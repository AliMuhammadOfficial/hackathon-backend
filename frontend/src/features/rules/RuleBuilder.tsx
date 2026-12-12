import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react'
import { flushSync } from 'react-dom'
import {
  ActivityIcon,
  CalendarDaysIcon,
  ChartLineIcon,
  CheckIcon,
  ChevronRightIcon,
  CircleDollarSignIcon,
  CopyIcon,
  InfoIcon,
  TrendingUpIcon,
  type LucideIcon,
} from 'lucide-react'
import { cn } from 'cn'
import { toast } from 'sonner'
import { errorMessage } from '@/api/client'
import { useCandles } from '@/api/hooks'
import type { Condition, RuleInput } from '@/api/types'
import { ErrorNote, KindBadge, Panel } from '@/components/panel'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { ConditionEditor } from './ConditionEditor'
import { SymbolInput } from './SymbolInput'
import { TEMPLATES, autoName, blankRule, describeCondition, draftProblems, ruleKind, toRuleInput } from './condition'
import { settingProblems } from './tree'

export type RuleBuilderProps = {
  // The rule being edited. It lives in the page so "copy into the builder" can replace it.
  draft: RuleInput
  onDraftChange: (draft: RuleInput) => void
  // Sends the rule. Rejects with the engine's reason (ApiError) when it answers 400.
  onCreate: (rule: RuleInput) => Promise<void>
}

const BLANK = JSON.stringify(blankRule())

const KIND_NOTE = {
  stream: 'Checked on every tick.',
  daily: 'Checked on daily candles, can be backtested.',
  mixed: 'Daily and intraday parts cannot share one rule.',
}

const TEMPLATE_ICON: Record<string, LucideIcon> = {
  'price-level': TrendingUpIcon,
  'rsi-oversold': ActivityIcon,
  'price-sma': ChartLineIcon,
  'daily-sma': CalendarDaysIcon,
  'earnings-rsi': CircleDollarSignIcon,
}

// A condition with its numbers blanked: a draft still "is" a template while only levels and periods differ.
const shape = (c: Condition) => JSON.stringify(c, (_key, v: unknown) => (typeof v === 'number' ? 0 : v))
const TEMPLATE_SHAPES = TEMPLATES.map((t) => shape(t.build().condition))

// describeCondition prints a number that is still empty as "NaN": show a gap instead.
const readable = (text: string) => text.replace(/\bNaN\b/g, '...')

// A second Enter or click right after a create would post the same rule again.
const REPEAT_MS = 1500

export function RuleBuilder({ draft, onDraftChange, onCreate }: RuleBuilderProps) {
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<{ draft: RuleInput; message: string } | null>(null)
  const [copied, setCopied] = useState(false)
  // What is missing is said once the trader asks to create, not while the form is still being filled.
  const [asked, setAsked] = useState(false)
  // Bumped when the draft is replaced, so number fields drop text they had rejected.
  const [epoch, setEpoch] = useState(0)
  const formRef = useRef<HTMLFormElement>(null)
  const lastCreate = useRef<{ symbols: string[]; condition: Condition; at: number } | null>(null)
  const id = useId()
  const symbolsId = `${id}-symbols`

  // A request can outlive the draft it was sent from (an edit, a copy from the list), so what follows it reads the current one.
  const latest = useRef(draft)
  useEffect(() => {
    latest.current = draft
  }, [draft])

  // With a mouse and keyboard the page opens ready to type the level. A phone would raise its keyboard.
  useEffect(() => {
    if (window.matchMedia('(pointer: fine)').matches) {
      formRef.current?.querySelector<HTMLInputElement>('input[data-value]')?.focus({ preventScroll: true })
    }
  }, [])

  const symbol = draft.symbols[0] ?? null
  const candles = useCandles(symbol, '1min', 1)
  const last =
    symbol && candles.status === 'ready' && candles.candles.length > 0
      ? { symbol, price: candles.candles[candles.candles.length - 1].close }
      : null

  const problems = [...draftProblems(draft), ...settingProblems(draft.condition)]
  const blank = JSON.stringify(draft) === BLANK
  const kind = ruleKind(draft.condition)
  const json = JSON.stringify(toRuleInput(draft), null, 2)
  const template = TEMPLATE_SHAPES.indexOf(shape(draft.condition))
  // Tied to the draft it was raised for, so any change to the draft clears it, also a copy from the list.
  const error = failure?.draft === draft ? failure.message : null

  // The number is what a trader changes first, so it takes the focus with its text selected.
  const focusValue = () => {
    const input = formRef.current?.querySelector<HTMLInputElement>('input[data-value]')
    input?.focus()
    input?.select()
    return Boolean(input)
  }
  const focusSymbols = () => document.getElementById(symbolsId)?.focus()

  const start = (next: RuleInput) => {
    // Rendered at once, so the template's number exists before the focus moves to it.
    flushSync(() => {
      setAsked(false)
      setEpoch((n) => n + 1)
      onDraftChange(next)
    })
    // A template without a number is ready as it is: from the symbols field Enter creates it.
    if (!focusValue()) focusSymbols()
  }

  const submit = async (e: FormEvent) => {
    e.preventDefault()
    const prev = lastCreate.current
    const repeat =
      prev !== null && prev.symbols === draft.symbols && prev.condition === draft.condition && e.timeStamp - prev.at < REPEAT_MS
    if (busy || repeat) return
    if (problems.length > 0) {
      setAsked(true)
      const empty = [...(formRef.current?.querySelectorAll<HTMLInputElement>('input[aria-required]') ?? [])].find((i) => !i.value.trim())
      if (draft.symbols.length === 0) focusSymbols()
      else empty?.focus()
      return
    }
    setAsked(false)
    const rule = toRuleInput(draft)
    setBusy(true)
    setFailure(null)
    try {
      await onCreate(rule)
      lastCreate.current = { symbols: draft.symbols, condition: draft.condition, at: performance.now() }
      toast.success('Rule created', { description: rule.name })
      // The draft stays for the next variation. Its name goes, unless the trader has already typed a new one.
      if (draft.name && latest.current.name === draft.name) onDraftChange({ ...latest.current, name: '' })
      if (!focusValue()) focusSymbols()
    } catch (err) {
      setFailure({ draft: latest.current, message: errorMessage(err) })
    } finally {
      setBusy(false)
    }
  }

  const copy = async () => {
    try {
      // Absent on a page served over plain http, which lands in the catch as well.
      await navigator.clipboard.writeText(json)
      setCopied(true)
      setTimeout(() => setCopied(false), 2000)
    } catch {
      toast.error('Could not copy', { description: 'Select the JSON and copy it by hand.' })
    }
  }

  return (
    <Panel title="New rule" description="Pick a template, set the level, press Enter.">
      <form ref={formRef} onSubmit={submit} className="flex flex-col gap-5">
        <Step n={1} title="Start from a template" labelId={`${id}-start`}>
          <div role="group" aria-labelledby={`${id}-start`} className="grid grid-cols-2 gap-2">
            {TEMPLATES.map((t, i) => {
              const Icon = TEMPLATE_ICON[t.id] ?? TrendingUpIcon
              const active = i === template
              return (
                <button
                  key={t.id}
                  type="button"
                  title={t.hint}
                  aria-pressed={active}
                  onClick={() => start(t.build())}
                  className={cn(
                    'flex min-h-10 min-w-0 items-center gap-2 rounded-xl px-3 py-2 text-left text-[13px] leading-tight font-medium transition-colors',
                    active ? 'bg-primary text-primary-foreground' : 'bg-accent/45 text-foreground hover:bg-accent',
                  )}
                >
                  <Icon aria-hidden className="size-4 shrink-0 opacity-80" />
                  <span className="min-w-0">{t.title}</span>
                </button>
              )
            })}
          </div>
        </Step>

        <Step n={2} title="Symbols" hint="One rule can watch several" labelFor={symbolsId}>
          <SymbolInput id={symbolsId} symbols={draft.symbols} onChange={(symbols) => onDraftChange({ ...draft, symbols })} />
        </Step>

        <Step n={3} title="Condition" labelId={`${id}-condition`}>
          <div role="group" aria-labelledby={`${id}-condition`}>
            <ConditionEditor
              key={epoch}
              condition={draft.condition}
              onChange={(condition) => onDraftChange({ ...draft, condition })}
              last={last}
            />
          </div>
        </Step>

        <Step n={4} title="Review and create" labelId={`${id}-review`}>
          <div className="rounded-xl bg-primary/10 p-4">
            <p className="text-[15px] leading-snug font-medium break-words">
              Alert when{' '}
              {draft.symbols.length > 0 ? (
                <span className="font-mono">{draft.symbols.join(', ')}</span>
              ) : (
                <span className="text-muted-foreground">(no symbol yet)</span>
              )}{' '}
              {readable(describeCondition(draft.condition))}
            </p>
            <p className="mt-2.5 flex items-center gap-2 text-[13px] text-muted-foreground">
              <KindBadge kind={kind} />
              {KIND_NOTE[kind]}
            </p>
            <label htmlFor={`${id}-name`} className="eyebrow mt-4 block">
              Name, optional
            </label>
            <Input
              id={`${id}-name`}
              value={draft.name}
              onChange={(e) => onDraftChange({ ...draft, name: e.target.value })}
              placeholder={readable(autoName(draft))}
              autoComplete="off"
              className="control-sm mt-1.5"
            />
          </div>

          <div role="status">
            {asked && problems.length > 0 ? (
              <ul className="flex flex-col gap-1 text-[13px] text-muted-foreground">
                {problems.map((p) => (
                  <li key={p} className="flex items-start gap-2">
                    <InfoIcon aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
                    {p}
                  </li>
                ))}
              </ul>
            ) : null}
          </div>

          <div className="flex gap-2">
            <Button type="submit" size="lg" disabled={busy} className="flex-1">
              {busy ? 'Creating' : 'Create rule'}
              <kbd className="hidden rounded-md bg-primary-foreground/12 px-1.5 py-0.5 font-mono text-[11px] font-medium sm:inline">
                Enter
              </kbd>
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="lg"
              disabled={blank}
              onClick={() => {
                setAsked(false)
                setEpoch((n) => n + 1)
                onDraftChange(blankRule())
                focusSymbols()
              }}
            >
              Clear
            </Button>
          </div>
          {error ? <ErrorNote message={error} /> : null}
        </Step>

        <details className="group -mt-2 text-[13px]">
          <summary className="inline-flex list-none items-center gap-1.5 rounded-md text-muted-foreground transition-colors hover:text-foreground [&::-webkit-details-marker]:hidden">
            <ChevronRightIcon aria-hidden className="size-4 transition-transform group-open:rotate-90" />
            Rule JSON
          </summary>
          <div className="relative mt-2">
            <pre tabIndex={0} aria-label="Rule JSON" className="max-h-64 overflow-auto rounded-xl bg-well p-3.5 font-mono text-xs leading-relaxed">
              {json}
            </pre>
            <Button type="button" variant="secondary" size="xs" onClick={copy} className="absolute top-2 right-2">
              {copied ? <CheckIcon aria-hidden /> : <CopyIcon aria-hidden />}
              {copied ? 'Copied' : 'Copy'}
            </Button>
          </div>
        </details>
      </form>
    </Panel>
  )
}

// One numbered part of the form: what to do, then the control that does it.
function Step({
  n,
  title,
  hint,
  labelId,
  labelFor,
  children,
}: {
  n: number
  title: string
  hint?: string
  // Either the id the group is labelled by, or the id of the single field the label belongs to.
  labelId?: string
  labelFor?: string
  children: ReactNode
}) {
  const heading = 'text-sm leading-none font-semibold'
  return (
    <div className="flex flex-col gap-2.5">
      <div className="flex items-center gap-2.5">
        <span aria-hidden className="grid size-5 shrink-0 place-items-center rounded-full bg-primary/15 font-mono text-[11px] font-semibold text-primary">
          {n}
        </span>
        {labelFor ? (
          <label htmlFor={labelFor} className={heading}>
            {title}
          </label>
        ) : (
          <p id={labelId} className={heading}>
            {title}
          </p>
        )}
        {hint ? <span className="text-[13px] leading-none text-muted-foreground">{hint}</span> : null}
      </div>
      {children}
    </div>
  )
}
