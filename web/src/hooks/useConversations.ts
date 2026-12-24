import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import {
  createConversation,
  deleteConversations,
  getClaudeStatus,
  getConversations,
  updateConversation,
} from '../lib/api/chat'
import { toast } from 'sonner'
import type { CreateConversationRequest } from '../lib/chat-types'

export const conversationsKey = ['conversations'] as const

const failed = (title: string) => (err: Error) => toast.error(title, { description: err.message })

export function useConversations() {
  const qc = useQueryClient()
  const invalidate = () => qc.invalidateQueries({ queryKey: conversationsKey })

  const query = useQuery({
    queryKey: conversationsKey,
    queryFn: getConversations,
    refetchInterval: 10_000,
  })

  const create = useMutation({
    mutationFn: (req: CreateConversationRequest) => createConversation(req),
    onSuccess: invalidate,
    onError: failed('Could not start a conversation'),
  })

  const rename = useMutation({
    mutationFn: ({ id, title }: { id: string; title: string }) => updateConversation(id, { title }),
    onSuccess: invalidate,
    onError: failed('Could not rename the conversation'),
  })

  const remove = useMutation({
    mutationFn: (ids: string[]) => deleteConversations(ids),
    onSuccess: invalidate,
    onError: failed('Could not delete'),
  })

  return { ...query, conversations: query.data ?? [], create, rename, remove }
}

export function useClaudeStatus() {
  return useQuery({ queryKey: ['claude-status'], queryFn: getClaudeStatus, staleTime: 60_000 })
}
