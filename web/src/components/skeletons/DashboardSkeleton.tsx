import { Skeleton } from '../ui/skeleton'
import { StatCardsSkeleton } from './StatCardsSkeleton'

export function DashboardSkeleton() {
  return (
    <div className="space-y-4">
      <Skeleton className="h-12 rounded-lg" />
      <StatCardsSkeleton count={4} className="grid grid-cols-2 gap-3 lg:grid-cols-4" />
      <div className="grid gap-4 md:grid-cols-2">
        <Skeleton className="h-36 rounded-xl" />
        <Skeleton className="h-36 rounded-xl" />
      </div>
    </div>
  )
}
