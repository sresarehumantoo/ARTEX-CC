import { describe, expect, it } from 'vitest'
import { ancestorsOf, lineageOf, type Link } from '../lineage'

const link = (source: string, target: string): Link => ({ source, target })
const links = [link('1', '2'), link('2', '3'), link('2', '4')]

describe('lineage', () => {
  it('collects what led to a node and what came of it, not its siblings', () => {
    expect([...ancestorsOf('3', links)].sort()).toEqual(['1', '2'])
    expect([...lineageOf('3', links)!].sort()).toEqual(['1', '2', '3'])
    expect([...lineageOf('2', links)!].sort()).toEqual(['1', '2', '3', '4'])
  })

  it('survives a cycle and reports nothing for an unconnected node', () => {
    expect([...lineageOf('1', [link('1', '2'), link('2', '1')])!].sort()).toEqual(['1', '2'])
    expect(lineageOf('9', links)).toBeNull()
  })
})
