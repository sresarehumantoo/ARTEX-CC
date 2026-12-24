import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router-dom'
import type { GraphData } from '../../lib/types'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const { toast } = await import('sonner')
const { GraphPage } = await import('../Graph')

const graph: GraphData = {
  nodes: [
    { id: 1, kind: 'fact', state: 'origin', origin: 'system', payload: { text: 'task root' } },
    { id: 2, kind: 'goal', state: 'open', payload: { text: 'Reach the database' } },
    { id: 3, kind: 'intent', state: 'running', payload: { summary: 'Fuzz the search endpoint' } },
    { id: 4, kind: 'finding', state: 'confirmed', payload: { name: 'SQL injection in search', severity: 'critical', finding_id: 12 } },
    { id: 5, kind: 'intent', state: 'open', payload: { summary: 'Check mail relay' } },
  ],
  edges: [
    { from: 1, rel: 'spawns', to: 2 },
    { from: 1, rel: 'derived_from', to: 3 },
    { from: 3, rel: 'yields', to: 4 },
    { from: 1, rel: 'derived_from', to: 5 },
  ],
}

let respond: () => Response
let client: QueryClient

function renderPage(path = '/graph') {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(
    <QueryClientProvider client={client}>
      <MemoryRouter initialEntries={[path]}><GraphPage /></MemoryRouter>
    </QueryClientProvider>,
  )
}

const card = (name: RegExp) => screen.findByRole('button', { name })
const dimmed = () => !!document.querySelector('.has-lit')

beforeEach(() => {
  respond = () => new Response(JSON.stringify(graph))
  vi.stubGlobal('fetch', vi.fn(async () => respond()))
  vi.stubGlobal('matchMedia', () => ({ matches: false }))
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal('CSS', { escape: (s: string) => s })
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.clearAllMocks()
})

describe('GraphPage', () => {
  it('opens a node with its lineage and closes on Escape', async () => {
    const user = userEvent.setup()
    renderPage()
    fireEvent.click(await card(/^Finding 4, critical/))

    const panel = await screen.findByRole('complementary', { name: 'Finding 4' })
    const ledHere = within(panel).getByRole('heading', { name: 'What led here' }).parentElement!
    expect(within(ledHere).getByText('Fuzz the search endpoint')).toBeInTheDocument()
    expect(within(ledHere).queryByText('Engagement start')).not.toBeInTheDocument()
    expect(dimmed()).toBe(true)

    await user.click(within(ledHere).getByRole('button'))
    expect(await screen.findByRole('complementary', { name: 'Intent 3' })).toHaveFocus()

    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('complementary')).not.toBeInTheDocument())
    expect(dimmed()).toBe(false)
  })

  it('steps through matches and says when there are none', async () => {
    const user = userEvent.setup()
    renderPage()
    const search = await screen.findByRole('searchbox', { name: 'Search nodes' })
    await user.type(search, 'search')
    expect(screen.getByRole('status')).toHaveTextContent('2 matches')
    await user.keyboard('{Enter}{Enter}')
    expect(screen.getByRole('status')).toHaveTextContent('2 of 2')
    await user.keyboard('{Enter}')
    expect(screen.getByRole('status')).toHaveTextContent('1 of 2')

    await user.clear(search)
    await user.type(search, 'nothing like this')
    expect(screen.getByRole('status')).toHaveTextContent('No matches')
    expect(screen.getByRole('button', { name: 'Next match' })).toBeDisabled()
    expect(dimmed()).toBe(false)

    await user.keyboard('{Escape}')
    expect(search).toHaveValue('')
  })

  it('filters by type and by progress', async () => {
    const user = userEvent.setup()
    renderPage()
    await user.click(await screen.findByRole('button', { name: '2 Intents' }))
    expect(screen.getByRole('status')).toHaveTextContent('2 matches')
    await user.click(within(screen.getByRole('group', { name: 'Progress' })).getByRole('button', { name: /running/ }))
    expect(screen.getByRole('status')).toHaveTextContent('1 match')
    expect(screen.getByRole('button', { name: '2 Intents' })).toHaveAttribute('aria-pressed', 'false')
  })

  it.each(['focus', 'node'])('opens the node a ?%s= link names', async (param) => {
    renderPage(`/graph?${param}=5`)
    expect(await screen.findByRole('complementary', { name: 'Intent 5' })).toBeInTheDocument()
  })

  it('says so when a linked node is not in the graph', async () => {
    renderPage('/graph?focus=99')
    await waitFor(() => expect(toast.error).toHaveBeenCalledWith("Node #99 is not in this engagement's graph"))
    expect(screen.queryByRole('complementary')).not.toBeInTheDocument()
  })

  it('tells an empty graph from one that failed to load', async () => {
    respond = () => new Response(JSON.stringify({ nodes: [], edges: [] }))
    const { unmount } = renderPage()
    expect(await screen.findByText('Nothing on the graph yet')).toBeInTheDocument()
    unmount()

    respond = () => new Response('', { status: 500, statusText: 'Internal Server Error' })
    renderPage()
    expect(await screen.findByRole('alert')).toHaveTextContent('500 Internal Server Error')
    respond = () => new Response(JSON.stringify(graph))
    await userEvent.setup().click(screen.getByRole('button', { name: 'Try again' }))
    expect(await card(/^Goal 2/)).toBeInTheDocument()
  })

  it('keeps the graph, the selection and node positions through refetches', async () => {
    renderPage()
    fireEvent.click(await card(/^Intent 5/))
    const position = () => document.querySelector<HTMLElement>('[data-id="5"]')!.style.transform
    const before = position()

    respond = () => new Response(JSON.stringify({
      nodes: [...graph.nodes, { id: 6, kind: 'fact', state: 'confirmed', payload: { summary: 'Relay is closed' } }],
      edges: [...graph.edges, { from: 5, rel: 'yields', to: 6 }],
    }))
    await client.invalidateQueries({ queryKey: ['graph'] })
    expect(await card(/^Fact 6/)).toHaveClass('entering')
    expect(position()).toBe(before)
    expect(screen.getByRole('complementary', { name: 'Intent 5' })).toBeInTheDocument()

    respond = () => new Response('', { status: 502, statusText: 'Bad Gateway' })
    await client.invalidateQueries({ queryKey: ['graph'] })
    expect(await screen.findByText(/Could not refresh/)).toBeInTheDocument()
    expect(await card(/^Fact 6/)).toBeInTheDocument()
  })
})
