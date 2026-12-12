import { useEffect, useId, useState } from 'react'
import { api, errorMessage } from '@/api/client'
import type { BacktestAlert, Rule } from '@/api/types'
import { EmptyState, ErrorNote } from '@/components/panel'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '@/components/ui/table'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { BacktestChart } from '@/features/charts/BacktestChart'
import { flattenValues, formatDay, parseTime } from '@/lib/format'
import { describeCondition } from './condition'

const WINDOWS = [7, 30, 90]

type Outcome = { key: string; alerts: BacktestAlert[] } | { key: string; error: string }

export type BacktestDialogProps = {
  userId: string
  rule: Rule
  open: boolean
  onOpenChange: (open: boolean) => void
  // Where the focus goes when the dialog closes: it has no trigger of its own to return to.
  onCloseAutoFocus?: (e: Event) => void
}

export function BacktestDialog({ userId, rule, open, onOpenChange, onCloseAutoFocus }: BacktestDialogProps) {
  const daysId = useId()
  const [days, setDays] = useState(30)
  const [attempt, setAttempt] = useState(0)
  const [outcome, setOutcome] = useState<Outcome | null>(null)
  const ruleId = rule.rule_id
  // An answer counts only for the request on screen: a newer request has another key.
  const key = `${userId}|${ruleId}|${days}|${attempt}`

  useEffect(() => {
    if (!open) return
    let active = true
    api.backtest(userId, ruleId, days).then(
      (alerts) => active && setOutcome({ key, alerts }),
      (e: unknown) => active && setOutcome({ key, error: errorMessage(e) }),
    )
    return () => {
      active = false
    }
  }, [open, userId, ruleId, days, key])

  const current = outcome?.key === key ? outcome : null

  const change = (next: boolean) => {
    // Opening again runs it again, so the old answer is not shown as if it were fresh.
    if (!next) setOutcome(null)
    onOpenChange(next)
  }

  return (
    <Dialog open={open} onOpenChange={change}>
      <DialogContent onCloseAutoFocus={onCloseAutoFocus} className="flex max-h-[85dvh] flex-col sm:max-w-2xl">
        <DialogHeader className="pr-8">
          <DialogTitle>Backtest</DialogTitle>
          <DialogDescription>
            <span className="block font-medium break-words text-foreground">{rule.name}</span>
            <span className="block break-words">{describeCondition(rule.condition)}</span>
          </DialogDescription>
        </DialogHeader>

        <div className="flex items-center gap-3">
          <Label htmlFor={daysId} className="eyebrow">
            Window
          </Label>
          <Select value={String(days)} onValueChange={(v) => setDays(Number(v))}>
            <SelectTrigger id={daysId} className="w-44">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {WINDOWS.map((d) => (
                <SelectItem key={d} value={String(d)}>
                  {d} trading days
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </div>

        {/* Only this part scrolls, so the title and the close button stay in reach. A block, not a
            flex column: the chart and the table keep their height instead of being squeezed. */}
        <div className="-mx-1 min-h-0 flex-1 space-y-4 overflow-y-auto px-1 pb-1 scheme-dark [scrollbar-width:thin]">
          {!current ? (
            <div role="status" className="flex flex-col gap-3">
              <span className="sr-only">Running the backtest</span>
              <Skeleton className="h-4 w-56" />
              <Skeleton className="h-40 w-full" />
              <Skeleton className="h-24 w-full" />
            </div>
          ) : 'error' in current ? (
            <ErrorNote
              message={current.error}
              action={
                <Button variant="outline" onClick={() => setAttempt((n) => n + 1)}>
                  Retry
                </Button>
              }
            />
          ) : current.alerts.length === 0 ? (
            <EmptyState
              title={`Would not have fired in the last ${days} trading days.`}
              hint={days < 90 ? 'Try more days.' : undefined}
            />
          ) : (
            <Results rule={rule} alerts={current.alerts} days={days} />
          )}
        </div>
      </DialogContent>
    </Dialog>
  )
}

function Results({ rule, alerts, days }: { rule: Rule; alerts: BacktestAlert[]; days: number }) {
  const newestFirst = alerts.toSorted((a, b) => b.triggered_at.localeCompare(a.triggered_at))
  const chart = (symbol: string) => (
    <BacktestChart symbol={symbol} alerts={alerts.filter((a) => a.symbol === symbol)} days={days} />
  )

  return (
    <>
      <p className="text-[13px] text-muted-foreground">
        <span className="me-1.5 font-display text-2xl font-semibold text-foreground tabular-nums">{alerts.length}</span>
        {alerts.length === 1 ? 'alert' : 'alerts'} in the last {days} trading days
      </p>

      {rule.symbols.length > 1 ? (
        <Tabs defaultValue={rule.symbols[0]}>
          <TabsList className="max-w-full flex-wrap justify-start group-data-horizontal/tabs:h-auto">
            {rule.symbols.map((symbol) => (
              <TabsTrigger key={symbol} value={symbol} className="min-h-8 flex-none px-2.5 font-mono text-xs">
                {symbol}
              </TabsTrigger>
            ))}
          </TabsList>
          {rule.symbols.map((symbol) => (
            <TabsContent key={symbol} value={symbol}>
              {chart(symbol)}
            </TabsContent>
          ))}
        </Tabs>
      ) : rule.symbols.length === 1 ? (
        chart(rule.symbols[0])
      ) : null}

      <Table aria-label="Backtest alerts">
        <TableHeader>
          <TableRow>
            <TableHead>Date</TableHead>
            <TableHead>Symbol</TableHead>
            <TableHead>Values</TableHead>
          </TableRow>
        </TableHeader>
        <TableBody>
          {newestFirst.map((a, i) => (
            <TableRow key={i}>
              <TableCell className="font-mono text-xs tabular-nums">{formatDay(parseTime(a.triggered_at))}</TableCell>
              <TableCell className="font-mono text-xs">{a.symbol}</TableCell>
              <TableCell className="whitespace-normal">
                <span className="flex flex-wrap gap-1.5">
                  {flattenValues(a.values).map(([name, value]) => (
                    <span key={name} className="rounded-md bg-accent/60 px-1.5 py-0.5 text-xs">
                      <span className="text-muted-foreground">{name}</span>{' '}
                      <span className="tabular-nums">{value}</span>
                    </span>
                  ))}
                </span>
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </>
  )
}
