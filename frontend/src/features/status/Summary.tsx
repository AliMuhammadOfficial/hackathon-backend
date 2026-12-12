import type { ReactNode } from 'react'
import { cn } from 'cn'
import type { Alert, Rule, Stats } from '@/api/types'
import { Skeleton } from '@/components/ui/skeleton'
import { ruleKind } from '@/features/rules/condition'
import { formatNumber, formatWhen, parseTime } from '@/lib/format'

export type SummaryProps = {
  rules: Rule[]
  alerts: Alert[]
  // The engine's own figures. `available` is false when it has no /stats: those tiles are then left out.
  status: { stats: Stats | null; available: boolean; error: string | null }
}

// The page at a glance: what is active, what has fired, and whether the engine is receiving prices.
export function Summary({ rules, alerts, status }: SummaryProps) {
  const daily = rules.filter((r) => ruleKind(r.condition) === 'daily').length
  const newest = alerts[alerts.length - 1]
  const when = newest ? parseTime(newest.triggered_at) : null
  const { stats } = status
  // The last answer is kept on screen when a refresh fails, and says that it is old.
  const stale = status.error && stats ? 'Out of date' : null

  return (
    <section aria-label="Summary" className="grid grid-cols-2 gap-3 sm:gap-4 xl:grid-flow-col xl:auto-cols-fr xl:grid-cols-none">
      <Tile
        label="Active rules"
        value={formatNumber(rules.length)}
        note={rules.length === 0 ? 'None yet' : `${formatNumber(rules.length - daily)} live · ${formatNumber(daily)} daily`}
      />
      <Tile
        label="Alerts fired"
        value={formatNumber(alerts.length)}
        note={newest && when && !Number.isNaN(when.getTime()) ? `Last ${formatWhen(when)} · ${newest.symbol}` : 'None yet'}
      />
      {status.available && stats ? (
        <>
          <Tile
            label="Price stream"
            value={
              <span className="inline-flex items-center gap-2">
                {/* An old answer cannot say the stream is live now. */}
                <span
                  aria-hidden
                  className={cn('size-2.5 rounded-full', stale ? 'bg-warning' : stats.stream.connected ? 'bg-good' : 'bg-critical')}
                />
                {stale ? 'No answer' : stats.stream.connected ? 'Live' : 'Down'}
              </span>
            }
            note={
              stale ??
              `${formatNumber(stats.stream.symbols)} ${stats.stream.symbols === 1 ? 'symbol' : 'symbols'} · ${stats.ticks_per_second.toFixed(1)} ticks/s`
            }
          />
          <Tile
            label="API credits"
            value={
              <>
                {formatNumber(stats.credits.used_this_minute)}
                <span className="text-base font-medium text-muted-foreground"> / {formatNumber(stats.credits.limit)}</span>
              </>
            }
            note={stale ?? 'Used this minute'}
          />
        </>
      ) : status.available && !status.error ? (
        <>
          <Skeleton className="h-[88px] rounded-2xl" />
          <Skeleton className="h-[88px] rounded-2xl" />
        </>
      ) : null}
    </section>
  )
}

function Tile({ label, value, note }: { label: string; value: ReactNode; note: string }) {
  return (
    <div className="panel min-w-0 px-4 py-3.5 sm:px-5">
      <p className="eyebrow truncate">{label}</p>
      <p className="mt-0.5 font-display text-2xl leading-tight font-semibold tabular-nums">{value}</p>
      <p className="truncate text-[13px] text-muted-foreground">{note}</p>
    </div>
  )
}
