import { useRef, useState, type ComponentProps } from 'react'
import { flushSync } from 'react-dom'
import { CheckIcon, PlusIcon, XIcon } from 'lucide-react'
import { cn } from 'cn'
import type { Comparison, Condition, Indicator, Operand } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import { formatNumber } from '@/lib/format'
import {
  FIELD_SUGGESTIONS,
  INDICATORS,
  INTERVALS,
  OPERATORS,
  OUTPUT_KEY,
  blankComparison,
  groupItems,
  indicatorSpec,
  isGroup,
  newIndicator,
  operandKind,
} from './condition'
import { addAt, removeAt, setMode, updateAt, type Path } from './tree'

// The latest price of the rule's first symbol, offered as a one-click level.
export type LastPrice = { symbol: string; price: number }

type Kind = ReturnType<typeof operandKind>
type Option<T extends string> = { value: T; label: string }

const KINDS: Option<Kind>[] = [
  { value: 'price', label: 'Price' },
  { value: 'value', label: 'Number' },
  { value: 'indicator', label: 'Indicator' },
  { value: 'field', label: 'Fundamental' },
]
const OPERATOR_OPTIONS = OPERATORS.map((o) => ({ value: o.op, label: o.label }))
const INTERVAL_OPTIONS = INTERVALS.map((i) => ({ value: i.interval, label: i.label }))
const INDICATOR_OPTIONS = INDICATORS.map((i) => ({ value: i.name, label: i.label }))
// Radix Select rejects an empty item value, so "type the path yourself" needs a value of its own.
const CUSTOM_FIELD = '__custom__'
const FIELD_OPTIONS = [...FIELD_SUGGESTIONS.map((f) => ({ value: f.path, label: f.label })), { value: CUSTOM_FIELD, label: 'Custom path' }]

// A new number starts empty, so a rule cannot be created on a level nobody typed.
const FRESH: Record<Kind, () => Operand> = {
  price: () => ({ price: {} }),
  value: () => ({ value: NaN }),
  indicator: () => ({ indicator: newIndicator(INDICATORS[0].name, '5min') }),
  field: () => ({ field: FIELD_SUGGESTIONS[0].path }),
}
const freshComparison = (): Comparison => ({ ...blankComparison(), right: FRESH.value() })

// A nested group only adds meaning when it joins its conditions the other way round.
function freshGroup(parent: Condition): Condition {
  const items = [freshComparison(), freshComparison()]
  return 'any' in parent ? { all: items } : { any: items }
}

export function ConditionEditor({
  condition,
  onChange,
  last,
}: {
  condition: Condition
  onChange: (condition: Condition) => void
  last: LastPrice | null
}) {
  const ref = useRef<HTMLDivElement>(null)

  // Adding and removing can replace the element that holds the keyboard focus (a comparison grows into
  // a group, a group gives way to its last child): hand the focus to a control that is always there.
  const restructure = (next: Condition) => {
    flushSync(() => onChange(next))
    if (!ref.current?.contains(document.activeElement)) {
      const adds = ref.current?.querySelectorAll<HTMLElement>('[data-add]')
      adds?.[adds.length - 1]?.focus()
    }
  }

  return (
    <div ref={ref} className="flex flex-col gap-2">
      <ConditionNode node={condition} path={[]} tree={{ root: condition, onChange, restructure, last }} />
    </div>
  )
}

type Tree = {
  root: Condition
  onChange: (root: Condition) => void
  restructure: (root: Condition) => void
  last: LastPrice | null
}

function ConditionNode({ node, path, tree }: { node: Condition; path: Path; tree: Tree }) {
  const nested = path.length > 0
  const add = (child: Condition) => tree.restructure(addAt(tree.root, path, child))
  const remove = () => tree.restructure(removeAt(tree.root, path))
  const addButtons = (
    <div className="flex flex-wrap gap-2">
      <Button type="button" variant="outline" size="sm" data-add onClick={() => add(freshComparison())}>
        <PlusIcon aria-hidden />
        Add condition
      </Button>
      <Button type="button" variant="ghost" size="sm" onClick={() => add(freshGroup(node))}>
        <PlusIcon aria-hidden />
        Add group
      </Button>
    </div>
  )

  if (!isGroup(node)) {
    return (
      <>
        <ComparisonRow
          value={node}
          onChange={(next) => tree.onChange(updateAt(tree.root, path, next))}
          onRemove={nested ? remove : undefined}
          last={tree.last}
        />
        {nested ? null : addButtons}
      </>
    )
  }

  const items = groupItems(node)
  return (
    <div className={cn('flex min-w-0 flex-col gap-2.5', nested && 'border-l-2 border-primary/40 pl-3.5')}>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <ModeSwitch mode={'any' in node ? 'any' : 'all'} onChange={(mode) => tree.onChange(setMode(tree.root, path, mode))} />
        {nested ? <RemoveButton label="Remove group" onClick={remove} /> : null}
      </div>
      {items.map((child, i) => (
        // Rows have no identity of their own in the API's JSON, and every input below shows the JSON, so the index is safe.
        <ConditionNode key={i} node={child} path={[...path, i]} tree={tree} />
      ))}
      {items.length === 0 ? <p className="text-[13px] text-muted-foreground">This group is empty. Add a condition to it.</p> : null}
      {addButtons}
    </div>
  )
}

function ModeSwitch({ mode, onChange }: { mode: 'all' | 'any'; onChange: (mode: 'all' | 'any') => void }) {
  return (
    <div role="group" aria-label="Match" className="inline-flex gap-1 rounded-xl bg-well p-1">
      {(['all', 'any'] as const).map((m) => (
        <Button
          key={m}
          type="button"
          variant={m === mode ? 'secondary' : 'ghost'}
          size="xs"
          aria-pressed={m === mode}
          onClick={() => onChange(m)}
          className={cn('px-2.5 text-[13px]', m !== mode && 'font-normal')}
        >
          {m === mode ? <CheckIcon aria-hidden /> : null}
          {m === 'all' ? 'All of these' : 'Any of these'}
        </Button>
      ))}
    </div>
  )
}

function ComparisonRow({
  value,
  onChange,
  onRemove,
  last,
}: {
  value: Comparison
  onChange: (next: Comparison) => void
  onRemove?: () => void
  last: LastPrice | null
}) {
  // The last price is a useful level only where a number faces the price itself.
  const facesPrice = (side: 'left' | 'right') => 'price' in value[side === 'left' ? 'right' : 'left']
  const lastFor = (side: 'left' | 'right') => (facesPrice(side) ? last : null)
  return (
    <div className="flex items-start gap-2 rounded-xl bg-accent/35 p-2.5">
      <div className="flex min-w-0 flex-1 flex-wrap items-start gap-2">
        <OperandPicker side="Left side" value={value.left} onChange={(left) => onChange({ ...value, left })} last={lastFor('left')} signed={!facesPrice('left')} />
        <Choice label="Operator" value={value.op} options={OPERATOR_OPTIONS} onChange={(op) => onChange({ ...value, op })} />
        <OperandPicker side="Right side" value={value.right} onChange={(right) => onChange({ ...value, right })} last={lastFor('right')} signed={!facesPrice('right')} />
      </div>
      {onRemove ? <RemoveButton label="Remove condition" onClick={onRemove} /> : null}
    </div>
  )
}

function OperandPicker({
  side,
  value,
  onChange,
  last,
  signed,
}: {
  side: string
  value: Operand
  onChange: (next: Operand) => void
  last: LastPrice | null
  // A threshold for an indicator or a fundamental can be negative; a price level cannot.
  signed: boolean
}) {
  const numberRef = useRef<HTMLInputElement>(null)
  const known = 'field' in value && FIELD_SUGGESTIONS.some((f) => f.path === value.field)
  return (
    <div role="group" aria-label={side} className="flex max-w-full min-w-0 flex-wrap items-start gap-2">
      <Choice label="Type" value={operandKind(value)} options={KINDS} onChange={(kind) => onChange(FRESH[kind]())} />
      {'value' in value ? (
        <div className="flex flex-col items-start gap-1">
          <NumberInput
            ref={numberRef}
            data-value
            // The phone number pad has no minus key on iOS.
            inputMode={signed ? 'text' : 'decimal'}
            aria-label="Number"
            aria-required
            placeholder={signed ? 'Value' : 'Price level'}
            value={value.value}
            onChange={(n) => onChange({ value: n })}
            // Typing replaces the template's 0 instead of adding digits to it.
            onFocus={(e) => e.target.select()}
            className="w-36"
          />
          {last ? (
            <Button
              type="button"
              variant="ghost"
              title={`Fill in the last ${last.symbol} price`}
              onClick={() => {
                onChange({ value: last.price })
                // From the number, Enter creates the rule; on this button it would only fill again.
                numberRef.current?.focus()
              }}
              size="xs"
              className="font-normal tabular-nums"
            >
              Last {formatNumber(last.price)}
            </Button>
          ) : null}
        </div>
      ) : null}
      {'indicator' in value ? (
        <IndicatorFields value={value.indicator} onChange={(indicator) => onChange({ indicator })} />
      ) : null}
      {'field' in value ? (
        <>
          <Choice
            label="Fundamental"
            value={known ? value.field : CUSTOM_FIELD}
            options={FIELD_OPTIONS}
            onChange={(v) => onChange({ field: v === CUSTOM_FIELD ? '' : v })}
          />
          {known ? null : (
            <Input
              aria-label="Fundamentals field"
              aria-required
              placeholder="endpoint.path.0.key"
              value={value.field}
              onChange={(e) => onChange({ field: e.target.value })}
              autoComplete="off"
              spellCheck={false}
              className="control-sm min-w-0 flex-1 basis-56 font-mono text-[13px]"
            />
          )}
        </>
      ) : null}
    </div>
  )
}

function IndicatorFields({ value, onChange }: { value: Indicator; onChange: (next: Indicator) => void }) {
  const spec = indicatorSpec(value.name)

  const setOutput = (key: string) => {
    const next = { ...value }
    // The engine's default line is not sent.
    if (key === spec?.implicitOutput) delete next[OUTPUT_KEY]
    else next[OUTPUT_KEY] = key
    onChange(next)
  }

  return (
    <>
      <Choice
        label="Indicator"
        value={value.name}
        options={INDICATOR_OPTIONS}
        onChange={(name) => onChange(newIndicator(name, value.interval))}
      />
      <Choice
        label="Interval"
        value={value.interval}
        options={INTERVAL_OPTIONS}
        onChange={(interval) => onChange({ ...value, interval })}
      />
      {spec?.params.map((p) => (
        <label key={p.key} className="flex h-9 items-center gap-2 text-[13px] text-muted-foreground">
          {p.label}
          <NumberInput
            aria-invalid={p.key in value && !(Number(value[p.key]) > 0 && Number(value[p.key]) < Infinity)}
            placeholder={String(p.default)}
            value={Number(value[p.key] ?? NaN)}
            onChange={(n) => onChange({ ...value, [p.key]: n })}
            className="w-16 px-2.5 text-foreground"
          />
        </label>
      ))}
      {spec?.outputs ? (
        <Choice
          label="Output"
          value={String(value[OUTPUT_KEY] ?? spec.implicitOutput ?? spec.outputs[0].key)}
          options={spec.outputs.map((o) => ({ value: o.key, label: o.label }))}
          onChange={setOutput}
        />
      ) : null}
    </>
  )
}

const parseNumber = (text: string) => (text.trim() === '' ? NaN : Number(text))
const numberText = (n: number) => (Number.isNaN(n) ? '' : String(n))

function NumberInput({
  value,
  onChange,
  className,
  ...props
}: Omit<ComponentProps<typeof Input>, 'value' | 'onChange'> & { value: number; onChange: (n: number) => void }) {
  const [text, setText] = useState(() => numberText(value))
  // The typed text is kept only while it still means the number in the rule: "1." survives typing,
  // and a template, a copy or a removed row above shows the rule's own number.
  const shown = Object.is(parseNumber(text), value) ? text : numberText(value)
  return (
    <Input
      inputMode="decimal"
      // An empty field is unfinished, not wrong: only text that is not a number is marked.
      aria-invalid={shown.trim() !== '' && !Number.isFinite(value)}
      {...props}
      autoComplete="off"
      value={shown}
      onChange={(e) => {
        setText(e.target.value)
        onChange(parseNumber(e.target.value))
      }}
      className={cn('control-sm tabular-nums', className)}
    />
  )
}

function Choice<T extends string>({
  label,
  value,
  options,
  onChange,
}: {
  label: string
  value: T
  options: Option<T>[]
  onChange: (value: T) => void
}) {
  // A copied rule may carry a name this page does not list: show it as it is instead of a blank.
  const all = value === '' || options.some((o) => o.value === value) ? options : [...options, { value, label: value }]
  return (
    <Select value={value} onValueChange={(v) => onChange(v as T)}>
      <SelectTrigger aria-label={label} className="max-w-full">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {all.map((o) => (
          <SelectItem key={o.value} value={o.value}>
            {o.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}

export function RemoveButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <Tooltip>
      <TooltipTrigger asChild>
        <Button type="button" variant="ghost" size="icon" aria-label={label} onClick={onClick} className="shrink-0">
          <XIcon aria-hidden />
        </Button>
      </TooltipTrigger>
      <TooltipContent>{label}</TooltipContent>
    </Tooltip>
  )
}
