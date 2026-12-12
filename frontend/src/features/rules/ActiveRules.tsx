import { useEffect, useRef, useState, type ReactNode } from 'react'
import { ChartLineIcon, CopyIcon, HistoryIcon, Trash2Icon } from 'lucide-react'
import { cn } from 'cn'
import { toast } from 'sonner'
import { errorMessage } from '@/api/client'
import type { LoadState } from '@/api/hooks'
import type { Alert, Rule } from '@/api/types'
import { EmptyState, ErrorNote, KindBadge, Panel } from '@/components/panel'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogClose,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { Skeleton } from '@/components/ui/skeleton'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { formatWhen, parseTime } from '@/lib/format'
import { BacktestDialog } from './BacktestDialog'
import { canBacktest, describeCondition, ruleKind } from './condition'

export type ActiveRulesProps = {
  userId: string
  rules: Rule[]
  // Every alert of this user, oldest first: used for the count and "last fired" of each rule.
  alerts: Alert[]
  state: LoadState
  selectedRuleId: string | null
  onSelect: (ruleId: string) => void
  onCopy: (rule: Rule) => void
  onDelete: (ruleId: string) => Promise<void>
}

const MAX_SYMBOLS = 4

type Fired = { count: number; last: string }

export function ActiveRules({
  userId,
  rules,
  alerts,
  state,
  selectedRuleId,
  onSelect,
  onCopy,
  onDelete,
}: ActiveRulesProps) {
  const [backtesting, setBacktesting] = useState<Rule | null>(null)
  const [deleting, setDeleting] = useState<Rule | null>(null)
  // The dialogs have no trigger of their own, so the focus is handed back to the button that opened them,
  // or to the builder when that row is gone.
  const opener = useRef<HTMLElement | null>(null)
  const open = (set: (rule: Rule) => void, rule: Rule) => {
    opener.current = document.activeElement instanceof HTMLElement ? document.activeElement : null
    set(rule)
  }
  const giveFocusBack = (e: Event) => {
    e.preventDefault()
    const target = opener.current?.isConnected ? opener.current : document.querySelector<HTMLElement>('#rule-builder input')
    target?.focus()
  }

  // A rule that was just created or picked in the feed is brought into view inside the list. Only the
  // list scrolls: the page stays where the trader is working.
  const listRef = useRef<HTMLUListElement>(null)
  const listed = rules.some((r) => r.rule_id === selectedRuleId)
  useEffect(() => {
    const list = listRef.current
    const row = list?.querySelector('li:has([aria-current])')
    if (!list || !row) return
    const r = row.getBoundingClientRect()
    const l = list.getBoundingClientRect()
    if (r.top < l.top) list.scrollTop -= l.top - r.top + 4
    else if (r.bottom > l.bottom) list.scrollTop += r.bottom - l.bottom + 4
  }, [selectedRuleId, listed])

  // Alerts arrive oldest first, so the last one seen for a rule is its newest.
  const fired = new Map<string, Fired>()
  for (const a of alerts) {
    fired.set(a.rule_id, { count: (fired.get(a.rule_id)?.count ?? 0) + 1, last: a.triggered_at })
  }

  return (
    <Panel
      title="Active rules"
      description={rules.length > 0 ? `${rules.length} ${rules.length === 1 ? 'rule' : 'rules'}` : undefined}
    >
      {state.error ? <ErrorNote message={state.error} className="mb-4" /> : null}

      {rules.length > 0 ? (
        // The padding keeps focus rings from being clipped by the scroll area. Beside the feed on a wide
        // screen the list starts at a fixed height and takes whatever the panel has left.
        <ul ref={listRef} className="@container -m-1 flex max-h-[28rem] flex-col gap-1.5 overflow-y-auto p-1 scheme-dark [scrollbar-color:var(--accent)_transparent] [scrollbar-width:thin] xl:max-h-none xl:min-h-0 xl:flex-1 xl:basis-[16.5rem]">
          {rules.toReversed().map((rule) => (
            <RuleRow
              key={rule.rule_id}
              rule={rule}
              fired={fired.get(rule.rule_id)}
              selected={rule.rule_id === selectedRuleId}
              onSelect={() => onSelect(rule.rule_id)}
              onBacktest={() => open(setBacktesting, rule)}
              onCopy={() => onCopy(rule)}
              onDelete={() => open(setDeleting, rule)}
            />
          ))}
        </ul>
      ) : state.loading ? (
        <div role="status" className="flex flex-col gap-2">
          <span className="sr-only">Loading rules</span>
          <Skeleton className="h-24 w-full rounded-xl" />
          <Skeleton className="h-24 w-full rounded-xl" />
        </div>
      ) : state.error ? null : (
        <EmptyState title="No rules yet" hint="Pick a template under New rule to create your first alert." />
      )}

      {backtesting ? (
        <BacktestDialog
          key={backtesting.rule_id}
          userId={userId}
          rule={backtesting}
          open
          onOpenChange={(open) => {
            if (!open) setBacktesting(null)
          }}
          onCloseAutoFocus={giveFocusBack}
        />
      ) : null}

      {deleting ? (
        <DeleteDialog
          key={deleting.rule_id}
          rule={deleting}
          onDelete={onDelete}
          onClose={() => setDeleting(null)}
          onCloseAutoFocus={giveFocusBack}
        />
      ) : null}
    </Panel>
  )
}

function RuleRow({
  rule,
  fired,
  selected,
  onSelect,
  onBacktest,
  onCopy,
  onDelete,
}: {
  rule: Rule
  fired: Fired | undefined
  selected: boolean
  onSelect: () => void
  onBacktest: () => void
  onCopy: () => void
  onDelete: () => void
}) {
  const kind = ruleKind(rule.condition)
  const hidden = rule.symbols.slice(MAX_SYMBOLS)

  return (
    // In a narrow panel the actions drop under the text instead of squeezing it.
    <li
      className={cn(
        'relative flex flex-wrap items-start rounded-xl transition-colors @xs:flex-nowrap',
        selected ? 'bg-accent/50' : 'hover:bg-accent/30',
      )}
    >
      {/* The charted rule is marked by a bar on the reading edge, not by an outline. */}
      {selected ? <span aria-hidden className="absolute inset-y-3 start-0 w-[3px] rounded-full bg-primary" /> : null}
      <button
        type="button"
        aria-current={selected ? 'true' : undefined}
        onClick={onSelect}
        className="flex min-w-0 grow basis-full flex-col gap-2 rounded-xl py-3 ps-4 pe-2 text-left"
      >
        <span className="flex min-w-0 items-center gap-2">
          <span className="min-w-0 truncate text-sm font-semibold">{rule.name}</span>
          {selected ? (
            <span className="flex shrink-0 items-center gap-1 text-xs font-medium text-primary">
              <ChartLineIcon aria-hidden className="size-3.5" />
              Charted
            </span>
          ) : null}
        </span>
        <span className="flex flex-wrap items-center gap-1.5">
          <KindBadge kind={kind} />
          {rule.symbols.slice(0, MAX_SYMBOLS).map((symbol) => (
            <Badge key={symbol} variant="secondary" className="font-mono">
              {symbol}
            </Badge>
          ))}
          {hidden.length > 0 ? (
            <Badge variant="outline" className="font-mono" title={hidden.join(', ')}>
              +{hidden.length}
            </Badge>
          ) : null}
        </span>
        <span className="line-clamp-2 text-[13px] leading-snug text-muted-foreground">{describeCondition(rule.condition)}</span>
        <span className="text-xs text-muted-foreground tabular-nums">
          {fired
            ? `${fired.count} ${fired.count === 1 ? 'alert' : 'alerts'}, last ${formatWhen(parseTime(fired.last))}`
            : 'No alerts yet'}
        </span>
      </button>

      <div className="ms-auto flex shrink-0 gap-0.5 p-2">
        <RowAction
          label={`Backtest ${rule.name}`}
          tip={canBacktest(rule.condition) ? 'Backtest' : 'No backtest for intraday indicators'}
          disabled={!canBacktest(rule.condition)}
          onClick={onBacktest}
        >
          <HistoryIcon aria-hidden />
        </RowAction>
        <RowAction label={`Copy ${rule.name} into builder`} tip="Copy into builder" onClick={onCopy}>
          <CopyIcon aria-hidden />
        </RowAction>
        <RowAction label={`Delete ${rule.name}`} tip="Delete" onClick={onDelete}>
          <Trash2Icon aria-hidden />
        </RowAction>
      </div>
    </li>
  )
}

function RowAction({
  label,
  tip,
  disabled = false,
  onClick,
  children,
}: {
  label: string
  tip: string
  disabled?: boolean
  onClick: () => void
  children: ReactNode
}) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-label={label}
          // Not `disabled`: that button takes no hover or focus, so the tooltip saying why would never show.
          aria-disabled={disabled || undefined}
          // A tap opens no tooltip, so the reason is said in a toast.
          onClick={disabled ? () => toast(tip) : onClick}
          className="aria-disabled:cursor-not-allowed aria-disabled:opacity-40"
        >
          {children}
        </Button>
      </TooltipTrigger>
      <TooltipContent>{tip}</TooltipContent>
    </Tooltip>
  )
}

function DeleteDialog({
  rule,
  onDelete,
  onClose,
  onCloseAutoFocus,
}: {
  rule: Rule
  onDelete: (ruleId: string) => Promise<void>
  onClose: () => void
  onCloseAutoFocus: (e: Event) => void
}) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const confirm = async () => {
    setBusy(true)
    setError(null)
    try {
      await onDelete(rule.rule_id)
    } catch (e) {
      setError(errorMessage(e))
      setBusy(false)
      return
    }
    toast.success('Rule deleted')
    onClose()
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !busy) onClose()
      }}
    >
      <DialogContent onCloseAutoFocus={onCloseAutoFocus}>
        <DialogHeader className="pr-8">
          <DialogTitle>Delete this rule?</DialogTitle>
          <DialogDescription>
            <span className="mb-1.5 block font-medium break-words text-foreground">{rule.name}</span>
            It stops firing at once. Alerts it already raised stay in the feed.
          </DialogDescription>
        </DialogHeader>
        {error ? <ErrorNote message={error} /> : null}
        <DialogFooter>
          {/* Cancel comes first, so it takes the focus when the dialog opens. */}
          <DialogClose asChild>
            <Button variant="outline" disabled={busy}>
              Cancel
            </Button>
          </DialogClose>
          <Button variant="destructive" disabled={busy} onClick={confirm}>
            Delete
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
