import { Skeleton } from '../ui/skeleton'

export function TableSkeleton({ rows = 8, columns = 5, label = 'Loading' }: { rows?: number; columns?: number; label?: string }) {
  return (
    <div role="status" aria-label={label} className="overflow-hidden rounded-lg border border-border bg-card">
      <div className="flex h-10 items-center gap-4 border-b border-border px-3">
        {Array.from({ length: columns }).map((_, i) => (
          <Skeleton key={i} className="h-3" style={{ flex: i === 0 ? '0 0 80px' : '1' }} />
        ))}
      </div>
      {Array.from({ length: rows }).map((_, row) => (
        <div key={row} className="flex h-9 items-center gap-4 border-b border-border px-3 last:border-0">
          {Array.from({ length: columns }).map((_, col) => (
            <Skeleton key={col} className="h-3.5" style={{ flex: col === 0 ? '0 0 80px' : '1' }} />
          ))}
        </div>
      ))}
    </div>
  )
}
