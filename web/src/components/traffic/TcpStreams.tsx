import { ChevronFirst, ChevronLast, ChevronLeft, ChevronRight, Clipboard, Network, Scissors, X } from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { toast } from 'sonner'
import { type StreamDirection, useTCPStream, useTCPStreamData, useTCPStreams } from '../../hooks/useTraffic'
import { hexColumns, hexDump, textDump } from '../../lib/bytes'
import type { TCPStreamDetail } from '../../lib/types'
import { cn, formatBytes, formatHostPort, relativeTime } from '../../lib/utils'
import { TableSkeleton } from '../skeletons/TableSkeleton'
import { Badge } from '../ui/badge'
import { Button } from '../ui/button'
import { Input } from '../ui/input'
import { Select } from '../ui/select'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../ui/table'
import { type DetailHeight, DetailPanel, DetailSkeleton, Pager, Segmented, TagLabel, TrafficViewToggle, useDebounced, useRowKeys } from './shared'

const PAGE_SIZE = 50

// One chunk is fetched and rendered at a time, so a stream of megabytes opens
// as fast as a short one.
const CHUNK = 32 * 1024

type Mode = 'text' | 'hex'

export function TcpStreams(detailHeight: DetailHeight) {
  const [searchParams, setSearchParams] = useSearchParams()
  const [host, setHost] = useState(searchParams.get('host') ?? '')
  const [port, setPort] = useState(searchParams.get('port') ?? '')
  const [identity, setIdentity] = useState(searchParams.get('identity') ?? '')
  const [tag, setTag] = useState(searchParams.get('tag') ?? '')
  const [page, setPage] = useState(0)
  const [selectedId, setSelectedId] = useState<string | null>(searchParams.get('selected'))
  const [mode, setMode] = useState<Mode>('text')

  const filters = {
    host: useDebounced(host),
    port: useDebounced(port),
    identity: useDebounced(identity),
    tag,
  }

  useEffect(() => {
    const timer = setTimeout(() => {
      const params = new URLSearchParams({ view: 'tcp' })
      if (host) params.set('host', host)
      if (port) params.set('port', port)
      if (identity) params.set('identity', identity)
      if (tag) params.set('tag', tag)
      if (selectedId) params.set('selected', selectedId)
      setSearchParams(params, { replace: true })
    }, 300)
    return () => clearTimeout(timer)
  }, [host, port, identity, tag, selectedId, setSearchParams])

  useEffect(() => {
    setPage(0)
  }, [filters.host, filters.port, filters.identity, tag])

  const { data, isLoading, error, refetch } = useTCPStreams({ ...filters, page, size: PAGE_SIZE })
  const { data: detail, error: detailError } = useTCPStream(selectedId)

  const rows = data?.rows ?? []
  const total = data?.total ?? 0
  useRowKeys(rows, selectedId, setSelectedId)

  const hasFilters = host || port || identity || tag
  const clearFilters = () => {
    setHost('')
    setPort('')
    setIdentity('')
    setTag('')
  }

  if (error) {
    return (
      <div className="flex h-96 items-center justify-center">
        <div className="rounded-lg border border-rose-200 dark:border-rose-800/50 bg-rose-50 dark:bg-rose-900/20 p-4">
          <p className="text-sm text-rose-600 dark:text-rose-400">Failed to load TCP streams: {error.message}</p>
          <button
            type="button"
            onClick={() => refetch()}
            className="mt-2 text-xs font-medium text-rose-700 hover:text-rose-900 dark:text-rose-400 dark:hover:text-rose-300"
          >
            Try again
          </button>
        </div>
      </div>
    )
  }

  return (
    <div className="flex h-full flex-col">
      <div className="flex flex-wrap items-center gap-2 md:gap-3 border-b border-border px-3 md:px-4 py-2">
        <TrafficViewToggle view="tcp" />
        <Input placeholder="Host..." value={host} onChange={e => setHost(e.target.value)} className="w-full sm:w-44" />
        <Input placeholder="Port" value={port} onChange={e => setPort(e.target.value)} className="w-20" type="number" />
        <Input
          placeholder="Tag label..."
          value={identity}
          onChange={e => setIdentity(e.target.value)}
          className="w-32"
          title="Attribution tag label (claimed by the client)"
        />
        <Select value={tag} onChange={e => setTag(e.target.value)} className="w-28" aria-label="Tag">
          <option value="">Tag</option>
          <option value="valid">Valid</option>
          <option value="invalid">Invalid</option>
          <option value="untagged">Untagged</option>
        </Select>
        {hasFilters && (
          <Button variant="ghost" size="sm" onClick={clearFilters}>
            <X className="mr-1 h-3 w-3" /> Clear
          </Button>
        )}
        <div className="ml-auto text-xs text-muted-foreground">
          {total > 0 && `${page * PAGE_SIZE + 1}-${Math.min((page + 1) * PAGE_SIZE, total)} of ${total}`}
        </div>
      </div>

      <div className="min-h-0 flex-1 overflow-auto">
        {isLoading ? (
          <div className="p-3 md:p-4"><TableSkeleton columns={6} rows={12} /></div>
        ) : rows.length === 0 ? (
          <div className="flex h-64 flex-col items-center justify-center gap-2 px-4 text-center text-muted-foreground">
            <Network className="h-10 w-10 text-muted-foreground dark:text-slate-600" />
            <p className="text-lg">No TCP streams recorded</p>
            <p className="text-sm">
              {hasFilters
                ? 'Try adjusting your filters'
                : 'Streams sent through the SOCKS5 listener (serve --socks5) appear once their connection closes'}
            </p>
          </div>
        ) : (
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>Started</TableHead>
                <TableHead>Host</TableHead>
                <TableHead className="hidden sm:table-cell">Port</TableHead>
                <TableHead className="hidden sm:table-cell">Tag</TableHead>
                <TableHead className="text-right">Sent</TableHead>
                <TableHead className="text-right">Received</TableHead>
                <TableHead className="px-0 sm:px-2"><span className="sr-only">Truncated</span></TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {rows.map(row => (
                <TableRow
                  key={row.id}
                  data-row-id={row.id}
                  className={cn('cursor-pointer leading-tight', selectedId === row.id && 'bg-accent')}
                  onClick={() => setSelectedId(selectedId === row.id ? null : row.id)}
                >
                  <TableCell className="whitespace-nowrap text-muted-foreground" title={new Date(row.started_at).toLocaleString()}>
                    {relativeTime(row.started_at)}
                  </TableCell>
                  <TableCell className="max-w-[100px] sm:max-w-[240px] truncate font-mono text-foreground" title={row.host}>
                    {row.host}
                    <span className="block text-xs text-muted-foreground sm:hidden">port {row.port}</span>
                  </TableCell>
                  <TableCell className="hidden sm:table-cell font-mono tabular-nums text-muted-foreground">{row.port}</TableCell>
                  <TableCell className="hidden sm:table-cell max-w-[140px] truncate font-mono text-muted-foreground">
                    <TagLabel row={row} />
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-right font-mono tabular-nums text-muted-foreground">
                    {formatBytes(row.c2s_bytes)}
                  </TableCell>
                  <TableCell className="whitespace-nowrap text-right font-mono tabular-nums text-muted-foreground">
                    {formatBytes(row.s2c_bytes)}
                  </TableCell>
                  <TableCell className="w-0 px-0 sm:px-2">
                    {row.truncated && (
                      <Badge variant="medium" className="px-1 py-0 sm:px-1.5" title="Not every byte was kept">
                        <Scissors className="h-3 w-3 sm:hidden" />
                        <span className="sr-only sm:not-sr-only">truncated</span>
                      </Badge>
                    )}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        )}
      </div>

      <Pager page={page} totalPages={Math.ceil(total / PAGE_SIZE)} onPage={setPage} />

      {selectedId !== null && (
        <DetailPanel id={selectedId} onClose={() => setSelectedId(null)} {...detailHeight}>
          {detailError ? (
            <p className="p-4 text-sm text-destructive">Could not load this stream: {detailError.message}</p>
          ) : !detail ? (
            <DetailSkeleton />
          ) : (
            <div key={detail.id} className="flex min-w-0 flex-1 flex-col">
              <div className="flex items-center gap-2 border-b border-border px-3 py-1 text-xs text-muted-foreground">
                <div className="min-w-0 flex-1">
                  <span className="break-all font-mono text-foreground">{formatHostPort(detail.host, detail.port)}</span>
                  {' '}{new Date(detail.started_at).toLocaleString()}, open for {(detail.duration_ms / 1000).toFixed(1)} s
                  {detail.client_addr && <>, from <span className="font-mono">{detail.client_addr}</span></>}
                  {detail.tag_valid !== undefined && <>, tag <span className="font-mono"><TagLabel row={detail} /></span></>}
                </div>
                <Segmented
                  label="Show as"
                  value={mode}
                  options={[{ value: 'text', label: 'Text' }, { value: 'hex', label: 'Hex' }]}
                  onChange={setMode}
                />
              </div>
              <div className="flex min-h-0 flex-1 flex-col overflow-y-auto md:flex-row md:overflow-hidden">
                <StreamPanel stream={detail} direction="c2s" mode={mode} />
                <div className="h-px w-full shrink-0 bg-border md:h-auto md:w-px" />
                <StreamPanel stream={detail} direction="s2c" mode={mode} />
              </div>
            </div>
          )}
        </DetailPanel>
      )}
    </div>
  )
}

function StreamPanel({ stream, direction, mode }: { stream: TCPStreamDetail; direction: StreamDirection; mode: Mode }) {
  const label = direction === 'c2s' ? 'Client to server' : 'Server to client'
  const total = stream[`${direction}_bytes`]
  const kept = stream[`${direction}_kept`]
  const [offset, setOffset] = useState(0)
  const [columns, setColumns] = useState<8 | 16>(16)
  const contentRef = useRef<HTMLDivElement>(null)
  const { data, error } = useTCPStreamData(stream.id, direction, offset, CHUNK, kept > 0)

  useEffect(() => {
    const el = contentRef.current
    if (!el) return
    const ro = new ResizeObserver(entries => setColumns(hexColumns(entries[0].contentRect.width)))
    ro.observe(el)
    return () => ro.disconnect()
  }, [])

  useEffect(() => {
    contentRef.current?.scrollTo?.(0, 0)
  }, [offset])

  const shown = useMemo(
    () => (data ? (mode === 'hex' ? hexDump(data, offset, columns) : textDump(data)) : ''),
    [data, mode, offset, columns],
  )
  const last = Math.max(0, Math.ceil(kept / CHUNK) - 1) * CHUNK

  const copy = () => {
    navigator.clipboard.writeText(shown).then(() => toast.success('Copied to clipboard'))
  }

  return (
    <section aria-label={label} className="flex min-h-52 min-w-0 shrink-0 flex-col md:min-h-0 md:flex-1">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-border px-3 py-1 text-xs text-muted-foreground">
        <span className="font-medium">{label}</span>
        <span className="tabular-nums">{formatBytes(total)}</span>
        {kept < total && <span className="text-amber-700 dark:text-amber-400">first {formatBytes(kept)} recorded</span>}
        <div className="ml-auto flex items-center gap-2">
          {last > 0 && (
            <div className="flex items-center gap-0.5">
              <ChunkButton label="First" onClick={() => setOffset(0)} disabled={offset === 0} icon={ChevronFirst} />
              <ChunkButton label="Previous" onClick={() => setOffset(offset - CHUNK)} disabled={offset === 0} icon={ChevronLeft} />
              <span className="tabular-nums">{offset / CHUNK + 1} of {last / CHUNK + 1}</span>
              <ChunkButton label="Next" onClick={() => setOffset(offset + CHUNK)} disabled={offset >= last} icon={ChevronRight} />
              <ChunkButton label="Last" onClick={() => setOffset(last)} disabled={offset >= last} icon={ChevronLast} />
            </div>
          )}
          <button type="button" onClick={copy} disabled={!shown} className="flex items-center gap-1 hover:text-foreground">
            <Clipboard className="h-3 w-3" /> Copy
          </button>
        </div>
      </div>
      <div ref={contentRef} className="max-h-96 min-h-0 flex-1 overflow-auto p-3 md:max-h-none">
        {error ? (
          <p className="text-xs text-destructive">Could not load the bytes: {error.message}</p>
        ) : kept === 0 ? (
          <p className="text-xs text-muted-foreground">Nothing recorded</p>
        ) : !data ? (
          <div className="h-3 w-3/4 animate-pulse rounded bg-muted" />
        ) : (
          <pre className={cn('font-mono text-xs leading-relaxed', mode === 'hex' ? 'whitespace-pre' : 'whitespace-pre-wrap break-all')}>
            {shown}
          </pre>
        )}
      </div>
    </section>
  )
}

function ChunkButton({ label, icon: Icon, ...props }: { label: string; icon: typeof ChevronFirst; onClick: () => void; disabled: boolean }) {
  return (
    <button type="button" aria-label={label} title={label} className="rounded p-1 hover:bg-accent disabled:opacity-40" {...props}>
      <Icon className="h-3 w-3" />
    </button>
  )
}
