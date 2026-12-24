import { useEffect, useRef, useState } from 'react'

const FRESH_MS = 1500

type Id = string | number
const none: ReadonlySet<Id> = new Set()

// Ids that a refetch added to a list already on screen. A new scope (filters,
// sort, page size) starts over, so only live changes count as fresh.
export function useFreshIds(ids: readonly Id[] | undefined, scope = ''): ReadonlySet<Id> {
  const known = useRef<{ scope: string; ids: Set<Id> } | null>(null)
  const [fresh, setFresh] = useState(none)

  useEffect(() => {
    if (!ids) return
    if (known.current?.scope !== scope) {
      known.current = { scope, ids: new Set(ids) }
      setFresh(none)
      return
    }
    const seen = known.current.ids
    const added = ids.filter(id => !seen.has(id))
    if (added.length === 0) return
    for (const id of added) seen.add(id)
    setFresh(prev => new Set([...prev, ...added]))
    setTimeout(() => {
      setFresh(prev => {
        const next = new Set(prev)
        for (const id of added) next.delete(id)
        return next
      })
    }, FRESH_MS)
  }, [ids, scope])

  return fresh
}

export const freshRow =
  'relative after:pointer-events-none after:absolute after:inset-0 after:animate-out after:bg-emerald-500/20 after:duration-1500 after:fade-out after:fill-mode-forwards'
