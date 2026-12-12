import { SYMBOL_SUGGESTIONS } from './condition'

// What each suggested symbol is, shown beside it in the list.
export const ABOUT: Record<string, string> = {
  'BTC/USD': 'Bitcoin · Crypto',
  'ETH/USD': 'Ethereum · Crypto',
  'EUR/USD': 'Euro / US dollar · Forex',
  'GBP/USD': 'British pound / US dollar · Forex',
  'USD/JPY': 'US dollar / Japanese yen · Forex',
  AAPL: 'Apple · Stock',
  MSFT: 'Microsoft · Stock',
  NVDA: 'NVIDIA · Stock',
  TSLA: 'Tesla · Stock',
  SPY: 'S&P 500 · ETF',
  QQQ: 'Nasdaq 100 · ETF',
}

export type Option = { symbol: string; custom?: boolean }

// What the list offers for the typed text, best first. The first option is the one Enter takes.
export function symbolOptions(query: string, chosen: string[]): { options: Option[] } {
  // 0: the symbol starts with the text, 1: contains it, 2: its description does (from three letters on).
  const rank = (s: string) =>
    s.startsWith(query) ? 0 : s.includes(query) ? 1 : query.length >= 3 && (ABOUT[s] ?? '').toUpperCase().includes(query) ? 2 : 3
  const matches = SYMBOL_SUGGESTIONS.filter((s) => !chosen.includes(s) && (query === '' || rank(s) < 3)).sort(
    (a, b) => rank(a) - rank(b),
  )
  const known: Option[] = matches.map((symbol) => ({ symbol }))
  if (query === '' || chosen.includes(query) || matches.includes(query)) return { options: known }
  const typed: Option = { symbol: query, custom: true }
  // A suggestion goes first only when the text clearly heads for it ("eth" for ETH/USD). One or two
  // letters are tickers of their own (T, MS), so what was typed stays first.
  const heading = query.length >= 3 && matches.length > 0 && matches[0].startsWith(query)
  return { options: heading ? [...known, typed] : [typed, ...known] }
}
