import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const { ApprovalCard } = await import('../ApprovalCard')

afterEach(() => vi.unstubAllGlobals())

function renderCard(status: string, level: 'low' | 'high' = 'low') {
  const fetchMock = vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
    const url = String(input)
    if (init?.method === 'POST') return Promise.resolve(new Response(JSON.stringify({ id: 'a1', status: 'approved' }), { status: 200 }))
    if (url.startsWith('/api/approvals')) return Promise.resolve(new Response(JSON.stringify([{ id: 'a1', status }]), { status: 200 }))
    return Promise.resolve(new Response('{}', { status: 200 }))
  })
  vi.stubGlobal('fetch', fetchMock)
  render(
    <QueryClientProvider client={new QueryClient()}>
      <ApprovalCard
        approval={{
          id: 'a1',
          tool_name: 'Bash',
          input: { command: 'rm -rf ./loot' },
          rule: '"Require approval for high-risk shell commands"',
          risk: { score: 70, level, reasons: ['destructive command'] },
        }}
      />
    </QueryClientProvider>,
  )
  const decisions = () =>
    fetchMock.mock.calls.filter(([u, i]) => String(u) === '/api/approvals/a1/decide' && i?.method === 'POST').map(([, i]) => JSON.parse(String(i?.body)))
  return { decisions }
}

async function button(name: string) {
  const el = await screen.findByRole('button', { name })
  await waitFor(() => expect(el).toBeEnabled())
  return el
}

describe('ApprovalCard', () => {
  it('shows the command and sends the decision', async () => {
    const { decisions } = renderCard('pending')
    expect(screen.getByText('rm -rf ./loot')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Approve' })).toBeDisabled()
    await userEvent.click(await button('Approve'))
    await waitFor(() => expect(decisions()).toEqual([{ action: 'approve' }]))
  })

  it('approves a high-risk call only after a second, separate click', async () => {
    const { decisions } = renderCard('pending', 'high')
    expect(screen.getByText('high risk')).toBeInTheDocument()
    await userEvent.click(await button('Approve...'))
    expect(screen.queryByRole('button', { name: 'Approve...' })).toBeNull()
    expect(decisions()).toEqual([])
    await userEvent.click(await button('Run this high-risk call'))
    await waitFor(() => expect(decisions()).toEqual([{ action: 'approve' }]))
  })

  it('denies a high-risk call at once', async () => {
    const { decisions } = renderCard('pending', 'high')
    await userEvent.click(await button('Deny'))
    await waitFor(() => expect(decisions()).toEqual([{ action: 'deny' }]))
  })

  it('shows the outcome once decided', async () => {
    renderCard('expired')
    expect(await screen.findByText('Expired')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
  })

  it('says when the outcome is unknown', async () => {
    renderCard('unknown')
    expect(await screen.findByText('Outcome unknown')).toBeInTheDocument()
  })
})
