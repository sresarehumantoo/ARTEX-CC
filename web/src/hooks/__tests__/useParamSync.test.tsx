import type { ReactNode } from 'react'
import { act, renderHook } from '@testing-library/react'
import { BrowserRouter } from 'react-router-dom'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useParamSync } from '../useParamSync'

const wrapper = ({ children }: { children: ReactNode }) => <BrowserRouter>{children}</BrowserRouter>

beforeEach(() => {
  vi.useFakeTimers()
  window.history.replaceState(null, '', '/findings')
})

afterEach(() => {
  vi.useRealTimers()
  window.history.replaceState(null, '', '/')
})

describe('useParamSync', () => {
  it('writes set values to the query string', () => {
    renderHook(() => useParamSync({ q: 'sqli', status: '' }), { wrapper })
    act(() => vi.advanceTimersByTime(300))
    expect(window.location.pathname + window.location.search).toBe('/findings?q=sqli')
  })

  it('does not pull the user back when they have already left the page', () => {
    renderHook(() => useParamSync({ q: 'sqli' }), { wrapper })
    window.history.pushState(null, '', '/traffic')
    act(() => vi.advanceTimersByTime(300))
    expect(window.location.pathname + window.location.search).toBe('/traffic')
  })
})
