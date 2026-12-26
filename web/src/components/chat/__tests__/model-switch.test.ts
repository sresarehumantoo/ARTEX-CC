import { describe, expect, it } from 'vitest'
import type { Conversation } from '../../../lib/chat-types'
import { modelSwitchNote, staleModel, stopProcessTitle } from '../model-switch'

const conv = (over: Partial<Conversation> = {}): Conversation => ({
  id: 'a',
  title: 'A',
  status: 'idle',
  model: 'claude-opus-4-8',
  health: { requested_model: 'claude-opus-5-5' },
  process_running: true,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
  ...over,
})

describe('a model picked while the process runs another', () => {
  it('says when the picked model takes over', () => {
    expect(staleModel(conv())).toBe('claude-opus-5-5')
    expect(modelSwitchNote(conv(), 'idle')).toBe('Your next message restarts Claude on opus-4-8, in the same session.')
    expect(modelSwitchNote(conv(), 'running')).toBe(
      'This turn, and messages you send during it, stay on opus-5-5. The first message after it restarts Claude on opus-4-8.',
    )
  })

  it('names the background tasks a restart ends', () => {
    const health = { requested_model: 'claude-opus-5-5', background_tasks: 2 }
    expect(modelSwitchNote(conv({ health }), 'idle')).toContain('Its 2 background tasks will stop.')
    expect(stopProcessTitle(conv({ health: { ...health, background_tasks: 1 } }))).toContain('Its background task will stop.')
  })

  it('says that ending the process also cancels the resume after a limit', () => {
    expect(stopProcessTitle(conv(), 'limited')).toContain('does not resume this conversation when the usage limit resets')
    expect(stopProcessTitle(conv())).not.toContain('usage limit')
  })

  it('stays quiet when nothing will change', () => {
    expect(modelSwitchNote(conv({ model: 'claude-opus-5-5' }), 'idle')).toBeUndefined()
    expect(modelSwitchNote(conv({ process_running: false }), 'idle')).toBeUndefined()
    expect(modelSwitchNote(conv({ health: undefined }), 'idle')).toBeUndefined()
  })
})
