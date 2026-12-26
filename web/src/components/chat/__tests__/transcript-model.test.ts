import { describe, expect, it } from 'vitest'
import type { ChatEvent } from '../../../lib/chat-types'
import { buildTranscript, heldCall } from '../transcript-model'

const seqd = (list: Omit<ChatEvent, 'seq' | 'time'>[]): ChatEvent[] =>
  list.map((e, i) => ({ seq: i + 1, time: '2026-12-01T00:00:00Z', ...e }))
const call = (tool_id: string, extra: Partial<ChatEvent> = {}) => ({ kind: 'tool_use' as const, tool_name: 'Bash', tool_id, ...extra })

describe('buildTranscript', () => {
  it('keeps a call running through a message the operator adds', () => {
    const { abandoned } = buildTranscript(seqd([{ kind: 'user' }, call('a'), { kind: 'user', text: 'also try 8443' }]))
    expect([...abandoned]).toEqual([])
  })

  it('gives up on a call once the lead answers a later message', () => {
    const { abandoned } = buildTranscript(seqd([call('a'), { kind: 'user' }, { kind: 'text', text: 'Back.' }, call('b')]))
    expect([...abandoned]).toEqual(['a'])
  })

  it('gives up on calls when the turn or their subagent ends', () => {
    expect([...buildTranscript(seqd([call('a'), { kind: 'result' }])).abandoned]).toEqual(['a'])
    const nested = seqd([call('lead'), call('sub', { parent_tool_use_id: 'lead' }), { kind: 'tool_result', tool_id: 'lead' }])
    expect([...buildTranscript(nested).abandoned]).toEqual(['sub'])
  })
})

describe('withdrawn messages', () => {
  it('collects the ids later messages replace', () => {
    const events = seqd([
      { kind: 'text', text: 'Partial answer', message_id: 'm1' },
      { kind: 'text', text: 'Full answer', message_id: 'm2', supersedes: ['m1', 'm2'] },
    ])
    const { rows, withdrawn } = buildTranscript(events)
    expect(rows).toHaveLength(2)
    expect([...withdrawn]).toEqual(['m1'])
  })
})

describe('heldCall', () => {
  it('finds the unanswered call an approval is about', () => {
    const events = seqd([
      call('old', { input: { command: 'id' } }),
      { kind: 'tool_result', tool_id: 'old' },
      call('other', { input: { command: 'ls' } }),
      call('held', { input: { command: 'id' } }),
      { kind: 'approval', approval: { id: 'a1', tool_name: 'Bash', input: { command: 'id' }, rule: 'r' } },
    ])
    expect(heldCall(events, events[4], buildTranscript(events).results)).toBe('held')
  })
})
