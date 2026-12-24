import dagre from 'dagre'
import type { Link } from './lineage'

export const NODE_WIDTH = 232
export const NODE_HEIGHT = 84
const COLUMN_GAP = 52
const ROW_GAP = 20
const COLUMN_STEP = NODE_WIDTH + COLUMN_GAP
const ROW_STEP = NODE_HEIGHT + ROW_GAP

export interface Point {
  x: number
  y: number
}

export type Positions = ReadonlyMap<string, Point>

export interface Rect extends Point {
  width: number
  height: number
}

export function layoutAll(ids: string[], links: Link[]): Positions {
  const g = new dagre.graphlib.Graph()
  g.setGraph({ rankdir: 'LR', nodesep: ROW_GAP, ranksep: COLUMN_GAP })
  g.setDefaultEdgeLabel(() => ({}))
  for (const id of ids) g.setNode(id, { width: NODE_WIDTH, height: NODE_HEIGHT })
  for (const l of links) {
    if (g.hasNode(l.source) && g.hasNode(l.target)) g.setEdge(l.source, l.target)
  }
  dagre.layout(g)
  return new Map(
    ids.map((id) => {
      const { x, y } = g.node(id)
      return [id, { x: x - NODE_WIDTH / 2, y: y - NODE_HEIGHT / 2 }]
    }),
  )
}

function freeSlot(taken: Point[], x: number, y: number): Point {
  const free = (candidate: number) =>
    taken.every((p) => Math.abs(p.x - x) >= NODE_WIDTH || Math.abs(p.y - candidate) >= NODE_HEIGHT + ROW_GAP / 2)
  for (let step = 0; ; step++) {
    if (free(y + step * ROW_STEP)) return { x, y: y + step * ROW_STEP }
    if (free(y - step * ROW_STEP)) return { x, y: y - step * ROW_STEP }
  }
}

// Places nodes that have no position yet in free slots beside their parents and
// leaves every other node where the operator last saw it.
export function placeNew(positions: Positions, ids: string[], links: Link[]): { positions: Positions; added: string[] } {
  const present = new Set(ids)
  const next = new Map([...positions].filter(([id]) => present.has(id)))
  const taken = [...next.values()]
  const parents = new Map<string, string[]>()
  for (const l of links) {
    if (positions.has(l.target) || !present.has(l.source) || l.source === l.target) continue
    parents.set(l.target, [...(parents.get(l.target) ?? []), l.source])
  }

  const added = ids.filter((id) => !positions.has(id))
  let pending = added
  while (pending.length > 0) {
    const ready = pending.filter((id) => (parents.get(id) ?? []).every((p) => next.has(p)))
    const batch = ready.length > 0 ? ready : pending.slice(0, 1)
    for (const id of batch) {
      const from = (parents.get(id) ?? []).flatMap((p) => next.get(p) ?? [])
      let slot: Point
      if (from.length > 0) {
        const nearest = from.reduce((a, b) => (b.x > a.x ? b : a))
        slot = freeSlot(taken, nearest.x + COLUMN_STEP, nearest.y)
      } else {
        const x = Math.min(...taken.map((p) => p.x))
        const bottom = Math.max(...taken.filter((p) => p.x < x + NODE_WIDTH).map((p) => p.y))
        slot = freeSlot(taken, x, bottom + ROW_STEP)
      }
      next.set(id, slot)
      taken.push(slot)
    }
    const done = new Set(batch)
    pending = pending.filter((id) => !done.has(id))
  }
  return { positions: next, added }
}

export function boundsOf(ids: Iterable<string>, positions: Positions): Rect | null {
  let left = Infinity
  let top = Infinity
  let right = -Infinity
  let bottom = -Infinity
  for (const id of ids) {
    const p = positions.get(id)
    if (!p) continue
    left = Math.min(left, p.x)
    top = Math.min(top, p.y)
    right = Math.max(right, p.x + NODE_WIDTH)
    bottom = Math.max(bottom, p.y + NODE_HEIGHT)
  }
  return left === Infinity ? null : { x: left, y: top, width: right - left, height: bottom - top }
}

// The node the arrow keys move to: a neighbor along an edge for left and right,
// the nearest node in the same column for up and down.
export function neighborInDirection(id: string, key: string, positions: Positions, links: Link[]): string | null {
  const at = positions.get(id)
  if (!at) return null
  const along = key === 'ArrowUp' || key === 'ArrowDown'
  let candidates: string[]
  if (along) {
    const sign = key === 'ArrowDown' ? 1 : -1
    candidates = [...positions.keys()].filter((other) => {
      const p = positions.get(other)!
      return Math.abs(p.x - at.x) < NODE_WIDTH / 2 && (p.y - at.y) * sign > 0
    })
  } else {
    candidates = key === 'ArrowLeft'
      ? links.filter((l) => l.target === id).map((l) => l.source)
      : links.filter((l) => l.source === id).map((l) => l.target)
  }
  let best: string | null = null
  let bestDistance = Infinity
  for (const c of candidates) {
    const p = positions.get(c)
    if (!p || c === id) continue
    const distance = Math.abs(p.y - at.y)
    if (distance < bestDistance) {
      best = c
      bestDistance = distance
    }
  }
  return best
}
