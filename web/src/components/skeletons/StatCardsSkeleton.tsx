import { Skeleton } from '../ui/skeleton'

export function StatCardsSkeleton({ count, className }: { count: number; className?: string }) {
  return (
    <div role="status" aria-label="Loading totals" className={className}>
      {Array.from({ length: count }).map((_, i) => (
        <div key={i} className="space-y-3 rounded-xl bg-card p-4 ring-1 ring-foreground/10">
          <Skeleton className="h-4 w-24" />
          <Skeleton className="h-9 w-16" />
          <Skeleton className="h-4 w-28" />
        </div>
      ))}
    </div>
  )
}
