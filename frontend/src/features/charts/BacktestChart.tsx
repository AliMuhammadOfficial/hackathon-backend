import { useMemo } from 'react'
import { useCandles } from '@/api/hooks'
import type { BacktestAlert } from '@/api/types'
import { Skeleton } from '@/components/ui/skeleton'
import { formatNumber } from '@/lib/format'
import { PriceChart } from './RuleChart'
import { priceSeries } from './shared'

export type BacktestChartProps = {
  symbol: string
  // The backtest's alerts for this symbol; triggered_at is a date, "2026-11-11".
  alerts: BacktestAlert[]
  days: number
}

export function BacktestChart({ symbol, alerts, days }: BacktestChartProps) {
  // Half as many candles again as days, so weekends and holidays still leave the whole window covered.
  const state = useCandles(symbol, '1day', Math.max(60, Math.ceil(days * 1.5)))
  const series = useMemo(() => priceSeries(state.status === 'ready' ? state.candles : [], alerts), [state, alerts])

  if (state.status === 'loading') return <Skeleton className="h-[220px] w-full rounded-xl" />

  const lastClose = series.rows.findLast((r) => r.close !== undefined)?.close
  if (lastClose === undefined) {
    return (
      <p className="text-[13px] text-muted-foreground">
        {state.status === 'error'
          ? `Price history for ${symbol} did not load: ${state.error}`
          : `No price history for ${symbol}, so there is no chart.`}
      </p>
    )
  }

  const markers = series.marks.length
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <PriceChart
        series={series}
        daily
        className="h-[220px]"
        label={`${symbol} daily closing price, last close ${formatNumber(lastClose)}, ${markers} alert ${markers === 1 ? 'marker' : 'markers'} from the ${days} day backtest`}
      />
      {series.earlier > 0 ? (
        <p className="text-xs text-muted-foreground">
          <span className="tabular-nums">{series.earlier}</span> {series.earlier === 1 ? 'alert is' : 'alerts are'} from
          before this price history and not marked.
        </p>
      ) : null}
    </div>
  )
}
