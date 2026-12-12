import { expect, test } from 'vitest'
import { symbolOptions } from './symbols'

const first = (query: string, chosen: string[] = []) => symbolOptions(query, chosen).options[0]

test('Enter takes a suggestion only when the typed text heads for it', () => {
  expect(first('ETH')).toEqual({ symbol: 'ETH/USD' })
  expect(first('AAPL')).toEqual({ symbol: 'AAPL' })
  // short tickers of their own are not replaced by TSLA or MSFT
  expect(first('T')).toEqual({ symbol: 'T', custom: true })
  expect(first('MS')).toEqual({ symbol: 'MS', custom: true })
  // a match in the middle or in the description is offered, not taken
  expect(first('USD')).toEqual({ symbol: 'USD/JPY' })
  expect(first('APPLE')).toEqual({ symbol: 'APPLE', custom: true })
  expect(symbolOptions('APPLE', []).options.map((o) => o.symbol)).toContain('AAPL')
  // a symbol already chosen is not offered again
  expect(symbolOptions('ETH', ['ETH/USD']).options).toEqual([{ symbol: 'ETH', custom: true }])
  expect(symbolOptions('', ['BTC/USD']).options.some((o) => o.symbol === 'BTC/USD')).toBe(false)
})
