// Shapes of the alert engine's HTTP API, as fixed by the brief and by BE-08-01 in TASKS.md.

export type Operator = 'gt' | 'gte' | 'lt' | 'lte' | 'crosses_above' | 'crosses_below'
export type Interval = '1min' | '5min' | '15min' | '30min' | '1h' | '1day'

// `name` and `interval` are ours; every other key is a parameter passed to the indicator.
export type Indicator = { name: string; interval: Interval; [param: string]: string | number }

export type Operand =
  | { value: number }
  | { price: Record<string, never> }
  | { indicator: Indicator }
  | { field: string }

export type Comparison = { left: Operand; op: Operator; right: Operand }
export type Condition = { all: Condition[] } | { any: Condition[] } | Comparison

export type RuleInput = { name: string; symbols: string[]; condition: Condition }
export type Rule = RuleInput & { rule_id: string }

// `values` is "in any shape you like" in the brief, so it is displayed generically.
export type Alert = {
  alert_id: string
  rule_id: string
  symbol: string
  triggered_at: string
  detected_at: string
  values: Record<string, unknown>
}

export type BacktestAlert = { symbol: string; triggered_at: string; values: Record<string, unknown> }

export type Stats = {
  stream: { connected: boolean; symbols: number }
  credits: { limit: number; used_this_minute: number; per_minute: { minute: string; used: number }[] }
  ticks_per_second: number
  rules: number
  alerts: number
}

export type Candle = { time: string; open: number; high: number; low: number; close: number }
