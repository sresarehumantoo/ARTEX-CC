import { memo, type ReactNode } from 'react'
import { Handle, Position, type NodeProps } from '@xyflow/react'
import { Check } from 'lucide-react'
import type { GraphNode } from '../../lib/types'
import { cn } from '../../lib/utils'
import { StatusBadge } from '../StatusBadge'
import { KINDS, badgeOf, isSettled, nodeText, toneOf } from './kinds'

export function CardFrame({ className, icon, meta, text }: { className: string; icon: ReactNode; meta: ReactNode; text: string }) {
  return (
    <>
      <Handle type="target" position={Position.Left} />
      <div className={cn('graph-card', className)}>
        <div className="graph-card-mark">{icon}</div>
        <div className="graph-card-body">
          <div className="graph-card-meta">{meta}</div>
          <p className="graph-card-text">{text}</p>
        </div>
      </div>
      <Handle type="source" position={Position.Right} />
    </>
  )
}

export const NodeCard = memo(function NodeCard({ data }: NodeProps & { data: GraphNode }) {
  const live = data.kind === 'intent' && data.state === 'running'
  const met = data.kind === 'goal' && (data.state === 'met' || data.state === 'proven')
  const Icon = met ? Check : KINDS[data.kind].icon
  const badge = badgeOf(data)
  return (
    <CardFrame
      className={cn(
        `tone-${toneOf(data)}`,
        (live || met || data.kind === 'finding') && 'is-solid',
        live && 'is-live',
        isSettled(data) && 'is-settled',
        data.kind === 'intent' && data.state === 'open' && 'is-open',
      )}
      icon={<Icon />}
      meta={(
        <>
          <span className="tabular-nums">#{data.id}</span>
          {badge && <StatusBadge {...badge} className="px-1.5 py-0 text-[11px]" />}
        </>
      )}
      text={nodeText(data)}
    />
  )
})

export function NodePreview({ node }: { node: GraphNode }) {
  const badge = badgeOf(node)
  const summary = node.kind === 'finding' && typeof node.payload.summary === 'string' ? node.payload.summary : null
  return (
    <div className="pointer-events-none w-max max-w-72 rounded-lg border border-border bg-popover px-3 py-2 text-xs text-popover-foreground shadow-lg animate-in fade-in duration-100">
      <div className="mb-1 flex items-center gap-2 text-muted-foreground">
        <span>{KINDS[node.kind].label} #{node.id}</span>
        {badge && <StatusBadge {...badge} className="px-1.5 py-0 text-[11px]" />}
      </div>
      <p className="line-clamp-6 text-sm leading-snug break-words">{nodeText(node)}</p>
      {summary && <p className="mt-1 line-clamp-4 leading-snug text-muted-foreground">{summary}</p>}
    </div>
  )
}
