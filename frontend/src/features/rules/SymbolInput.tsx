import { useId, useRef, useState } from 'react'
import { ChevronDownIcon, PlusIcon, XIcon } from 'lucide-react'
import { cn } from 'cn'
import { ABOUT, symbolOptions } from './symbols'

// Chosen symbols as chips, with a list of suggestions that filters while typing. Any symbol can be
// typed: the engine is the judge of what exists.
export function SymbolInput({ id, symbols, onChange }: { id: string; symbols: string[]; onChange: (symbols: string[]) => void }) {
  const [text, setText] = useState('')
  const [open, setOpen] = useState(false)
  // -1: nothing highlighted, so Enter in the empty field is left to submit the form.
  const [active, setActive] = useState(-1)
  const inputRef = useRef<HTMLInputElement>(null)
  const listId = useId()

  const query = text.trim().toUpperCase()
  const { options } = symbolOptions(query, symbols)
  const shown = open && options.length > 0

  // Takes one symbol or a pasted "btc/usd, eth/usd": trimmed, upper-cased, no duplicates.
  const add = (raw: string) => {
    const typed = raw.split(',').map((s) => s.trim().toUpperCase())
    const next = [...new Set([...symbols, ...typed.filter(Boolean)])]
    if (next.length > symbols.length) onChange(next)
    setText('')
    setOpen(false)
    setActive(-1)
  }

  return (
    <div className="relative">
      <div
        // A click anywhere in the field lands in its input.
        onMouseDown={(e) => {
          if ((e.target as HTMLElement).closest('button')) return
          if (e.target !== inputRef.current) e.preventDefault()
          inputRef.current?.focus()
          setOpen(true)
        }}
        className="control flex h-auto min-h-11 cursor-text flex-wrap items-center gap-1.5 py-1.5 pr-9 pl-2"
      >
        {symbols.map((s) => (
          <span key={s} className="inline-flex h-7 items-center gap-0.5 rounded-md bg-accent pr-0.5 pl-2 font-mono text-xs font-medium">
            {s}
            <button
              type="button"
              aria-label={`Remove ${s}`}
              onClick={() => {
                onChange(symbols.filter((x) => x !== s))
                // The chip goes away with its button, so the focus moves to the field it belongs to.
                inputRef.current?.focus()
              }}
              className="grid size-6 place-items-center rounded text-muted-foreground transition-colors hover:text-foreground focus-visible:text-foreground"
            >
              <XIcon aria-hidden className="size-3.5" />
            </button>
          </span>
        ))}
        <input
          ref={inputRef}
          id={id}
          role="combobox"
          aria-expanded={shown}
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={shown && active >= 0 ? `${listId}-${active}` : undefined}
          value={text}
          placeholder={symbols.length > 0 ? 'Add another' : 'Search or type a symbol'}
          autoComplete="off"
          autoCapitalize="characters"
          spellCheck={false}
          onChange={(e) => {
            const value = e.target.value
            // A comma ends a symbol, also in a pasted list.
            if (value.includes(',')) return add(value)
            setText(value)
            setOpen(true)
            // While typing, the first option is one Enter away.
            setActive(value.trim() ? 0 : -1)
          }}
          onKeyDown={(e) => {
            if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
              e.preventDefault()
              setOpen(true)
              const step = e.key === 'ArrowDown' ? 1 : -1
              const next = Math.max(0, Math.min(options.length - 1, shown ? active + step : 0))
              setActive(next)
              document.getElementById(`${listId}-${next}`)?.scrollIntoView({ block: 'nearest' })
            } else if (e.key === 'Enter' && shown && active >= 0 && options[active]) {
              e.preventDefault()
              add(options[active].symbol)
            } else if (e.key === 'Enter' && text.trim()) {
              // With text, Enter adds the symbol. In the empty field it is left to submit the form.
              e.preventDefault()
              add(text)
            } else if (e.key === 'Escape' && shown) {
              e.stopPropagation()
              setOpen(false)
              setActive(-1)
            } else if (e.key === 'Backspace' && text === '' && symbols.length > 0) {
              onChange(symbols.slice(0, -1))
            }
          }}
          onBlur={() => {
            // A symbol typed but not confirmed still counts when the trader moves on to Create.
            if (text.trim()) add(options[0]?.symbol ?? text)
            setOpen(false)
            setActive(-1)
          }}
          className="h-7 min-w-24 flex-1 bg-transparent px-1 font-mono text-sm uppercase outline-none placeholder:font-sans placeholder:text-muted-foreground placeholder:normal-case"
        />
        <span aria-hidden className="absolute top-2 right-1.5 grid size-7 place-items-center text-muted-foreground">
          <ChevronDownIcon className={cn('size-4 transition-transform', shown && 'rotate-180')} />
        </span>
      </div>

      <ul
        id={listId}
        role="listbox"
        aria-label="Symbol suggestions"
        hidden={!shown}
        onMouseLeave={() => setActive(text.trim() ? 0 : -1)}
        className="absolute inset-x-0 top-full z-30 mt-1.5 max-h-72 overflow-y-auto rounded-xl bg-popover p-1 shadow-lg [scrollbar-width:thin]"
      >
        {options.map((o, i) => (
          <li
            key={o.symbol}
            id={`${listId}-${i}`}
            role="option"
            aria-selected={i === active}
            // The field keeps the focus: its blur would add the half-typed text and swallow this click.
            onMouseDown={(e) => e.preventDefault()}
            onMouseMove={(e) => {
              if ((e.movementX || e.movementY) && i !== active) setActive(i)
            }}
            onClick={() => {
              add(o.symbol)
              inputRef.current?.focus()
            }}
            className={cn(
              'flex cursor-pointer items-center justify-between gap-3 rounded-lg px-2.5 py-2 text-sm',
              i === active && 'bg-accent',
            )}
          >
            {o.custom ? (
              <span className="inline-flex items-center gap-2">
                <PlusIcon aria-hidden className="size-4 text-muted-foreground" />
                Add <span className="font-mono font-medium">{o.symbol}</span>
              </span>
            ) : (
              <>
                <span className="font-mono font-medium">{o.symbol}</span>
                <span className="truncate text-[13px] text-muted-foreground">{ABOUT[o.symbol]}</span>
              </>
            )}
          </li>
        ))}
      </ul>
    </div>
  )
}
