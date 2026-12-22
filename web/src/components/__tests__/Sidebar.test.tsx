import { beforeEach, describe, it, expect, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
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
const desktopWidth = (matches: boolean) => vi.stubGlobal('matchMedia', () => ({ matches }))
const badgeDot = (link: HTMLElement) => link.querySelector('span.relative > span.rounded-full')

vi.stubGlobal('ResizeObserver', class {
  observe() {}
  unobserve() {}
  disconnect() {}
})

beforeEach(() => {
  desktopWidth(true)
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

describe('Sidebar link names', () => {
  it('names links after their label, with what the badge counts', async () => {
    usePreferences.mockReturnValue({ sidebar_collapsed: true, setSidebarCollapsed: vi.fn() })
    getScope.mockResolvedValue([entry(1, 'task', true)])
    getEngagement.mockResolvedValue({
      findings_total: 2,
      finding_list: [{ severity: 'high' }, { severity: 'low' }],
    } as unknown as EngagementData)
    renderSidebar(false)

    expect(await screen.findByRole('link', { name: 'Scope, 1 awaiting approval' })).toBeInTheDocument()
    expect(await screen.findByRole('link', { name: 'Findings, 2 recorded, some critical or high' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Dashboard' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Source (AGPL-3.0)' })).toBeInTheDocument()
  })

  it.each([
    ['the collapsed sidebar', true, true, false, true],
    ['the narrow icon strip', false, false, false, true],
    ['the expanded sidebar', false, true, false, false],
    ['the mobile drawer', false, false, true, false],
  ])('shows a tooltip on focus only where the label is hidden: %s', async (_, collapsed, wide, mobileOpen, shown) => {
    usePreferences.mockReturnValue({ sidebar_collapsed: collapsed, setSidebarCollapsed: vi.fn() })
    desktopWidth(wide)
    renderSidebar(mobileOpen)

    act(() => screen.getByRole('link', { name: 'Dashboard' }).focus())
    if (shown) expect(await screen.findByRole('tooltip')).toHaveTextContent('Dashboard')
    else expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
  })

  it('closes the tooltip when the link is followed', async () => {
    usePreferences.mockReturnValue({ sidebar_collapsed: true, setSidebarCollapsed: vi.fn() })
    renderSidebar(false)

    const link = screen.getByRole('link', { name: 'Chat' })
    act(() => link.focus())
    expect(await screen.findByRole('tooltip')).toBeInTheDocument()
    fireEvent.click(link)
    await waitFor(() => expect(screen.queryByRole('tooltip')).not.toBeInTheDocument())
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
