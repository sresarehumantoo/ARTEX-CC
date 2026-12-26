import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'
import { beforeEach, expect, it, vi } from 'vitest'
import { getCoverage, getCoverageGaps } from '../../lib/api'
import Coverage from '../Coverage'

vi.mock('../../lib/api', async (original) => ({
  ...(await original<typeof import('../../lib/api')>()),
  getCoverage: vi.fn(),
  getCoverageGaps: vi.fn(),
}))

beforeEach(() => {
  vi.mocked(getCoverage).mockResolvedValue({ entries: [], gaps: [], unexamined: [] })
})

function renderGaps(total: number) {
  vi.mocked(getCoverageGaps).mockResolvedValue({
    totals: { untargeted_assets: total, unresolved_intents: 0, unproven_goals: 0, unenriched_services: 0 },
    untargeted_assets: [{ id: 5, type: 'subdomain', label: 'app.example.test', data: {} }],
    unresolved_intents: [],
    unproven_goals: [],
    unenriched_services: [],
  })
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter>
        <Coverage />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

it('says when a list of gaps is cut short', async () => {
  renderGaps(1204)
  expect(await screen.findByText('Showing the first 1 of 1,204')).toBeInTheDocument()
  expect(screen.getByRole('button', { name: /Untargeted assets/ })).toHaveTextContent('1,204')
})

it('shows a complete list without a note', async () => {
  renderGaps(1)
  expect(await screen.findByText('subdomain: app.example.test')).toBeInTheDocument()
  expect(screen.queryByText(/Showing the first/)).not.toBeInTheDocument()
})
