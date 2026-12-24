import { Skeleton } from '../ui/skeleton'
import { TableSkeleton } from './TableSkeleton'

export function CoverageSkeleton() {
  return (
    <div className="space-y-4">
      <div className="flex gap-2">
        {Array.from({ length: 4 }).map((_, i) => (
          <Skeleton key={i} className="h-7 w-20 rounded-full" />
        ))}
      </div>
      <TableSkeleton label="Loading coverage" columns={6} rows={7} />
    </div>
  )
}
