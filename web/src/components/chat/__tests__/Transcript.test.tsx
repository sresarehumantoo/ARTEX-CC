import { describe, it, expect, vi } from 'vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { fireEvent, render as rtlRender, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactElement, ReactNode } from 'react'
import { PENDING_SEQ } from '../../../hooks/useConversationStream'
import type { ChatEvent } from '../../../lib/chat-types'
import { Transcript } from '../Transcript'

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)

const client = new QueryClient()
const wrapper = ({ children }: { children: ReactNode }) => <QueryClientProvider client={client}>{children}</QueryClientProvider>
const render = (ui: ReactElement) => rtlRender(ui, { wrapper })

let seq = 0
const ev = (e: Omit<ChatEvent, 'seq' | 'time'>): ChatEvent => ({ seq: ++seq, time: '2026-12-01T00:00:00Z', ...e })

describe('Transcript subagent activity', () => {
  const lead = ev({
    kind: 'tool_use',
    tool_name: 'Agent',
    tool_id: 'toolu_lead',
    input: { description: 'Scan ports', subagent_type: 'recon', prompt: 'Scan example.com' },
  })
  const subText = ev({ kind: 'text', text: 'Running nmap.', parent_tool_use_id: 'toolu_lead' })
  const subTool = ev({ kind: 'tool_use', tool_name: 'Bash', tool_id: 'toolu_sub', input: { command: 'nmap example.com' }, parent_tool_use_id: 'toolu_lead' })
  const subResult = ev({ kind: 'tool_result', tool_id: 'toolu_sub', text: '80/tcp open', parent_tool_use_id: 'toolu_lead' })
  const after = ev({ kind: 'text', text: 'Lead continues.' })

  it('groups a running subagent under the tool call that started it', () => {
    render(<Transcript events={[lead, subText, subTool, subResult, after]} />)
    const group = screen.getByTestId('subagent-group')
    expect(within(group).getByText('recon')).toBeInTheDocument()
    expect(within(group).getByText('Scan ports')).toBeInTheDocument()
    expect(within(group).getByText('2 steps')).toBeInTheDocument()
    expect(within(group).getByText('Running nmap.')).toBeInTheDocument()
    expect(within(group).queryByText('Lead continues.')).toBeNull()
  })

  it('collapses a finished subagent until opened', async () => {
    const done = ev({ kind: 'tool_result', tool_id: 'toolu_lead', text: 'Port 80 open' })
    render(<Transcript events={[lead, subText, subTool, subResult, done, after]} />)
    const group = screen.getByTestId('subagent-group')
    expect(within(group).queryByText('Running nmap.')).toBeNull()
    await userEvent.click(within(group).getByRole('button', { name: /recon/ }))
    expect(within(group).getByText('Running nmap.')).toBeInTheDocument()
  })

  it('collapses a running subagent once it returns', () => {
    const done = ev({ kind: 'tool_result', tool_id: 'toolu_lead', text: 'Port 80 open' })
    const { rerender } = render(<Transcript events={[lead, subText, subTool, subResult]} />)
    expect(within(screen.getByTestId('subagent-group')).getByText('Running nmap.')).toBeInTheDocument()
    rerender(<Transcript events={[lead, subText, subTool, subResult, done, after]} />)
    expect(within(screen.getByTestId('subagent-group')).queryByText('Running nmap.')).toBeNull()
  })

  it('labels subagent events whose parent call is not loaded', () => {
    render(<Transcript events={[ev({ kind: 'text', text: 'Orphan step.', parent_tool_use_id: 'toolu_gone' })]} />)
    expect(screen.queryByTestId('subagent-group')).toBeNull()
    expect(screen.getByText('Subagent')).toBeInTheDocument()
    expect(screen.getByText('Orphan step.')).toBeInTheDocument()
  })
})

describe('Transcript progress', () => {
  const call = ev({ kind: 'tool_use', tool_name: 'Bash', tool_id: 'toolu_scan', input: { command: 'nmap example.com' } })

  it('says what is running', () => {
    render(<Transcript events={[call]} status="running" />)
    expect(screen.getByRole('status')).toHaveTextContent('Running Bash')
    expect(screen.getByLabelText('Running')).toBeInTheDocument()
  })

  it('stops the spinner of a call the conversation stopped on', () => {
    render(<Transcript events={[call]} status="idle" />)
    expect(screen.queryByLabelText('Running')).toBeNull()
    expect(screen.getByText('No result')).toBeInTheDocument()
  })

  it('shows why a call failed without opening it', () => {
    render(<Transcript events={[call, ev({ kind: 'tool_result', tool_id: 'toolu_scan', text: '\nnmap: not found', is_error: true })]} status="idle" />)
    expect(screen.getByText('Failed')).toBeInTheDocument()
    expect(screen.getByText('nmap: not found')).toBeInTheDocument()
  })

  it('marks a message the server has not taken yet', () => {
    const pending: ChatEvent = { seq: PENDING_SEQ, kind: 'user', text: 'go on', time: '2026-12-01T00:00:00Z' }
    render(<Transcript events={[pending]} status="idle" />)
    expect(screen.getByText('Sending...')).toBeInTheDocument()
  })

  it('draws only the newest rows of a long transcript until asked', () => {
    const events = Array.from({ length: 420 }, (_, i) => ev({ kind: 'notice', text: `Step ${i}` }))
    render(<Transcript events={events} status="idle" />)
    expect(screen.queryByText('Step 219')).toBeNull()
    fireEvent.click(screen.getByText('Show 200 earlier (220 hidden)'))
    expect(screen.getByText('Step 219')).toBeInTheDocument()
    expect(screen.queryByText('Step 19')).toBeNull()
    expect(screen.getByText('Show 20 earlier (20 hidden)')).toBeInTheDocument()
  }, 15_000)
})
