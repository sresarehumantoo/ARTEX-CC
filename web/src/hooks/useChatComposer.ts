import { useCallback, useState } from 'react'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import { getConversation, sendMessage, stopConversation, updateConversation } from '../lib/api/chat'
import { conversationsKey } from './useConversations'
import { sendMessageKey } from './useConversationStream'

// Outlives the page, so a draft survives switching conversations and routes.
const drafts = new Map<string, string>()

function errorToast(title: string) {
  return (err: unknown) => toast.error(title, { description: err instanceof Error ? err.message : 'Unknown error' })
}

export function useChatComposer(conversationId: string | null) {
  const qc = useQueryClient()
  const [, redraw] = useState(0)
  const invalidate = () => qc.invalidateQueries({ queryKey: conversationsKey })
  const text = (conversationId && drafts.get(conversationId)) || ''

  const setDraft = useCallback((id: string, value: string) => {
    if (value) drafts.set(id, value)
    else drafts.delete(id)
    redraw(n => n + 1)
  }, [])

  const setText = useCallback(
    (value: string) => {
      if (conversationId) setDraft(conversationId, value)
    },
    [conversationId, setDraft],
  )

  const send = useMutation({
    mutationKey: sendMessageKey(conversationId),
    mutationFn: ({ id, message }: { id: string; message: string }) => sendMessage(id, { message }),
    onSuccess: invalidate,
    onError: async (err, { id, message }) => {
      const since = drafts.get(id)
      setDraft(id, since ? `${message}\n\n${since}` : message)
      const deleted = await getConversation(id).then(
        () => false,
        (e: Error) => e.message === 'conversation not found',
      )
      if (deleted) {
        setDraft(id, '')
        toast.error('Message not sent. The conversation was deleted.')
        return
      }
      errorToast('Message not sent. Your text is back in the box.')(err)
    },
  })

  const stop = useMutation({
    mutationFn: () => stopConversation(conversationId!),
    onSuccess: invalidate,
    onError: errorToast('Could not stop the conversation'),
  })

  const setModel = useMutation({
    mutationFn: (model: string) => updateConversation(conversationId!, { model }),
    onSuccess: invalidate,
    onError: errorToast('Could not change the model'),
  })

  const setAccount = useMutation({
    mutationFn: (account_id: string) => updateConversation(conversationId!, { account_id }),
    onSuccess: invalidate,
    onError: errorToast('Could not change the Claude account'),
  })

  const submit = useCallback(() => {
    const message = text.trim()
    if (!conversationId || !message || send.isPending) return
    setDraft(conversationId, '')
    send.mutate({ id: conversationId, message })
  }, [conversationId, text, send, setDraft])

  return { text, setText, submit, send, stop, setModel, setAccount }
}
