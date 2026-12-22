import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router-dom'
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

    await user.type(screen.getByPlaceholderText('Search vulnclass, summary or endpoint...'), '/api/users')

    expect(screen.getByText('Any profile is readable')).toBeInTheDocument()
    expect(screen.queryByText('Reflected script')).not.toBeInTheDocument()
  })
})
