import { describe, it, expect, vi, afterEach, beforeEach } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ClaudeAccount } from '../../lib/api/accounts'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const { default: ClaudeAccountsTab } = await import('../ClaudeAccountsTab')

const accounts: ClaudeAccount[] = [
  {
    id: 'work',
    label: 'Work Max',
    kind: 'login',
    logged_in: true,
    auth_method: 'claude.ai',
    email: 'op@example.com',
    subscription_type: 'max',
    created_at: '2026-12-01T00:00:00Z',
    checked_at: '2026-12-01T00:00:00Z',
  },
  {
    id: 'console',
    label: 'Console',
    kind: 'api_key',
    logged_in: true,
    auth_method: 'api_key',
    key_encrypted: false,
    created_at: '2026-12-02T00:00:00Z',
    checked_at: '2026-12-02T00:00:00Z',
  },
]

function stubFetch() {
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    const method = init?.method ?? 'GET'
    if (url === '/api/claude/login') return Promise.resolve(new Response(JSON.stringify({ mode: 'local', login: {} })))
    if (url === '/api/system') return Promise.resolve(new Response(JSON.stringify({ data_dir: '/srv/pentest' })))
    if (url === '/api/claude/accounts' && method === 'POST') {
      return Promise.resolve(new Response(JSON.stringify({ ...accounts[1], id: 'new', label: 'New' }), { status: 201 }))
    }
    if (method === 'DELETE') return Promise.resolve(new Response(null, { status: 204 }))
    return Promise.resolve(new Response(JSON.stringify({ accounts, encrypted: false })))
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function renderTab() {
  return render(
    <QueryClientProvider client={new QueryClient()}>
      <ClaudeAccountsTab />
    </QueryClientProvider>,
  )
}

class NoResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', NoResizeObserver)
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('ClaudeAccountsTab', () => {
  it('lists the host login and each account with its status', async () => {
    stubFetch()
    renderTab()
    const work = (await screen.findByText('Work Max')).closest('li')!
    expect(within(work).getByText(/claude\.ai · max · op@example\.com/)).toBeInTheDocument()
    const consoleRow = screen.getByText('Console').closest('li')!
    expect(within(consoleRow).getByText('Key in plaintext')).toBeInTheDocument()
    expect(screen.getByText('Host login')).toBeInTheDocument()
    expect(await screen.findByText(/claude-account add "Work" --data \/srv\/pentest/)).toBeInTheDocument()
    expect(screen.getByText(/docker compose exec -it claude-login artex-cc claude-account add "Work" --callback-relay/)).toBeInTheDocument()
    expect(await screen.findByRole('button', { name: 'Sign in' })).toBeInTheDocument()
  })

  it('posts a new API key once and clears the field', async () => {
    const fetchMock = stubFetch()
    renderTab()
    const key = screen.getByLabelText('Console API key') as HTMLInputElement
    expect(key.type).toBe('password')
    await userEvent.type(screen.getByLabelText('Label'), 'New')
    await userEvent.type(key, 'sk-ant-api03-test')
    await userEvent.click(screen.getByRole('button', { name: 'Add API key account' }))
    await waitFor(() => expect(key.value).toBe(''))
    const post = fetchMock.mock.calls.find(([, init]) => init?.method === 'POST')!
    expect(JSON.parse(post[1]!.body as string)).toEqual({ label: 'New', api_key: 'sk-ant-api03-test' })
  })

  it('asks before removing an account', async () => {
    const fetchMock = stubFetch()
    renderTab()
    await userEvent.click(await screen.findByRole('button', { name: 'Remove Work Max' }))
    expect(fetchMock.mock.calls.some(([, init]) => init?.method === 'DELETE')).toBe(false)
    await userEvent.click(screen.getByRole('button', { name: 'Remove' }))
    await waitFor(() =>
      expect(fetchMock.mock.calls.some(([url, init]) => url === '/api/claude/accounts/work' && init?.method === 'DELETE')).toBe(true),
    )
  })
})
