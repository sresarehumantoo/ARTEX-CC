import { beforeEach, describe, it, expect, vi } from 'vitest'
import { act, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router-dom'
import type { ScopeEntry } from '../../lib/api/scope'
import type { EngagementData } from '../../lib/types'

const getScope = vi.hoisted(() => vi.fn<() => Promise<ScopeEntry[]>>())
const getEngagement = vi.hoisted(() => vi.fn<() => Promise<EngagementData | undefined>>())
const usePreferences = vi.hoisted(() => vi.fn(() => ({ sidebar_collapsed: false, setSidebarCollapsed: vi.fn() })))

vi.mock('../../lib/api', () => ({ getEngagement }))
vi.mock('../../lib/api/scope', () => ({ getScope }))
vi.mock('../../stores/preferences', () => ({ usePreferences }))

const { Sidebar } = await import('../Sidebar')

function entry(id: number, table: ScopeEntry['table'], pending: boolean): ScopeEntry {
  return { id, table, kind: 'root_domain', value: `e${id}.example`, pending, created_at: '2026-12-21T00:00:00Z' }
}

function renderSidebar(mobileOpen = true) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <MemoryRouter>
        <Sidebar mobileOpen={mobileOpen} />
      </MemoryRouter>
    </QueryClientProvider>,
  )
  return client
}

const scopeLink = () => screen.getByRole('link', { name: /Scope/ })
const findingsLink = () => screen.getByRole('link', { name: /Findings/ })
const badgeDot = (link: HTMLElement) => link.querySelector('span.relative > span.rounded-full')
const groupContent = (label: string) => {
  const id = screen.getByRole('button', { name: label }).getAttribute('aria-controls')
  expect(id).toBeTruthy()
  return document.getElementById(id!)!
}

beforeEach(() => {
  getScope.mockResolvedValue([])
  getEngagement.mockResolvedValue(undefined)
  usePreferences.mockReturnValue({ sidebar_collapsed: false, setSidebarCollapsed: vi.fn() })
})

describe('Sidebar scope badge', () => {
  it('counts pending task and company scope entries', async () => {
    getScope.mockResolvedValue([entry(1, 'task', true), entry(2, 'company', true), entry(3, 'task', false)])
    renderSidebar()
    expect(await within(scopeLink()).findByText('2')).toBeInTheDocument()
  })

  it('drops the badge when /api/scope starts failing, rather than keeping the last count', async () => {
    getScope.mockResolvedValue([entry(1, 'task', true)])
    const client = renderSidebar()
    expect(await within(scopeLink()).findByText('1')).toBeInTheDocument()

    // React Query keeps the last successful data when a refetch fails.
    getScope.mockRejectedValue(new Error('500 Internal Server Error'))
    await act(() => client.refetchQueries({ queryKey: ['scope'] }))
    await waitFor(() => expect(within(scopeLink()).queryByText('1')).not.toBeInTheDocument())
  })
})

describe('Sidebar collapsed badge dots', () => {
  it('shows urgent dot on desktop when collapsed', async () => {
    usePreferences.mockReturnValue({ sidebar_collapsed: true, setSidebarCollapsed: vi.fn() })
    getScope.mockResolvedValue([entry(1, 'task', true)])
    renderSidebar(false)

    const count = await within(scopeLink()).findByText('1')
    expect(count).toHaveClass('hidden')
    const dot = badgeDot(scopeLink())
    expect(dot).not.toBeNull()
    expect(dot).not.toHaveClass('md:hidden')
    expect(dot).toHaveClass('bg-destructive')
  })

  it('shows non-urgent dot matching badge color when collapsed', async () => {
    usePreferences.mockReturnValue({ sidebar_collapsed: true, setSidebarCollapsed: vi.fn() })
    getEngagement.mockResolvedValue({
      findings_total: 2,
      finding_list: [{ severity: 'medium' }],
    } as unknown as EngagementData)
    renderSidebar(false)

    const count = await within(findingsLink()).findByText('2')
    expect(count).toHaveClass('hidden')
    const dot = badgeDot(findingsLink())
    expect(dot).not.toBeNull()
    expect(dot).not.toHaveClass('md:hidden')
    expect(dot).toHaveClass('bg-muted-foreground')
  })

  it('hides badge dot on desktop when expanded', async () => {
    getScope.mockResolvedValue([entry(1, 'task', true)])
    renderSidebar(false)

    const count = await within(scopeLink()).findByText('1')
    expect(count).toHaveClass('hidden', 'md:inline-flex')
    const dot = badgeDot(scopeLink())
    expect(dot).not.toBeNull()
    expect(dot).toHaveClass('md:hidden')
  })
})

describe('Sidebar group folding', () => {
  it('hides closed group items on desktop while keeping them for the mobile rail', async () => {
    const user = userEvent.setup()
    renderSidebar(false)

    const content = groupContent('Functions')
    expect(content).toHaveAttribute('data-state', 'open')

    await user.click(screen.getByRole('button', { name: 'Functions' }))
    expect(content).toHaveAttribute('data-state', 'closed')
    expect(content).toHaveClass('md:data-[state=closed]:hidden')
    expect(content).not.toHaveClass('data-[state=closed]:hidden')

    await user.click(screen.getByRole('button', { name: 'Functions' }))
    expect(content).toHaveAttribute('data-state', 'open')
  })

  it('hides closed group items in the mobile drawer', async () => {
    const user = userEvent.setup()
    renderSidebar(true)

    const content = groupContent('Functions')
    await user.click(screen.getByRole('button', { name: 'Functions' }))
    expect(content).toHaveAttribute('data-state', 'closed')
    expect(content).toHaveClass('data-[state=closed]:hidden')
  })

  it('keeps closed group items visible when the desktop sidebar is collapsed', async () => {
    const user = userEvent.setup()
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
    const tree = (
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <Sidebar mobileOpen={false} />
        </MemoryRouter>
      </QueryClientProvider>
    )
    const { rerender } = render(tree)

    const content = groupContent('Functions')
    await user.click(screen.getByRole('button', { name: 'Functions' }))
    expect(content).toHaveAttribute('data-state', 'closed')

    usePreferences.mockReturnValue({ sidebar_collapsed: true, setSidebarCollapsed: vi.fn() })
    rerender(
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <Sidebar mobileOpen={false} />
        </MemoryRouter>
      </QueryClientProvider>,
    )

    expect(content).toHaveAttribute('data-state', 'closed')
    expect(content).not.toHaveClass('data-[state=closed]:hidden')
    expect(content).not.toHaveClass('md:data-[state=closed]:hidden')
    expect(within(content).getByRole('link', { name: /Dashboard/ })).toBeInTheDocument()
  })
})
