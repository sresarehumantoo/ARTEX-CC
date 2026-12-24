import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useFreshIds } from '../useFreshIds'

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

function setup(ids: number[] | undefined, scope = '') {
  return renderHook(({ ids, scope }) => useFreshIds(ids, scope), { initialProps: { ids, scope } })
}

describe('useFreshIds', () => {
  it('ignores the first load and refetches without additions', () => {
    const { result, rerender } = setup(undefined)
    rerender({ ids: [1, 2], scope: '' })
    expect(result.current.size).toBe(0)
    rerender({ ids: [2, 1], scope: '' })
    expect(result.current.size).toBe(0)
  })

  it('marks an added id for a moment', () => {
    const { result, rerender } = setup([1])
    rerender({ ids: [2, 1], scope: '' })
    expect([...result.current]).toEqual([2])
    act(() => vi.advanceTimersByTime(1500))
    expect(result.current.size).toBe(0)
  })

  it('does not mark ids that a filter change brings in', () => {
    const { result, rerender } = setup([1])
    rerender({ ids: [1, 2, 3], scope: 'severity=low' })
    expect(result.current.size).toBe(0)
  })
})
