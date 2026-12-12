import { expect, test } from 'vitest'
import { formatLatency } from './format'

test('a delay is shown only when the two times measure one', () => {
  expect(formatLatency('2026-12-12T10:05:00.120Z', '2026-12-12T10:05:00.480Z')).toBe('360 ms')
  expect(formatLatency('2026-12-12T10:05:07.000Z', '2026-12-12T10:05:09.400Z')).toBe('2 s')
  // a live tick stamped with its minute: the gap is rounding
  expect(formatLatency('2026-12-12T10:05:00.000Z', '2026-12-12T10:05:58.000Z')).toBe('')
  expect(formatLatency('2026-12-12T10:05:00.000Z', '2026-12-12T10:05:00.200Z')).toBe('')
  // equal times: the engine set the detection time from the tick
  expect(formatLatency('2026-12-12T10:05:07.300Z', '2026-12-12T10:05:07.300Z')).toBe('')
  // a candle date
  expect(formatLatency('2026-12-11', '2026-12-12T10:05:00.200Z')).toBe('')
})
