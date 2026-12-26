import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { afterEach, describe, expect, it, vi } from 'vitest'
import Chat from '../Chat'

const observer = class {
  observe() {}
  unobserve() {}
  disconnect() {}
}
vi.stubGlobal('ResizeObserver', observer)
vi.stubGlobal(
  'EventSource',
  class {
    close() {}
  },
)

const conversation = {
  id: 'a',
  title: 'Recon',
  model: 'claude-opus-5-5',
  status: 'idle',
  process_running: true,
  health: { requested_model: 'claude-opus-5-5' },
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
}

function open() {
  const stops: string[] = []
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    if (init?.method === 'POST') {
      stops.push(url)
      return new Response(null, { status: 204 })
    }
    if (url.endsWith('/api/conversations')) return Response.json([conversation])
    return Response.json(/settings|status|accounts\/host/.test(url) ? {} : [])
  })
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter initialEntries={['/chat?c=a']}>
        <Chat />
      </MemoryRouter>
    </QueryClientProvider>,
  )
  return stops
}

afterEach(() => vi.restoreAllMocks())

describe('ending the process of an idle conversation', () => {
  it('moves keyboard focus to the message box', async () => {
    const stops = open()
    const button = await screen.findByRole('button', { name: "Stop Claude's process" })
    button.focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(stops).toHaveLength(1))
    expect(stops[0]).toContain('/api/conversations/a/stop')
    expect(screen.getByRole('textbox', { name: 'Message' })).toHaveFocus()
  })

  it('leaves the message box alone after a click, which would open a phone keyboard', async () => {
    const stops = open()
    await userEvent.click(await screen.findByRole('button', { name: "Stop Claude's process" }))
    await waitFor(() => expect(stops).toHaveLength(1))
    expect(screen.getByRole('textbox', { name: 'Message' })).not.toHaveFocus()
  })
})
