import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import type { Credential } from '../../lib/types'
import Credentials from '../Credentials'

const credentials: Credential[] = [
  { id: 1, domain: 'app.example', username: 'alice', password: 'readable' },
  { id: 2, domain: 'app.example', username: 'bob', password_error: 'cannot be decrypted: no key' },
]

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('Credentials', () => {
  it('shows why a password cannot be decrypted, without a reveal button', async () => {
    vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
    vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response(JSON.stringify(credentials), { status: 200 }))))
    render(
      <QueryClientProvider client={new QueryClient()}>
        <Credentials />
      </QueryClientProvider>,
    )
    expect(await screen.findByText('cannot be decrypted: no key')).toBeInTheDocument()
    expect(screen.getAllByTitle('Show password')).toHaveLength(1)
  })
})
