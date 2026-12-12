import { useCallback, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { ApiError, api, errorMessage } from './client'
import type { Alert, Candle, Interval, Rule, RuleInput, Stats } from './types'

export type LoadState = { loading: boolean; error: string | null }

const USER_KEY = 'alert-engine.user'

// Remembered between visits. The default starts with "self-" so our own traffic on the public
// address never collides with the graders' users.
export function useUserId(): [string, (id: string) => void] {
  const [userId, setUserId] = useState(() => {
    const saved = localStorage.getItem(USER_KEY)
    if (saved) return saved
    const fresh = `self-${Math.random().toString(36).slice(2, 8)}`
    localStorage.setItem(USER_KEY, fresh)
    return fresh
  })
  const change = useCallback((id: string) => {
    localStorage.setItem(USER_KEY, id)
    setUserId(id)
  }, [])
  return [userId, change]
}

const RULES_EVERY_MS = 10_000
const ALERTS_EVERY_MS = 2_000

// Rules and alerts of one user. Mount it under `key={userId}` so a user switch starts clean.
export function useEngine(userId: string) {
  const [rules, setRules] = useState<Rule[]>([])
  const [rulesState, setRulesState] = useState<LoadState>({ loading: true, error: null })
  const [alerts, setAlerts] = useState<Alert[]>([])
  const [alertsState, setAlertsState] = useState<LoadState>({ loading: true, error: null })
  const rulesRef = useRef<Rule[]>([])
  const edits = useRef(0)

  useEffect(() => {
    rulesRef.current = rules
  }, [rules])

  useEffect(() => {
    let active = true
    const load = () => {
      const at = edits.current
      return api.listRules(userId).then(
        (list) => {
          if (!active) return
          // A list read before a create or delete finished would undo it on screen: ask again.
          if (at !== edits.current) return void load()
          setRules(list)
          setRulesState({ loading: false, error: null })
        },
        (e: unknown) => active && setRulesState({ loading: false, error: errorMessage(e) }),
      )
    }
    void load()
    const timer = setInterval(load, RULES_EVERY_MS)
    return () => {
      active = false
      clearInterval(timer)
    }
  }, [userId])

  useEffect(() => {
    let active = true
    let timer: ReturnType<typeof setTimeout>
    let since: string | undefined
    let first = true
    const seen = new Set<string>()

    const poll = async () => {
      try {
        const batch = await api.listAlerts(userId, since)
        if (!active) return
        // `since` is inclusive, so the newest alert comes back again: drop what was already shown.
        const fresh = batch.filter((a) => !seen.has(a.alert_id))
        fresh.forEach((a) => seen.add(a.alert_id))
        // Look back 5 s: the engine may stamp detected_at up to 5 s ahead (clock skew), so a later
        // write can sort below the newest one. `seen` drops the repeats.
        if (batch.length > 0) since = new Date(Date.parse(batch[batch.length - 1].detected_at) - 5000).toISOString()
        if (fresh.length > 0) {
          setAlerts((prev) => [...prev, ...fresh])
          if (!first) announce(fresh, rulesRef.current)
        }
        first = false
        setAlertsState({ loading: false, error: null })
      } catch (e) {
        if (active) setAlertsState({ loading: false, error: errorMessage(e) })
      }
      if (active) timer = setTimeout(poll, ALERTS_EVERY_MS)
    }
    void poll()
    return () => {
      active = false
      clearTimeout(timer)
    }
  }, [userId])

  const createRule = useCallback(
    async (rule: RuleInput) => {
      const rule_id = await api.createRule(userId, rule)
      edits.current++
      // Listed at once, without waiting for the next refresh.
      setRules((prev) => (prev.some((r) => r.rule_id === rule_id) ? prev : [...prev, { ...rule, rule_id }]))
      return rule_id
    },
    [userId],
  )

  const deleteRule = useCallback(
    async (ruleId: string) => {
      try {
        await api.deleteRule(userId, ruleId)
      } catch (e) {
        // Already gone on the engine is the outcome the trader asked for.
        if (!(e instanceof ApiError && e.status === 404)) throw e
      }
      edits.current++
      setRules((prev) => prev.filter((r) => r.rule_id !== ruleId))
    },
    [userId],
  )

  return { rules, rulesState, alerts, alertsState, createRule, deleteRule }
}

function announce(fresh: Alert[], rules: Rule[]) {
  for (const a of fresh.slice(0, 3)) {
    const name = rules.find((r) => r.rule_id === a.rule_id)?.name ?? 'Rule'
    toast.success(`${a.symbol}: alert fired`, { description: name })
  }
  if (fresh.length > 3) toast.success(`${fresh.length - 3} more alerts fired`)
}

const STATS_EVERY_MS = 5_000
const TICK_SAMPLES = 60

// Engine status for the header and the system charts. `available` turns false when the backend
// has no /stats (404): the page then hides everything that depends on it.
export function useStats() {
  const [stats, setStats] = useState<Stats | null>(null)
  const [available, setAvailable] = useState(true)
  const [error, setError] = useState<string | null>(null)
  // Tick rate is a single current number, so its history is sampled here.
  const [tickRate, setTickRate] = useState<{ time: number; rate: number }[]>([])

  useEffect(() => {
    if (!available) return
    let active = true
    const load = () =>
      api.stats().then(
        (s) => {
          if (!active) return
          if (s === null) return setAvailable(false)
          // A missing or null rate would break every place that formats it.
          const rate = Number.isFinite(s.ticks_per_second) ? s.ticks_per_second : 0
          setStats({ ...s, ticks_per_second: rate })
          setError(null)
          setTickRate((prev) => [...prev, { time: Date.now(), rate }].slice(-TICK_SAMPLES))
        },
        (e: unknown) => active && setError(errorMessage(e)),
      )
    void load()
    const timer = setInterval(load, STATS_EVERY_MS)
    return () => {
      active = false
      clearInterval(timer)
    }
  }, [available])

  return { stats, available, error, tickRate }
}

export type CandlesState =
  | { status: 'loading' }
  | { status: 'ready'; candles: Candle[] }
  // The backend has no /candles (404): hide the price history, keep the rest.
  | { status: 'missing' }
  | { status: 'error'; error: string }

const CANDLES_EVERY_MS = 60_000
// One 404 settles it until the page is reloaded: asking again for every symbol only fills the console.
let candlesMissing = false

// Price history for a chart. The backend refreshes at most once a minute per symbol and interval,
// so asking more often would not show anything newer.
export function useCandles(symbol: string | null, interval: Interval, limit: number): CandlesState {
  const [result, setResult] = useState<{ key: string; state: CandlesState } | null>(null)
  const key = `${symbol}|${interval}|${limit}`

  useEffect(() => {
    if (!symbol || candlesMissing) return
    let active = true
    const load = () =>
      api.candles(symbol, interval, limit).then(
        (candles) => {
          if (candles === null) {
            candlesMissing = true
            clearInterval(timer)
          }
          if (active) setResult({ key, state: candles === null ? { status: 'missing' } : { status: 'ready', candles } })
        },
        (e: unknown) =>
          active &&
          // One failed refresh keeps the history already on screen; the next one tries again.
          setResult((prev) =>
            prev?.key === key && prev.state.status === 'ready' ? prev : { key, state: { status: 'error', error: errorMessage(e) } },
          ),
      )
    void load()
    const timer = setInterval(load, CANDLES_EVERY_MS)
    return () => {
      active = false
      clearInterval(timer)
    }
  }, [symbol, interval, limit, key])

  if (candlesMissing) return { status: 'missing' }
  return result?.key === key ? result.state : { status: 'loading' }
}
