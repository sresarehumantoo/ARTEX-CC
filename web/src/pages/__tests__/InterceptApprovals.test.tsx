import { afterEach, expect, it, vi } from 'vitest'
import { render, screen, within } from '@testing-library/react'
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
