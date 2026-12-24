import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ArrowDown, ChevronRight, Pause, Play, ScrollText, SearchX, Trash2 } from 'lucide-react'
import { EmptyState } from '../components/DataStates'
import { PageHeader } from '../components/layout/PageHeader'
import { SearchField } from '../components/SearchField'
import { Button } from '../components/ui/button'
import { Select } from '../components/ui/select'
import { toneClasses } from '../lib/status'
import { cn } from '../lib/utils'

interface LogEntry {
  seq: number
  level: 'debug' | 'info' | 'warn' | 'error'
  time: string
  message: string
  attrs: Record<string, unknown> | null
}

const LEVELS = ['debug', 'info', 'warn', 'error'] as const
const MAX_ENTRIES = 2000
const INITIAL_DELAY = 1000
const MAX_DELAY = 30000
const STICK_THRESHOLD = 48

const LEVEL_STYLES: Record<string, string> = {
  debug: toneClasses.neutral,
  info: toneClasses.blue,
  warn: toneClasses.amber,
  error: toneClasses.red,
}

function rank(level: string) {
  return Math.max(0, LEVELS.indexOf(level as (typeof LEVELS)[number]))
}

function formatTime(iso: string) {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  const p = (n: number, w = 2) => String(n).padStart(w, '0')
  return `${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}.${p(d.getMilliseconds(), 3)}`
}

function formatValue(v: unknown) {
  return typeof v === 'string' ? v : JSON.stringify(v)
}

function LogLine({ entry }: { entry: LogEntry }) {
  const [open, setOpen] = useState(false)
  const attrs = entry.attrs ? Object.entries(entry.attrs) : []
  const hasAttrs = attrs.length > 0

  return (
    <div className="px-3 py-0.5 hover:bg-muted/50">
      <div className="flex flex-wrap items-start gap-x-2 sm:flex-nowrap">
        <button
          type="button"
          disabled={!hasAttrs}
          aria-label={open ? 'Collapse attributes' : 'Expand attributes'}
          aria-expanded={open}
          onClick={() => setOpen(v => !v)}
          className={cn('mt-0.5 size-4 shrink-0 rounded text-muted-foreground hover:text-foreground', !hasAttrs && 'invisible')}
        >
          <ChevronRight className={cn('size-4 transition-transform duration-150', open && 'rotate-90')} />
        </button>
        <span className="shrink-0 text-muted-foreground">{formatTime(entry.time)}</span>
        <span className={cn('w-12 shrink-0 rounded px-1.5 text-center text-xs leading-5 uppercase', LEVEL_STYLES[entry.level])}>
          {entry.level}
        </span>
        <span className="min-w-0 break-words whitespace-pre-wrap text-foreground max-sm:basis-full max-sm:pl-6 sm:flex-1">
          {entry.message}
          {!open && hasAttrs && (
            <span className="ml-2 text-muted-foreground max-sm:line-clamp-2 max-sm:ml-0">
              {attrs.map(([k, v]) => `${k}=${formatValue(v)}`).join(' ')}
            </span>
          )}
        </span>
      </div>
      {open && hasAttrs && (
        <div className="my-1 ml-6 grid grid-cols-[auto_1fr] gap-x-3 text-xs sm:ml-[7.5rem]">
          {attrs.map(([k, v]) => (
            <div key={k} className="contents">
              <span className="text-blue-700 dark:text-blue-400">{k}</span>
              <span className="break-all whitespace-pre-wrap text-foreground">{formatValue(v)}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

export default function Logs() {
  const [entries, setEntries] = useState<LogEntry[]>([])
  const [level, setLevel] = useState<string>('debug')
  const [search, setSearch] = useState('')
  const [paused, setPaused] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const lastSeq = useRef(0)
  const scroller = useRef<HTMLDivElement>(null)
  const stick = useRef(true)
  const [atEnd, setAtEnd] = useState(true)

  const append = useCallback((incoming: LogEntry[]) => {
    if (incoming.length === 0) return
    setEntries(prev => {
      const seen = new Set(prev.map(e => e.seq))
      const fresh = incoming.filter(e => !seen.has(e.seq))
      if (fresh.length === 0) return prev
      return [...prev, ...fresh].slice(-MAX_ENTRIES)
    })
  }, [])

  useEffect(() => {
    if (paused) return

    let disposed = false
    let es: EventSource | null = null
    let timer: ReturnType<typeof setTimeout> | null = null
    let delay = INITIAL_DELAY

    function connect() {
      es = new EventSource(`/api/logs/stream?after=${lastSeq.current}`)
      es.onopen = () => {
        delay = INITIAL_DELAY
        setError(null)
      }
      es.onmessage = (e: MessageEvent<string>) => {
        try {
          const entry = JSON.parse(e.data) as LogEntry
          if (entry.seq > lastSeq.current) lastSeq.current = entry.seq
          append([entry])
        } catch {
          return
        }
      }
      es.onerror = () => {
        es?.close()
        if (disposed) return
        setError('Connection lost, reconnecting')
        timer = setTimeout(connect, delay)
        delay = Math.min(delay * 2, MAX_DELAY)
      }
    }

    connect()
    return () => {
      disposed = true
      es?.close()
      if (timer !== null) clearTimeout(timer)
    }
  }, [paused, append])

  const visible = useMemo(() => {
    const min = rank(level)
    const q = search.trim().toLowerCase()
    return entries.filter(e => {
      if (rank(e.level) < min) return false
      if (!q) return true
      return e.message.toLowerCase().includes(q) || JSON.stringify(e.attrs ?? {}).toLowerCase().includes(q)
    })
  }, [entries, level, search])

  useLayoutEffect(() => {
    const el = scroller.current
    if (el && stick.current && !paused) el.scrollTop = el.scrollHeight
  }, [visible, paused])

  const onScroll = () => {
    const el = scroller.current
    if (!el) return
    stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < STICK_THRESHOLD
    setAtEnd(stick.current)
  }

  const clear = () => {
    setEntries([])
  }

  const filtered = level !== 'debug' || search !== ''

  return (
    <div className="flex h-full flex-col gap-3 p-3 md:p-6">
      <PageHeader
        title="Logs"
        status={
          <span role="status" className="text-xs text-muted-foreground">
            {paused ? 'Paused' : error}
          </span>
        }
        actions={
          <>
            <Button variant="outline" size="sm" onClick={() => setPaused(v => !v)}>
              {paused ? <Play /> : <Pause />}
              {paused ? 'Resume' : 'Pause'}
            </Button>
            <Button variant="outline" size="sm" onClick={clear} disabled={entries.length === 0}>
              <Trash2 /> Clear
            </Button>
          </>
        }
      />
      <div className="flex flex-wrap items-center gap-2">
        <SearchField value={search} onChange={setSearch} placeholder="Search logs" />
        <Select value={level} onChange={e => setLevel(e.target.value)} aria-label="Minimum level">
          <option value="debug">All levels</option>
          <option value="info">Info and above</option>
          <option value="warn">Warn and above</option>
          <option value="error">Error only</option>
        </Select>
        <span className="text-xs tabular-nums text-muted-foreground">
          {filtered ? `${visible.length} of ${entries.length} lines` : `${entries.length} lines`}
        </span>
      </div>

      <div className="relative min-h-0 flex-1 overflow-hidden rounded-lg border border-border bg-card">
        <div ref={scroller} onScroll={onScroll} className="h-full overflow-y-auto py-2 font-mono text-[13px] leading-5">
          {visible.length > 0 ? (
            visible.map(e => <LogLine key={e.seq} entry={e} />)
          ) : entries.length > 0 ? (
            <EmptyState
              icon={SearchX}
              title="No lines match these filters"
              className="font-sans"
              action={
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setSearch('')
                    setLevel('debug')
                  }}
                >
                  Clear filters
                </Button>
              }
            />
          ) : (
            <EmptyState
              icon={ScrollText}
              title={paused ? 'Paused' : error ? 'Not connected' : 'Waiting for log output'}
              description={
                paused
                  ? 'Resume to load new lines.'
                  : error
                    ? 'The log stream dropped. Check that the ARTEX server is running; this page keeps retrying.'
                    : 'New server log lines appear here as they are written.'
              }
              className="font-sans"
            />
          )}
        </div>
        {!atEnd && visible.length > 0 && (
          <Button
            size="sm"
            variant="secondary"
            className="absolute right-4 bottom-3 animate-in shadow-md duration-150 fade-in"
            onClick={() => {
              const el = scroller.current
              if (el) el.scrollTop = el.scrollHeight
            }}
          >
            <ArrowDown /> Latest
          </Button>
        )}
      </div>
    </div>
  )
}
