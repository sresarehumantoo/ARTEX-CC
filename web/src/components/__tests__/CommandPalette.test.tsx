import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, useLocation } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { CommandPalette } from '../CommandPalette'

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} })
  vi.stubGlobal('fetch', vi.fn(() => Promise.resolve(new Response('{"results":[]}'))))
  Element.prototype.scrollIntoView = vi.fn()
})

afterEach(() => vi.unstubAllGlobals())

function Location() {
  const { pathname, search } = useLocation()
  return <output>{pathname + search}</output>
}

it.each(['sign in', 'Claude'])('finds the Claude sign-in for %s', async query => {
  render(
    <QueryClientProvider client={new QueryClient()}>
      <MemoryRouter>
        <CommandPalette open onClose={() => {}} />
        <Location />
      </MemoryRouter>
    </QueryClientProvider>,
  )
  await userEvent.type(screen.getByRole('combobox'), query)
  await new Promise(r => setTimeout(r, 250))
  await userEvent.click(screen.getByText('Sign in to Claude'))
  expect(screen.getByText('/settings?tab=accounts&signin=1')).toBeInTheDocument()
})
