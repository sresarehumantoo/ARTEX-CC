import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { ClaudeAccount, HostClaudeStatus } from '../../../lib/api/accounts'
import type { Conversation } from '../../../lib/chat-types'
import { DashboardSignInNotice } from '../DashboardSignInNotice'

class NoEventSource extends EventTarget {
  close() {}
}

class NoResizeObserver {
  observe() {}
  unobserve() {}
  disconnect() {}
}

const { default: Chat } = await import('../../../pages/Chat')

const at = '2026-12-01T00:00:00Z'
const signedOut: HostClaudeStatus = { state: 'signed_out', checked_at: at }
const signedIn: HostClaudeStatus = { state: 'signed_in', auth_method: 'claude.ai', checked_at: at }

function account(id: string, loggedIn: boolean): ClaudeAccount {
  return { id, label: id[0].toUpperCase() + id.slice(1), kind: 'login', logged_in: loggedIn, created_at: at, checked_at: at }
}

interface Server {
  host: HostClaudeStatus | 'error'
  accounts?: ClaudeAccount[]
  defaultAccount?: string
  conversation?: Partial<Conversation>
}

function serve({ host, accounts = [], defaultAccount = '', conversation }: Server) {
  const conv = { id: 'c1', title: 'Recon', model: 'sonnet', status: 'idle', created_at: at, updated_at: at, ...conversation }
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = new URL(String(input), location.origin).pathname
    const json = (body: unknown, status = 200) => Promise.resolve(new Response(JSON.stringify(body), { status }))
    if (url === '/api/claude/accounts/host/refresh') return json(signedIn)
    if (url === '/api/claude/accounts/host') return host === 'error' ? json({ error: 'boom' }, 500) : json(host)
    if (url === '/api/claude/accounts') return json({ accounts, encrypted: true })
    if (url === '/api/llm/settings') return json({ default_account: defaultAccount })
    if (url === '/api/llm/status') return json({ backends: [], models: [] })
    if (url === '/api/conversations' && init?.method === 'POST') return json({ ...conv, id: 'c2' }, 201)
    if (url === '/api/conversations') return json(conversation ? [conv] : [])
    if (url === '/api/conversations/c1' && init?.method === 'PATCH') return json(conv)
    if (url.endsWith('/messages')) return json([])
    if (url === '/api/approvals') return json([])
    return json({})
  })
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function show(ui: React.ReactNode, path = '/') {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter initialEntries={[path]}>{ui}</MemoryRouter>
    </QueryClientProvider>,
  )
}

async function settled(fetchMock: ReturnType<typeof serve>) {
  await waitFor(() => expect(fetchMock.mock.calls.some(([url]) => url === '/api/claude/accounts/host')).toBe(true))
  await new Promise(r => setTimeout(r, 20))
}

function sentBody(fetchMock: ReturnType<typeof serve>, method: string) {
  const call = fetchMock.mock.calls.find(([, init]) => init?.method === method)
  return call && JSON.parse(call[1]!.body as string)
}

beforeEach(() => {
  vi.stubGlobal('EventSource', NoEventSource)
  vi.stubGlobal('ResizeObserver', NoResizeObserver)
  localStorage.clear()
})

afterEach(() => vi.unstubAllGlobals())

describe('chat start panel', () => {
  it('asks for a sign-in when no account has one', async () => {
    serve({ host: signedOut })
    show(<Chat />, '/chat')
    expect(await screen.findByRole('link', { name: 'Sign in to Claude' })).toHaveAttribute(
      'href',
      '/settings?tab=accounts&signin=1&from=chat',
    )
    await userEvent.click(screen.getByRole('button', { name: 'Check again' }))
    expect(await screen.findByText('Start a new conversation')).toBeInTheDocument()
  })

  it.each([
    ['signed in', signedIn],
    ['a failed check', { state: 'unknown', reason: 'check_failed', checked_at: at } as const],
    ['a gateway', { state: 'unknown', reason: 'environment', checked_at: at } as const],
    ['a status request that fails', 'error' as const],
  ])('does not ask with %s', async (_, host) => {
    const fetchMock = serve({ host })
    show(<Chat />, '/chat')
    await settled(fetchMock)
    expect(screen.getByText('Start a new conversation')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Sign in to Claude' })).not.toBeInTheDocument()
  })

  it('says when claude is not installed', async () => {
    serve({ host: { state: 'unknown', reason: 'no_binary', checked_at: at } })
    show(<Chat />, '/chat')
    expect(await screen.findByText('Claude Code was not found')).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Sign in to Claude' })).not.toBeInTheDocument()
  })

  it('selects a signed-in account over a signed-out default, and creates with it', async () => {
    const fetchMock = serve({ host: signedOut, accounts: [account('old', false), account('work', true)] })
    show(<Chat />, '/chat')
    expect(await screen.findByText('Host login is not signed in, so Work is selected.')).toBeInTheDocument()
    expect(screen.getByRole('combobox', { name: 'Claude account' })).toHaveTextContent('Work')
    await userEvent.click(screen.getAllByRole('button', { name: 'New conversation' })[1])
    await waitFor(() => expect(sentBody(fetchMock, 'POST')).toEqual({ model: 'sonnet', account_id: 'work' }))
  })

  it('selects the account a sign-in returned with', async () => {
    const fetchMock = serve({ host: signedIn, accounts: [account('work', true)] })
    show(<Chat />, '/chat?account=work')
    await waitFor(() => expect(screen.getByRole('combobox', { name: 'Claude account' })).toHaveTextContent('Work'))
    await userEvent.click(screen.getAllByRole('button', { name: 'New conversation' })[1])
    await waitFor(() => expect(sentBody(fetchMock, 'POST')).toEqual({ model: 'sonnet', account_id: 'work' }))
  })
})

describe('conversation notice', () => {
  it('offers a sign-in that returns to an unstarted conversation, and leaves sending on', async () => {
    serve({ host: signedOut, conversation: {} })
    show(<Chat />, '/chat?c=c1')
    expect(await screen.findByText(/Host login is not signed in to Claude/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Sign in to Claude' })).toHaveAttribute(
      'href',
      '/settings?tab=accounts&signin=1&from=chat&c=c1',
    )
    expect(screen.getByRole('textbox')).toBeEnabled()
  })

  it('appears after a turn that failed on the credential', async () => {
    serve({ host: signedIn, conversation: { session_id: 's', health: { auth_failed: true, terminal_reason: 'api_error' } } })
    show(<Chat />, '/chat?c=c1')
    expect(await screen.findByText(/did not accept the credentials of Host login/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Sign in to Claude' })).toHaveAttribute('href', '/settings?tab=accounts&signin=1&from=chat')
  })

  it('does not suggest a sign-in for a rejected API key', async () => {
    serve({ host: { ...signedIn, auth_method: 'api_key' }, conversation: { session_id: 's', health: { auth_failed: true } } })
    show(<Chat />, '/chat?c=c1')
    expect(await screen.findByRole('link', { name: 'Open Claude accounts' })).toHaveAttribute('href', '/settings?tab=accounts')
    expect(screen.queryByRole('link', { name: 'Sign in to Claude' })).not.toBeInTheDocument()
  })

  it('switches an unstarted conversation to an account that is signed in', async () => {
    const fetchMock = serve({ host: signedOut, accounts: [account('work', true)], conversation: {} })
    show(<Chat />, '/chat?c=c1')
    await userEvent.click(await screen.findByRole('button', { name: 'Switch to Work' }))
    await waitFor(() => expect(sentBody(fetchMock, 'PATCH')).toEqual({ account_id: 'work' }))
  })

  it.each([
    ['another failure', { health: { terminal_reason: 'model_error' } }, signedIn],
    ['a live turn', { status: 'running' as const }, signedOut],
  ])('stays away with %s', async (_, conversation, host) => {
    const fetchMock = serve({ host, conversation })
    show(<Chat />, '/chat?c=c1')
    await settled(fetchMock)
    expect(screen.queryByRole('link', { name: 'Sign in to Claude' })).not.toBeInTheDocument()
  })
})

describe('dashboard notice', () => {
  it('shows when every account is signed out, until dismissed', async () => {
    serve({ host: signedOut, accounts: [account('old', false)] })
    show(<DashboardSignInNotice />)
    expect(await screen.findByRole('link', { name: 'Sign in' })).toHaveAttribute('href', '/settings?tab=accounts&signin=1')
    await userEvent.click(screen.getByRole('button', { name: 'Dismiss the sign-in notice' }))
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })

  it.each([
    ['another account is signed in', { host: signedOut, accounts: [account('work', true)] }],
    ['an account was never checked', { host: signedOut, accounts: [{ ...account('old', false), checked_at: undefined }] }],
    ['the host status is unknown', { host: 'error' as const }],
  ])('stays away when %s', async (_, server) => {
    const fetchMock = serve(server)
    show(<DashboardSignInNotice />)
    await settled(fetchMock)
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })
})
