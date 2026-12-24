import { useEffect, useReducer, useState } from 'react'

export function formatDuration(ms: number) {
  if (ms < 1000) return `${Math.max(0, Math.round(ms))}ms`
  const s = Math.round(ms / 1000)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ${s % 60}s`
  return `${Math.floor(m / 60)}h ${m % 60}m`
}

export function useElapsed(since: string) {
  const [now, setNow] = useState(() => Date.now())
  useEffect(() => {
    const t = setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(t)
  }, [])
  return Math.max(0, now - Date.parse(since))
}

// Reads the clock on each render, since a poll can move the deadline between
// ticks. It ticks just after each second turns over, so a deadline that moves
// by a few milliseconds does not make the count jump.
export function useTimeLeft(deadline: number) {
  const [, tick] = useReducer((n: number) => n + 1, 0)
  const left = Math.max(0, deadline - Date.now())
  useEffect(() => {
    if (left === 0) return
    const t = setTimeout(tick, (left % 1000) + 100)
    return () => clearTimeout(t)
  })
  return left
}
