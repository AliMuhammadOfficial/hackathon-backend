import type { Alert, BacktestAlert, Candle, Interval, Rule, RuleInput, Stats } from './types'

// Carries the engine's own reason (`{"error": "..."}`) so the page can show it as is.
export class ApiError extends Error {
  status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

export function errorMessage(e: unknown): string {
  return e instanceof Error ? e.message : 'Something went wrong.'
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  let res: Response
  try {
    res = await fetch(path, init)
  } catch {
    throw new ApiError(0, 'Cannot reach the alert engine. Check the connection.')
  }
  if (res.status === 204) return undefined as T
  const body: unknown = await res.json().catch(() => null)
  if (!res.ok) {
    const reason = (body as { error?: unknown } | null)?.error
    throw new ApiError(res.status, typeof reason === 'string' ? reason : `The engine answered ${res.status}.`)
  }
  return body as T
}

// The read endpoints for the page are optional in the backend: a 404 means "not built", not an error.
async function optional<T>(path: string): Promise<T | null> {
  try {
    return await request<T>(path)
  } catch (e) {
    if (e instanceof ApiError && e.status === 404) return null
    throw e
  }
}

const user = (userId: string) => `/users/${encodeURIComponent(userId)}`

export const api = {
  listRules: (userId: string) => request<{ rules: Rule[] }>(`${user(userId)}/rules`).then((r) => r.rules ?? []),

  createRule: (userId: string, rule: RuleInput) =>
    request<{ rule_id: string }>(`${user(userId)}/rules`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(rule),
    }).then((r) => r.rule_id),

  deleteRule: (userId: string, ruleId: string) =>
    request<void>(`${user(userId)}/rules/${encodeURIComponent(ruleId)}`, { method: 'DELETE' }),

  // Alerts whose detected_at is at or after `since`, oldest first.
  listAlerts: (userId: string, since?: string) =>
    request<{ alerts: Alert[] }>(
      `${user(userId)}/alerts${since ? `?since=${encodeURIComponent(since)}` : ''}`,
    ).then((r) => r.alerts ?? []),

  backtest: (userId: string, ruleId: string, days = 30) =>
    request<{ alerts: BacktestAlert[] }>(
      `${user(userId)}/rules/${encodeURIComponent(ruleId)}/backtest?days=${days}`,
    ).then((r) => r.alerts ?? []),

  stats: () => optional<Stats>('/stats'),

  candles: (symbol: string, interval: Interval, limit: number) =>
    optional<{ candles: Candle[] }>(
      `/candles?symbol=${encodeURIComponent(symbol)}&interval=${interval}&limit=${limit}`,
    ).then((r) => (r ? (r.candles ?? []) : null)),
}
