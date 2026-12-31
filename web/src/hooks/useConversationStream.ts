import { useEffect, useMemo, useReducer, useState } from 'react'
import { useMutationState, useQueryClient } from '@tanstack/react-query'
import { getMessages } from '../lib/api/chat'
import type { ChatEvent, Conversation, ConversationStatus } from '../lib/chat-types'
import { conversationsKey } from './useConversations'

export const sendMessageKey = (id: string | null) => ['send-message', id] as const

// Marks a message the server has not acknowledged yet. It sorts after every real event.
export const PENDING_SEQ = Number.MAX_SAFE_INTEGER

export interface StreamState {
  id: string | null
  events: ChatEvent[]
  status: ConversationStatus | null
  error: string | null
  loading: boolean
}

export type StreamAction =
  | { type: 'reset'; id: string | null }
  | { type: 'merge'; events: ChatEvent[] }
  | { type: 'status'; status: ConversationStatus }
  | { type: 'error'; error: string | null }

export function initialStreamState(id: string | null): StreamState {
  return { id, events: [], status: null, error: null, loading: id !== null }
}

function mergeEvents(current: ChatEvent[], incoming: ChatEvent[]) {
  const last = current.at(-1)?.seq ?? 0
  if (incoming.length === 1 && incoming[0].seq > last) return [...current, incoming[0]]
  const bySeq = new Map(current.map(e => [e.seq, e]))
  // Keep the event already held: the rows drawn from it are memoized on identity.
  const added = incoming.filter(e => !bySeq.has(e.seq))
  if (added.length === 0) return current
  for (const e of added) bySeq.set(e.seq, e)
  return [...bySeq.values()].sort((a, b) => a.seq - b.seq)
}

export function streamReducer(state: StreamState, action: StreamAction): StreamState {
  switch (action.type) {
    case 'reset':
      return initialStreamState(action.id)
    case 'merge': {
      const events = mergeEvents(state.events, action.events)
      if (events === state.events && !state.loading) return state
      return { ...state, events, loading: false }
    }
    case 'status':
      return { ...state, status: action.status }
    case 'error':
      if (action.error === state.error) return state
      return { ...state, error: action.error, loading: action.error ? false : state.loading }
  }
}

const INITIAL_DELAY = 1000
const MAX_DELAY = 30000

export function useConversationStream(id: string | null) {
  const qc = useQueryClient()
  const [stored, dispatch] = useReducer(streamReducer, id, initialStreamState)

  useEffect(() => {
    dispatch({ type: 'reset', id })
    if (!id) return

    let disposed = false
    let es: EventSource | null = null
    let timer: ReturnType<typeof setTimeout> | null = null
    let delay = INITIAL_DELAY
    let lastSeq = 0

    const refreshList = () => qc.invalidateQueries({ queryKey: conversationsKey })
    const listedAsRunning = () =>
      qc.getQueryData<Conversation[]>(conversationsKey)?.some(c => c.id === id && c.status === 'running')

    function connect() {
      const url = `/api/conversations/${id}/stream?last_event_id=${lastSeq}`
      es = new EventSource(url)

      es.onopen = () => {
        delay = INITIAL_DELAY
        dispatch({ type: 'error', error: null })
        // The stream itself sends everything after lastSeq. This fetch brings
        // a long gap in one piece, and events that arrive twice are merged.
        void backfill()
      }

      es.onmessage = (e: MessageEvent<string>) => {
        try {
          const ev = JSON.parse(e.data) as ChatEvent
          if (ev.seq > lastSeq) lastSeq = ev.seq
          dispatch({ type: 'merge', events: [ev] })
          if (ev.kind === 'error' || ev.kind === 'result' || !listedAsRunning()) refreshList()
        } catch {
          return
        }
      }

      es.onerror = () => {
        es?.close()
        if (disposed) return
        dispatch({ type: 'error', error: 'Connection lost, reconnecting' })
        timer = setTimeout(() => {
          timer = null
          if (!disposed) void backfill().then(connect)
        }, delay)
        delay = Math.min(delay * 2, MAX_DELAY)
      }
    }

    async function backfill() {
      try {
        const events = await getMessages(id!, lastSeq || undefined)
        if (disposed) return
        if (events.length > 0) lastSeq = Math.max(lastSeq, ...events.map(e => e.seq))
        dispatch({ type: 'merge', events })
      } catch (err) {
        if (!disposed) dispatch({ type: 'error', error: err instanceof Error ? err.message : 'Failed to load messages' })
      }
    }

    void backfill().then(() => {
      if (!disposed) connect()
    })

    return () => {
      disposed = true
      es?.close()
      if (timer !== null) clearTimeout(timer)
    }
  }, [id, qc])

  // The first render after a switch still holds the previous conversation.
  const state = useMemo(() => (stored.id === id ? stored : initialStreamState(id)), [stored, id])

  const sending = useMutationState({
    filters: { mutationKey: sendMessageKey(id), status: 'pending' },
    select: m => ({ at: m.state.submittedAt, text: (m.state.variables as { message: string }).message }),
  }).at(-1)
  const lastSeq = state.events.at(-1)?.seq ?? 0
  const [sent, setSent] = useState({ at: 0, afterSeq: 0 })
  if (sending && sending.at !== sent.at) setSent({ at: sending.at, afterSeq: lastSeq })

  const events = useMemo(() => {
    if (!sending) return state.events
    const arrived = state.events.some(e => e.seq > sent.afterSeq && e.kind === 'user' && e.text === sending.text)
    if (arrived) return state.events
    const pending: ChatEvent = {
      seq: PENDING_SEQ,
      kind: 'user',
      text: sending.text,
      time: new Date(sending.at).toISOString(),
    }
    return [...state.events, pending]
  }, [state.events, sending, sent.afterSeq])

  return { ...state, events }
}
