import { expect, test } from 'vitest'
import type { RuleInput } from '@/api/types'
import {
  TEMPLATES,
  autoName,
  blankRule,
  canBacktest,
  describeCondition,
  draftProblems,
  newIndicator,
  priceLevel,
  ruleKind,
  toRuleInput,
} from './condition'

const template = (id: string) => TEMPLATES.find((t) => t.id === id)!.build()

// The exact bodies the API must accept, written out by hand from the brief's rule format.
test('each template is the exact JSON the API accepts', () => {
  expect(toRuleInput({ ...template('price-level'), condition: { left: { price: {} }, op: 'crosses_above', right: { value: 97000 } } })).toEqual({
    name: 'BTC/USD price crosses above 97000',
    symbols: ['BTC/USD'],
    condition: { left: { price: {} }, op: 'crosses_above', right: { value: 97000 } },
  })
  expect(toRuleInput(template('rsi-oversold'))).toEqual({
    name: 'BTC/USD RSI(14) 5min is below 30',
    symbols: ['BTC/USD'],
    condition: { left: { indicator: { name: 'rsi', interval: '5min', time_period: 14 } }, op: 'lt', right: { value: 30 } },
  })
  expect(toRuleInput(template('price-sma'))).toEqual({
    name: 'EUR/USD price crosses above SMA(20) 5min',
    symbols: ['EUR/USD'],
    condition: { left: { price: {} }, op: 'crosses_above', right: { indicator: { name: 'sma', interval: '5min', time_period: 20 } } },
  })
  expect(toRuleInput(template('daily-sma'))).toEqual({
    name: 'AAPL price crosses above SMA(50) daily',
    symbols: ['AAPL'],
    condition: { left: { price: {} }, op: 'crosses_above', right: { indicator: { name: 'sma', interval: '1day', time_period: 50 } } },
  })
  expect(toRuleInput(template('earnings-rsi'))).toEqual({
    name: 'AAPL latest earnings surprise % is above 0 and RSI(14) daily is below 40',
    symbols: ['AAPL'],
    condition: {
      all: [
        { left: { field: 'earnings.earnings.0.surprise_prc' }, op: 'gt', right: { value: 0 } },
        { left: { indicator: { name: 'rsi', interval: '1day', time_period: 14 } }, op: 'lt', right: { value: 40 } },
      ],
    },
  })
  expect(TEMPLATES).toHaveLength(5)
})

test('a name the trader typed is kept', () => {
  expect(toRuleInput({ ...template('rsi-oversold'), name: '  Dip buy ' }).name).toBe('Dip buy')
})

test('the brief example reads as one sentence, with nested groups in brackets', () => {
  const brief: RuleInput['condition'] = {
    all: [
      { left: { price: {} }, op: 'crosses_above', right: { value: 1.085 } },
      { left: { indicator: { name: 'rsi', interval: '5min', time_period: 14 } }, op: 'lt', right: { value: 40 } },
    ],
  }
  expect(describeCondition(brief)).toBe('price crosses above 1.085 and RSI(14) 5min is below 40')
  expect(describeCondition({ any: [brief, { left: { price: {} }, op: 'lte', right: { value: 1 } }] })).toBe(
    '(price crosses above 1.085 and RSI(14) 5min is below 40) or price is at or below 1',
  )
  expect(describeCondition({ all: [] })).toBe('nothing yet')
})

test('indicator defaults and the output selector', () => {
  expect(newIndicator('macd', '1h')).toEqual({ name: 'macd', interval: '1h', fast_period: 12, slow_period: 26, signal_period: 9 })
  expect(newIndicator('bbands', '1day')).toEqual({ name: 'bbands', interval: '1day', time_period: 20, sd: 2, output: 'middle_band' })
  expect(
    describeCondition({
      left: { indicator: newIndicator('macd', '1h') },
      op: 'crosses_above',
      right: { indicator: { ...newIndicator('macd', '1h'), output: 'macd_signal' } },
    }),
  ).toBe('MACD(12, 26, 9) 1h crosses above MACD signal line(12, 26, 9) 1h')
})

test('rule kind follows the operands', () => {
  expect(ruleKind(template('price-level').condition)).toBe('stream')
  expect(ruleKind(template('rsi-oversold').condition)).toBe('stream')
  expect(ruleKind(template('daily-sma').condition)).toBe('daily')
  expect(ruleKind(template('earnings-rsi').condition)).toBe('daily')
  expect(
    ruleKind({
      all: [template('rsi-oversold').condition, template('daily-sma').condition],
    }),
  ).toBe('mixed')
})

// The engine answers a backtest for everything except intraday indicators (seen on the real engine).
test('backtest is offered for price-only and daily rules, not for intraday indicators', () => {
  expect(canBacktest(template('price-level').condition)).toBe(true)
  expect(canBacktest(template('daily-sma').condition)).toBe(true)
  expect(canBacktest(template('earnings-rsi').condition)).toBe(true)
  expect(canBacktest(template('rsi-oversold').condition)).toBe(false)
  expect(canBacktest({ any: [template('daily-sma').condition, template('price-sma').condition] })).toBe(false)
})

test('problems are found before sending', () => {
  // A blank form with only a symbol added has no level yet, so it cannot be sent.
  expect(draftProblems({ ...blankRule(), symbols: ['BTC/USD'] })).toHaveLength(1)
  expect(draftProblems(template('rsi-oversold'))).toEqual([])
  expect(draftProblems(template('price-level'))).toEqual(['Enter a number for every value, with digits and a dot only: 97500 or 1.085.'])
  expect(draftProblems({ name: '', symbols: [], condition: { all: [] } })).toEqual([
    'Add at least one symbol.',
    'A group needs at least one condition.',
  ])
  expect(draftProblems({ name: '', symbols: ['X'], condition: { left: { price: {} }, op: 'gt', right: { value: NaN } } })).toEqual([
    'Enter a number for every value, with digits and a dot only: 97500 or 1.085.',
  ])
  expect(
    draftProblems({ name: '', symbols: ['X'], condition: { all: [template('rsi-oversold').condition, template('daily-sma').condition] } }),
  ).toHaveLength(1)
})

test('the price level for the chart and the automatic name', () => {
  expect(priceLevel({ all: [template('rsi-oversold').condition, { left: { value: 5 }, op: 'lt', right: { price: {} } }] })).toBe(5)
  expect(priceLevel(template('rsi-oversold').condition)).toBeNull()
  expect(autoName({ name: '', symbols: ['A'.repeat(90)], condition: template('rsi-oversold').condition })).toHaveLength(80)
})
