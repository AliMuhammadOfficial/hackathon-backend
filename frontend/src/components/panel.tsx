import type { ReactNode } from 'react'
import { CircleAlertIcon } from 'lucide-react'
import { cn } from 'cn'
import { Badge } from '@/components/ui/badge'

// The frame every area of the page shares: a titled section with an optional action on the right.
export function Panel({
  title,
  description,
  action,
  className,
  children,
}: {
  title: string
  description?: ReactNode
  action?: ReactNode
  className?: string
  children: ReactNode
}) {
  return (
    <section aria-label={title} className={cn('panel flex h-full flex-col text-foreground', className)}>
      <header className="flex min-h-[72px] flex-wrap items-center justify-between gap-x-4 gap-y-2 border-b px-5 py-3.5 sm:px-6">
        <div className="min-w-0">
          <h2 className="font-display text-[17px] leading-tight font-semibold tracking-tight">{title}</h2>
          {description ? <p className="mt-0.5 truncate text-[13px] text-muted-foreground">{description}</p> : null}
        </div>
        {action}
      </header>
      <div className="flex min-h-0 flex-1 flex-col p-5 sm:p-6">{children}</div>
    </section>
  )
}

// Nothing to show yet: says so and names the next step.
export function EmptyState({ title, hint, action }: { title: string; hint?: ReactNode; action?: ReactNode }) {
  return (
    <div className="flex flex-1 flex-col items-center justify-center gap-1.5 py-10 text-center">
      <p className="font-display text-base font-semibold">{title}</p>
      {hint ? <p className="max-w-xs text-[13px] leading-relaxed text-muted-foreground">{hint}</p> : null}
      {action}
    </div>
  )
}

// The engine's own reason for a failure, with an optional way to try again.
export function ErrorNote({ message, action, className }: { message: string; action?: ReactNode; className?: string }) {
  return (
    <div
      role="alert"
      className={cn('flex items-start gap-2.5 rounded-lg border-l-[3px] border-destructive bg-destructive/10 px-3.5 py-2.5 text-sm', className)}
    >
      <CircleAlertIcon aria-hidden className="mt-0.5 size-4 shrink-0 text-destructive" />
      <span className="min-w-0 flex-1 break-words">{message}</span>
      {action}
    </div>
  )
}

// Live rules run on the tick stream; daily rules run on closed daily candles and can be backtested.
export function KindBadge({ kind }: { kind: 'stream' | 'daily' | 'mixed' }) {
  return (
    <Badge variant="outline" className="shrink-0 font-normal">
      {kind === 'daily' ? 'Daily' : kind === 'stream' ? 'Live' : 'Mixed'}
    </Badge>
  )
}
