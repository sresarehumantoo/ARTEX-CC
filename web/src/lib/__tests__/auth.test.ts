import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { logout, returnPath } from '../auth'

describe('returnPath', () => {
  it.each([
    ['/findings?id=3#top', '/findings?id=3#top'],
    ['/%2f/evil.example', '/%2f/evil.example'],
    [null, '/'],
    ['', '/'],
    ['graph', '/'],
    ['//evil.example', '/'],
    ['///evil.example', '/'],
    ['/\\evil.example', '/'],
    ['/\t/evil.example', '/'],
    ['/.//evil.example', '/'],
    ['//', '/'],
    ['https://evil.example/', '/'],
    ['javascript:alert(1)', '/'],
  ])('reads %j as %j', (next, want) => {
    expect(returnPath(next)).toBe(want)
  })
})

describe('logout', () => {
  let assign: ReturnType<typeof vi.fn>

  beforeEach(() => {
    assign = vi.fn()
    vi.stubGlobal('location', { ...window.location, assign })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('goes to the login page once the server ends the session', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response('{"ok":true}', { status: 200 })))
    await logout()
    expect(assign).toHaveBeenCalledWith(expect.stringMatching(/login$/))
  })

  it('reports a failed logout instead of leaving the session live', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValue(new Response('{"error":"disk full"}', { status: 500 })),
    )
    await expect(logout()).rejects.toThrow('disk full')
    expect(assign).not.toHaveBeenCalled()
  })

  it('reports a network failure', async () => {
    vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Failed to fetch')))
    await expect(logout()).rejects.toThrow('Failed to fetch')
    expect(assign).not.toHaveBeenCalled()
  })
})
