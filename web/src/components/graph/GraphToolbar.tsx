import { ChevronDown, ChevronUp, Search, X } from 'lucide-react'
import type { ReactNode } from 'react'
import { cn } from '../../lib/utils'
import { Button } from '../ui/button'

interface SearchProps {
  query: string
  onQueryChange: (query: string) => void
  // null while nothing is being searched or filtered.
  matches: number | null
  current: number
  onStep: (direction: 1 | -1) => void
  onClear: () => void
}

export function GraphSearch({ query, onQueryChange, matches, current, onStep, onClear }: SearchProps) {
  const status = matches === null
    ? ''
    : matches === 0
      ? 'No matches'
      : current >= 0
        ? `${current + 1} of ${matches}`
        : `${matches} ${matches === 1 ? 'match' : 'matches'}`
  return (
    <div className="flex h-9 items-center rounded-lg border border-border bg-card pl-2.5 pr-0.5 @max-xl/graph:w-full shadow-sm transition-colors focus-within:border-ring focus-within:ring-3 focus-within:ring-ring/50">
      <Search className="size-4 shrink-0 text-muted-foreground" />
      <input
        type="text"
        role="searchbox"
        aria-label="Search nodes"
        placeholder="Search nodes"
        value={query}
        onChange={(e) => onQueryChange(e.target.value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            e.preventDefault()
            onStep(e.shiftKey ? -1 : 1)
          } else if (e.key === 'Escape' && matches !== null) {
            e.stopPropagation()
            onClear()
          }
        }}
        className="h-full w-44 min-w-0 @max-xl/graph:flex-1 bg-transparent px-2 text-base outline-none! placeholder:text-muted-foreground md:text-sm"
      />
      <span role="status" className="text-xs whitespace-nowrap text-muted-foreground tabular-nums">{status}</span>
      {matches !== null && (
        <span className="ml-1 flex">
          <Button variant="ghost" size="icon-sm" aria-label="Previous match" disabled={matches === 0} onClick={() => onStep(-1)}><ChevronUp /></Button>
          <Button variant="ghost" size="icon-sm" aria-label="Next match" disabled={matches === 0} onClick={() => onStep(1)}><ChevronDown /></Button>
          <Button variant="ghost" size="icon-sm" aria-label="Clear search and filter" onClick={onClear}><X /></Button>
        </span>
      )}
    </div>
  )
}

export function FilterBar({ label, className, children }: { label: string; className?: string; children: ReactNode }) {
  return (
    <div role="group" aria-label={label} className={cn('flex max-w-full rounded-lg border border-border bg-card p-0.5 text-xs shadow-sm', className)}>
      {children}
    </div>
  )
}

export function FilterButton({ pressed, onClick, label, children }: { pressed: boolean; onClick: () => void; label?: string; children: ReactNode }) {
  return (
    <button
      type="button"
      aria-pressed={pressed}
      aria-label={label}
      onClick={onClick}
      className={cn(
        'flex h-8 items-center gap-1.5 rounded-md px-2.5 whitespace-nowrap text-muted-foreground transition-colors @max-xl/graph:px-2 hover:bg-accent hover:text-foreground',
        pressed && 'bg-accent font-medium text-foreground',
      )}
    >
      {children}
    </button>
  )
}
