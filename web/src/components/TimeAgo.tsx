import { useSyncExternalStore } from 'react'
import { timeAgo } from '../lib/format'

const TICK_MS = 15_000
const listeners = new Set<() => void>()
let timer: ReturnType<typeof setInterval> | undefined

function subscribe(listener: () => void) {
  listeners.add(listener)
  timer ??= setInterval(() => listeners.forEach(l => l()), TICK_MS)
  return () => {
    listeners.delete(listener)
    if (listeners.size === 0) {
      clearInterval(timer)
      timer = undefined
    }
  }
}

const tick = () => Math.floor(Date.now() / TICK_MS)

export function TimeAgo({ ts, className }: { ts: number | string; className?: string }) {
  useSyncExternalStore(subscribe, tick, tick)
  const date = typeof ts === 'number' ? new Date(ts * 1000) : new Date(ts)
  if (Number.isNaN(date.getTime())) return <span className={className}>{ts}</span>
  return (
    <time dateTime={date.toISOString()} title={date.toLocaleString()} className={className}>
      {timeAgo(ts)}
    </time>
  )
}
