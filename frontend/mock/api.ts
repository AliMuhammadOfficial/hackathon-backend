// A stand-in for the alert engine, for building the page before the backend is up.
// It runs inside the Vite dev server only (`pnpm dev:mock`), so it can never ship in a build.
import type { IncomingMessage, ServerResponse } from 'node:http'
import type { Plugin } from 'vite'
import type { Alert, Candle, Condition, Rule } from '../src/api/types.ts'

const rules = new Map<string, Rule[]>()
const alerts = new Map<string, Alert[]>()
let nextId = 1

const iso = (d: Date) => d.toISOString()
const send = (res: ServerResponse, status: number, body?: unknown) => {
  res.statusCode = status
  if (body === undefined) return res.end()
  res.setHeader('Content-Type', 'application/json')
  res.end(JSON.stringify(body))
}
const readJson = (req: IncomingMessage) =>
  new Promise<unknown>((resolve) => {
    let raw = ''
    req.on('data', (c) => (raw += c))
    req.on('end', () => {
      try {
        resolve(JSON.parse(raw))
      } catch {
        resolve(undefined)
      }
    })
  })

const basePrice = (symbol: string) =>
  symbol.startsWith('BTC') ? 97000 : symbol.startsWith('ETH') ? 3400 : symbol.includes('/') ? 1.085 : 240

function walk(seed: string, n: number, base: number): number[] {
  let h = [...seed].reduce((a, c) => (a * 31 + c.charCodeAt(0)) >>> 0, 7)
  const rand = () => ((h = (h * 1664525 + 1013904223) >>> 0) / 2 ** 32 - 0.5) * 2
  const out: number[] = []
  let p = base
  for (let i = 0; i < n; i++) out.push((p *= 1 + rand() * 0.004))
  return out
}

function hasIntraday(c: Condition): boolean {
  if ('all' in c) return c.all.some(hasIntraday)
  if ('any' in c) return c.any.some(hasIntraday)
  return [c.left, c.right].some((o) => 'indicator' in o && o.indicator.interval !== '1day')
}

// Every few seconds one rule of each user fires, so the feed, the toasts and the markers can be seen.
function fireSomething() {
  for (const [user, list] of rules) {
    if (list.length === 0) continue
    const rule = list[Math.floor(Math.random() * list.length)]
    const symbol = rule.symbols[Math.floor(Math.random() * rule.symbols.length)]
    const now = new Date()
    const tick = new Date(Math.floor(now.getTime() / 60000) * 60000)
    const mine = alerts.get(user) ?? []
    mine.push({
      alert_id: `a${nextId++}`,
      rule_id: rule.rule_id,
      symbol,
      triggered_at: iso(tick),
      detected_at: iso(now),
      values: { price: Number((basePrice(symbol) * (1 + (Math.random() - 0.5) * 0.01)).toPrecision(7)) },
    })
    alerts.set(user, mine)
  }
}

export function mockApi(): Plugin {
  return {
    name: 'mock-alert-engine',
    configureServer(server) {
      const timer = setInterval(fireSomething, 7000)
      server.httpServer?.on('close', () => clearInterval(timer))

      server.middlewares.use(async (req, res, next) => {
        const url = new URL(req.url ?? '/', 'http://mock')
        const parts = url.pathname.split('/').filter(Boolean).map(decodeURIComponent)

        if (url.pathname === '/stats') {
          const minute = Math.floor(Date.now() / 60000) * 60000
          return send(res, 200, {
            stream: { connected: true, symbols: 4 },
            credits: {
              limit: 610,
              used_this_minute: 7,
              per_minute: Array.from({ length: 30 }, (_, i) => ({
                minute: iso(new Date(minute - (29 - i) * 60000)),
                used: Math.round(40 + 35 * Math.sin(i / 3) + (i === 22 ? 380 : 0)),
              })),
            },
            ticks_per_second: Number((3 + Math.random()).toFixed(1)),
            rules: [...rules.values()].reduce((n, l) => n + l.length, 0),
            alerts: [...alerts.values()].reduce((n, l) => n + l.length, 0),
          })
        }

        if (url.pathname === '/candles') {
          const symbol = url.searchParams.get('symbol') ?? ''
          const interval = url.searchParams.get('interval') ?? '1day'
          const limit = Math.min(Number(url.searchParams.get('limit')) || 60, 500)
          if (symbol.startsWith('EVAL:')) return send(res, 502, { error: `no price history for ${symbol}` })
          const stepMs = interval === '1day' ? 86400000 : interval === '1h' ? 3600000 : (parseInt(interval) || 1) * 60000
          const end = Math.floor(Date.now() / stepMs) * stepMs
          const closes = walk(symbol + interval, limit, basePrice(symbol))
          const candles: Candle[] = closes.map((close, i) => {
            const t = new Date(end - (limit - i) * stepMs)
            const open = i === 0 ? close : closes[i - 1]
            return {
              time: interval === '1day' ? iso(t).slice(0, 10) : iso(t),
              open,
              high: Math.max(open, close) * 1.001,
              low: Math.min(open, close) * 0.999,
              close,
            }
          })
          return send(res, 200, { candles })
        }

        if (parts[0] !== 'users' || !parts[1]) return next()
        const user = parts[1]
        const mine = rules.get(user) ?? []

        if (parts[2] === 'rules' && parts.length === 3 && req.method === 'GET') return send(res, 200, { rules: mine })

        if (parts[2] === 'rules' && parts.length === 3 && req.method === 'POST') {
          const body = (await readJson(req)) as Partial<Rule> | undefined
          if (!body || typeof body.name !== 'string' || body.name === '') return send(res, 400, { error: 'name is required' })
          if (!Array.isArray(body.symbols) || body.symbols.length === 0)
            return send(res, 400, { error: 'symbols must list at least one symbol' })
          if (!body.condition) return send(res, 400, { error: 'condition is required' })
          if (body.symbols.some((s) => s === 'BAD'))
            return send(res, 400, { error: 'symbols[0]: "BAD" is not a known symbol' })
          const rule: Rule = { rule_id: `r${nextId++}`, name: body.name, symbols: body.symbols, condition: body.condition }
          rules.set(user, [...mine, rule])
          return send(res, 201, { rule_id: rule.rule_id })
        }

        if (parts[2] === 'rules' && parts.length === 4 && req.method === 'DELETE') {
          if (!mine.some((r) => r.rule_id === parts[3])) return send(res, 404, { error: 'rule not found' })
          rules.set(user, mine.filter((r) => r.rule_id !== parts[3]))
          return send(res, 204)
        }

        if (parts[2] === 'rules' && parts[4] === 'backtest' && req.method === 'GET') {
          const rule = mine.find((r) => r.rule_id === parts[3])
          if (!rule) return send(res, 404, { error: 'rule not found' })
          if (hasIntraday(rule.condition))
            return send(res, 400, { error: 'backtest covers daily rules only: this rule uses an intraday indicator' })
          const today = Math.floor(Date.now() / 86400000) * 86400000
          return send(res, 200, {
            alerts: rule.symbols.flatMap((symbol) => {
              const closes = walk(symbol + '1day', 60, basePrice(symbol))
              return [22, 9, 3].map((ago) => ({
                symbol,
                triggered_at: iso(new Date(today - ago * 86400000)).slice(0, 10),
                values: { price: Number(closes[60 - ago].toPrecision(7)) },
              }))
            }),
          })
        }

        if (parts[2] === 'alerts' && req.method === 'GET') {
          const since = url.searchParams.get('since')
          const list = alerts.get(user) ?? []
          return send(res, 200, { alerts: since ? list.filter((a) => a.detected_at >= since) : list })
        }

        next()
      })
    },
  }
}
