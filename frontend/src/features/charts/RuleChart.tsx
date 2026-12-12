import { useMemo, useState, type ReactNode } from 'react'
import {
  CartesianGrid,
  ComposedChart,
  DefaultZIndexes,
  Line,
  ReferenceLine,
  XAxis,
  YAxis,
  ZIndexLayer,
  useXAxisScale,
  useYAxisScale,
} from 'recharts'
import { cn } from 'cn'
import { useCandles } from '@/api/hooks'
import type { Alert, Rule } from '@/api/types'
import { EmptyState, ErrorNote, Panel } from '@/components/panel'
import { ChartContainer, ChartTooltip, ChartTooltipContent, type ChartConfig } from '@/components/ui/chart'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { describeCondition, priceLevel, ruleKind } from '@/features/rules/condition'
import { flattenValues, formatClockShort, formatDay, formatNumber, formatWhen } from '@/lib/format'
import {
  AXIS_TICK,
  CHART_FOCUS,
  DAY,
  LABEL_HALO,
  TIP_CURSOR,
  TIP_SURFACE,
  priceSeries,
  priceTicks,
  timeTicks,
  type Mark,
  type PriceRow,
  type PriceSeries,
} from './shared'

export type RuleChartProps = {
  // The rule picked in the list, or null when the user has no rules.
  rule: Rule | null
  // Every alert of this user, oldest first.
  alerts: Alert[]
}

const HEIGHT = 'h-[220px] sm:h-[300px]'
// In the panel the chart takes the height that is left, starting from the same sizes.
const FILL = 'min-h-0 flex-1 basis-[220px] sm:basis-[300px]'

export function RuleChart({ rule, alerts }: RuleChartProps) {
  if (!rule) {
    return (
      <Panel title="Price and alerts">
        <EmptyState title="Create a rule to see its price and alerts here." />
      </Panel>
    )
  }
  // Keyed by rule, so the symbol choice starts over when another rule is picked.
  return <RulePanel key={rule.rule_id} rule={rule} alerts={alerts} />
}

function RulePanel({ rule, alerts }: { rule: Rule; alerts: Alert[] }) {
  const symbols = [...new Set(rule.symbols)]
  const [picked, setPicked] = useState(symbols[0])
  const symbol = symbols.includes(picked) ? picked : symbols[0]
  const sentence = describeCondition(rule.condition)

  return (
    <Panel
      title={rule.name}
      description={<span title={sentence}>{sentence}</span>}
      action={
        symbols.length > 1 ? (
          <Select value={symbol} onValueChange={setPicked}>
            <SelectTrigger aria-label="Symbol" className="font-mono text-[13px]">
              <SelectValue />
            </SelectTrigger>
            <SelectContent align="end">
              {symbols.map((s) => (
                <SelectItem key={s} value={s} className="font-mono text-[13px]">
                  {s}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        ) : null
      }
    >
      {symbol === undefined ? (
        <EmptyState title="This rule has no symbols" hint="Delete it and create one with at least one symbol." />
      ) : (
        <SymbolChart rule={rule} symbol={symbol} alerts={alerts} />
      )}
    </Panel>
  )
}

function SymbolChart({ rule, symbol, alerts }: { rule: Rule; symbol: string; alerts: Alert[] }) {
  const daily = ruleKind(rule.condition) === 'daily'
  const state = useCandles(symbol, daily ? '1day' : '1min', 120)
  const fired = useMemo(
    () => alerts.filter((a) => a.rule_id === rule.rule_id && a.symbol === symbol),
    [alerts, rule.rule_id, symbol],
  )
  const series = useMemo(() => priceSeries(state.status === 'ready' ? state.candles : [], fired), [state, fired])
  const level = priceLevel(rule.condition)
  const lastClose = series.rows.findLast((r) => r.close !== undefined)?.close

  const whyNoLine =
    lastClose !== undefined
      ? null
      : state.status === 'error'
        ? `Only alert prices are shown. Price history did not load: ${state.error}`
        : state.status === 'missing'
          ? 'Only alert prices are shown: this engine does not serve price history.'
          : `Only alert prices are shown: there is no price history for ${symbol} yet.`

  const label =
    `${symbol} ${daily ? 'daily' : 'one minute'} closing price, ` +
    (lastClose !== undefined ? `last close ${formatNumber(lastClose)}, ` : 'no price history, ') +
    (level !== null ? `level ${formatNumber(level)}, ` : '') +
    `${series.marks.length} alert ${series.marks.length === 1 ? 'marker' : 'markers'}`

  return (
    <div className="flex min-h-0 min-w-0 flex-1 flex-col gap-4">
      <div className="flex flex-wrap items-baseline justify-between gap-x-4 gap-y-1 text-[13px] text-muted-foreground">
        <p>
          <span className="font-medium text-foreground tabular-nums">{fired.length}</span> {fired.length === 1 ? 'alert' : 'alerts'} on{' '}
          <span className="font-mono text-foreground">{symbol}</span>
          {series.earlier > 0 ? (
            <>
              , <span className="tabular-nums">{series.earlier}</span> from before this chart starts
            </>
          ) : null}
        </p>
        {lastClose !== undefined ? (
          <p>
            Last close <span className="font-mono font-medium text-foreground tabular-nums">{formatNumber(lastClose)}</span>
          </p>
        ) : null}
      </div>
      {state.status === 'loading' ? (
        <Skeleton className={cn('w-full', HEIGHT)} />
      ) : series.rows.length === 0 ? (
        <>
          {state.status === 'error' ? <ErrorNote message={state.error} /> : null}
          <EmptyState
            title={`No price history for ${symbol} yet`}
            hint={
              (state.status === 'error' ? 'Price history is retried every minute. ' : '') +
              (fired.length > 0
                ? 'The alerts so far carry no price, so they cannot be placed without it.'
                : 'Alerts will be marked here as they fire.')
            }
          />
        </>
      ) : (
        <>
          {whyNoLine ? <p className="text-[13px] text-muted-foreground">{whyNoLine}</p> : null}
          <PriceChart series={series} level={level} daily={daily} label={label} className={FILL} fill />
        </>
      )}
    </div>
  )
}

const priceConfig = {
  close: { label: 'Close', color: 'var(--chart-1)' },
  alert: { label: 'Alert', color: 'var(--chart-2)' },
} satisfies ChartConfig

// Room on top and on the right for a marker that sits on the edge of the plot.
const PRICE_MARGIN = { top: 8, right: 12, bottom: 0, left: 0 }
// The size drawn before the panel is measured: narrow enough to fit a phone, so it never spills out.
const PRICE_INITIAL = { width: 280, height: 220 }

// Points without candles can span days: they need a date, in local time like the clock.
const localDay = new Intl.DateTimeFormat(undefined, { month: 'short', day: 'numeric' })

// A price line with a marker on every alert, shared with the backtest. Needs at least one row.
export function PriceChart({
  series,
  level = null,
  daily,
  label,
  className,
  fill = false,
}: {
  series: PriceSeries
  level?: number | null
  daily: boolean
  // What the chart shows, for people who cannot see it.
  label: string
  className: string
  // Grow with a flex parent instead of keeping the height in className.
  fill?: boolean
}) {
  const { rows, marks } = series
  const first = rows[0].t
  const last = rows[rows.length - 1].t
  // One moment has no span: a step either side gives the axis something to draw.
  const pad = first === last ? (daily ? DAY : 60_000) : 0
  const from = first - pad
  const to = last + pad
  const dated = daily || to - from > DAY
  const tick = daily ? formatDay : dated ? (d: Date) => localDay.format(d) : formatClockShort
  // Dates on an intraday chart are local, like its clock times, so their ticks sit on local midnight.
  const shift = dated && !daily ? new Date(from).getTimezoneOffset() * 60_000 : 0
  const when = (t: number) => (daily && t % DAY === 0 ? formatDay(new Date(t)) : formatWhen(new Date(t)))

  const yTicks = priceTicks(rows, level)
  const bottom = yTicks[0]
  const top = yTicks[yTicks.length - 1]
  const closes = rows.filter((r) => r.close !== undefined).length

  // A named group: the chart inside takes the focus, and the arrow keys move the same tooltip the mouse shows.
  return (
    <div className={cn('flex min-w-0 flex-col gap-3', fill && 'min-h-0 flex-1')}>
      <ChartContainer
        config={priceConfig}
        role="group"
        aria-label={label}
        initialDimension={PRICE_INITIAL}
        className={cn('aspect-auto w-full min-w-0', CHART_FOCUS, className)}
      >
        <ComposedChart data={rows} margin={PRICE_MARGIN}>
          <CartesianGrid vertical={false} stroke="var(--chart-grid)" />
          <XAxis
            dataKey="t"
            type="number"
            scale="time"
            domain={[from, to]}
            ticks={timeTicks(from - shift, to - shift, 7, dated ? DAY : undefined).map((t) => t + shift)}
            tickFormatter={(t: number) => tick(new Date(t))}
            tick={AXIS_TICK}
            tickLine={false}
            axisLine={false}
            tickMargin={8}
          />
          <YAxis
            type="number"
            domain={[bottom, top]}
            ticks={yTicks}
            tickFormatter={formatNumber}
            tick={AXIS_TICK}
            tickLine={false}
            axisLine={false}
            tickMargin={4}
            width="auto"
          />
          <ChartTooltip
            cursor={TIP_CURSOR}
            content={
              <ChartTooltipContent
                className={cn(TIP_SURFACE, 'max-w-60')}
                labelFormatter={(_, payload) => when((payload[0].payload as PriceRow).t)}
                formatter={(value, _name, item) =>
                  item.dataKey === 'alert' ? (
                    <AlertLines marks={(item.payload as PriceRow).marks ?? []} />
                  ) : (
                    <TipRow color={item.color} name="Close" value={formatNumber(Number(value))} />
                  )
                }
              />
            }
          />
          {level !== null ? (
            <ReferenceLine
              y={level}
              stroke="var(--muted-foreground)"
              strokeWidth={1.5}
              strokeDasharray="6 4"
              label={{
                value: `Level ${formatNumber(level)}`,
                // Below a line in the upper half and above one in the lower half, so the plot edge never cuts it.
                position: level > (bottom + top) / 2 ? 'insideTopLeft' : 'insideBottomLeft',
                fill: 'var(--muted-foreground)',
                fontSize: 11,
                ...LABEL_HALO,
              }}
            />
          ) : null}
          <Line
            dataKey="close"
            type="linear"
            stroke="var(--color-close)"
            strokeWidth={2}
            strokeLinejoin="round"
            strokeLinecap="round"
            // A single close draws no line, so it gets a dot.
            dot={closes === 1 ? { r: 4, fill: 'var(--color-close)', strokeWidth: 0 } : false}
            activeDot={{ r: 5, stroke: 'var(--card)', strokeWidth: 2 }}
            connectNulls
            isAnimationActive={false}
          />
          {/* Not drawn: it puts the alerts of a moment into the tooltip. The markers are drawn one per
              alert below, because several alerts can share a minute at different prices. */}
          <Line
            dataKey="alert"
            stroke="var(--color-alert)"
            strokeWidth={0}
            dot={false}
            activeDot={false}
            legendType="none"
            isAnimationActive={false}
          />
          <Markers marks={marks} />
        </ComposedChart>
      </ChartContainer>
      <ul className="flex flex-wrap gap-x-5 gap-y-1 text-xs text-muted-foreground">
        {closes > 0 ? <Key className="h-0.5 w-3 rounded-full bg-chart-1">Close</Key> : null}
        <Key className="size-2 rounded-full bg-chart-2">Alert</Key>
        {level !== null ? <Key className="w-3 border-t-[1.5px] border-dashed border-muted-foreground">Level</Key> : null}
      </ul>
    </div>
  )
}

// Every alert as a dot at its own time and price, with a ring in the card colour. They sit above the
// hover dot of the line, which would otherwise cover an alert that fired on a close.
// One layer for all of them: a ReferenceDot each would cost a chart update per dot on every render.
function Markers({ marks }: { marks: Mark[] }) {
  const x = useXAxisScale()
  const y = useYAxisScale()
  if (!x || !y) return null
  return (
    <ZIndexLayer zIndex={DefaultZIndexes.activeDot + 1}>
      {marks.map((m) => (
        <circle key={m.id} cx={x(m.t)} cy={y(m.y)} r={5} fill="var(--color-alert)" stroke="var(--card)" strokeWidth={2} />
      ))}
    </ZIndexLayer>
  )
}

function Key({ className, children }: { className: string; children: ReactNode }) {
  return (
    <li className="flex items-center gap-1.5">
      <span aria-hidden className={cn('shrink-0', className)} />
      {children}
    </li>
  )
}

// One line of a chart tooltip: a short stroke in the series colour, the name, then the value.
export function TipRow({ color, name, value }: { color: string | undefined; name: ReactNode; value: string }) {
  return (
    <div className="flex w-full items-center gap-2">
      <span aria-hidden className="h-0.5 w-3 shrink-0 rounded-full" style={{ backgroundColor: color }} />
      <span className="min-w-0 text-muted-foreground">{name}</span>
      <span className="ml-auto pl-2 font-mono font-medium text-foreground tabular-nums">{value}</span>
    </div>
  )
}

const TIP_ALERTS = 3

// The alerts of one moment in the tooltip, each with every value the engine reported.
function AlertLines({ marks }: { marks: Mark[] }) {
  return (
    <div className="grid w-full gap-1.5">
      {marks.slice(-TIP_ALERTS).map((m) => (
        <div key={m.id} className="grid gap-0.5">
          <div className="flex items-center gap-2">
            <span aria-hidden className="size-2 shrink-0 rounded-full bg-chart-2" />
            <span className="text-muted-foreground">Alert</span>
          </div>
          {flattenValues(m.values).map(([name, value]) => (
            <div key={name} className="flex justify-between gap-3 pl-4">
              <span className="min-w-0 break-words text-muted-foreground">{name}</span>
              <span className="font-mono font-medium text-foreground tabular-nums">{value}</span>
            </div>
          ))}
        </div>
      ))}
      {marks.length > TIP_ALERTS ? (
        <p className="text-muted-foreground">and {marks.length - TIP_ALERTS} more at this time</p>
      ) : null}
    </div>
  )
}
