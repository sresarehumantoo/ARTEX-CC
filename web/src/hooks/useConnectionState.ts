import { useEffect, useRef, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { useSSEStatus } from './useSSEStatus'

export type ConnectionState = 'connecting' | 'connected' | 'reconnecting' | 'disconnected'

export const BLIP_MS = 2_000
export const DISCONNECTED_MS = 30_000

export const connectionLabels: Record<ConnectionState, string> = {
  connecting: 'Connecting',
  connected: 'Connected',
  reconnecting: 'Reconnecting',
  disconnected: 'Disconnected',
}

export function useConnectionState(): ConnectionState {
  const { connected } = useSSEStatus()
  const [state, setState] = useState<ConnectionState>(connected ? 'connected' : 'connecting')

  useEffect(() => {
    if (connected) {
      setState('connected')
      return
    }
    const blip = setTimeout(() => setState('reconnecting'), BLIP_MS)
    const down = setTimeout(() => setState('disconnected'), DISCONNECTED_MS)
    return () => {
      clearTimeout(blip)
      clearTimeout(down)
    }
  }, [connected])

  return state
}

// The server does not replay events missed while the stream was down.
export function useRefetchOnReconnect() {
  const queryClient = useQueryClient()
  const { connected } = useSSEStatus()
  const dropped = useRef(false)
  const opened = useRef(false)

  useEffect(() => {
    if (!connected) {
      dropped.current = opened.current
      return
    }
    opened.current = true
    if (dropped.current) queryClient.invalidateQueries()
    dropped.current = false
  }, [connected, queryClient])
}
