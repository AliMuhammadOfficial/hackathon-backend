import { useState } from 'react'
import { RadioIcon, TriangleAlertIcon } from 'lucide-react'
import { cn } from 'cn'
import type { LoadState } from '@/api/hooks'
import type { Alert, Rule } from '@/api/types'
import { EmptyState, ErrorNote, Panel } from '@/components/panel'
import { Button } from '@/components/ui/button'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { flattenValues, formatLatency, formatNumber, formatWhen, parseTime } from '@/lib/format'

export type AlertFeedProps = {
  rules: Rule[]
  // Every alert of this user, oldest first; new ones are appended as they are polled.
  alerts: Alert[]
  state: LoadState
  onSelectRule: (ruleId: string) => void
}

const MAX_ROWS = 200
// Radix Select rejects an empty item value, so "no filter" needs a value of its own.
const ALL = '__all__'
const LATENCY_HELP = 'Time between the tick and the engine noticing it.'

export function AlertFeed({ rules, alerts, state, onSelectRule }: AlertFeedProps) {
  const [ruleFilter, setRuleFilter] = useState(ALL)
  const [symbolFilter, setSymbolFilter] = useState(ALL)
  // Alerts that need no highlight: the ones of the first successful load, then each one whose highlight has played.
  const [seen, setSeen] = useState<ReadonlySet<string> | null>(null)
  if (seen === null && !state.loading && !state.error) setSeen(new Set(alerts.map((a) => a.alert_id)))

  const ruleNames = new Map(rules.map((r) => [r.rule_id, r.name]))
  const ruleOptions = [...new Set(alerts.map((a) => a.rule_id))]
    .map((id) => ({ value: id, label: ruleNames.get(id) ?? `Deleted rule ${id.slice(0, 8)}` }))
    .sort((a, b) => a.label.localeCompare(b.label))
  const symbolOptions = [...new Set(alerts.map((a) => a.symbol))].sort().map((s) => ({ value: s, label: s }))

  const filtered = ruleFilter !== ALL || symbolFilter !== ALL
  const matching = alerts.filter(
    (a) => (ruleFilter === ALL || a.rule_id === ruleFilter) && (symbolFilter === ALL || a.symbol === symbolFilter),
  )
  const shown = matching.slice(-MAX_ROWS).reverse()
  const clearFilters = () => {
    setRuleFilter(ALL)
    setSymbolFilter(ALL)
  }

  const description =
    state.loading && alerts.length === 0 ? (
      'Loading'
    ) : (
      <span className="inline-flex items-center gap-2">
        <span className="tabular-nums">
          {filtered ? `${formatNumber(matching.length)} of ` : ''}
          {formatNumber(alerts.length)} fired
        </span>
        {state.error ? (
          <span className="inline-flex items-center gap-1">
            <TriangleAlertIcon aria-hidden className="size-4 text-warning" />
            Retrying
          </span>
        ) : (
          <span className="inline-flex items-center gap-1">
            <RadioIcon aria-hidden className="size-4 text-good" />
            Live
          </span>
        )}
      </span>
    )

  const filters =
    alerts.length > 0 ? (
      <div className="mb-3 flex flex-wrap gap-2">
        <FilterSelect label="Filter by rule" allLabel="All rules" value={ruleFilter} options={ruleOptions} onChange={setRuleFilter} />
        <FilterSelect
          label="Filter by symbol"
          allLabel="All symbols"
          value={symbolFilter}
          options={symbolOptions}
          onChange={setSymbolFilter}
          mono
        />
      </div>
    ) : undefined

  return (
    <Panel title="Alerts" description={description}>
      {/* In the body, so the header keeps the height of its neighbour whatever is picked. */}
      {filters}
      {state.error ? (
        <ErrorNote className="mb-4" message={`The feed could not refresh and keeps retrying. ${state.error}`} />
      ) : null}
      {alerts.length === 0 ? (
        state.loading ? (
          <div role="status" className="flex flex-col gap-2">
            <span className="sr-only">Loading alerts</span>
            {[0, 1, 2, 3].map((i) => (
              <Skeleton key={i} className="h-14 rounded-xl" />
            ))}
          </div>
        ) : state.error ? null : (
          // Shown only after a refresh that worked: a failed one cannot tell whether there are alerts.
          <EmptyState title="No alerts yet" hint="A rule's alert shows up here within seconds of firing." />
        )
      ) : shown.length === 0 ? (
        <EmptyState
          title="No alerts match this filter."
          action={
            <Button variant="outline" onClick={clearFilters}>
              Clear filters
            </Button>
          }
        />
      ) : (
        <>
          <ul
            aria-label="Alerts, newest first"
            className="-mx-2 max-h-112 divide-y overflow-y-auto scheme-dark [scrollbar-color:var(--accent)_transparent] [scrollbar-width:thin] xl:max-h-none xl:min-h-0 xl:flex-1 xl:basis-[16.5rem]"
          >
            {shown.map((a) => (
              <AlertRow
                key={a.alert_id}
                alert={a}
                ruleName={ruleNames.get(a.rule_id)}
                fresh={seen !== null && !seen.has(a.alert_id)}
                onSelectRule={onSelectRule}
                onHighlightEnd={() => setSeen((prev) => prev && new Set(prev).add(a.alert_id))}
              />
            ))}
          </ul>
          {matching.length > MAX_ROWS ? (
            <p className="pt-3 text-xs text-muted-foreground tabular-nums">
              Showing the newest {MAX_ROWS} of {formatNumber(matching.length)}
            </p>
          ) : null}
        </>
      )}
    </Panel>
  )
}

function FilterSelect({
  label,
  allLabel,
  value,
  options,
  onChange,
  mono = false,
}: {
  label: string
  allLabel: string
  value: string
  options: { value: string; label: string }[]
  onChange: (value: string) => void
  mono?: boolean
}) {
  const font = mono ? 'font-mono' : undefined
  const picked = options.find((o) => o.value === value)
  return (
    <Select value={value} onValueChange={onChange}>
      <SelectTrigger aria-label={label} className="max-w-36">
        <SelectValue>
          <span className={cn('truncate', picked && font)}>{picked?.label ?? allLabel}</span>
        </SelectValue>
      </SelectTrigger>
      <SelectContent className="max-w-[calc(100vw-1.5rem)]">
        <SelectItem value={ALL}>{allLabel}</SelectItem>
        {options.map((o) => (
          <SelectItem key={o.value} value={o.value} className={font}>
            {o.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

function AlertRow({
  alert,
  ruleName,
  fresh,
  onSelectRule,
  onHighlightEnd,
}: {
  alert: Alert
  // Undefined when the rule no longer exists.
  ruleName: string | undefined
  fresh: boolean
  onSelectRule: (ruleId: string) => void
  onHighlightEnd: () => void
}) {
  const when = parseTime(alert.triggered_at)
  const latency = formatLatency(alert.triggered_at, alert.detected_at)
  const detected = parseTime(alert.detected_at)
  return (
    <li className="relative isolate flex flex-col gap-1.5 px-2 py-2.5 first:pt-1">
      {fresh ? (
        <span
          aria-hidden
          onAnimationEnd={onHighlightEnd}
          className="pointer-events-none absolute inset-0 -z-10 animate-out bg-chart-1/15 ease-in fade-out fill-mode-forwards animation-duration-3000 motion-reduce:hidden"
        />
      ) : null}
      <div className="flex min-h-7 items-center gap-2">
        <time dateTime={alert.triggered_at} className="shrink-0 font-mono text-xs text-muted-foreground tabular-nums">
          {/* Formatting an unreadable time throws, and one bad row must not take the feed down. */}
          {Number.isNaN(when.getTime()) ? alert.triggered_at : formatWhen(when)}
        </time>
        <span className="shrink-0 rounded-md bg-accent px-1.5 py-0.5 font-mono text-xs font-medium">{alert.symbol}</span>
        {ruleName === undefined ? (
          <span className="truncate text-sm text-muted-foreground">Deleted rule</span>
        ) : (
          <button
            type="button"
            title={ruleName}
            onClick={() => onSelectRule(alert.rule_id)}
            className="min-h-7 min-w-0 rounded-sm text-left text-sm leading-snug font-medium break-words underline decoration-muted-foreground/40 underline-offset-4 hover:decoration-foreground"
          >
            {ruleName}
          </button>
        )}
      </div>
      <div className="flex flex-wrap items-center gap-x-1.5 gap-y-1">
        {flattenValues(alert.values).map(([name, value]) => (
          <span key={name} className="max-w-full truncate rounded-md bg-accent/60 px-1.5 py-0.5 text-xs">
            <span className="text-muted-foreground">{name}</span> <span className="tabular-nums">{value}</span>
          </span>
        ))}
        {latency ? (
          <Tooltip>
            {/* Text with an explanation, not a control: focusable so the keyboard reaches the tooltip. */}
            <TooltipTrigger asChild>
              <span tabIndex={0} className="cursor-help rounded-sm text-xs text-muted-foreground">
                detected after {latency}
              </span>
            </TooltipTrigger>
            <TooltipContent>{LATENCY_HELP}</TooltipContent>
          </Tooltip>
        ) : Number.isNaN(detected.getTime()) ? null : (
          // The tick carries its minute or a candle date, so the moment of detection says more than a gap.
          <span className="text-xs text-muted-foreground tabular-nums">detected {formatWhen(detected)}</span>
        )}
      </div>
    </li>
  )
}
