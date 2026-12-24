import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { keepPreviousData, useQuery } from '@tanstack/react-query'
import { ChevronRight, Clock, Download, SearchX, X } from 'lucide-react'
import { EmptyState, ErrorNotice } from '../components/DataStates'
import { Page, PageHeader } from '../components/layout/PageHeader'
import { SearchField } from '../components/SearchField'
import { TimeAgo } from '../components/TimeAgo'
import { Badge } from '../components/ui/badge'
import { StatusBadge } from '../components/StatusBadge'
import { Button } from '../components/ui/button'
import { Select } from '../components/ui/select'
import { ActivitySkeleton } from '../components/skeletons/ActivitySkeleton'
import { freshRow, useFreshIds } from '../hooks/useFreshIds'
import { getActivity } from '../lib/api'
import { exportActivityCSV } from '../lib/export'
import { toast } from 'sonner'
import { statusMeta } from '../lib/status'
import type { Activity as ActivityType } from '../lib/types'
import { cn } from '../lib/utils'

const PAGE_SIZE = 50

function ActivityItem({ item, fresh }: { item: ActivityType; fresh: boolean }) {
  const [expanded, setExpanded] = useState(false)
  const row = 'flex w-full items-start gap-3 px-3 py-2 text-left'
  const summary = (
    <>
      <span
        aria-hidden="true"
        className={cn('mt-1.5 size-2 shrink-0 rounded-full', item.is_error ? 'bg-rose-500' : 'bg-emerald-500')}
      />
      <span className="min-w-0 flex-1">
        <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
          <span className="truncate text-sm font-medium text-foreground">{item.tool}</span>
          <StatusBadge domain="activity" value={item.kind} />
          {item.is_error && <Badge variant="critical">error</Badge>}
          {item.worker && <span className="text-xs text-muted-foreground">{item.worker}</span>}
        </span>
        <span className="mt-0.5 line-clamp-2 text-sm text-muted-foreground">{item.summary}</span>
      </span>
      <span className="flex shrink-0 items-center gap-1 text-xs whitespace-nowrap text-muted-foreground">
        {item.created_at && <TimeAgo ts={item.created_at} />}
        <ChevronRight className={cn('size-4 transition-transform duration-150', expanded && 'rotate-90', !item.detail && 'invisible')} />
      </span>
    </>
  )

  return (
    <li className={cn('border-b border-border last:border-0', fresh && freshRow)}>
      {item.detail ? (
        <button
          type="button"
          aria-expanded={expanded}
          onClick={() => setExpanded(v => !v)}
          className={cn(row, 'transition-colors duration-150 -outline-offset-2 hover:bg-muted/50')}
        >
          {summary}
        </button>
      ) : (
        <div className={row}>{summary}</div>
      )}
      {expanded && item.detail && (
        <pre className="mr-3 mb-3 ml-8 max-h-96 overflow-auto rounded-md bg-muted p-3 text-xs break-words whitespace-pre-wrap text-foreground">
          {item.detail}
        </pre>
      )}
    </li>
  )
}

export default function Activity() {
  const [searchParams, setSearchParams] = useSearchParams()
  const [limit, setLimit] = useState(PAGE_SIZE)
  const [kindFilter, setKindFilter] = useState(() => searchParams.get('kind') ?? '')
  const [errorsOnly, setErrorsOnly] = useState(() => searchParams.get('errors') === 'true')
  const [toolFilter, setToolFilter] = useState(() => searchParams.get('tool') ?? '')
  const [searchText, setSearchText] = useState(() => searchParams.get('q') ?? '')
  const [seenId, setSeenId] = useState<number | null>(null)
  const listTop = useRef<HTMLDivElement>(null)
  const [topVisible, setTopVisible] = useState(true)

  const { data, isLoading, isPlaceholderData, isError, error, refetch } = useQuery({
    queryKey: ['activity', limit, kindFilter],
    queryFn: () =>
      getActivity({
        limit: String(limit),
        kind: kindFilter || undefined,
      }),
    refetchInterval: 10_000,
    placeholderData: keepPreviousData,
  })

  const fresh = useFreshIds(
    useMemo(() => (isPlaceholderData ? undefined : data?.map(a => a.id)), [data, isPlaceholderData]),
    `${limit} ${kindFilter}`,
  )

  // Once the top of the list scrolls away, count what arrives above it.
  const hasData = !!data
  useEffect(() => {
    const el = listTop.current
    if (!el) return
    const io = new IntersectionObserver(([entry]) => setTopVisible(entry.isIntersecting))
    io.observe(el)
    return () => io.disconnect()
  }, [hasData])

  const newestId = data?.[0]?.id ?? 0
  if (topVisible && newestId !== seenId) setSeenId(newestId)

  useEffect(() => {
    const timer = setTimeout(() => {
      const next = new URLSearchParams()
      if (kindFilter) next.set('kind', kindFilter)
      if (errorsOnly) next.set('errors', 'true')
      if (toolFilter) next.set('tool', toolFilter)
      if (searchText) next.set('q', searchText)
      setSearchParams(next, { replace: true })
    }, 300)
    return () => clearTimeout(timer)
  }, [kindFilter, errorsOnly, toolFilter, searchText, setSearchParams])

  const newCount = topVisible ? 0 : (data ?? []).filter(a => a.id > (seenId ?? 0)).length

  const clearFilters = useCallback(() => {
    setKindFilter('')
    setErrorsOnly(false)
    setToolFilter('')
    setSearchText('')
    setSearchParams({}, { replace: true })
  }, [setSearchParams])

  const uniqueKinds = useMemo(() => {
    if (!data) return []
    const kinds = new Set(data.map(a => a.kind))
    return Array.from(kinds).sort()
  }, [data])

  const uniqueTools = useMemo(() => {
    if (!data) return []
    const tools = new Set(data.map(a => a.tool).filter(Boolean))
    return Array.from(tools).sort()
  }, [data])

  const kindCounts = useMemo(() => {
    if (!data) return {} as Record<string, number>
    const counts: Record<string, number> = {}
    for (const a of data) {
      counts[a.kind] = (counts[a.kind] ?? 0) + 1
    }
    return counts
  }, [data])

  const filtered = useMemo(() => {
    if (!data) return []
    let items = data
    if (errorsOnly) {
      items = items.filter(a => a.is_error)
    }
    if (toolFilter) {
      items = items.filter(a => a.tool === toolFilter)
    }
    if (searchText) {
      const q = searchText.toLowerCase()
      items = items.filter(
        a =>
          (a.summary ?? '').toLowerCase().includes(q) ||
          (a.tool ?? '').toLowerCase().includes(q) ||
          (a.worker ?? '').toLowerCase().includes(q),
      )
    }
    return items
  }, [data, errorsOnly, toolFilter, searchText])

  const hasFilters = kindFilter || errorsOnly || toolFilter || searchText

  return (
    <Page>
      <PageHeader
        title="Activity"
        status={
          hasData && !isError && (
            <span className="flex items-center gap-1.5 text-xs text-muted-foreground" title="Refreshes every 10 seconds">
              <span aria-hidden="true" className="size-2 rounded-full bg-emerald-500" />
              Live
            </span>
          )
        }
        actions={
          <Button
            variant="outline"
            size="sm"
            disabled={!filtered.length}
            onClick={() => {
              exportActivityCSV(filtered)
              toast.success('Activity exported')
            }}
          >
            <Download /> Export CSV
          </Button>
        }
      />

      <div className="flex flex-wrap items-center gap-2">
        <SearchField value={searchText} onChange={setSearchText} placeholder="Search summary, tool, worker..." />
        <Select value={kindFilter} onChange={e => setKindFilter(e.target.value)} aria-label="Kind">
          <option value="">All kinds</option>
          {[...new Set([...uniqueKinds, kindFilter])].filter(Boolean).map(k => (
            <option key={k} value={k}>
              {statusMeta('activity', k).label}
              {!kindFilter && ` (${kindCounts[k]})`}
            </option>
          ))}
        </Select>
        <Select value={toolFilter} onChange={e => setToolFilter(e.target.value)} aria-label="Tool">
          <option value="">All tools</option>
          {uniqueTools.map(t => (
            <option key={t} value={t}>
              {t}
            </option>
          ))}
        </Select>
        <Button
          variant={errorsOnly ? 'secondary' : 'outline'}
          aria-pressed={errorsOnly}
          onClick={() => setErrorsOnly(v => !v)}
          className={cn(errorsOnly && 'ring-1 ring-foreground/40')}
        >
          Errors only
        </Button>
        {hasFilters && (
          <Button variant="ghost" size="sm" onClick={clearFilters}>
            <X /> Clear filters
          </Button>
        )}
      </div>

      {isLoading && <ActivitySkeleton />}

      {isError && <ErrorNotice what="activity" error={error} stale={!!data} onRetry={() => refetch()} />}

      {data && (
        <div className="space-y-2">
          <div ref={listTop} className="h-px" />
          <p className="text-xs tabular-nums text-muted-foreground">
            {filtered.length === data.length ? `Latest ${data.length} entries` : `${filtered.length} of the latest ${data.length} entries`}
          </p>
          {newCount > 0 && (
            <div className="pointer-events-none sticky top-2 z-10 flex h-0 justify-center">
              <Button
                size="sm"
                className="pointer-events-auto animate-in shadow-md duration-150 fade-in slide-in-from-top-2"
                onClick={() => listTop.current?.scrollIntoView({ block: 'center' })}
              >
                {newCount} new
              </Button>
            </div>
          )}
          {filtered.length === 0 ? (
            hasFilters ? (
              <EmptyState
                icon={SearchX}
                title="No activity matches these filters"
                description={`Filters look at the latest ${limit} entries.`}
                className="border"
                action={
                  <Button variant="outline" size="sm" onClick={clearFilters}>
                    Clear filters
                  </Button>
                }
              />
            ) : (
              <EmptyState
                icon={Clock}
                title="No activity yet"
                description="Tool calls by agents appear here as they happen."
                className="border"
              />
            )
          ) : (
            <ul className={cn('rounded-lg border border-border bg-card transition-opacity duration-150', isPlaceholderData && 'opacity-60')}>
              {filtered.map(item => (
                <ActivityItem key={item.id} item={item} fresh={fresh.has(item.id)} />
              ))}
            </ul>
          )}
          {data.length >= limit && (
            <div className="text-center">
              <Button variant="outline" size="sm" onClick={() => setLimit(prev => prev + PAGE_SIZE)}>
                Load more
              </Button>
            </div>
          )}
        </div>
      )}
    </Page>
  )
}
