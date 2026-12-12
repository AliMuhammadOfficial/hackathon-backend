import { expect, test } from 'vitest'
import type { Alert, Rule } from '@/api/types'
import { alertBuckets, priceSeries, type SeriesKey } from './shared'

const END = Date.UTC(2026, 11, 12, 12, 0, 0)
const rule = (id: string): Rule => ({ rule_id: id, name: id, symbols: ['X'], condition: { left: { price: {} }, op: 'gt', right: { value: 1 } } })
const fire = (id: string, n: number): Alert[] =>
  Array.from({ length: n }, (_, i) => ({
    alert_id: `${id}-${i}`,
    rule_id: id,
    symbol: 'X',
    triggered_at: new Date(END - 60_000).toISOString(),
    detected_at: new Date(END - 60_000).toISOString(),
    values: { price: 1 },
  }))

test('a rule keeps its colour slot when other rules get busier or are deleted', () => {
  const slots = new Map<string, SeriesKey>()
  const rules = ['a', 'b', 'c', 'd', 'e'].map(rule)
  const before = [...fire('a', 1), ...fire('b', 5), ...fire('c', 5), ...fire('d', 5)]
  const key = (alerts: Alert[], list: Rule[], name: string) => alertBuckets(list, alerts, END, slots).series.find((s) => s.name === name)?.key
  const a = key(before, rules, 'a')
  const b = key(before, rules, 'b')
  // A fifth rule fires more than the first: the first keeps its colour and the newcomer is "Other".
  const after = [...before, ...fire('e', 2)]
  expect(key(after, rules, 'a')).toBe(a)
  expect(alertBuckets(rules, after, END, slots).series.find((s) => s.key === 'other')?.count).toBe(2)
  // Deleting the first rule frees its slot for the newcomer and moves nobody else.
  const without = rules.slice(1)
  expect(key(after, without, 'b')).toBe(b)
  expect(key(after, without, 'e')).toBe(a)
})

test('without candles only the newest 200 alerts are plotted and the rest are counted', () => {
  const alerts = Array.from({ length: 230 }, (_, i) => ({ triggered_at: new Date(END + i * 60_000).toISOString(), values: { price: i } }))
  const series = priceSeries([], alerts)
  expect(series.marks).toHaveLength(200)
  expect(series.earlier).toBe(30)
  expect(series.marks[0].y).toBe(30)
})
