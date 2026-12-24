import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { MemoryRouter } from 'react-router-dom'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const { default: Traffic } = await import('../Traffic')

const row = { id: 'x1', ts: 1_790_000_000, method: 'GET', host: 'app.example', url: '/login', url_template: '', status: 200, content_type: 'text/html', req_len: 0, resp_len: 12 }

function stubTraffic(detail: () => Response) {
  const fetchMock = vi.fn((input: RequestInfo | URL) =>
    Promise.resolve(
      String(input).includes('/api/traffic?')
        ? new Response(JSON.stringify({ rows: [row], total: 1, page: 0, size: 50 }), { status: 200 })
        : detail(),
    ),
  )
  vi.stubGlobal('fetch', fetchMock)
  return fetchMock
}

function renderTraffic(path = '/traffic') {
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <MemoryRouter initialEntries={[path]}>
        <Traffic />
      </MemoryRouter>
    </QueryClientProvider>,
  )
}

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  vi.stubGlobal('CSS', { escape: (s: string) => s })
  Element.prototype.scrollIntoView = vi.fn()
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Traffic', () => {
  it('opens an exchange on click and stays closed after Escape', async () => {
    stubTraffic(() => new Response(JSON.stringify({ ...row, request: 'GET /login HTTP/1.1', response: 'HTTP/1.1 200 OK' }), { status: 200 }))
    const user = userEvent.setup()
    renderTraffic()
    const open = await screen.findByRole('button', { name: '/login' })
    expect(screen.queryByRole('region', { name: 'Exchange details' })).not.toBeInTheDocument()

    await user.click(open)
    expect(await screen.findByRole('region', { name: 'Exchange details' })).toBeInTheDocument()

    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Exchange details' })).not.toBeInTheDocument())
  })

  it('applies filters from the URL to the first request', async () => {
    const fetchMock = stubTraffic(() => new Response('{}', { status: 200 }))
    renderTraffic('/traffic?host=app.example')
    await screen.findByRole('button', { name: '/login' })
    expect(String(fetchMock.mock.calls[0][0])).toContain('host=app.example')
  })

  it('reports an exchange that cannot be loaded', async () => {
    stubTraffic(() => new Response('{}', { status: 404, statusText: 'Not Found' }))
    renderTraffic('/traffic?selected=x1')
    expect(await screen.findByText('Failed to load this exchange: 404 Not Found')).toBeInTheDocument()
  })
})
