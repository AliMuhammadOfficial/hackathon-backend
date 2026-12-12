import { useState, type FormEvent } from 'react'
import { flushSync } from 'react-dom'
import { BellRingIcon } from 'lucide-react'
import { useEngine, useStats, useUserId } from '@/api/hooks'
import type { Rule, RuleInput } from '@/api/types'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Toaster } from '@/components/ui/sonner'
import { TooltipProvider } from '@/components/ui/tooltip'
import { AlertFeed } from '@/features/alerts/AlertFeed'
import { ActivityCharts } from '@/features/charts/ActivityCharts'
import { RuleChart } from '@/features/charts/RuleChart'
import { ActiveRules } from '@/features/rules/ActiveRules'
import { RuleBuilder } from '@/features/rules/RuleBuilder'
import { TEMPLATES, autoName } from '@/features/rules/condition'
import { Summary } from '@/features/status/Summary'

export default function App() {
  const [userId, setUserId] = useUserId()
  const status = useStats()

  return (
    <TooltipProvider>
      <div className="mx-auto flex min-h-svh max-w-[1600px] flex-col gap-5 px-4 py-5 sm:px-6 lg:px-8 lg:py-6">
        <header className="flex flex-wrap items-center justify-between gap-x-6 gap-y-3">
          <div className="flex items-center gap-3">
            <span aria-hidden className="grid size-10 shrink-0 place-items-center rounded-xl bg-primary/15 text-primary">
              <BellRingIcon className="size-5" />
            </span>
            <div>
              <h1 className="font-display text-xl leading-tight font-semibold tracking-tight">Alert engine</h1>
              <p className="text-[13px] text-muted-foreground">Rules on live prices, indicators and fundamentals</p>
            </div>
            {__MOCK__ ? <Badge variant="outline">Mock data</Badge> : null}
          </div>
          <UserSwitch userId={userId} onChange={setUserId} />
        </header>
        {/* Keyed by user, so switching user starts from a clean slate. */}
        <Workspace key={userId} userId={userId} status={status} />
      </div>
      {/* In the one-column layout the bottom edge is where Create sits, so toasts go to the top there. */}
      <Toaster position={window.matchMedia('(max-width: 1023px)').matches ? 'top-center' : 'bottom-right'} />
    </TooltipProvider>
  )
}

function Workspace({ userId, status }: { userId: string; status: ReturnType<typeof useStats> }) {
  const engine = useEngine(userId)
  // Opens on the most common alert, so the first rule is: type a level, press Enter.
  const [draft, setDraft] = useState<RuleInput>(() => TEMPLATES[0].build())
  const [picked, setPicked] = useState<string | null>(null)

  // The chart follows the picked rule, or the newest one while nothing is picked.
  const selected: Rule | null =
    engine.rules.find((r) => r.rule_id === picked) ?? engine.rules[engine.rules.length - 1] ?? null

  const create = async (rule: RuleInput) => {
    setPicked(await engine.createRule(rule))
  }

  const copy = (rule: Rule) => {
    // A generated name is left empty, so it keeps following the copy's edits.
    const name = rule.name === autoName(rule) ? '' : `${rule.name} (copy)`
    // Rendered at once, so the copied number exists before the focus moves to it.
    flushSync(() => setDraft({ name, symbols: rule.symbols, condition: rule.condition }))
    const builder = document.getElementById('rule-builder')
    builder?.scrollIntoView({ behavior: 'smooth', block: 'start' })
    const input = builder?.querySelector<HTMLInputElement>('input[data-value]') ?? builder?.querySelector('input')
    input?.focus({ preventScroll: true })
    input?.select()
  }

  return (
    <main className="grid grid-cols-1 gap-4 sm:gap-5 lg:grid-cols-12 lg:grid-rows-[auto_auto_auto_1fr] xl:grid-rows-[auto_auto_1fr]">
      {/* Wide screens: the builder runs down the left, with the summary, the lists and the price chart beside it.
          On a phone the summary comes first. */}
      <div id="rule-builder" className="lg:col-span-5 lg:row-span-4 lg:self-start xl:col-span-4 xl:row-span-3 xl:self-auto">
        <RuleBuilder draft={draft} onDraftChange={setDraft} onCreate={create} />
      </div>
      <div className="order-first lg:order-none lg:col-span-7 xl:col-span-8">
        <Summary rules={engine.rules} alerts={engine.alerts} status={status} />
      </div>
      <div className="lg:col-span-7 xl:col-span-4">
        <ActiveRules
          userId={userId}
          rules={engine.rules}
          alerts={engine.alerts}
          state={engine.rulesState}
          selectedRuleId={selected?.rule_id ?? null}
          onSelect={setPicked}
          onCopy={copy}
          onDelete={engine.deleteRule}
        />
      </div>
      <div className="lg:col-span-7 xl:col-span-4">
        <AlertFeed rules={engine.rules} alerts={engine.alerts} state={engine.alertsState} onSelectRule={setPicked} />
      </div>
      <div className="lg:col-span-7 xl:col-span-8">
        <RuleChart rule={selected} alerts={engine.alerts} />
      </div>
      <div className="lg:col-span-12">
        <ActivityCharts
          rules={engine.rules}
          alerts={engine.alerts}
          stats={status.available ? status.stats : null}
          tickRate={status.tickRate}
        />
      </div>
    </main>
  )
}

function UserSwitch({ userId, onChange }: { userId: string; onChange: (id: string) => void }) {
  const [text, setText] = useState(userId)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    const next = text.trim()
    if (next && next !== userId) onChange(next)
  }
  return (
    <form onSubmit={submit} className="flex items-center gap-2">
      <Label htmlFor="user-id" className="eyebrow">
        User
      </Label>
      <Input
        id="user-id"
        value={text}
        onChange={(e) => setText(e.target.value)}
        className="control-sm w-44 font-mono text-[13px]"
        autoComplete="off"
        spellCheck={false}
      />
      {text.trim() && text.trim() !== userId ? (
        <Button type="submit" variant="secondary">
          Switch
        </Button>
      ) : null}
    </form>
  )
}
