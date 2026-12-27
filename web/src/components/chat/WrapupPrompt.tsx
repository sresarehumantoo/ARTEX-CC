import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Hourglass } from 'lucide-react'
import { toast } from 'sonner'
import type { ChatWrapupHold } from '../../lib/chat-types'
import { decideWrapup, getWrapup, pendingAutomaticWrapup, wrapupKey, type Wrapup, type WrapupDecision } from '../../lib/api/wrapup'
import { conversationsKey } from '../../hooks/useConversations'
import { Button } from '../ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '../ui/dialog'

const WINDOW_NAMES: Record<string, string> = {
  five_hour: 'Five-hour usage',
  seven_day: 'Weekly usage',
  budget: 'Web runner spend',
}

export function wrapupSummary(w: { window?: string; utilization?: number; resets_at?: string; reason?: string }) {
  const name = WINDOW_NAMES[w.window ?? '']
  if (!name || w.utilization === undefined) return w.reason ?? 'A usage limit is nearly reached'
  let out = `${name} is at ${Math.round(w.utilization * 100)}%`
  if (w.resets_at) {
    const at = new Date(w.resets_at)
    out += ` (resets ${at.toLocaleDateString([], { weekday: 'short', month: 'short', day: 'numeric' })}, ${at.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })})`
  }
  return out
}

function HowToChange() {
  return (
    <p className="text-xs text-muted-foreground">
      Proceed clears wrap-up until the usage window resets. To stop being asked, raise the thresholds under Settings &gt; LLM &gt;
      Wrap-up, or start <code className="font-mono">serve</code> with <code className="font-mono">ARTEX_WRAPUP=off</code>.
    </p>
  )
}

export function useWrapupDecision(conversationId?: string) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (decision: WrapupDecision) => decideWrapup(decision, conversationId),
    onSuccess: (w) => {
      qc.setQueryData(wrapupKey, w)
      qc.invalidateQueries({ queryKey: conversationsKey })
      qc.invalidateQueries({ queryKey: ['engagement'] })
    },
    onError: (err: Error) => toast.error(`Wrap-up decision failed: ${err.message}`),
  })
}

const DAY = 24 * 60 * 60 * 1000

function waitingFor(hold: ChatWrapupHold) {
  const reset = hold.last_reset ?? hold.resets_at
  if (hold.window !== 'budget' && reset && Date.now() - Date.parse(reset) >= DAY) {
    return ' The limit reset more than a day ago, so ARTEX does not go on by itself any more. The conversation waits for you to proceed.'
  }
  return ' The conversation is waiting for you.'
}

export function WrapupHoldCard({
  hold,
  active,
  conversationId,
}: {
  hold: ChatWrapupHold
  active: boolean
  conversationId?: string
}) {
  const decide = useWrapupDecision(conversationId)
  return (
    <div role={active ? 'alert' : undefined} className="space-y-2 rounded-lg border border-amber-500/30 bg-amber-500/10 px-3 py-2 text-sm">
      <div className="flex items-center gap-2 font-medium text-amber-700 dark:text-amber-400">
        <Hourglass className="size-4 shrink-0" />
        <span>Paused: {wrapupSummary(hold)}</span>
      </div>
      <p className="text-xs">
        ARTEX would wrap up this engagement{hold.level === 'hard' ? ' and refuse new work' : ''}.{active && waitingFor(hold)}
      </p>
      {active ? (
        <>
          <div className="flex flex-wrap gap-2">
            <Button size="sm" className="pointer-coarse:h-10" disabled={decide.isPending} onClick={() => decide.mutate('proceed')}>
              Proceed anyway
            </Button>
            <Button size="sm" variant="outline" className="pointer-coarse:h-10" disabled={decide.isPending} onClick={() => decide.mutate('wrapup')}>
              Wrap up
            </Button>
          </div>
          <HowToChange />
        </>
      ) : (
        <p className="text-xs text-muted-foreground">No longer paused.</p>
      )}
    </div>
  )
}

export function useWrapupGate() {
  const wrapup = useQuery({ queryKey: wrapupKey, queryFn: getWrapup, refetchInterval: 10_000 })
  return pendingAutomaticWrapup(wrapup.data)
}

const chats = (n: number) => `${n} other paused ${n === 1 ? 'chat' : 'chats'}`

function decisionNote(w: Wrapup | undefined, conversationId?: string) {
  const others = (ids?: string[]) => (ids ?? []).filter(id => id !== conversationId).length
  const [released, waiting] = [others(w?.held_released), others(w?.held_waiting)]
  if (!released && !waiting) return undefined
  const release = released ? `Either choice also applies to ${chats(released)}.` : 'Your choice applies to no other paused chat.'
  return waiting ? `${release} ${chats(waiting)} held for longer or for another reason ${waiting === 1 ? 'waits' : 'wait'} for a click there.` : release
}

export function WrapupGateDialog({
  open,
  conversationId,
  onOpenChange,
  onSend,
}: {
  open: boolean
  conversationId?: string
  onOpenChange: (open: boolean) => void
  onSend: () => void
}) {
  const pending = useWrapupGate()
  const decide = useWrapupDecision(conversationId)
  const note = decisionNote(pending, conversationId)
  const choose = (decision: WrapupDecision) =>
    decide.mutate(decision, {
      onSuccess: () => {
        onOpenChange(false)
        onSend()
      },
    })
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle>Send while wrapping up?</DialogTitle>
          <DialogDescription>
            {pending ? wrapupSummary(pending) : 'A usage limit is nearly reached'}, so ARTEX has the engagement wrapping up
            {pending?.level === 'hard' ? ' and agents refuse new work' : ''}.
          </DialogDescription>
        </DialogHeader>
        {note && <p className="text-xs">{note}</p>}
        <HowToChange />
        <DialogFooter className="flex-wrap">
          <Button variant="outline" disabled={decide.isPending} onClick={() => onOpenChange(false)}>
            Cancel
          </Button>
          <Button variant="outline" disabled={decide.isPending} onClick={() => choose('wrapup')}>
            Send and wrap up
          </Button>
          <Button disabled={decide.isPending} onClick={() => choose('proceed')}>
            Proceed anyway
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
