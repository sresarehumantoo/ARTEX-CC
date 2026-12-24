import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link } from 'react-router-dom'
import { Coins, DatabaseZap, MessagesSquare, Repeat, SearchX, Sigma } from 'lucide-react'
import { EmptyState, ErrorNotice } from '../components/DataStates'
import { Page, PageHeader } from '../components/layout/PageHeader'
import { ScrollTable } from '../components/ScrollTable'
import { SearchField } from '../components/SearchField'
import { TableSkeleton } from '../components/skeletons/TableSkeleton'
import { StatCard } from '../components/StatCard'
import { TimeAgo } from '../components/TimeAgo'
import { Badge } from '../components/ui/badge'
import { Card, CardContent, CardHeader, CardTitle } from '../components/ui/card'
import { Button } from '../components/ui/button'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../components/ui/table'
import { getUsage, getUsageTotals } from '../lib/api/usage'
import { cn } from '../lib/utils'

const HIGH_COST_USD = 5

function formatTokens(n: number) {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(1)}m`
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`
  return String(n)
}

function formatCost(n: number) {
  return `$${n.toFixed(2)}`
}

function formatDuration(ms: number) {
  const s = Math.round(ms / 1000)
  const h = Math.floor(s / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (h > 0) return `${h}h ${m}m`
  return `${m}m ${s % 60}s`
}

function costClass(n: number) {
  return n >= HIGH_COST_USD
    ? 'text-amber-700 dark:text-amber-400'
    : 'text-emerald-700 dark:text-emerald-400'
}

export default function Usage() {
  const [search, setSearch] = useState('')
  const totals = useQuery({ queryKey: ['usage', 'totals'], queryFn: getUsageTotals, refetchInterval: 15_000 })
  const list = useQuery({ queryKey: ['usage', 'list'], queryFn: () => getUsage(), refetchInterval: 15_000 })

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase()
    const rows = list.data ?? []
    if (!q) return rows
    return rows.filter(r => (r.conversation_title || r.conversation_id).toLowerCase().includes(q))
  }, [list.data, search])

  const t = totals.data
  const cacheDenominator = t ? t.total_cache_read_tokens + t.total_input_tokens : 0
  const cacheRate = t && cacheDenominator > 0 ? (t.total_cache_read_tokens / cacheDenominator) * 100 : 0
  const models = useMemo(
    () => Object.entries(t?.by_model ?? {}).sort((a, b) => b[1].cost_usd - a[1].cost_usd),
    [t],
  )
  const maxModelTokens = Math.max(1, ...models.map(([, m]) => m.input_tokens + m.output_tokens))

  return (
    <Page>
      <PageHeader title="Token usage" />

      {totals.isError && <ErrorNotice what="usage totals" error={totals.error} stale={!!t} onRetry={() => totals.refetch()} />}

      <div className="grid gap-3 grid-cols-2 lg:grid-cols-3 xl:grid-cols-5">
        <StatCard icon={Coins} title="Total cost" value={t && formatCost(t.total_cost_usd)} valueClass={costClass(t?.total_cost_usd ?? 0)} />
        <StatCard icon={Sigma} title="Total tokens" value={t && formatTokens(t.total_input_tokens + t.total_output_tokens)}>
          {t && (
            <span className="text-xs tabular-nums">
              {formatTokens(t.total_input_tokens)} in / {formatTokens(t.total_output_tokens)} out
            </span>
          )}
        </StatCard>
        <StatCard icon={MessagesSquare} title="Conversations" value={t?.conversation_count} />
        <StatCard icon={Repeat} title="Turns" value={t?.total_turns.toLocaleString()} />
        <StatCard icon={DatabaseZap} title="Cache hit rate" value={t && `${cacheRate.toFixed(1)}%`}>
          {t && <span className="text-xs tabular-nums">{formatTokens(t.total_cache_read_tokens)} cached reads</span>}
        </StatCard>
      </div>

      {models.length > 0 && (
        <Card>
          <CardHeader>
            <CardTitle>By model</CardTitle>
          </CardHeader>
          <CardContent className="space-y-2">
            {models.map(([name, m]) => {
              const tokens = m.input_tokens + m.output_tokens
              return (
                <div key={name} className="grid grid-cols-[1fr_auto] items-center gap-x-3 gap-y-1 text-xs sm:grid-cols-[8rem_1fr_auto] tabular-nums">
                  <span className="truncate font-mono">{name}</span>
                  <div className="h-1.5 rounded-full bg-muted overflow-hidden max-sm:order-last max-sm:col-span-2">
                    <div className="h-full rounded-full bg-primary" style={{ width: `${(tokens / maxModelTokens) * 100}%` }} />
                  </div>
                  <span className="text-muted-foreground whitespace-nowrap">
                    {formatTokens(m.input_tokens)} in / {formatTokens(m.output_tokens)} out ·{' '}
                    <span className={costClass(m.cost_usd)}>{formatCost(m.cost_usd)}</span>
                  </span>
                </div>
              )
            })}
          </CardContent>
        </Card>
      )}

      <SearchField value={search} onChange={setSearch} placeholder="Search conversations..." />

      {list.isError && <ErrorNotice what="usage" error={list.error} stale={!!list.data} onRetry={() => list.refetch()} />}

      {list.isLoading && <TableSkeleton label="Loading usage" columns={6} rows={5} />}

      {list.data &&
        (filtered.length === 0 ? (
          search ? (
            <EmptyState
              icon={SearchX}
              title="No conversations match this search"
              className="border"
              action={
                <Button variant="outline" size="sm" onClick={() => setSearch('')}>
                  Clear search
                </Button>
              }
            />
          ) : (
            <EmptyState
              icon={Coins}
              title="No usage yet"
              description="Tokens and cost are recorded here once a chat conversation runs."
              className="border"
            />
          )
        ) : (
          <ScrollTable>
            <Table className="text-xs">
              <TableHeader>
                <TableRow>
                  <TableHead className="pl-3">Conversation</TableHead>
                  <TableHead className="text-right">Cost</TableHead>
                  <TableHead>Model</TableHead>
                  <TableHead className="text-right">Input</TableHead>
                  <TableHead className="text-right">Output</TableHead>
                  <TableHead className="text-right">Cache read</TableHead>
                  <TableHead className="text-right">Duration</TableHead>
                  <TableHead className="text-right">Turns</TableHead>
                  <TableHead className="pr-3">Last active</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {filtered.map(r => (
                  <TableRow key={r.conversation_id}>
                    <TableCell className="max-w-44 truncate pl-3 sm:max-w-64">
                      <Link to={`/chat?c=${encodeURIComponent(r.conversation_id)}`} className="hover:underline underline-offset-2">
                        {r.conversation_title || r.conversation_id}
                      </Link>
                    </TableCell>
                    <TableCell className={cn('text-right', costClass(r.total_cost_usd))}>{formatCost(r.total_cost_usd)}</TableCell>
                    <TableCell>{r.model && <Badge variant="outline">{r.model}</Badge>}</TableCell>
                    <TableCell className="text-right">{formatTokens(r.total_input_tokens)}</TableCell>
                    <TableCell className="text-right">{formatTokens(r.total_output_tokens)}</TableCell>
                    <TableCell className="text-right">{formatTokens(r.total_cache_read_tokens)}</TableCell>
                    <TableCell className="text-right">{formatDuration(r.total_duration_ms)}</TableCell>
                    <TableCell className="text-right">{r.total_turns}</TableCell>
                    <TableCell className="pr-3 text-muted-foreground"><TimeAgo ts={r.last_time} /></TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </ScrollTable>
        ))}
    </Page>
  )
}
