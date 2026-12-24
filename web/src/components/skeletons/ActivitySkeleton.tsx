import { Skeleton } from '../ui/skeleton'

export function ActivitySkeleton() {
  return (
    <div role="status" aria-label="Loading activity" className="divide-y divide-border overflow-hidden rounded-lg border border-border bg-card">
      {Array.from({ length: 10 }).map((_, i) => (
        <div key={i} className="flex h-15 items-start gap-3 px-3 py-2.5">
          <Skeleton className="mt-1.5 size-2 shrink-0 rounded-full" />
          <div className="min-w-0 flex-1 space-y-2">
            <Skeleton className="h-4 w-48 max-w-full" />
            <Skeleton className="h-3.5 w-3/4" />
          </div>
          <Skeleton className="h-3 w-12" />
        </div>
      ))}
    </div>
  )
}
