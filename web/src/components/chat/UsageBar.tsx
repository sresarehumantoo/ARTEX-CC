import { Coins } from 'lucide-react'
import type { ChatUsage } from '../../lib/chat-types'
import { Button } from '../ui/button'
import { Popover, PopoverContent, PopoverTitle, PopoverTrigger } from '../ui/popover'
import { formatDuration } from './duration'

function tokens(n: number) {
  return n >= 1000 ? `${(n / 1000).toFixed(1)}k` : String(n)
}

export function UsageBar({ usage }: { usage: ChatUsage | null }) {
  if (!usage) return null
  const cached = (usage.cache_read_tokens ?? 0) + (usage.cache_creation_tokens ?? 0)
  const turns = usage.num_turns ?? 0
  const io = [
    usage.input_tokens > 0 && `${tokens(usage.input_tokens)} in`,
    usage.output_tokens > 0 && `${tokens(usage.output_tokens)} out`,
  ].filter(Boolean)
  const parts = [
    io.join(' / '),
    cached > 0 && `${tokens(cached)} cached`,
    usage.cost_usd ? `$${usage.cost_usd.toFixed(2)}` : '',
    usage.duration_ms ? formatDuration(usage.duration_ms) : '',
    turns > 0 && `${turns} ${turns === 1 ? 'turn' : 'turns'}`,
  ].filter(Boolean)
  if (parts.length === 0) return null
  const details: [string, string][] = [
    ['Tokens in', usage.input_tokens.toLocaleString()],
    ['Tokens out', usage.output_tokens.toLocaleString()],
    ['Cache read', (usage.cache_read_tokens ?? 0).toLocaleString()],
    ['Cache written', (usage.cache_creation_tokens ?? 0).toLocaleString()],
    ['Time', usage.duration_ms ? formatDuration(usage.duration_ms) : ''],
    ['Model turns', turns > 0 ? String(turns) : ''],
    ['Session cost', usage.cost_usd ? `$${usage.cost_usd.toFixed(2)}` : ''],
  ]
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button size="xs" variant="ghost" className="min-w-0 shrink font-normal text-muted-foreground pointer-coarse:h-9" aria-label="Usage of the last turn">
          <Coins className="sm:hidden" />
          <span className="hidden truncate tabular-nums sm:inline">{parts.join(' · ')}</span>
        </Button>
      </PopoverTrigger>
      <PopoverContent align="end" className="w-56">
        <PopoverTitle>Last turn</PopoverTitle>
        <dl className="grid grid-cols-[1fr_auto] gap-x-4 gap-y-1 text-xs">
          {details
            .filter(([, value]) => value && value !== '0')
            .map(([name, value]) => (
              <div key={name} className="contents">
                <dt className="text-muted-foreground">{name}</dt>
                <dd className="text-right tabular-nums">{value}</dd>
              </div>
            ))}
        </dl>
      </PopoverContent>
    </Popover>
  )
}
