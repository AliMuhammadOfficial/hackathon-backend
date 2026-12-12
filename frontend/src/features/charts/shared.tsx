import type { Alert, Candle, Rule } from '@/api/types'
import { alertPrice, parseTime } from '@/lib/format'

// The data behind the charts, kept apart from the components so it stays plain functions.

const MINUTE = 60_000
export const DAY = 24 * 60 * MINUTE

// An outline in the card colour keeps a reference line's label readable where the data runs through it.
export const LABEL_HALO = { stroke: 'var(--card)', strokeWidth: 3, paintOrder: 'stroke' } as const

// Chart chrome shared by every chart on the page: quiet axis text, a hover line and the tooltip surface.
export const AXIS_TICK = { fontSize: 11 }
// Inline, because the chart wrapper's own stylesheet rule would win over a stroke attribute.
export const TIP_CURSOR = { style: { stroke: 'var(--chart-cursor)' } }
export const TIP_SURFACE = 'rounded-xl border-0 bg-popover px-3 py-2 shadow-lg'
// The plot hides its own focus outline, so the wrapper shows one ring while the keyboard is inside.
export const CHART_FOCUS = 'rounded-lg has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-ring'

// An alert placed on the price chart.
export type Mark = { id: number; t: number; y: number; values: Record<string, unknown> }
// One moment on the price chart: a candle close, the alerts fired at that time, or both.
export type PriceRow = { t: number; close?: number; alert?: number; marks?: Mark[] }
export type PriceSeries = { rows: PriceRow[]; marks: Mark[]; earlier: number }

// Live alerts and backtest alerts both carry these two.
type Firing = { triggered_at: string; values: Record<string, unknown> }

function nearestClose(closes: { t: number; close: number }[], t: number): number | null {
  if (closes.length === 0) return null
  return closes.reduce((best, p) => (Math.abs(p.t - t) < Math.abs(best.t - t) ? p : best)).close
}

const MAX_UNBOUNDED = 200

// Candles and alerts on one time line, one row per moment, because the tooltip reads a row.
export function priceSeries(candles: Candle[], alerts: Firing[]): PriceSeries {
  const closes = candles
    .map((c) => ({ t: parseTime(c.time).getTime(), close: c.close }))
    .filter((p) => Number.isFinite(p.t) && Number.isFinite(p.close))
    .sort((a, b) => a.t - b.t)
  const byTime = new Map<number, PriceRow>(closes.map((p) => [p.t, { ...p }]))
  const from = closes.length > 0 ? closes[0].t : -Infinity
  // Without candles nothing bounds the window, so only the newest alerts are plotted and the rest counted.
  const skip = closes.length > 0 ? 0 : Math.max(0, alerts.length - MAX_UNBOUNDED)
  let earlier = skip
  alerts.forEach((a, id) => {
    if (id < skip) return
    const t = parseTime(a.triggered_at).getTime()
    if (!Number.isFinite(t)) return
    // The alert history is longer than the price history: older alerts are counted, not squeezed in.
    if (t < from) {
      earlier++
      return
    }
    const y = alertPrice(a.values) ?? nearestClose(closes, t)
    if (y === null) return
    const row = byTime.get(t) ?? { t }
    row.alert = y
    row.marks = [...(row.marks ?? []), { id, t, y, values: a.values }]
    byTime.set(t, row)
  })
  const rows = [...byTime.values()].sort((a, b) => a.t - b.t)
  return { rows, marks: rows.flatMap((r) => r.marks ?? []), earlier }
}

const TICK_STEPS = [
  ...[1, 2, 5, 10, 15, 20, 30, 60, 120, 180, 360, 720].map((m) => m * MINUTE),
  ...[1, 2, 7, 14, 28, 56, 112, 224, 448].map((d) => d * DAY),
]

// Ticks on round clock times or dates: a time scale left to itself picks arbitrary moments.
// Steps are multiples from the epoch, so day steps fall on UTC midnight, which is what formatDay prints.
// `least` is the smallest step the labels can tell apart: a day when they print dates.
export function timeTicks(min: number, max: number, count = 7, least = MINUTE): number[] {
  const step = TICK_STEPS.find((s) => s >= least && (max - min) / s <= count) ?? TICK_STEPS[TICK_STEPS.length - 1]
  const ticks: number[] = []
  for (let t = Math.ceil(min / step) * step; t <= max; t += step) ticks.push(t)
  return ticks
}

// Round values that cover lo to hi, so an axis reads 97,000 and not 96,812.34. Needs lo < hi.
export function niceTicks(lo: number, hi: number, count = 4): number[] {
  const raw = (hi - lo) / count
  const magnitude = 10 ** Math.floor(Math.log10(raw))
  const step = ([1, 2, 2.5, 5].find((m) => m * magnitude >= raw) ?? 10) * magnitude
  const first = Math.floor(lo / step)
  const last = Math.ceil(hi / step)
  return Array.from({ length: last - first + 1 }, (_, i) => (first + i) * step)
}

// The price axis: the closes, the markers and the level, with a little room above and below.
export function priceTicks(rows: PriceRow[], level: number | null): number[] {
  const ys = rows.flatMap((r) => [...(r.close === undefined ? [] : [r.close]), ...(r.marks ?? []).map((m) => m.y)])
  if (level !== null) ys.push(level)
  const lo = Math.min(...ys)
  const hi = Math.max(...ys)
  const pad = (hi - lo) * 0.05 || Math.abs(hi) * 0.01 || 1
  // A price is never negative, so the room below it stops at zero.
  return niceTicks(lo >= 0 ? Math.max(0, lo - pad) : lo - pad, hi + pad)
}

export const BUCKET_MS = 5 * MINUTE
const BUCKETS = 12
const SLOTS = ['s1', 's2', 's3', 's4'] as const

export type SeriesKey = (typeof SLOTS)[number] | 'other'
export type BucketRow = { t: number } & Partial<Record<SeriesKey, number>>
export type BucketSeries = { key: SeriesKey; name: string; count: number }

// Colour follows the rule: a rule keeps the slot it was first given, and the slot is freed only when
// the rule is deleted or has no alert left in the hour.
const held = new Map<string, SeriesKey>()

// Alerts of the hour that ends at `end`, counted per five minutes and per rule.
export function alertBuckets(rules: Rule[], alerts: Alert[], end: number, slot = held) {
  const start = end - BUCKETS * BUCKET_MS
  const recent = alerts.flatMap((a) => {
    const t = parseTime(a.detected_at).getTime()
    return t >= start ? [{ rule_id: a.rule_id, t }] : []
  })
  const counts = new Map<string, number>()
  for (const a of recent) counts.set(a.rule_id, (counts.get(a.rule_id) ?? 0) + 1)
  const count = (r: Rule) => counts.get(r.rule_id) ?? 0

  for (const id of [...slot.keys()]) {
    if (!counts.has(id) || !rules.some((r) => r.rule_id === id)) slot.delete(id)
  }
  // The free slots go to the busiest rules without one; every other rule is counted under "Other".
  const taken = new Set(slot.values())
  const waiting = rules.filter((r) => count(r) > 0 && !slot.has(r.rule_id)).sort((a, b) => count(b) - count(a))
  SLOTS.filter((key) => !taken.has(key)).forEach((key, k) => {
    if (waiting[k]) slot.set(waiting[k].rule_id, key)
  })

  const rows: BucketRow[] = Array.from({ length: BUCKETS }, (_, i) => ({ t: start + i * BUCKET_MS }))
  for (const a of recent) {
    // An engine clock a little ahead of this one lands in the current bucket, not outside the chart.
    const row = rows[Math.min(BUCKETS - 1, Math.floor((a.t - start) / BUCKET_MS))]
    const key = slot.get(a.rule_id) ?? 'other'
    row[key] = (row[key] ?? 0) + 1
  }

  const named = SLOTS.flatMap((key): BucketSeries[] => {
    const rule = rules.find((r) => slot.get(r.rule_id) === key)
    return rule ? [{ key, name: rule.name, count: count(rule) }] : []
  })
  const other = recent.length - named.reduce((n, s) => n + s.count, 0)
  const series = [...named, { key: 'other', name: 'Other', count: other } satisfies BucketSeries].filter((s) => s.count > 0)
  return { rows, series, total: recent.length }
}
