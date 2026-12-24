import { AlarmClock, Clock } from 'lucide-react'
import { cn } from '../../lib/utils'
import { formatDuration, useTimeLeft } from './duration'

export function ApprovalTimeLeft({ deadline, toolName }: { deadline: number; toolName: string }) {
  const seconds = Math.ceil(useTimeLeft(deadline) / 1000)
  const due = seconds === 0
  const low = seconds < 60
  const Icon = low ? AlarmClock : Clock
  const count = formatDuration(seconds * 1000)
  return (
    <>
      <span
        role="timer"
        className={cn('inline-flex items-center gap-1 whitespace-nowrap tabular-nums', low && 'font-semibold text-rose-700 dark:text-rose-400')}
      >
        <Icon className="size-3.5 shrink-0" aria-hidden />
        {due ? 'Time is up, checking...' : low ? `Only ${count} left` : `${count} left`}
      </span>
      {/* Announced once per change, unlike the count, which screen readers read only on request. */}
      <span role="status" className="sr-only">
        {due
          ? `Time to decide on the ${toolName} call is up. Checking the outcome.`
          : low
            ? `Less than a minute left to decide on the ${toolName} call.`
            : ''}
      </span>
    </>
  )
}
