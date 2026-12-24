import { afterEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'

vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const { default: Skills } = await import('../Skills')

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Skills', () => {
  it('deletes a skill only after confirmation', async () => {
    const fetchMock = vi.fn((_input: RequestInfo | URL, init?: RequestInit) =>
      Promise.resolve(
        init?.method === 'DELETE'
          ? new Response(null, { status: 204 })
          : new Response(JSON.stringify([{ name: 'web-recon', description: '', content: 'x' }]), { status: 200 }),
      ),
    )
    vi.stubGlobal('fetch', fetchMock)
    const deletes = () => fetchMock.mock.calls.filter(([, init]) => init?.method === 'DELETE')
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Skills />
      </QueryClientProvider>,
    )
    await user.click(await screen.findByRole('button', { name: 'web-recon' }))
    await user.click(screen.getByRole('button', { name: 'Delete' }))

    const dialog = await screen.findByRole('alertdialog', { name: 'Delete web-recon?' })
    expect(deletes()).toHaveLength(0)
    await user.click(within(dialog).getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(deletes()).toHaveLength(1))
  })
})
