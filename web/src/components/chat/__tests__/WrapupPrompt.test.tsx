import { describe, it, expect, vi, afterEach } from 'vitest'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { pendingAutomaticWrapup, type Wrapup } from '../../../lib/api/wrapup'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const { WrapupGateDialog, WrapupHoldCard } = await import('../WrapupPrompt')

afterEach(() => vi.unstubAllGlobals())

const weekly: Wrapup = {
  level: 'hard',
  window: 'seven_day',
  utilization: 0.95,
  automatic: true,
  windows: [{ window: 'seven_day', level: 'hard' }],
}

describe('pendingAutomaticWrapup', () => {
  it('asks only for an undecided wrap-up from usage windows', () => {
    expect(pendingAutomaticWrapup(weekly)).toBe(weekly)
    expect(pendingAutomaticWrapup({ ...weekly, decided: true })).toBeUndefined()
    expect(pendingAutomaticWrapup({ level: 'none', automatic: true })).toBeUndefined()
    expect(pendingAutomaticWrapup({ ...weekly, paused_until: '2026-12-01T14:05:00Z' })).toBeUndefined()
    expect(pendingAutomaticWrapup({ ...weekly, windows: [...weekly.windows!, { window: 'manual', level: 'soft' }] })).toBeUndefined()
  })
})

describe('WrapupHoldCard', () => {
  function renderCard(active: boolean, reset = {}) {
    const fetchMock = vi.fn(() => Promise.resolve(new Response(JSON.stringify({ level: 'none', automatic: true }), { status: 200 })))
    vi.stubGlobal('fetch', fetchMock)
    render(
      <QueryClientProvider client={new QueryClient()}>
        <WrapupHoldCard hold={{ level: 'hard', window: 'seven_day', reason: 'weekly', utilization: 0.95, ...reset }} active={active} conversationId="a" />
      </QueryClientProvider>,
    )
    return fetchMock
  }

  it('sends the operator choice and explains how to change the thresholds', async () => {
    const fetchMock = renderCard(true)
    expect(screen.getByText(/Weekly usage is at 95%/)).toBeInTheDocument()
    expect(screen.getByText(/ARTEX_WRAPUP=off/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Proceed anyway' }))
    await waitFor(() => expect(fetchMock).toHaveBeenCalled())
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('/api/wrapup/decision')
    expect(JSON.parse(String(init.body))).toEqual({ decision: 'proceed', conversation_id: 'a' })
  })

  it('shows no buttons once decided', () => {
    renderCard(false)
    expect(screen.queryByRole('button')).toBeNull()
    expect(screen.getByText('No longer paused.')).toBeInTheDocument()
  })

  it('says when a hold is too old to go on by itself', () => {
    const ago = (hours: number) => new Date(Date.now() - hours * 3_600_000).toISOString()
    renderCard(true, { resets_at: ago(25) })
    expect(screen.getByText(/does not go on by itself any more/)).toBeInTheDocument()
    cleanup()
    renderCard(true, { resets_at: ago(70), last_reset: ago(1) })
    expect(screen.queryByText(/by itself/)).toBeNull()
    cleanup()
    renderCard(true, { resets_at: ago(25), window: 'budget' })
    expect(screen.queryByText(/by itself/)).toBeNull()
  })
})

describe('WrapupGateDialog', () => {
  it('says which other paused chats the choice applies to, and names its own', async () => {
    const state = { ...weekly, held_released: ['a', 'b', 'c'], held_waiting: ['d'] }
    const fetchMock = vi.fn((_url: string, _init?: RequestInit) => Promise.resolve(Response.json(state)))
    vi.stubGlobal('fetch', fetchMock)
    const onSend = vi.fn()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <WrapupGateDialog open conversationId="a" onOpenChange={() => {}} onSend={onSend} />
      </QueryClientProvider>,
    )
    expect(
      await screen.findByText(
        'Either choice also applies to 2 other paused chats. 1 other paused chat held for longer or for another reason waits for a click there.',
      ),
    ).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Proceed anyway' }))
    await waitFor(() => expect(onSend).toHaveBeenCalled())
    const post = fetchMock.mock.calls.find(([, init]) => init?.method === 'POST')
    expect(JSON.parse(String(post?.[1]?.body))).toEqual({ decision: 'proceed', conversation_id: 'a' })
  })
})
