import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { act, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { ChatEvent } from '../../lib/chat-types'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const { toast } = await import('sonner')
const { useChatComposer } = await import('../useChatComposer')
const { PENDING_SEQ, useConversationStream } = await import('../useConversationStream')

class FakeEventSource {
  static last: FakeEventSource
  onopen?: () => void
  onmessage?: (e: { data: string }) => void
  onerror?: () => void
  constructor() {
    FakeEventSource.last = this
  }
  close() {}
}

const ev = (seq: number, text: string, kind: ChatEvent['kind'] = 'text'): ChatEvent => ({ seq, kind, text, time: '2026-12-01T00:00:00Z' })

let stored: ChatEvent[]
let send: () => Promise<Response>
let deleted: boolean

beforeEach(() => {
  stored = []
  deleted = false
  send = () => Promise.resolve(new Response('{}', { status: 202 }))
  vi.stubGlobal('EventSource', FakeEventSource)
  vi.stubGlobal('fetch', (input: string, init?: RequestInit) => {
    if (init?.method === 'POST') return send()
    const url = new URL(input, 'http://localhost')
    if (deleted) return Promise.resolve(Response.json({ error: 'conversation not found' }, { status: 404 }))
    if (!url.pathname.endsWith('/messages')) return Promise.resolve(new Response('[]'))
    const after = Number(url.searchParams.get('after') ?? 0)
    return Promise.resolve(new Response(JSON.stringify(stored.filter(e => e.seq > after))))
  })
})
afterEach(() => vi.unstubAllGlobals())

function hook<T, P>(fn: (p: P) => T, initialProps: P) {
  const client = new QueryClient()
  const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>
  return renderHook(fn, { wrapper, initialProps })
}

const texts = (events: ChatEvent[]) => events.map(e => e.text)

describe('useConversationStream', () => {
  it('fetches events that landed before the stream opened', async () => {
    stored = [ev(1, 'one')]
    const { result } = hook(() => useConversationStream('gap'), undefined)
    expect(result.current.loading).toBe(true)
    await waitFor(() => expect(texts(result.current.events)).toEqual(['one']))
    expect(result.current.loading).toBe(false)
    stored.push(ev(2, 'two'))
    act(() => FakeEventSource.last.onopen?.())
    await waitFor(() => expect(texts(result.current.events)).toEqual(['one', 'two']))
  })

  it('never returns the previous conversation after a switch', async () => {
    stored = [ev(1, 'one')]
    const seen: [string, number][] = []
    const { result, rerender } = hook<ReturnType<typeof useConversationStream>, string>((id: string) => {
      const s = useConversationStream(id)
      seen.push([id, s.events.length])
      return s
    }, 'first')
    await waitFor(() => expect(result.current.events).toHaveLength(1))
    stored = []
    rerender('second')
    await waitFor(() => expect(result.current.loading).toBe(false))
    expect(seen.filter(([id, n]) => id === 'second' && n > 0)).toEqual([])
  })

  it('shows a message on its way once, until the server echoes it', async () => {
    let finish!: (r: Response) => void
    send = () => new Promise(r => (finish = r))
    const { result } = hook(() => ({ stream: useConversationStream('s'), composer: useChatComposer('s') }), undefined)
    await waitFor(() => expect(result.current.stream.loading).toBe(false))
    act(() => result.current.composer.setText('go on'))
    act(() => result.current.composer.submit())
    await waitFor(() => expect(result.current.stream.events.map(e => e.seq)).toEqual([PENDING_SEQ]))
    act(() => FakeEventSource.last.onmessage?.({ data: JSON.stringify(ev(1, 'go on', 'user')) }))
    expect(result.current.stream.events.map(e => e.seq)).toEqual([1])
    await act(async () => finish(new Response('{}', { status: 202 })))
    expect(result.current.stream.events.map(e => e.seq)).toEqual([1])
  })
})

describe('useChatComposer', () => {
  it('keeps a draft per conversation', () => {
    const { result, rerender } = hook<ReturnType<typeof useChatComposer>, string>(id => useChatComposer(id), 'a')
    act(() => result.current.setText('for a'))
    rerender('b')
    expect(result.current.text).toBe('')
    rerender('a')
    expect(result.current.text).toBe('for a')
  })

  it('puts a failed message back where it was written, before anything typed since', async () => {
    let fail!: (e: Error) => void
    send = () => new Promise((_, reject) => (fail = reject))
    const { result, rerender } = hook<ReturnType<typeof useChatComposer>, string>(id => useChatComposer(id), 'f1')
    act(() => result.current.setText('lost?'))
    act(() => result.current.submit())
    expect(result.current.text).toBe('')
    act(() => result.current.setText('next thought'))
    rerender('f2')
    await waitFor(() => expect(fail).toBeDefined())
    await act(async () => fail(new Error('offline')))
    expect(result.current.text).toBe('')
    rerender('f1')
    await waitFor(() => expect(result.current.text).toBe('lost?\n\nnext thought'))
    expect(toast.error).toHaveBeenLastCalledWith('Message not sent. Your text is back in the box.', { description: 'offline' })
  })

  it('does not promise the text back when the conversation was deleted', async () => {
    send = () => Promise.resolve(Response.json({ error: 'stopped' }, { status: 409 }))
    deleted = true
    const { result } = hook(() => useChatComposer('gone'), undefined)
    act(() => result.current.setText('too late'))
    act(() => result.current.submit())
    await waitFor(() => expect(toast.error).toHaveBeenLastCalledWith('Message not sent. The conversation was deleted.'))
    expect(result.current.text).toBe('')
  })
})
