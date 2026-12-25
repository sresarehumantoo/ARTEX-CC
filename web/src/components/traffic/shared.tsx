import { ChevronLeft, ChevronRight, X } from 'lucide-react'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { useSearchParams } from 'react-router-dom'
import type { TrafficExchange } from '../../lib/types'
import { cn } from '../../lib/utils'
import { Button } from '../ui/button'
import { Skeleton } from '../ui/skeleton'

const MIN_DETAIL_HEIGHT = 200
const MAX_DETAIL_HEIGHT = 800
const RESIZE_STEP = 40

const clampHeight = (h: number) => Math.max(MIN_DETAIL_HEIGHT, Math.min(MAX_DETAIL_HEIGHT, h))

export function Segmented<T extends string>({ label, value, options, onChange }: {
  label: string
  value: T
  options: { value: T; label: string }[]
  onChange: (value: T) => void
}) {
  return (
    <div role="group" aria-label={label} className="flex shrink-0 rounded-lg bg-muted p-0.5">
      {options.map(o => (
        <button
          key={o.value}
          type="button"
          aria-pressed={o.value === value}
          onClick={() => onChange(o.value)}
          className={cn(
            'h-7 rounded-md px-2.5 text-xs font-medium whitespace-nowrap transition-colors duration-150 pointer-coarse:h-9',
            o.value === value ? 'bg-background text-foreground shadow-sm' : 'text-muted-foreground hover:text-foreground',
          )}
        >
          {o.label}
        </button>
      ))}
    </div>
  )
}

export function TrafficViewToggle({ view }: { view: 'http' | 'tcp' }) {
  const [, setSearchParams] = useSearchParams()
  return (
    <Segmented
      label="Traffic view"
      value={view}
      options={[{ value: 'http', label: 'HTTP' }, { value: 'tcp', label: 'TCP streams' }]}
      onChange={v => setSearchParams(v === 'tcp' ? { view: 'tcp' } : {}, { replace: true })}
    />
  )
}

export function useDebounced<T>(value: T, ms = 300): T {
  const [debounced, setDebounced] = useState(value)
  useEffect(() => {
    const timer = setTimeout(() => setDebounced(value), ms)
    return () => clearTimeout(timer)
  }, [value, ms])
  return debounced
}

export function useRowKeys(rows: { id: string }[], selectedId: string | null, setSelectedId: (id: string | null) => void) {
  useEffect(() => {
    function handleKey(e: KeyboardEvent) {
      if (e.defaultPrevented) return
      const tag = (e.target as HTMLElement).tagName
      if (tag === 'INPUT' || tag === 'TEXTAREA' || tag === 'SELECT') return
      if (e.key === 'Escape' && selectedId !== null) {
        setSelectedId(null)
        return
      }
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        if (rows.length === 0) return
        e.preventDefault()
        const currentIdx = selectedId !== null ? rows.findIndex(r => r.id === selectedId) : -1
        let nextIdx: number
        if (e.key === 'ArrowDown') {
          nextIdx = currentIdx < rows.length - 1 ? currentIdx + 1 : currentIdx
        } else {
          nextIdx = currentIdx > 0 ? currentIdx - 1 : 0
        }
        setSelectedId(rows[nextIdx].id)
      }
    }
    document.addEventListener('keydown', handleKey)
    return () => document.removeEventListener('keydown', handleKey)
  }, [selectedId, rows, setSelectedId])

  useEffect(() => {
    if (selectedId) document.querySelector(`[data-row-id="${CSS.escape(selectedId)}"]`)?.scrollIntoView({ block: 'nearest' })
  }, [selectedId])
}

export function Pager({ page, totalPages, onPage }: { page: number; totalPages: number; onPage: (page: number) => void }) {
  if (totalPages <= 1) return null
  return (
    <div className="flex items-center justify-between border-t border-border px-3 py-1.5 md:px-6">
      <Button variant="ghost" size="sm" disabled={page === 0} onClick={() => onPage(page - 1)}>
        <ChevronLeft /> Prev
      </Button>
      <span className="text-xs tabular-nums text-muted-foreground">
        Page {page + 1} of {totalPages}
      </span>
      <Button variant="ghost" size="sm" disabled={page >= totalPages - 1} onClick={() => onPage(page + 1)}>
        Next <ChevronRight />
      </Button>
    </div>
  )
}

export function TagLabel({ row }: { row: Pick<TrafficExchange, 'identity' | 'tag_valid'> }) {
  if (row.tag_valid === undefined) return null
  if (!row.tag_valid) {
    return <span className="text-rose-700 dark:text-rose-400" title="The tag's MAC did not verify">invalid</span>
  }
  return <span title="Claimed by the client process, not verified">{row.identity}</span>
}

// The page keeps the height, so that it outlives a closed panel.
export interface DetailHeight {
  height: number
  setHeight: (height: number) => void
}

export function DetailPanel({ id, label, toolbar, onClose, height, setHeight, children }: DetailHeight & {
  id: string
  label: string
  toolbar?: ReactNode
  onClose: () => void
  children: ReactNode
}) {
  const dragRef = useRef<{ startY: number; startH: number } | null>(null)

  return (
    <section
      aria-label={label}
      style={{ height }}
      className="flex max-h-[65%] shrink-0 animate-in flex-col bg-background duration-200 ease-out fade-in slide-in-from-bottom-4"
    >
      <div
        role="separator"
        aria-orientation="horizontal"
        aria-label="Resize details"
        aria-valuenow={height}
        aria-valuemin={MIN_DETAIL_HEIGHT}
        aria-valuemax={MAX_DETAIL_HEIGHT}
        tabIndex={0}
        className="group/resize flex h-2.5 shrink-0 cursor-row-resize touch-none items-center justify-center border-t border-border bg-muted -outline-offset-2 hover:bg-accent"
        onPointerDown={e => {
          e.currentTarget.setPointerCapture(e.pointerId)
          dragRef.current = { startY: e.clientY, startH: height }
        }}
        onPointerMove={e => {
          if (dragRef.current) setHeight(clampHeight(dragRef.current.startH + dragRef.current.startY - e.clientY))
        }}
        onLostPointerCapture={() => {
          dragRef.current = null
        }}
        onKeyDown={e => {
          if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return
          e.preventDefault()
          setHeight(clampHeight(height + (e.key === 'ArrowUp' ? RESIZE_STEP : -RESIZE_STEP)))
        }}
      >
        <span aria-hidden="true" className="h-0.5 w-8 rounded-full bg-muted-foreground/40 group-hover/resize:bg-muted-foreground" />
      </div>
      <div className="flex items-center gap-2 border-b border-border px-3 py-1 md:px-6">
        {toolbar}
        <span className={cn('min-w-0 truncate font-mono text-xs text-muted-foreground', toolbar && 'max-md:hidden')}>{id}</span>
        <Button variant="ghost" size="icon-sm" className="ml-auto" aria-label="Close details" onClick={onClose}>
          <X />
        </Button>
      </div>
      {children}
    </section>
  )
}

export function DetailSkeleton({ label }: { label: string }) {
  return (
    <div role="status" aria-label={label} className="grid flex-1 gap-6 px-3 py-3 md:grid-cols-2 md:px-6">
      {[0, 1].map(i => (
        <div key={i} className={cn('space-y-2.5', i === 1 && 'max-md:hidden')}>
          <Skeleton className="h-3.5 w-1/3" />
          <Skeleton className="h-3.5 w-3/4" />
          <Skeleton className="h-3.5 w-1/2" />
          <Skeleton className="h-3.5 w-2/3" />
        </div>
      ))}
    </div>
  )
}
