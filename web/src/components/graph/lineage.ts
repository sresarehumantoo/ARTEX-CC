export interface Link {
  source: string
  target: string
}

function walk(start: string, next: Map<string, string[]>): Set<string> {
  const seen = new Set([start])
  const queue = [start]
  for (let id = queue.pop(); id !== undefined; id = queue.pop()) {
    for (const n of next.get(id) ?? []) {
      if (seen.has(n)) continue
      seen.add(n)
      queue.push(n)
    }
  }
  seen.delete(start)
  return seen
}

function adjacency(links: Link[], from: 'source' | 'target', to: 'source' | 'target'): Map<string, string[]> {
  const map = new Map<string, string[]>()
  for (const l of links) {
    const list = map.get(l[from])
    if (list) list.push(l[to])
    else map.set(l[from], [l[to]])
  }
  return map
}

export function ancestorsOf(id: string, links: Link[]): Set<string> {
  return walk(id, adjacency(links, 'target', 'source'))
}

export function descendantsOf(id: string, links: Link[]): Set<string> {
  return walk(id, adjacency(links, 'source', 'target'))
}

// Everything that led to a node and everything that came of it, or null when
// the node is unconnected and there is nothing to set it apart from.
export function lineageOf(id: string, links: Link[]): Set<string> | null {
  const related = new Set([...ancestorsOf(id, links), ...descendantsOf(id, links)])
  if (related.size === 0) return null
  return related.add(id)
}
