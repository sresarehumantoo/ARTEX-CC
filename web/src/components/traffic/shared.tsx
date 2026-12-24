import { ChevronDown, ChevronUp, X } from 'lucide-react'
import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { useSearchParams } from 'react-router-dom'
import type { TrafficExchange } from '../../lib/types'
import { cn } from '../../lib/utils'
import { Button } from '../ui/button'

export function Segmented<T extends string>({ label, value, options, onChange }: {
  label: string
  value: T
  options: { value: T; label: string }[]
  onChange: (value: T) => void
}) {
  return (
    <div role="group" aria-label={label} className="flex shrink-0 rounded-md bg-muted p-0.5">
      {options.map(o => (
        <button
          key={o.value}
          type="button"
          aria-pressed={o.value === value}
          onClick={() => onChange(o.value)}
          className={cn(
            'rounded px-2 py-1 text-xs font-medium whitespace-nowrap',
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
        const nextId = rows[nextIdx].id
        setSelectedId(nextId)
        document.querySelector(`[data-row-id="${nextId}"]`)?.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
      }
    }
    document.addEventListener('keydown', handleKey)
    return () => document.removeEventListener('keydown', handleKey)
  }, [selectedId, rows, setSelectedId])
}

export function Pager({ page, totalPages, onPage }: { page: number; totalPages: number; onPage: (page: number) => void }) {
  if (totalPages <= 1) return null
  return (
    <div className="flex items-center justify-between border-t border-border px-4 py-2">
      <Button
        variant="ghost"
        size="sm"
        disabled={page === 0}
        onClick={() => onPage(page - 1)}
      >
        <ChevronUp className="mr-1 h-3 w-3 -rotate-90" /> Prev
      </Button>
      <span className="text-xs text-muted-foreground">
        Page {page + 1} of {totalPages}
      </span>
      <Button
        variant="ghost"
        size="sm"
        disabled={page >= totalPages - 1}
        onClick={() => onPage(page + 1)}
      >
        Next <ChevronDown className="ml-1 h-3 w-3 -rotate-90" />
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

export function DetailPanel({ id, onClose, height, setHeight, children }: DetailHeight & { id: string; onClose: () => void; children: ReactNode }) {
  const dragRef = useRef<{ startY: number; startH: number } | null>(null)

  const onDragStart = useCallback(
    (e: React.MouseEvent) => {
      e.preventDefault()
      dragRef.current = { startY: e.clientY, startH: height }
      const onMove = (ev: MouseEvent) => {
        if (!dragRef.current) return
        const delta = dragRef.current.startY - ev.clientY
        setHeight(Math.max(200, Math.min(800, dragRef.current.startH + delta)))
      }
      const onUp = () => {
        dragRef.current = null
        document.removeEventListener('mousemove', onMove)
        document.removeEventListener('mouseup', onUp)
      }
      document.addEventListener('mousemove', onMove)
      document.addEventListener('mouseup', onUp)
    },
    [height, setHeight],
  )

  return (
    <>
      <div
        className="h-1.5 cursor-row-resize border-t border-border bg-muted hover:bg-accent"
        onMouseDown={onDragStart}
      />
      <div style={{ height, maxHeight: '60vh' }} className="flex flex-col bg-background">
        <div className="flex items-center gap-2 border-b border-border px-4 py-1.5">
          <span className="text-xs font-medium text-muted-foreground">
            {id}
          </span>
          <div className="ml-auto flex items-center gap-1">
            <Button
              variant="ghost"
              size="sm"
              onClick={onClose}
            >
              <X className="h-3 w-3" />
            </Button>
          </div>
        </div>
        <div className="flex min-h-0 flex-1">{children}</div>
      </div>
    </>
  )
}

export function DetailSkeleton() {
  return (
    <div className="flex-1 p-4 space-y-4 animate-pulse">
      <div className="flex items-center gap-2">
        <div className="h-5 w-12 rounded bg-muted" />
        <div className="h-5 w-48 rounded bg-muted" />
      </div>
      <div className="space-y-2">
        <div className="h-3 w-full rounded bg-muted" />
        <div className="h-3 w-3/4 rounded bg-muted" />
        <div className="h-3 w-5/6 rounded bg-muted" />
      </div>
      <div className="h-24 rounded bg-muted" />
    </div>
  )
}
