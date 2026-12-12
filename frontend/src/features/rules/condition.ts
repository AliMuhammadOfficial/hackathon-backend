import type { Comparison, Condition, Indicator, Interval, Operand, Operator, RuleInput } from '@/api/types'

// The editor works on the API's own JSON, so what the trader sees is what is sent: no second model.

export const OPERATORS: { op: Operator; label: string }[] = [
  { op: 'crosses_above', label: 'crosses above' },
  { op: 'crosses_below', label: 'crosses below' },
  { op: 'gt', label: 'is above' },
  { op: 'gte', label: 'is at or above' },
  { op: 'lt', label: 'is below' },
  { op: 'lte', label: 'is at or below' },
]

export const INTERVALS: { interval: Interval; label: string }[] = [
  { interval: '1min', label: '1 min' },
  { interval: '5min', label: '5 min' },
  { interval: '15min', label: '15 min' },
  { interval: '30min', label: '30 min' },
  { interval: '1h', label: '1 hour' },
  { interval: '1day', label: 'Daily' },
]

// The key that picks one line of an indicator with several (MACD, Bollinger Bands).
// It is an open question with the organisers, so it lives in one place.
export const OUTPUT_KEY = 'output'

export type IndicatorSpec = {
  name: string
  label: string
  params: { key: string; label: string; default: number }[]
  outputs?: { key: string; label: string }[]
  // The output the engine uses when the key is absent; it is not sent. Without one the key is always sent.
  implicitOutput?: string
}

// The six indicators the engine computes on the live stream; daily rules accept the same six.
export const INDICATORS: IndicatorSpec[] = [
  { name: 'sma', label: 'SMA', params: [{ key: 'time_period', label: 'Period', default: 9 }] },
  { name: 'ema', label: 'EMA', params: [{ key: 'time_period', label: 'Period', default: 9 }] },
  { name: 'rsi', label: 'RSI', params: [{ key: 'time_period', label: 'Period', default: 14 }] },
  { name: 'roc', label: 'Change %', params: [{ key: 'time_period', label: 'Candles', default: 9 }] },
  {
    name: 'macd',
    label: 'MACD',
    params: [
      { key: 'fast_period', label: 'Fast', default: 12 },
      { key: 'slow_period', label: 'Slow', default: 26 },
      { key: 'signal_period', label: 'Signal', default: 9 },
    ],
    outputs: [
      { key: 'macd', label: 'MACD line' },
      { key: 'macd_signal', label: 'Signal line' },
      { key: 'macd_hist', label: 'Histogram' },
    ],
    implicitOutput: 'macd',
  },
  {
    name: 'bbands',
    label: 'Bollinger',
    params: [
      { key: 'time_period', label: 'Period', default: 20 },
      { key: 'sd', label: 'Std dev', default: 2 },
    ],
    outputs: [
      { key: 'middle_band', label: 'Middle band' },
      { key: 'upper_band', label: 'Upper band' },
      { key: 'lower_band', label: 'Lower band' },
    ],
  },
]

export const FIELD_SUGGESTIONS: { path: string; label: string }[] = [
  { path: 'earnings.earnings.0.surprise_prc', label: 'Latest earnings surprise %' },
  { path: 'earnings.earnings.0.eps_actual', label: 'Latest EPS (actual)' },
  { path: 'statistics.valuations_metrics.trailing_pe', label: 'Trailing P/E' },
  { path: 'statistics.valuations_metrics.forward_pe', label: 'Forward P/E' },
  { path: 'statistics.valuations_metrics.market_capitalization', label: 'Market cap' },
  { path: 'income_statement.income_statement.0.sales', label: 'Latest sales' },
]

export const SYMBOL_SUGGESTIONS = [
  'BTC/USD', 'ETH/USD', 'EUR/USD', 'GBP/USD', 'USD/JPY', 'AAPL', 'MSFT', 'NVDA', 'TSLA', 'SPY', 'QQQ',
]

export function indicatorSpec(name: string): IndicatorSpec | undefined {
  return INDICATORS.find((i) => i.name === name)
}

export function newIndicator(name: string, interval: Interval): Indicator {
  const out: Indicator = { name, interval }
  const spec = indicatorSpec(name)
  for (const p of spec?.params ?? []) out[p.key] = p.default
  if (spec?.outputs && !spec.implicitOutput) out[OUTPUT_KEY] = spec.outputs[0].key
  return out
}

export function isGroup(c: Condition): c is { all: Condition[] } | { any: Condition[] } {
  return 'all' in c || 'any' in c
}

export function groupItems(c: Condition): Condition[] {
  return 'all' in c ? c.all : 'any' in c ? c.any : []
}

export function operandKind(o: Operand): 'value' | 'price' | 'indicator' | 'field' {
  return 'value' in o ? 'value' : 'price' in o ? 'price' : 'indicator' in o ? 'indicator' : 'field'
}

export const blankComparison = (): Comparison => ({
  left: { price: {} },
  op: 'crosses_above',
  // Empty, so a level nobody typed cannot be sent.
  right: { value: NaN },
})

export const blankRule = (): RuleInput => ({ name: '', symbols: [], condition: blankComparison() })

const intervalLabel = (i: Interval) => (i === '1day' ? 'daily' : i)

export function describeOperand(o: Operand): string {
  if ('value' in o) return String(o.value)
  if ('price' in o) return 'price'
  if ('field' in o) return FIELD_SUGGESTIONS.find((f) => f.path === o.field)?.label.toLowerCase() ?? o.field
  const ind = o.indicator
  const spec = indicatorSpec(ind.name)
  const params = (spec?.params ?? []).map((p) => ind[p.key]).filter((v) => v !== undefined)
  const output = spec?.outputs?.find((x) => x.key === ind[OUTPUT_KEY])
  const head = output && output.key !== spec?.implicitOutput ? `${spec?.label} ${output.label.toLowerCase()}` : (spec?.label ?? ind.name)
  return `${head}${params.length ? `(${params.join(', ')})` : ''} ${intervalLabel(ind.interval)}`
}

// One plain sentence for the whole tree, for example "price crosses above 1.085 and RSI(14) 5min is below 40".
export function describeCondition(c: Condition, nested = false): string {
  if (isGroup(c)) {
    const items = groupItems(c)
    if (items.length === 0) return 'nothing yet'
    const text = items.map((i) => describeCondition(i, true)).join('all' in c ? ' and ' : ' or ')
    return nested && items.length > 1 ? `(${text})` : text
  }
  const op = OPERATORS.find((x) => x.op === c.op)?.label ?? c.op
  return `${describeOperand(c.left)} ${op} ${describeOperand(c.right)}`
}

function operands(c: Condition): Operand[] {
  return isGroup(c) ? groupItems(c).flatMap(operands) : [c.left, c.right]
}

// The engine derives the kind: daily when the rule reads a daily indicator or a fundamentals field,
// live otherwise. Mixing daily and intraday in one rule is rejected.
export function ruleKind(c: Condition): 'stream' | 'daily' | 'mixed' {
  let daily = false
  let intraday = false
  for (const o of operands(c)) {
    if ('field' in o) daily = true
    else if ('indicator' in o) {
      if (o.indicator.interval === '1day') daily = true
      else intraday = true
    }
  }
  return daily && intraday ? 'mixed' : daily ? 'daily' : 'stream'
}

// The engine backtests on daily closes: price, numbers, daily indicators and fundamentals all work,
// and only an intraday indicator is refused.
export const canBacktest = (c: Condition) =>
  !operands(c).some((o) => 'indicator' in o && o.indicator.interval !== '1day')

export function autoName(rule: RuleInput): string {
  const text = `${rule.symbols.join(', ')} ${describeCondition(rule.condition)}`.trim()
  return text.length > 80 ? `${text.slice(0, 77)}...` : text
}

// Problems the trader can fix before sending. The engine's validation stays the authority.
export function draftProblems(rule: RuleInput): string[] {
  const problems: string[] = []
  if (rule.symbols.length === 0) problems.push('Add at least one symbol.')
  const walk = (c: Condition) => {
    if (isGroup(c)) {
      if (groupItems(c).length === 0) problems.push('A group needs at least one condition.')
      groupItems(c).forEach(walk)
      return
    }
    for (const o of [c.left, c.right]) {
      if ('value' in o && !Number.isFinite(o.value)) problems.push('Enter a number for every value, with digits and a dot only: 97500 or 1.085.')
      if ('field' in o && o.field.trim() === '') problems.push('Choose a fundamentals field.')
    }
  }
  walk(rule.condition)
  if (ruleKind(rule.condition) === 'mixed')
    problems.push('Daily indicators and fundamentals cannot be combined with intraday indicators in one rule.')
  return [...new Set(problems)]
}

// What is sent: the draft with a name filled in when the trader left it empty.
export function toRuleInput(draft: RuleInput): RuleInput {
  return { ...draft, name: draft.name.trim() || autoName(draft) }
}

// The first comparison of price against a constant, used to draw the level on the chart.
export function priceLevel(c: Condition): number | null {
  if (isGroup(c)) {
    for (const item of groupItems(c)) {
      const level = priceLevel(item)
      if (level !== null) return level
    }
    return null
  }
  if ('price' in c.left && 'value' in c.right) return c.right.value
  if ('price' in c.right && 'value' in c.left) return c.left.value
  return null
}

export type Template = { id: string; title: string; hint: string; build: () => RuleInput }

export const TEMPLATES: Template[] = [
  {
    id: 'price-level',
    title: 'Price crosses a level',
    hint: 'Live, on every tick',
    build: () => ({
      name: '',
      symbols: ['BTC/USD'],
      // The level starts empty, so the rule cannot be sent before the trader types one.
      condition: { left: { price: {} }, op: 'crosses_above', right: { value: NaN } },
    }),
  },
  {
    id: 'rsi-oversold',
    title: 'RSI oversold',
    hint: 'Live, 5 min candles',
    build: () => ({
      name: '',
      symbols: ['BTC/USD'],
      condition: {
        left: { indicator: { name: 'rsi', interval: '5min', time_period: 14 } },
        op: 'lt',
        right: { value: 30 },
      },
    }),
  },
  {
    id: 'price-sma',
    title: 'Price crosses its SMA',
    hint: 'Live, 5 min candles',
    build: () => ({
      name: '',
      symbols: ['EUR/USD'],
      condition: {
        left: { price: {} },
        op: 'crosses_above',
        right: { indicator: { name: 'sma', interval: '5min', time_period: 20 } },
      },
    }),
  },
  {
    id: 'daily-sma',
    title: 'Daily close above SMA',
    hint: 'Daily, can be backtested',
    build: () => ({
      name: '',
      symbols: ['AAPL'],
      condition: {
        left: { price: {} },
        op: 'crosses_above',
        right: { indicator: { name: 'sma', interval: '1day', time_period: 50 } },
      },
    }),
  },
  {
    id: 'earnings-rsi',
    title: 'Earnings beat, low RSI',
    hint: 'Daily, fundamentals',
    build: () => ({
      name: '',
      symbols: ['AAPL'],
      condition: {
        all: [
          { left: { field: 'earnings.earnings.0.surprise_prc' }, op: 'gt', right: { value: 0 } },
          { left: { indicator: { name: 'rsi', interval: '1day', time_period: 14 } }, op: 'lt', right: { value: 40 } },
        ],
      },
    }),
  },
]
