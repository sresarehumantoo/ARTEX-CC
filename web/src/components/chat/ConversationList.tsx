import { type KeyboardEvent, useMemo, useRef, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { CheckSquare, MoreHorizontal, Pencil, Plus, Trash2, X } from 'lucide-react'
import { conversationsKey } from '../../hooks/useConversations'
import { getConversations } from '../../lib/api/chat'
import type { Conversation } from '../../lib/chat-types'
import { timeAgo } from '../../lib/format'
import { cn } from '../../lib/utils'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '../ui/alert-dialog'
import { modelLabel } from '../../lib/api/llm'
import { Badge } from '../ui/badge'
import { Button } from '../ui/button'
import { Checkbox } from '../ui/checkbox'
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from '../ui/dropdown-menu'
import { Input } from '../ui/input'
import { ScrollArea } from '../ui/scroll-area'
import { Skeleton } from '../ui/skeleton'
import { useApprovals } from './ApprovalCard'
import { staleModel } from './model-switch'

export function RunningDot({ className }: { className?: string }) {
  return (
    <span className={cn('relative flex size-2 shrink-0', className)} aria-label="Running">
      <span className="absolute inline-flex size-full animate-ping rounded-full bg-sky-500 opacity-75" />
      <span className="relative inline-flex size-2 rounded-full bg-sky-500" />
    </span>
  )
}

const RANK: Partial<Record<Conversation['status'], number>> = { held: 0, running: 1 }

function sortConversations(list: Conversation[]) {
  const rank = (c: Conversation) => RANK[c.status] ?? 2
  return [...list].sort((a, b) => rank(a) - rank(b) || Date.parse(b.updated_at) - Date.parse(a.updated_at))
}

interface ConversationListProps {
  conversations: Conversation[]
  activeId: string | null
  onSelect: (id: string) => void
  onNew: () => void
  onRename: (id: string, title: string) => void
  onDelete: (ids: string[]) => void
  creating?: boolean
  className?: string
}

export function ConversationList({
  conversations,
  activeId,
  onSelect,
  onNew,
  onRename,
  onDelete,
  creating,
  className,
}: ConversationListProps) {
  const [selectMode, setSelectMode] = useState(false)
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [editingId, setEditingId] = useState<string | null>(null)
  const [draft, setDraft] = useState('')
  const [pendingDelete, setPendingDelete] = useState<string[] | null>(null)

  const [menuId, setMenuId] = useState<string | null>(null)
  const listRef = useRef<HTMLUListElement>(null)
  const { isPending, isError, refetch } = useQuery({ queryKey: conversationsKey, queryFn: getConversations, enabled: false })
  const { data: approvals } = useApprovals(conversations.some(c => c.status === 'running'))
  const needsApproval = useMemo(
    () => new Set(approvals?.filter(a => a.status === 'pending').map(a => a.conversation_id)),
    [approvals],
  )

  const sorted = useMemo(() => sortConversations(conversations), [conversations])
  const chosen = sorted.filter(c => selected.has(c.id)).map(c => c.id)
  const deletingRunning = conversations.filter(c => pendingDelete?.includes(c.id) && c.status === 'running').length
  const onlyDelete = pendingDelete?.length === 1 ? conversations.find(c => c.id === pendingDelete[0]) : undefined

  function startEdit(c: Conversation) {
    setEditingId(c.id)
    setDraft(c.title)
  }

  function focusRow(id: string) {
    requestAnimationFrame(() => listRef.current?.querySelector<HTMLElement>(`[data-row="${CSS.escape(id)}"]`)?.focus())
  }

  function commitEdit(c: Conversation) {
    if (editingId !== c.id) return
    const title = draft.trim()
    if (title && title !== c.title) onRename(c.id, title)
    setEditingId(null)
  }

  function toggle(id: string) {
    setSelected(prev => {
      const next = new Set(prev)
      if (next.has(id)) next.delete(id)
      else next.add(id)
      return next
    })
  }

  function exitSelectMode() {
    setSelectMode(false)
    setSelected(new Set())
  }

  function onRowKeyDown(e: KeyboardEvent<HTMLElement>, c: Conversation) {
    const rows = [...(listRef.current?.querySelectorAll<HTMLElement>('[data-row]') ?? [])]
    const at = rows.indexOf(e.currentTarget)
    const target = { ArrowDown: rows[at + 1], ArrowUp: rows[at - 1], Home: rows[0], End: rows.at(-1) }[e.key]
    if (target) target.focus()
    else if (e.key === 'F2') startEdit(c)
    else if (e.key === 'Delete') setPendingDelete(selectMode && chosen.length > 0 ? chosen : [c.id])
    else if (e.key === 'Escape' && selectMode) exitSelectMode()
    else return
    e.preventDefault()
  }

  const allSelected = sorted.length > 0 && chosen.length === sorted.length

  return (
    <div className={cn('flex min-h-0 flex-col rounded-xl bg-card ring-1 ring-foreground/10', className)}>
      <div className="flex items-center gap-2 border-b border-border p-2">
        {selectMode ? (
          <>
            <Checkbox
              checked={allSelected || (chosen.length > 0 && 'indeterminate')}
              onCheckedChange={v => setSelected(v ? new Set(sorted.map(c => c.id)) : new Set())}
              aria-label="Select all"
            />
            <span className="flex-1 text-xs text-muted-foreground">{chosen.length} selected</span>
            <Button
              size="xs"
              variant="destructive"
              className="pointer-coarse:h-10"
              disabled={chosen.length === 0}
              onClick={() => setPendingDelete(chosen)}
            >
              <Trash2 />
              Delete
            </Button>
            <Button size="icon-xs" variant="ghost" className="pointer-coarse:size-10" onClick={exitSelectMode} aria-label="Exit select mode">
              <X />
            </Button>
          </>
        ) : (
          <>
            <Button size="sm" className="flex-1 pointer-coarse:h-10" onClick={onNew} disabled={creating}>
              <Plus />
              New conversation
            </Button>
            <Button
              size="icon-sm"
              variant="ghost"
              className="pointer-coarse:size-10"
              onClick={() => setSelectMode(true)}
              disabled={conversations.length === 0}
              aria-label="Select conversations"
            >
              <CheckSquare />
            </Button>
          </>
        )}
      </div>

      <ScrollArea className="min-h-0 flex-1">
        <ul ref={listRef} className="space-y-0.5 p-1.5">
          {sorted.length === 0 && isPending && (
            <li className="space-y-3 p-2" role="status" aria-label="Loading conversations">
              {[0, 1, 2].map(i => (
                <Skeleton key={i} className="h-9 w-full" />
              ))}
            </li>
          )}
          {sorted.length === 0 && isError && (
            <li className="flex flex-col items-center gap-2 p-3 text-center text-xs text-muted-foreground">
              Could not load your conversations.
              <Button size="xs" variant="outline" onClick={() => void refetch()}>
                Try again
              </Button>
            </li>
          )}
          {sorted.length === 0 && !isPending && !isError && (
            <li className="p-3 text-center text-xs text-muted-foreground">No conversations yet. Start one above.</li>
          )}
          {sorted.map(c => {
            const active = c.id === activeId
            const editing = editingId === c.id
            return (
              <li
                key={c.id}
                onContextMenu={e => {
                  if (selectMode || editing) return
                  e.preventDefault()
                  setMenuId(c.id)
                }}
                className={cn(
                  'group relative flex items-start rounded-lg transition-colors hover:bg-muted/60',
                  active && 'bg-accent before:absolute before:inset-y-2 before:left-0 before:w-0.5 before:rounded-full before:bg-primary hover:bg-accent',
                )}
              >
                {selectMode && (
                  <Checkbox
                    className="mt-2.5 ml-2"
                    checked={selected.has(c.id)}
                    onCheckedChange={() => toggle(c.id)}
                    aria-label={`Select ${c.title}`}
                    tabIndex={-1}
                  />
                )}
                {editing ? (
                  <Input
                    autoFocus
                    value={draft}
                    aria-label="Conversation title"
                    className="m-1.5 h-8 px-1.5 text-sm"
                    onFocus={e => e.target.select()}
                    onChange={e => setDraft(e.target.value)}
                    onBlur={() => commitEdit(c)}
                    onKeyDown={e => {
                      if (e.nativeEvent.isComposing || (e.key !== 'Enter' && e.key !== 'Escape')) return
                      if (e.key === 'Enter') commitEdit(c)
                      else setEditingId(null)
                      focusRow(c.id)
                    }}
                  />
                ) : (
                  <button
                    type="button"
                    data-row={c.id}
                    aria-current={active || undefined}
                    aria-pressed={selectMode ? selected.has(c.id) : undefined}
                    onClick={() => (selectMode ? toggle(c.id) : onSelect(c.id))}
                    onDoubleClick={() => !selectMode && startEdit(c)}
                    onKeyDown={e => onRowKeyDown(e, c)}
                    className="min-w-0 flex-1 space-y-1 rounded-lg px-2.5 py-1.5 text-left outline-none focus-visible:ring-2 focus-visible:ring-ring"
                  >
                    <span className="flex items-start gap-1.5">
                      {c.status === 'running' && <RunningDot className="mt-1.5" />}
                      <span className="line-clamp-2 min-w-0 text-sm font-medium break-words">{c.title}</span>
                    </span>
                    <span className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-xs text-muted-foreground">
                      <Badge className="max-w-24 truncate px-1.5 py-0 text-xs">{modelLabel(staleModel(c) ?? c.model ?? '')}</Badge>
                      {c.status === 'error' && <Badge variant="critical" className="px-1.5 py-0 text-xs">error</Badge>}
                      {c.status === 'limited' && <Badge variant="critical" className="px-1.5 py-0 text-xs">limited</Badge>}
                      {c.status === 'idle' && c.health?.refusal && <Badge variant="high" className="px-1.5 py-0 text-xs">refused</Badge>}
                      {c.status === 'held' && <Badge variant="medium" className="px-1.5 py-0 text-xs">waiting for you</Badge>}
                      {needsApproval.has(c.id) && <Badge variant="medium" className="px-1.5 py-0 text-xs">needs approval</Badge>}
                      <span>{timeAgo(c.updated_at)}</span>
                    </span>
                  </button>
                )}
                {!selectMode && !editing && (
                  <DropdownMenu open={menuId === c.id} onOpenChange={open => setMenuId(open ? c.id : null)}>
                    <DropdownMenuTrigger asChild>
                      <Button
                        size="icon-xs"
                        variant="ghost"
                        className="mt-1.5 mr-1.5 opacity-0 group-hover:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100 pointer-coarse:mt-1 pointer-coarse:size-9 pointer-coarse:opacity-100"
                        aria-label={`Actions for ${c.title}`}
                      >
                        <MoreHorizontal />
                      </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent
                      align="end"
                      onCloseAutoFocus={e => {
                        // Focus belongs to the title field that Rename just opened.
                        if (editingId) e.preventDefault()
                      }}
                    >
                      <DropdownMenuItem onSelect={() => startEdit(c)}>
                        <Pencil />
                        Rename
                      </DropdownMenuItem>
                      <DropdownMenuItem variant="destructive" onSelect={() => setPendingDelete([c.id])}>
                        <Trash2 />
                        Delete
                      </DropdownMenuItem>
                    </DropdownMenuContent>
                  </DropdownMenu>
                )}
              </li>
            )
          })}
        </ul>
      </ScrollArea>

      <AlertDialog open={pendingDelete !== null} onOpenChange={open => !open && setPendingDelete(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>
              Delete {pendingDelete?.length === 1 ? 'conversation' : `${pendingDelete?.length ?? 0} conversations`}?
            </AlertDialogTitle>
            <AlertDialogDescription>
              {onlyDelete ? `"${onlyDelete.title}" and its transcript are` : 'Their transcripts are'} removed permanently.
              {deletingRunning > 0 &&
                (onlyDelete ? ' Claude is still working in it and will be stopped.' : ` ${deletingRunning} still running will be stopped.`)}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              onClick={() => {
                if (pendingDelete) onDelete(pendingDelete)
                setPendingDelete(null)
                exitSelectMode()
              }}
            >
              Delete
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
