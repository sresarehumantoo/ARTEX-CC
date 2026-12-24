import { ArrowDown, ArrowUp, ArrowUpDown } from 'lucide-react'
import { cn } from '../lib/utils'
import { TableHead } from './ui/table'

export type SortDir = 'asc' | 'desc'

export function SortHead({
  label,
  dir,
  onToggle,
  className,
}: {
  label: string
  dir: SortDir | null
  onToggle: () => void
  className?: string
}) {
  const Icon = dir === 'asc' ? ArrowUp : dir === 'desc' ? ArrowDown : ArrowUpDown
  return (
    <TableHead aria-sort={dir === 'asc' ? 'ascending' : dir === 'desc' ? 'descending' : undefined} className={className}>
      <button
        type="button"
        onClick={onToggle}
        className="group/sort -mx-1 inline-flex h-7 items-center gap-1 rounded px-1 hover:bg-muted"
      >
        {label}
        <Icon className={cn('size-3', dir ? 'text-foreground' : 'text-muted-foreground/60 group-hover/sort:text-foreground')} />
      </button>
    </TableHead>
  )
}
