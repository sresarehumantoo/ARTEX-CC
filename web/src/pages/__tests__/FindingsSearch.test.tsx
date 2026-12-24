import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { Link, MemoryRouter } from 'react-router-dom'
import type { Finding } from '../../lib/types'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const { default: Findings } = await import('../Findings')

const base = { node_id: 0, state: 'confirmed', status: 'pending', merged_into: 0, dismissed: false, dismiss_reason: '' }
const findings: Finding[] = [
  { ...base, id: 1, vulnclass: 'idor', severity: 'high', summary: 'Any profile is readable', location: { method: 'GET', path: '/api/users/{id}', parameter: 'id' } },
  { ...base, id: 2, vulnclass: 'xss', severity: 'low', summary: 'Reflected script', location: { method: 'GET', path: '/search', parameter: 'q' } },
]

afterEach(() => {
  vi.unstubAllGlobals()
})

function renderFindings() {
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <Link to="/findings?id=99">Linked finding</Link>
        <Findings />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

describe('Findings search', () => {
  it('matches a finding by its endpoint', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify(findings), { status: 200 })))
    vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <MemoryRouter>
          <Findings />
        </MemoryRouter>
      </QueryClientProvider>,
    )
    expect(await screen.findByText('Any profile is readable')).toBeInTheDocument()
    expect(screen.getByText('GET /api/users/{id} (parameter id)')).toBeInTheDocument()

    await user.type(screen.getByPlaceholderText('Search vulnclass, summary or endpoint...'), '/users')

    expect(screen.getByText('Any profile is readable')).toBeInTheDocument()
    expect(screen.queryByText('Reflected script')).not.toBeInTheDocument()
  })
})

describe('Findings filters', () => {
  it('filters by severity and offers a way back when nothing matches', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify(findings), { status: 200 })))
    const user = userEvent.setup()
    renderFindings()
    await screen.findByText('Any profile is readable')

    const low = screen.getByRole('button', { name: /low\s*1/i })
    await user.click(low)
    expect(low).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByText('Any profile is readable')).not.toBeInTheDocument()
    expect(screen.getByText('Reflected script')).toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: /critical\s*0/i }))
    expect(screen.getByText('No findings match these filters')).toBeInTheDocument()

    await user.click(screen.getAllByRole('button', { name: 'Clear filters' })[0])
    expect(screen.getByText('Any profile is readable')).toBeInTheDocument()
  })

  it('follows a link while open, and says why the finding cannot be shown', async () => {
    vi.stubGlobal('fetch', vi.fn((input: RequestInfo | URL) =>
      Promise.resolve(
        String(input).endsWith('/99')
          ? new Response('{}', { status: 404, statusText: 'Not Found' })
          : new Response(JSON.stringify(findings), { status: 200 }),
      ),
    ))
    renderFindings()
    await screen.findByText('Any profile is readable')
    await userEvent.click(screen.getByRole('link', { name: 'Linked finding' }))
    expect(await screen.findByText('Failed to load finding #99: 404 Not Found')).toBeInTheDocument()
  })
})
