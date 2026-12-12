// Times from the engine are UTC: "2026-12-12T15:00:00.480Z" for alerts, "2026-12-11" for daily
// candles and backtests. A provider-style "2026-12-12 15:00:00" is read as UTC too.
export function parseTime(s: string): Date {
  if (/^\d{4}-\d{2}-\d{2}$/.test(s)) return new Date(`${s}T00:00:00Z`)
  const iso = s.replace(' ', 'T')
  return new Date(/[zZ]|[+-]\d{2}:?\d{2}$/.test(iso) ? iso : `${iso}Z`)
}

const clock = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false })
const clockShort = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', hour12: false })
const day = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' })
const dayUtc = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric', timeZone: 'UTC' })

// Local time of day, "15:00:02".
export const formatClock = (d: Date) => clock.format(d)
// Local time of day without seconds, "15:00", for chart axes.
export const formatClockShort = (d: Date) => clockShort.format(d)

// "15:00:02" today, "Dec 11, 15:00:02" on another day.
export function formatWhen(d: Date): string {
  const today = new Date().toDateString() === d.toDateString()
  return today ? clock.format(d) : `${day.format(d)}, ${clock.format(d)}`
}

// A calendar date from the engine ("2026-12-11"), shown without shifting it into the local zone.
export const formatDay = (d: Date) => dayUtc.format(d)

const number = new Intl.NumberFormat('en-US', { maximumSignificantDigits: 7 })
export const formatNumber = (n: number) => number.format(n)

// Time between the tick and the engine noticing it, or '' when the two times do not measure a delay:
// a live tick is stamped with its minute, equal times mean the engine set one from the other, and an
// hour or more is a candle date or replayed time.
export function formatLatency(triggeredAt: string, detectedAt: string): string {
  const at = parseTime(triggeredAt).getTime()
  const ms = parseTime(detectedAt).getTime() - at
  if (!Number.isFinite(ms) || ms <= 0 || ms >= 3_600_000 || at % 60_000 === 0) return ''
  if (ms < 1000) return `${Math.round(ms)} ms`
  const s = Math.round(ms / 1000)
  return s < 60 ? `${s} s` : `${Math.floor(s / 60)} min ${s % 60} s`
}

// The engine may shape `values` any way it likes: show every number it holds as "name value".
export function flattenValues(values: unknown, prefix = ''): [string, string][] {
  if (values === null || values === undefined) return []
  if (typeof values !== 'object') {
    return [[prefix || 'value', typeof values === 'number' ? formatNumber(values) : String(values)]]
  }
  return Object.entries(values).flatMap(([k, v]) => flattenValues(v, prefix ? `${prefix}.${k}` : k))
}

// The price in an alert's values when the engine reports one, for chart markers.
export function alertPrice(values: Record<string, unknown> | null): number | null {
  const direct = values?.price
  if (typeof direct === 'number') return direct
  const nested = flattenValues(values).find(([k]) => k === 'price' || k.endsWith('.price'))
  if (!nested) return null
  const n = Number(nested[1].replaceAll(',', ''))
  return Number.isFinite(n) ? n : null
}
