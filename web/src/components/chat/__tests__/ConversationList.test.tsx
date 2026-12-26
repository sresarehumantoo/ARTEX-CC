import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { conversationsKey } from '../../../hooks/useConversations'
import type { Conversation, ConversationStatus } from '../../../lib/chat-types'
import { ConversationList } from '../ConversationList'

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)
vi.stubGlobal('CSS', { escape: (s: string) => s })

const conv = (id: string, status: ConversationStatus, minute: number): Conversation => ({
  id,
  title: `Title ${id}`,
  status,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: `2026-12-01T00:${String(minute).padStart(2, '0')}:00Z`,
})

function setup(conversations: Conversation[], loaded = true) {
  const client = new QueryClient()
  if (loaded) client.setQueryData(conversationsKey, conversations)
  const props = { onSelect: vi.fn(), onNew: vi.fn(), onRename: vi.fn(), onDelete: vi.fn() }
  render(
    <QueryClientProvider client={client}>
      <ConversationList conversations={conversations} activeId={null} {...props} />
    </QueryClientProvider>,
  )
  return props
}

const rows = () => [...document.querySelectorAll<HTMLElement>('[data-row]')]

afterEach(() => vi.restoreAllMocks())

describe('ConversationList', () => {
  const list = [conv('idle', 'idle', 30), conv('run', 'running', 10), conv('held', 'held', 5)]

  it('puts what needs the operator first, then what is running', () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('[]'))
    setup(list)
    expect(rows().map(r => r.dataset.row)).toEqual(['held', 'run', 'idle'])
  })

  it('tells a refused conversation from a finished one', () => {
    const refused: Conversation = { ...conv('declined', 'idle', 30), health: { refusal: 'cyber' } }
    setup([refused, conv('done', 'idle', 20)])
    expect(screen.getAllByText('refused')).toHaveLength(1)
    expect(rows()[0]).toHaveTextContent('refused')
  })

  it('names the model that runs until a picked one takes over', () => {
    const picked = { ...conv('a', 'idle', 1), model: 'claude-opus-4-8', health: { requested_model: 'claude-opus-5-5' } }
    setup([{ ...picked, process_running: true }, { ...picked, id: 'b' }])
    expect(rows().map(r => r.textContent)).toEqual([expect.stringContaining('opus-5-5'), expect.stringContaining('opus-4-8')])
  })

  it('tells loading apart from empty', () => {
    setup([], false)
    expect(screen.getByRole('status', { name: 'Loading conversations' })).toBeInTheDocument()
    expect(screen.queryByText(/No conversations yet/)).toBeNull()
  })

  it('moves with the arrow keys', async () => {
    setup([conv('a', 'idle', 2), conv('b', 'idle', 1)])
    rows()[0].focus()
    await userEvent.keyboard('{ArrowDown}')
    expect(rows()[1]).toHaveFocus()
    await userEvent.keyboard('{Home}')
    expect(rows()[0]).toHaveFocus()
  })

  it('renames once with Enter and not at all with Escape', async () => {
    const { onRename } = setup([conv('a', 'idle', 1)])
    rows()[0].focus()
    await userEvent.keyboard('{F2}dropped{Escape}')
    expect(onRename).not.toHaveBeenCalled()
    await waitFor(() => expect(rows()[0]).toHaveFocus())
    await userEvent.keyboard('{F2}New title{Enter}')
    expect(onRename).toHaveBeenCalledExactlyOnceWith('a', 'New title')
  })

  it('names the conversation it is about to delete', async () => {
    vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('[]'))
    const { onDelete } = setup([conv('run', 'running', 1)])
    rows()[0].focus()
    await userEvent.keyboard('{Delete}')
    expect(await screen.findByText(/"Title run" and its transcript are removed permanently\. Claude is still working/)).toBeInTheDocument()
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    expect(onDelete).toHaveBeenCalledWith(['run'])
  })
})
