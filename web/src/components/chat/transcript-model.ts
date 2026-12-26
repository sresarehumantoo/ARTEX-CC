import type { ChatEvent } from '../../lib/chat-types'

export interface TranscriptModel {
  rows: ChatEvent[]
  results: Map<string, ChatEvent>
  subagentRows: Map<string, ChatEvent[]>
  // Tool calls whose turn moved on without a result: stopped or crashed.
  abandoned: Set<string>
  // Ids of messages a later one replaced.
  withdrawn: Set<string>
  lastHold?: number
}

export function buildTranscript(events: ChatEvent[]): TranscriptModel {
  const calls = new Map<string, ChatEvent>()
  const results = new Map<string, ChatEvent>()
  for (const e of events) {
    if (!e.tool_id) continue
    if (e.kind === 'tool_use') calls.set(e.tool_id, e)
    else if (e.kind === 'tool_result') results.set(e.tool_id, e)
  }

  const supersededRetries = new Set<number>()
  let laterRetry = false
  for (let i = events.length - 1; i >= 0; i--) {
    const e = events[i]
    if (e.kind === 'user' || e.kind === 'result') laterRetry = false
    else if (e.kind === 'api_retry') {
      if (laterRetry) supersededRetries.add(e.seq)
      laterRetry = true
    }
  }

  // A turn cannot go on until its calls return, so a call is over once the turn
  // ends or the lead speaks again after a new message from the operator.
  const abandoned = new Set<string>()
  let turnOver = false
  let spokeSinceUser = false
  for (let i = events.length - 1; i >= 0; i--) {
    const e = events[i]
    if (e.kind === 'result' || e.kind === 'error') turnOver = true
    else if (e.kind === 'user') turnOver ||= spokeSinceUser
    else if (!e.parent_tool_use_id && (e.kind === 'text' || e.kind === 'thinking' || e.kind === 'tool_use')) spokeSinceUser = true
    if (turnOver && e.kind === 'tool_use' && e.tool_id && !results.has(e.tool_id)) abandoned.add(e.tool_id)
  }
  for (const [id, e] of calls) {
    if (e.parent_tool_use_id && results.has(e.parent_tool_use_id) && !results.has(id)) abandoned.add(id)
  }

  const rows: ChatEvent[] = []
  const subagentRows = new Map<string, ChatEvent[]>()
  for (const e of events) {
    if (e.kind === 'api_retry' && supersededRetries.has(e.seq)) continue
    if (e.kind === 'rate_limit' && (!e.rate_limit || e.rate_limit.status === 'allowed')) continue
    if (e.kind === 'tool_result' && e.tool_id && calls.has(e.tool_id)) continue
    const parent = e.parent_tool_use_id
    if (parent && calls.has(parent)) {
      const group = subagentRows.get(parent)
      if (group) group.push(e)
      else subagentRows.set(parent, [e])
    } else {
      rows.push(e)
    }
  }
  const withdrawn = new Set(events.flatMap(e => e.supersedes?.filter(id => id !== e.message_id) ?? []))
  return { rows, results, subagentRows, abandoned, withdrawn, lastHold: events.findLast(e => e.kind === 'wrapup_hold')?.seq }
}

// The approval event does not name its tool call, so match on what was called.
export function heldCall(events: ChatEvent[], approval: ChatEvent, results: Map<string, ChatEvent>) {
  const wanted = JSON.stringify(approval.approval?.input)
  return events.findLast(
    e =>
      e.kind === 'tool_use' &&
      e.tool_id !== undefined &&
      !results.has(e.tool_id) &&
      e.tool_name === approval.approval?.tool_name &&
      JSON.stringify(e.input) === wanted,
  )?.tool_id
}
