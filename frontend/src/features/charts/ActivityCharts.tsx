import { useMemo, useSyncExternalStore, type ReactNode } from 'react'
import {
  Bar,
  BarChart,
  CartesianGrid,
  Line,
  LineChart,
  Rectangle,
  ReferenceLine,
  XAxis,
  YAxis,
  type BarShapeProps,
} from 'recharts'
import type { Alert, Rule, Stats } from '@/api/types'
import { Panel } from '@/components/panel'
import { ChartContainer, ChartTooltip, ChartTooltipContent, type ChartConfig } from '@/components/ui/chart'
import { formatClock, formatClockShort, formatNumber, parseTime } from '@/lib/format'
import { cn } from 'cn'
import { TipRow } from './RuleChart'
import {
  AXIS_TICK,
  BUCKET_MS,
  CHART_FOCUS,
  LABEL_HALO,
  TIP_CURSOR,
  TIP_SURFACE,
  alertBuckets,
  niceTicks,
  timeTicks,
  type BucketRow,
  type SeriesKey,
} from './shared'

export type ActivityChartsProps = {
  rules: Rule[]
  alerts: Alert[]
  // Null when the engine has no /stats or it has not answered yet: hide what depends on it.
  stats: Stats | null
  // Ticks per second sampled every five seconds, oldest first.
  tickRate: { time: number; rate: number }[]
}

export function ActivityCharts({ rules, alerts, stats, tickRate }: ActivityChartsProps) {
  return (
    <Panel title="Activity">
      {/* One strip of tiles, parted by dividers inside the panel. */}
      <div className="grid min-w-0 divide-y md:grid-cols-3 md:divide-x md:divide-y-0">
        <AlertsLastHour rules={rules} alerts={alerts} />
        {stats ? <Credits credits={stats.credits} /> : null}
        {stats && tickRate.length >= 2 ? <TickRate samples={tickRate} /> : null}
      </div>
    </Panel>
  )
}

const CHART = 'aspect-auto h-[120px] w-full min-w-0'
const MARGIN = { top: 6, right: 4, bottom: 0, left: 0 }
// The size drawn before the panel is measured: narrow enough to fit a phone, so it never spills out.
const INITIAL = { width: 280, height: 120 }

function Mini({ title, headline, children }: { title: string; headline?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex min-w-0 flex-col gap-2 py-5 first:pt-0 last:pb-0 md:px-6 md:py-0 md:first:pl-0 md:last:pr-0">
      <h3 className="eyebrow">{title}</h3>
      {headline !== undefined ? <p className="font-display text-2xl leading-tight font-semibold tabular-nums">{headline}</p> : null}
      {children}
    </div>
  )
}

const Aside = ({ children }: { children: ReactNode }) => (
  <span className="font-sans text-[13px] font-normal text-muted-foreground">{children}</span>
)

// A rule keeps its slot, and so its colour, however the other rules are doing.
const SERIES_COLOR: Record<SeriesKey, string> = {
  s1: 'var(--chart-1)',
  s2: 'var(--chart-2)',
  s3: 'var(--chart-3)',
  s4: 'var(--chart-4)',
  other: 'var(--chart-5)',
}

// The clock as a store: the end of the five minutes we are in, checked often enough to roll over on time.
const everyFewSeconds = (notify: () => void) => {
  const timer = setInterval(notify, 10_000)
  return () => clearInterval(timer)
}
const bucketEnd = () => (Math.floor(Date.now() / BUCKET_MS) + 1) * BUCKET_MS

function AlertsLastHour({ rules, alerts }: { rules: Rule[]; alerts: Alert[] }) {
  const end = useSyncExternalStore(everyFewSeconds, bucketEnd)
  const { rows, series, total } = useMemo(() => alertBuckets(rules, alerts, end), [rules, alerts, end])

  if (total === 0) {
    return (
      <Mini title="Alerts in the last hour">
        <p className="text-[13px] text-muted-foreground">No alerts in the last hour.</p>
      </Mini>
    )
  }

  const config: ChartConfig = Object.fromEntries(series.map((s) => [s.key, { label: s.name, color: SERIES_COLOR[s.key] }]))
  const names = series.map((s) => `${s.name} ${s.count}`).join(', ')

  return (
    <Mini title="Alerts in the last hour" headline={formatNumber(total)}>
      <ChartContainer
        config={config}
        role="group"
        aria-label={`Alerts per five minutes over the last hour, stacked by rule. ${total} in total: ${names}.`}
        initialDimension={INITIAL}
        className={cn(CHART, CHART_FOCUS)}
      >
        <BarChart data={rows} margin={MARGIN}>
          <CartesianGrid vertical={false} stroke="var(--chart-grid)" />
          <XAxis
            dataKey="t"
            tickFormatter={(t: number) => formatClockShort(new Date(t))}
            interval={2}
            tick={AXIS_TICK}
            tickLine={false}
            axisLine={false}
            tickMargin={6}
          />
          <YAxis allowDecimals={false} tickCount={3} tick={AXIS_TICK} tickLine={false} axisLine={false} tickMargin={4} width="auto" />
          <ChartTooltip
            content={
              <ChartTooltipContent
                className={cn(TIP_SURFACE, 'max-w-60')}
                labelFormatter={(_, payload) => {
                  const t = (payload[0].payload as BucketRow).t
                  return `${formatClockShort(new Date(t))} to ${formatClockShort(new Date(t + BUCKET_MS))}`
                }}
                formatter={(value, _name, item) => (
                  <TipRow
                    color={item.color}
                    name={<span className="line-clamp-1 break-all">{config[String(item.dataKey)]?.label}</span>}
                    value={formatNumber(Number(value))}
                  />
                )}
              />
            }
          />
          {series.map((s, i) => {
            const above = series.slice(i + 1).map((x) => x.key)
            return (
              <Bar
                key={s.key}
                dataKey={s.key}
                stackId="rules"
                fill={`var(--color-${s.key})`}
                maxBarSize={24}
                isAnimationActive={false}
                shape={(bar: BarShapeProps) => (
                  <Segment bar={bar} top={above.every((key) => !(bar.payload as BucketRow)[key])} />
                )}
              />
            )
          })}
        </BarChart>
      </ChartContainer>
      <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted-foreground">
        {series.map((s) => (
          <li key={s.key} className="flex min-w-0 items-center gap-1.5">
            <span aria-hidden className="size-2 shrink-0 rounded-[2px]" style={{ backgroundColor: SERIES_COLOR[s.key] }} />
            <span className="max-w-40 truncate" title={s.name}>
              {s.name}
            </span>
          </li>
        ))}
      </ul>
    </Mini>
  )
}

// Stacked segments keep a 2px gap in the card colour below them, without hiding a short one,
// and only the segment on top of a bar gets the rounded end.
function Segment({ bar, top }: { bar: BarShapeProps; top: boolean }) {
  return (
    <Rectangle
      x={bar.x}
      y={bar.y}
      width={bar.width}
      height={bar.height > 0 ? Math.max(bar.height - 2, 1) : 0}
      radius={top ? [4, 4, 0, 0] : 0}
      fill={bar.fill}
    />
  )
}

const creditsConfig = { used: { label: 'Credits', color: 'var(--chart-1)' } } satisfies ChartConfig

function Credits({ credits }: { credits: Stats['credits'] }) {
  // A Go engine sends null for a list with nothing in it yet.
  const rows = (credits.per_minute ?? []).map((m) => ({ t: parseTime(m.minute).getTime(), used: m.used }))
  // The axis reaches the limit, so the bars show how much room is left.
  const ticks = niceTicks(0, Math.max(credits.limit, ...rows.map((r) => r.used), 1), 3)
  const headline = (
    <>
      {formatNumber(credits.used_this_minute)} <Aside>of {formatNumber(credits.limit)} this minute</Aside>
    </>
  )

  if (rows.length === 0) {
    return (
      <Mini title="API credits per minute" headline={headline}>
        <p className="text-[13px] text-muted-foreground">No minutes recorded yet.</p>
      </Mini>
    )
  }

  return (
    <Mini title="API credits per minute" headline={headline}>
      <ChartContainer
        config={creditsConfig}
        role="group"
        aria-label={`API credits used per minute over the last ${rows.length} minutes against the limit of ${formatNumber(credits.limit)}. ${formatNumber(credits.used_this_minute)} used this minute.`}
        initialDimension={INITIAL}
        className={cn(CHART, CHART_FOCUS)}
      >
        <BarChart data={rows} margin={MARGIN}>
          <CartesianGrid vertical={false} stroke="var(--chart-grid)" />
          <XAxis
            dataKey="t"
            tickFormatter={(t: number) => formatClockShort(new Date(t))}
            minTickGap={24}
            tick={AXIS_TICK}
            tickLine={false}
            axisLine={false}
            tickMargin={6}
          />
          <YAxis
            domain={[0, ticks[ticks.length - 1]]}
            ticks={ticks}
            tickFormatter={formatNumber}
            tick={AXIS_TICK}
            tickLine={false}
            axisLine={false}
            tickMargin={4}
            width="auto"
          />
          <ChartTooltip
            content={
              <ChartTooltipContent
                className={TIP_SURFACE}
                labelFormatter={(_, payload) => formatClockShort(new Date((payload[0].payload as { t: number }).t))}
                formatter={(value, _name, item) => (
                  <>
                    <TipRow color={item.color} name="Credits" value={formatNumber(Number(value))} />
                    <TipRow color="var(--muted-foreground)" name="Limit" value={formatNumber(credits.limit)} />
                  </>
                )}
              />
            }
          />
          <Bar dataKey="used" fill="var(--color-used)" radius={[4, 4, 0, 0]} maxBarSize={24} isAnimationActive={false} />
          <ReferenceLine
            y={credits.limit}
            stroke="var(--muted-foreground)"
            strokeWidth={1.5}
            strokeDasharray="6 4"
            label={{
              value: `Limit ${formatNumber(credits.limit)}`,
              position: 'insideBottomRight',
              fill: 'var(--muted-foreground)',
              fontSize: 11,
              ...LABEL_HALO,
            }}
          />
        </BarChart>
      </ChartContainer>
    </Mini>
  )
}

const rateConfig = { rate: { label: 'Ticks per second', color: 'var(--chart-3)' } } satisfies ChartConfig

function TickRate({ samples }: { samples: { time: number; rate: number }[] }) {
  const first = samples[0].time
  const last = samples[samples.length - 1]
  const round = timeTicks(first, last.time, 4)

  return (
    <Mini title="Ticks per second" headline={last.rate.toFixed(1)}>
      <ChartContainer
        config={rateConfig}
        role="group"
        aria-label={`Ticks per second from ${formatClock(new Date(first))} to ${formatClock(new Date(last.time))}. Latest ${last.rate.toFixed(1)}.`}
        initialDimension={INITIAL}
        className={cn(CHART, CHART_FOCUS)}
      >
        <LineChart data={samples} margin={MARGIN}>
          <CartesianGrid vertical={false} stroke="var(--chart-grid)" />
          <XAxis
            dataKey="time"
            type="number"
            scale="time"
            domain={[first, last.time]}
            // In the first minute no round time has passed yet: mark the latest sample instead.
            ticks={round.length > 0 ? round : [last.time]}
            tickFormatter={(t: number) => formatClockShort(new Date(t))}
            tick={AXIS_TICK}
            tickLine={false}
            axisLine={false}
            tickMargin={6}
          />
          <YAxis tickCount={3} tickFormatter={formatNumber} tick={AXIS_TICK} tickLine={false} axisLine={false} tickMargin={4} width="auto" />
          <ChartTooltip
            cursor={TIP_CURSOR}
            content={
              <ChartTooltipContent
                className={TIP_SURFACE}
                labelFormatter={(_, payload) => formatClock(new Date((payload[0].payload as { time: number }).time))}
                formatter={(value, _name, item) => (
                  <TipRow color={item.color} name="Ticks per second" value={formatNumber(Number(value))} />
                )}
              />
            }
          />
          <Line
            dataKey="rate"
            type="linear"
            stroke="var(--color-rate)"
            strokeWidth={2}
            strokeLinejoin="round"
            strokeLinecap="round"
            dot={false}
            activeDot={{ r: 5, stroke: 'var(--card)', strokeWidth: 2 }}
            isAnimationActive={false}
          />
        </LineChart>
      </ChartContainer>
    </Mini>
  )
}
