import { Info } from 'lucide-react'
import type { ChatHealth, ChatModelFallback, ChatRateLimit, ConversationStatus } from '../../lib/chat-types'
import { cn } from '../../lib/utils'
import { refusalText } from './refusal'
import { Badge, type BadgeVariant } from '../ui/badge'
import { Button } from '../ui/button'
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from '../ui/popover'
import { Progress } from '../ui/progress'

const WINDOW_NAMES: Record<string, string> = {
  five_hour: '5-hour limit',
  seven_day: '7-day limit',
  seven_day_overage_included: '7-day limit with overage',
}

const WINDOW_LABELS: Record<string, string> = {
  five_hour: '5h',
  seven_day: '7d',
  seven_day_overage_included: '7d+',
}

export function resetTime(epoch?: number, now = new Date()) {
  if (!epoch) return ''
  const at = new Date(epoch * 1000)
  const time = at.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
  if (at.toDateString() === now.toDateString()) return time
  return `${at.toLocaleDateString([], { month: 'short', day: 'numeric' })}, ${time}`
}

export function liveRateLimit(rl: ChatRateLimit | undefined, now = new Date()) {
  if (!rl || (rl.resets_at && rl.resets_at * 1000 <= now.getTime())) return undefined
  return rl
}

function pct(u: number) {
  return `${Math.round(u * 100)}%`
}

function knownWindows(rateLimit?: ChatRateLimit) {
  return Object.entries(rateLimit?.windows ?? {}).filter(([name]) => WINDOW_LABELS[name])
}

function meterTone(utilization: number) {
  if (utilization >= 0.9) return '[&>[data-slot=progress-indicator]]:bg-rose-500'
  if (utilization >= 0.75) return '[&>[data-slot=progress-indicator]]:bg-amber-500'
  return ''
}

function UsageMeter({ rateLimit, now }: { rateLimit: ChatRateLimit; now: Date }) {
  const windows = knownWindows(rateLimit)
  if (windows.length === 0) return null
  return (
    <div role="group" aria-label="Usage limits" className="hidden items-center gap-2 sm:flex">
      {windows.map(([name, w]) => (
        <span
          key={name}
          className="flex items-center gap-1 text-xs text-muted-foreground"
          title={w.resets_at ? `Resets ${resetTime(w.resets_at, now)}` : undefined}
        >
          <span>{WINDOW_LABELS[name]}</span>
          <Progress
            value={Math.min(w.utilization, 1) * 100}
            aria-label={`${WINDOW_LABELS[name]} usage`}
            className={cn('w-10', meterTone(w.utilization))}
          />
          <span className="tabular-nums">{pct(w.utilization)}</span>
        </span>
      ))}
    </div>
  )
}

interface Signal {
  label: string
  variant: BadgeVariant
  title?: string
  minor?: boolean
}

export function fallbackSummary(fb: ChatModelFallback) {
  const category = fb.category ? ` (${fb.category})` : ''
  if (fb.scope === 'local') {
    return `Safeguards moved a subagent's request from ${fb.original_model} to ${fb.fallback_model}${category}. The conversation stays on its own model`
  }
  return `Safeguards moved this conversation from ${fb.original_model} to ${fb.fallback_model}${category}`
}

export function healthSignals(status: ConversationStatus | null, health?: ChatHealth, now = new Date()): Signal[] {
  const out: Signal[] = []
  const rl = liveRateLimit(health?.rate_limit, now)
  if (status === 'limited') {
    const at = resetTime(rl?.resets_at, now)
    out.push({ label: at ? `Usage limit, resets ${at}` : 'Usage limit reached', variant: 'critical', title: rl?.rate_limit_type })
  } else if (rl?.status === 'rejected') {
    out.push({ label: 'Rate limited', variant: 'critical', title: rl.rate_limit_type })
  } else if (rl?.status === 'allowed_warning') {
    const used = rl.utilization !== undefined ? ` (${pct(rl.utilization)})` : ''
    out.push({ label: `Near usage limit${used}`, variant: 'medium', title: rl.rate_limit_type, minor: true })
  }
  if (!health) return out
  if (health.api_retries) {
    out.push({ label: `Retrying (${health.api_retries})`, variant: 'medium', title: health.last_retry_error })
  }
  if (health.refusal) {
    out.push({ label: `Refused: ${health.refusal}`, variant: 'high', title: refusalText(health.refusal) })
  }
  if (health.background_tasks && status === 'idle') {
    const n = health.background_tasks
    out.push({
      label: `${n} background ${n === 1 ? 'task' : 'tasks'}`,
      variant: 'default',
      title: "Still running. They end with Claude's process: when you end it, or when a message restarts it on another model.",
    })
  }
  const fb = health.fallback
  if (fb) {
    const category = fb.category ? ` (${fb.category})` : ''
    out.push({
      label: `Fallback: ${fb.fallback_model.replace(/^claude-/, '')}${category}`,
      variant: 'high',
      title: [
        fallbackSummary(fb),
        fb.reason,
        `To go back to ${fb.original_model}, keep it picked, end Claude's process with the power button above once the turn is over, and send a message. Claude Code may fall back again while the flagged request is in this conversation.`,
      ]
        .filter(Boolean)
        .join('\n\n'),
    })
  }
  // A refused turn also ends as an API error, which would read as an outage.
  const refused = health.refusal && health.terminal_reason === 'api_error'
  if (health.terminal_reason && status !== 'limited' && !refused) {
    const repeated = (health.error_results ?? 0) > 1 ? ` x${health.error_results}` : ''
    out.push({ label: `Stopped: ${health.terminal_reason}${repeated}`, variant: 'critical', title: health.api_error })
  }
  if (health.model_mismatch && health.model && health.model !== fb?.fallback_model) {
    out.push({ label: `Model: ${health.model}`, variant: 'medium', title: `Requested ${health.requested_model}`, minor: true })
  }
  return out
}

export function HealthBar({
  status,
  health,
  now = new Date(),
}: {
  status: ConversationStatus | null
  health?: ChatHealth
  now?: Date
}) {
  const signals = healthSignals(status, health, now)
  const rl = liveRateLimit(health?.rate_limit, now)
  const windows = knownWindows(rl)
  if (signals.length === 0 && windows.length === 0) return null
  return (
    <div role="group" aria-label="Conversation health" className="flex min-w-0 flex-wrap items-center justify-end gap-1">
      {rl && <UsageMeter rateLimit={rl} now={now} />}
      {signals.map(s => (
        <Badge
          key={s.label}
          variant={s.variant}
          className={cn('px-1.5 py-0 text-xs whitespace-nowrap', s.minor && 'hidden sm:inline-flex')}
          title={s.title}
        >
          {s.label}
        </Badge>
      ))}
      <Popover>
        <PopoverTrigger asChild>
          <Button size="icon-xs" variant="ghost" className="text-muted-foreground pointer-coarse:size-9" aria-label="Health details">
            <Info />
          </Button>
        </PopoverTrigger>
        <PopoverContent align="end" className="max-h-(--radix-popover-content-available-height) overflow-y-auto text-xs">
          {windows.length > 0 && (
            <div className="space-y-2">
              <PopoverTitle>Usage limits</PopoverTitle>
              {windows.map(([name, w]) => (
                <div key={name} className="space-y-1">
                  <div className="flex justify-between gap-2">
                    <span>{WINDOW_NAMES[name]}</span>
                    <span className="tabular-nums">{pct(w.utilization)} used</span>
                  </div>
                  <Progress value={Math.min(w.utilization, 1) * 100} aria-label={WINDOW_NAMES[name]} className={meterTone(w.utilization)} />
                  {w.resets_at && <p className="text-muted-foreground">Resets {resetTime(w.resets_at, now)}</p>}
                </div>
              ))}
            </div>
          )}
          {signals.map(s => (
            <div key={s.label}>
              <p className="font-medium">{s.label}</p>
              {s.title && <p className="break-words whitespace-pre-wrap text-muted-foreground">{WINDOW_NAMES[s.title] ?? s.title}</p>}
            </div>
          ))}
        </PopoverContent>
      </Popover>
    </div>
  )
}
