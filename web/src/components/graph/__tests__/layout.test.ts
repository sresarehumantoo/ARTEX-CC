import { describe, expect, it } from 'vitest'
import { NODE_HEIGHT, NODE_WIDTH, layoutAll, neighborInDirection, placeNew, type Positions } from '../layout'
import type { Link } from '../lineage'

const link = (source: string, target: string): Link => ({ source, target })
const links = [link('1', '2'), link('2', '3'), link('2', '4')]

function overlaps(positions: Positions): boolean {
  const all = [...positions.values()]
  return all.some((a, i) => all.slice(i + 1).some((b) => Math.abs(a.x - b.x) < NODE_WIDTH && Math.abs(a.y - b.y) < NODE_HEIGHT))
}

describe('graph layout', () => {
  it('runs left to right without overlaps and ignores edges to missing nodes', () => {
    const positions = layoutAll(['1', '2', '3', '4'], [...links, link('4', '99')])
    expect(positions.get('1')!.x).toBeLessThan(positions.get('2')!.x)
    expect(positions.get('2')!.x).toBeLessThan(positions.get('3')!.x)
    expect(positions.size).toBe(4)
    expect(overlaps(positions)).toBe(false)
  })

  it('places new nodes beside their parents and leaves the others alone', () => {
    const before = layoutAll(['1', '2', '3', '4'], links)
    const ids = ['1', '2', '3', '4', '5', '6', '7', '8']
    const { positions, added } = placeNew(before, ids, [...links, link('2', '5'), link('5', '6'), link('2', '7')])

    expect(added).toEqual(['5', '6', '7', '8'])
    for (const id of ['1', '2', '3', '4']) expect(positions.get(id)).toBe(before.get(id))
    expect(positions.get('5')!.x).toBeGreaterThan(positions.get('2')!.x)
    expect(positions.get('6')!.x).toBeGreaterThan(positions.get('5')!.x)
    expect(overlaps(positions)).toBe(false)
  })

  it('places a new node whose parent is newer than itself, and nodes in a cycle', () => {
    const before = layoutAll(['1'], [])
    const parentLater = placeNew(before, ['1', '2', '3'], [link('3', '2'), link('1', '3')]).positions
    expect(parentLater.get('2')!.x).toBeGreaterThan(parentLater.get('3')!.x)
    expect(placeNew(before, ['1', '2', '3'], [link('2', '3'), link('3', '2')]).positions.size).toBe(3)
  })

  it('forgets nodes that are gone', () => {
    const before = layoutAll(['1', '2', '3', '4'], links)
    expect([...placeNew(before, ['1', '2'], links).positions.keys()]).toEqual(['1', '2'])
  })

  it('moves along edges sideways and within the column up and down', () => {
    const positions = layoutAll(['1', '2', '3', '4'], links)
    const [upper, lower] = positions.get('3')!.y < positions.get('4')!.y ? ['3', '4'] : ['4', '3']
    expect(neighborInDirection('2', 'ArrowLeft', positions, links)).toBe('1')
    expect(['3', '4']).toContain(neighborInDirection('2', 'ArrowRight', positions, links))
    expect(neighborInDirection(upper, 'ArrowDown', positions, links)).toBe(lower)
    expect(neighborInDirection(lower, 'ArrowUp', positions, links)).toBe(upper)
    expect(neighborInDirection(upper, 'ArrowUp', positions, links)).toBeNull()
  })
})
