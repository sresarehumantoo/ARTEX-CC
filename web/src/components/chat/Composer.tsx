import { useEffect, useRef, useState } from 'react'
import { ArrowUp, Loader2, Square } from 'lucide-react'
import type { ConversationStatus } from '../../lib/chat-types'
import { Button } from '../ui/button'
import { SelectRoot, SelectTrigger, SelectContent, SelectItem, SelectValue } from '../ui/select'
import { Textarea } from '../ui/textarea'
import type { ModelOption } from '../../lib/api/llm'
import { ModelOptions } from './ModelOptions'
import { MENTION_LIST_ID, MentionPopover, mentionOptionId, useMentionResults, type Mention } from './MentionPopover'

const PILL_TRIGGER =
  "h-6 pointer-coarse:h-9! gap-1 rounded-full border-transparent bg-transparent py-0 pr-1.5 pl-2.5 text-xs text-muted-foreground hover:bg-muted/60 hover:text-foreground data-[size=sm]:h-6 data-[size=sm]:rounded-full dark:bg-transparent dark:hover:bg-muted/60 [&_svg:not([class*='size-'])]:size-3 [&_svg]:opacity-60"

const SEND_BUTTON = 'pointer-coarse:size-11'

// Phone keyboards have no Shift+Enter, so Enter there is always a newline.
const hasTouchKeyboard = () => window.matchMedia?.('(pointer: coarse)').matches ?? false

export const MESSAGE_BOX_ID = 'chat-message'

const MENTION_RE = /(^|\s)@([\w.-]*)$/

interface ComposerProps {
  text: string
  onTextChange: (text: string) => void
  onSubmit: () => void
  onStop: () => void
  models: ModelOption[]
  model: string
  onModelChange: (model: string) => void
  modelNote?: string
  accounts?: { id: string; label: string }[]
  account?: string
  onAccountChange?: (account: string) => void
  status: ConversationStatus | null
  disabled?: boolean
  sending?: boolean
}

export function Composer({
  text,
  onTextChange,
  onSubmit,
  onStop,
  models,
  model,
  onModelChange,
  modelNote,
  accounts,
  account,
  onAccountChange,
  status,
  disabled,
  sending,
}: ComposerProps) {
  const ref = useRef<HTMLTextAreaElement>(null)
  const running = status === 'running'
  const [touch] = useState(hasTouchKeyboard)
  const canSend = !disabled && !sending && text.trim() !== ''
  const [caret, setCaret] = useState(0)
  const [active, setActive] = useState(0)
  const [dismissed, setDismissed] = useState(false)
  const match = MENTION_RE.exec(text.slice(0, caret))
  const mentionQuery = match && !dismissed ? match[2] : null
  const results = useMentionResults(mentionQuery)
  const open = results.length > 0

  useEffect(() => {
    setActive(0)
    setDismissed(false)
  }, [match?.[2]])

  function insert(m: Mention) {
    if (!match) return
    const start = caret - match[2].length - 1
    const token = `@${m.type}:${m.id} `
    onTextChange(text.slice(0, start) + token + text.slice(caret))
    const pos = start + token.length
    requestAnimationFrame(() => {
      ref.current?.focus()
      ref.current?.setSelectionRange(pos, pos)
      setCaret(pos)
    })
  }

  let placeholder = running ? 'Add a message' : 'Message Claude'
  if (!touch) placeholder += `${running ? ' while Claude works' : ''} (Enter to send, Shift+Enter for newline)`
  if (disabled) placeholder = 'Select a conversation'

  useEffect(() => {
    const el = ref.current
    if (!el) return
    el.style.height = 'auto'
    el.style.height = `${Math.min(el.scrollHeight, 200)}px`
    el.style.overflowY = el.scrollHeight > 200 ? 'auto' : 'hidden'
  }, [text])

  return (
    <div className="border-t border-border p-3">
      {modelNote && (
        <p role="status" className="mb-2 text-xs text-amber-700 dark:text-amber-400">
          {modelNote}
        </p>
      )}
      <div className="relative flex items-end gap-2">
        {open && <MentionPopover results={results} active={active} onSelect={insert} onHover={setActive} />}
        <Textarea
          ref={ref}
          id={MESSAGE_BOX_ID}
          rows={1}
          value={text}
          disabled={disabled}
          placeholder={placeholder}
          aria-label="Message"
          aria-autocomplete="list"
          aria-controls={open ? MENTION_LIST_ID : undefined}
          aria-activedescendant={open ? mentionOptionId(active) : undefined}
          className="max-h-[200px] min-h-9 flex-1 resize-none pointer-coarse:min-h-11"
          onChange={e => {
            onTextChange(e.target.value)
            setCaret(e.target.selectionStart)
          }}
          onBlur={() => setDismissed(true)}
          onFocus={() => setDismissed(false)}
          onSelect={e => setCaret(e.currentTarget.selectionStart)}
          onKeyDown={e => {
            if (open) {
              if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
                e.preventDefault()
                setActive(i => (i + (e.key === 'ArrowDown' ? 1 : results.length - 1)) % results.length)
                return
              }
              if ((e.key === 'Enter' || e.key === 'Tab') && !e.nativeEvent.isComposing) {
                e.preventDefault()
                insert(results[active])
                return
              }
              if (e.key === 'Escape') {
                e.preventDefault()
                setDismissed(true)
                return
              }
            }
            if (e.key === 'Enter' && !e.shiftKey && !touch && !e.nativeEvent.isComposing) {
              e.preventDefault()
              if (canSend) onSubmit()
            }
          }}
        />
        {running && (
          <Button size="icon" variant="destructive" className={SEND_BUTTON} onClick={onStop} aria-label="Stop" title="Stop Claude">
            <Square className="fill-current" />
          </Button>
        )}
        {(!running || text.trim() !== '' || sending) && (
          <Button
            size="icon"
            className={SEND_BUTTON}
            onClick={onSubmit}
            disabled={!canSend}
            aria-label={sending ? 'Sending' : 'Send'}
          >
            {sending ? <Loader2 className="animate-spin" /> : <ArrowUp />}
          </Button>
        )}
      </div>
      <div className="mt-2 flex items-center justify-between text-xs text-muted-foreground">
        <div className="flex items-center gap-1">
          <SelectRoot value={model} onValueChange={onModelChange} disabled={disabled}>
            <SelectTrigger
              size="sm"
              aria-label="Model"
              className={PILL_TRIGGER}
            >
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <ModelOptions models={models} />
            </SelectContent>
          </SelectRoot>
          {accounts && account && onAccountChange && (
            <SelectRoot value={account} onValueChange={onAccountChange} disabled={disabled}>
              <SelectTrigger
                size="sm"
                aria-label="Claude account"
                className={PILL_TRIGGER}
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {accounts.map(a => (
                  <SelectItem key={a.id} value={a.id}>
                    {a.label}
                  </SelectItem>
                ))}
              </SelectContent>
            </SelectRoot>
          )}
        </div>
        <span className="tabular-nums">{text.length > 0 ? `~${Math.ceil(text.length / 4)} tokens` : ''}</span>
      </div>
    </div>
  )
}
