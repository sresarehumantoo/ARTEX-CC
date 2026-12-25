import { afterEach, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import Intercept from '../Intercept'

afterEach(() => vi.unstubAllGlobals())

it('shows the time left on pending approvals that have a deadline', async () => {
  const approval = { conversation_id: '', tool_input: {}, created_at: new Date().toISOString() }
  const approvals = [
    { ...approval, id: 'a1', tool_name: 'Bash', status: 'pending', expires_in_ms: 150_000 },
    { ...approval, id: 'a2', tool_name: 'Write', status: 'pending' },
    { ...approval, id: 'a3', tool_name: 'WebFetch', status: 'expired', expires_at: new Date().toISOString() },
  ]
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  vi.stubGlobal(
    'fetch',
    vi.fn((url: string) => Promise.resolve(new Response(JSON.stringify(url.startsWith('/api/approvals') ? approvals : [])))),
  )
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <Intercept />
      </MemoryRouter>
    </QueryClientProvider>,
  )
  await userEvent.click(screen.getByRole('tab', { name: /Approvals/ }))
  const row = (tool: string) => within(screen.getByText(tool).closest('tr')!)
  expect(await screen.findByText('Bash')).toBeInTheDocument()
  expect(row('Bash').getByRole('timer')).toHaveTextContent(/^2m \d+s left$/)
  expect(row('Write').queryByRole('timer')).toBeNull()
  expect(row('Write').getByRole('button', { name: 'Approve' })).toBeInTheDocument()
  expect(row('WebFetch').queryByRole('timer')).toBeNull()
})

it('approves a high-risk call only after showing all of it', async () => {
  const command = `rm -rf ./loot ${'x'.repeat(200)}`
  const approval = { conversation_id: '', created_at: new Date().toISOString(), status: 'pending', expires_in_ms: 150_000 }
  let approvals = [
    { ...approval, id: 'a1', tool_name: 'Bash', tool_input: { command }, risk: { score: 70, level: 'high', reasons: ['destructive command'] } },
    { ...approval, id: 'a2', tool_name: 'Write', tool_input: {}, risk: { score: 10, level: 'low' } },
  ]
  const decided: string[] = []
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  vi.stubGlobal(
    'fetch',
    vi.fn((url: string, init?: RequestInit) => {
      if (init?.method === 'POST') decided.push(`${url} ${init.body}`)
      return Promise.resolve(new Response(JSON.stringify(url.startsWith('/api/approvals') ? approvals : [])))
    }),
  )
  const client = new QueryClient()
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <Intercept />
      </MemoryRouter>
    </QueryClientProvider>,
  )
  await userEvent.click(screen.getByRole('tab', { name: /Approvals/ }))
  await userEvent.click(await screen.findByRole('button', { name: 'Approve...' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(command)).toBeInTheDocument()
  expect(within(dialog).getByText('destructive command')).toBeInTheDocument()
  expect(within(dialog).getByRole('button', { name: 'Go back' })).toHaveFocus()
  expect(decided).toEqual([])
  await userEvent.click(within(dialog).getByRole('button', { name: 'Run this high-risk call' }))
  await waitFor(() => expect(decided).toEqual(['/api/approvals/a1/decide {"action":"approve"}']))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

  await waitFor(() => expect(screen.getByRole('button', { name: 'Approve' })).toBeEnabled())
  await userEvent.click(screen.getByRole('button', { name: 'Approve' }))
  await waitFor(() => expect(decided).toHaveLength(2))

  await waitFor(() => expect(screen.getByRole('button', { name: 'Approve...' })).toBeEnabled())
  await userEvent.click(screen.getByRole('button', { name: 'Approve...' }))
  await screen.findByRole('alertdialog')
  approvals = approvals.map(a => ({ ...a, status: 'expired' }))
  await client.invalidateQueries()
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(decided).toHaveLength(2)
})
