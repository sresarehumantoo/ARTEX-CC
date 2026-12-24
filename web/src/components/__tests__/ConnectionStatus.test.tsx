import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, render, screen } from '@testing-library/react'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { ConnectionStatus } from '../ConnectionStatus'
import { BLIP_MS, DISCONNECTED_MS } from '../../hooks/useConnectionState'
import { setConnected } from '../../hooks/useSSEStatus'

const wait = (ms: number) => act(() => vi.advanceTimersByTime(ms))
const connect = (v: boolean) => act(() => setConnected(v))

function renderStatus() {
  const client = new QueryClient()
  const invalidate = vi.spyOn(client, 'invalidateQueries')
  render(
    <QueryClientProvider client={client}>
      <ConnectionStatus />
    </QueryClientProvider>,
  )
  return invalidate
}

beforeEach(() => vi.useFakeTimers())
afterEach(() => {
  setConnected(false)
  vi.useRealTimers()
})

describe('ConnectionStatus', () => {
  it('stays quiet through the first connect and a brief blip', () => {
    renderStatus()
    connect(true)
    wait(5_000)
    connect(false)
    wait(BLIP_MS - 1)
    connect(true)
    wait(1)
    expect(screen.getByRole('status')).toBeEmptyDOMElement()
  })

  it('escalates an outage, then confirms the recovery and clears', () => {
    renderStatus()
    connect(true)
    connect(false)
    wait(BLIP_MS)
    expect(screen.getByRole('status')).toHaveTextContent('Reconnecting')
    wait(DISCONNECTED_MS)
    expect(screen.getByRole('status')).toHaveTextContent('Disconnected, data may be out of date')
    connect(true)
    expect(screen.getByRole('status')).toHaveTextContent('Reconnected')
    wait(3_000)
    expect(screen.getByRole('status')).toBeEmptyDOMElement()
  })

  it('refetches after a drop, since missed events are not replayed, but not on the first connect', () => {
    const invalidate = renderStatus()
    connect(true)
    expect(invalidate).not.toHaveBeenCalled()
    connect(false)
    connect(true)
    expect(invalidate).toHaveBeenCalledTimes(1)
  })
})
