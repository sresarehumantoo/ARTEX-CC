import { useEffect, useState } from 'react'
import { Check, RefreshCw, WifiOff } from 'lucide-react'
import { cn } from '../lib/utils'
import { useConnectionState, useRefetchOnReconnect } from '../hooks/useConnectionState'

const RECOVERED_MS = 3_000

const pills = {
  reconnecting: {
    icon: RefreshCw,
    text: 'Reconnecting',
    detail: ' to live updates',
    className: 'border-amber-500/30 bg-amber-500/10 text-amber-800 dark:text-amber-300',
  },
  disconnected: {
    icon: WifiOff,
    text: 'Disconnected',
    detail: ', data may be out of date',
    className: 'border-destructive/30 bg-destructive/10 text-red-700 dark:text-red-300',
  },
  recovered: {
    icon: Check,
    text: 'Reconnected',
    detail: '',
    className: 'border-emerald-500/30 bg-emerald-500/10 text-emerald-800 dark:text-emerald-300',
  },
}

export function ConnectionStatus() {
  useRefetchOnReconnect()
  const state = useConnectionState()
  const [shown, setShown] = useState<keyof typeof pills | null>(null)

  useEffect(() => {
    if (state === 'reconnecting' || state === 'disconnected') {
      setShown(state)
      return
    }
    setShown(prev => (prev ? 'recovered' : null))
    const timer = setTimeout(() => setShown(null), RECOVERED_MS)
    return () => clearTimeout(timer)
  }, [state])

  const pill = shown && pills[shown]

  return (
    <div role="status" className="no-print flex min-w-0">
      {pill && (
        <span
          key={shown}
          className={cn(
            'flex h-7 min-w-0 animate-in items-center gap-1.5 rounded-full border px-2.5 text-xs font-medium fade-in slide-in-from-top-1 duration-200 ease-out',
            pill.className,
          )}
        >
          <pill.icon className={cn('size-3.5 shrink-0', shown === 'reconnecting' && 'animate-spin')} />
          <span className="truncate">
            {pill.text}
            <span className="max-sm:sr-only">{pill.detail}</span>
          </span>
        </span>
      )}
    </div>
  )
}
