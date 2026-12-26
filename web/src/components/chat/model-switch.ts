import { modelLabel } from '../../lib/api/llm'
import type { Conversation, ConversationStatus } from '../../lib/chat-types'

// The model Claude's process runs on while it differs from the picked one.
export function staleModel(c: Conversation) {
  const started = c.health?.requested_model
  return c.process_running && c.model && started && started !== c.model ? started : undefined
}

function backgroundNote(c: Conversation) {
  const n = c.health?.background_tasks
  if (!n) return ''
  return n === 1 ? ' Its background task will stop.' : ` Its ${n} background tasks will stop.`
}

export function modelSwitchNote(c: Conversation, status: ConversationStatus | null) {
  const from = staleModel(c)
  if (!from) return undefined
  const to = modelLabel(c.model!)
  if (status === 'running') {
    return `This turn, and messages you send during it, stay on ${modelLabel(from)}. The first message after it restarts Claude on ${to}.`
  }
  return `Your next message restarts Claude on ${to}, in the same session.${backgroundNote(c)}`
}

export function stopProcessTitle(c: Conversation, status: ConversationStatus | null = 'idle') {
  const resume = status === 'limited' ? ' ARTEX then does not resume this conversation when the usage limit resets.' : ''
  return `End Claude's process. Your next message resumes the session on ${modelLabel(c.model || 'the default model')}.${resume}${backgroundNote(c)}`
}
