import { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Link, useSearchParams } from 'react-router-dom'
import { ArrowRight, ChevronRight, Download, SearchX, Target, AlertTriangle, CheckCircle2, XCircle, HelpCircle, MinusCircle } from 'lucide-react'
import { getCoverage, getCoverageGaps } from '../lib/api'
import type { CoverageEntry, CoverageGap, CoverageGaps } from '../lib/types'
import { EmptyState, ErrorNotice } from '../components/DataStates'
import { Page, PageHeader } from '../components/layout/PageHeader'
import { ScrollTable } from '../components/ScrollTable'
import { StatusBadge } from '../components/StatusBadge'
import { Button } from '../components/ui/button'
import { Skeleton } from '../components/ui/skeleton'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../components/ui/table'
import { CoverageSkeleton } from '../components/skeletons/CoverageSkeleton'
import { toast } from 'sonner'
import { exportCoverageCSV } from '../lib/export'
import { useParamSync } from '../hooks/useParamSync'
import { riskLabel } from '../lib/format'
import { statusMeta, toneClasses } from '../lib/status'
import { cn } from '../lib/utils'
import { goalLabel } from '../lib/report'

const OUTCOME_ICONS: Record<string, typeof CheckCircle2> = {
  reported: AlertTriangle,
  no_issue_found: CheckCircle2,
  ruled_out: XCircle,
  not_applicable: MinusCircle,
  needs_follow_up: HelpCircle,
}

const GAP_KIND_LABELS: Record<string, string> = {
  needs_follow_up: 'Needs follow-up',
  unrecorded_risk_class: 'Unrecorded risk class',
  missing_evidence: 'Missing evidence',
  missing_reason: 'Missing reason',
}

function OutcomeBadge({ outcome }: { outcome: string }) {
  const Icon = OUTCOME_ICONS[outcome]
  return (
    <StatusBadge domain="outcome" value={outcome} className="gap-1 rounded-full">
      {Icon && <Icon className="h-3 w-3" />}
    </StatusBadge>
  )
}

function OutcomeFilter({ entries, active, onToggle }: {
  entries: CoverageEntry[]
  active: string | null
  onToggle: (outcome: string | null) => void
}) {
  const counts = useMemo(() => {
    const c: Record<string, number> = {}
    for (const e of entries) {
      c[e.outcome] = (c[e.outcome] ?? 0) + 1
    }
    return c
  }, [entries])

  const total = entries.length

  return (
    <div role="group" aria-label="Filter by outcome" className="flex flex-wrap items-center gap-1.5">
      <Button
        variant={active === null ? 'secondary' : 'ghost'}
        size="sm"
        aria-pressed={active === null}
        onClick={() => onToggle(null)}
        className={cn(active === null ? 'ring-1 ring-foreground/40' : 'text-muted-foreground')}
      >
        All <span className="tabular-nums text-muted-foreground">{total}</span>
      </Button>
      {Object.entries(OUTCOME_ICONS).map(([key, Icon]) => {
        const count = counts[key] ?? 0
        if (count === 0 && active !== key) return null
        const meta = statusMeta('outcome', key)
        const on = active === key
        return (
          <Button
            key={key}
            variant="ghost"
            size="sm"
            aria-pressed={on}
            onClick={() => onToggle(on ? null : key)}
            className={cn(on ? [toneClasses[meta.tone], 'ring-1 ring-current'] : 'text-muted-foreground')}
          >
            <Icon />
            {meta.label} <span className="tabular-nums">{count}</span>
          </Button>
        )
      })}
    </div>
  )
}

function GapKindBadge({ kind }: { kind: string }) {
  const label = GAP_KIND_LABELS[kind] ?? kind
  const colorMap: Record<string, string> = {
    needs_follow_up: 'bg-amber-500/10 text-amber-700 dark:text-amber-400 border-amber-500/20',
    unrecorded_risk_class: 'bg-violet-500/10 text-violet-700 dark:text-violet-400 border-violet-500/20',
    missing_evidence: 'bg-sky-500/10 text-sky-700 dark:text-sky-400 border-sky-500/20',
    missing_reason: 'bg-orange-500/10 text-orange-700 dark:text-orange-400 border-orange-500/20',
  }
  return (
    <span className={cn('inline-flex items-center rounded-full border px-2 py-0.5 text-xs font-medium', colorMap[kind] ?? 'bg-slate-500/10 text-muted-foreground border-slate-500/20')}>
      {label}
    </span>
  )
}

function CoverageMatrix({ entries }: { entries: CoverageEntry[] }) {
  const surfaces = [...new Set(entries.map(e => e.surface))]
  const riskAreas = [...new Set(entries.map(e => e.risk_area))]

  const entryMap = new Map<string, CoverageEntry>()
  for (const e of entries) {
    entryMap.set(`${e.surface}|${e.risk_area}`, e)
  }

  if (surfaces.length > 20 || riskAreas.length > 20) {
    return <CoverageList entries={entries} />
  }

  return (
    <ScrollTable>
      <Table>
        <TableHeader>
          <TableRow>
            <TableHead className="sticky left-0 z-10 bg-card pl-3">Surface</TableHead>
            {riskAreas.map(ra => (
              <TableHead key={ra} title={ra}>{riskLabel(ra)}</TableHead>
            ))}
          </TableRow>
        </TableHeader>
        <TableBody>
          {surfaces.map(surface => (
            <TableRow key={surface}>
              <TableHead
                scope="row"
                title={surface}
                className="sticky left-0 z-10 max-w-40 truncate bg-card pl-3 font-mono text-xs font-normal sm:max-w-xs lg:max-w-sm"
              >
                {surface}
              </TableHead>
              {riskAreas.map(ra => {
                const entry = entryMap.get(`${surface}|${ra}`)
                return (
                  <TableCell key={ra} title={entry ? entry.reason || entry.evidence || undefined : `${riskLabel(ra)} not tested on ${surface}`}>
                    {entry ? (
                      <OutcomeBadge outcome={entry.outcome} />
                    ) : (
                      <span className="text-muted-foreground">
                        <span aria-hidden="true">-</span>
                        <span className="sr-only">Not tested</span>
                      </span>
                    )}
                  </TableCell>
                )
              })}
            </TableRow>
          ))}
        </TableBody>
      </Table>
    </ScrollTable>
  )
}

function CoverageList({ entries }: { entries: CoverageEntry[] }) {
  const grouped = new Map<string, CoverageEntry[]>()
  for (const e of entries) {
    const list = grouped.get(e.surface) ?? []
    list.push(e)
    grouped.set(e.surface, list)
  }

  return (
    <div className="space-y-4">
      {[...grouped.entries()].map(([surface, items]) => (
        <div key={surface}>
          <h4 className="text-sm font-medium text-foreground mb-2">{surface}</h4>
          <div className="space-y-1">
            {items.map(e => (
              <div key={`${e.surface}-${e.risk_area}`} className="flex items-center gap-2 md:gap-3 px-2 md:px-3 py-1.5 rounded-md bg-muted/50 flex-wrap min-w-0">
                <OutcomeBadge outcome={e.outcome} />
                <span className="text-sm text-muted-foreground min-w-0 truncate" title={e.risk_area}>{riskLabel(e.risk_area)}</span>
                {e.evidence && (
                  <span className="text-xs text-muted-foreground truncate max-w-[200px] md:max-w-xs" title={e.evidence}>{e.evidence}</span>
                )}
              </div>
            ))}
          </div>
        </div>
      ))}
    </div>
  )
}

function GapsList({ gaps }: { gaps: CoverageGap[] }) {
  if (gaps.length === 0) {
    return <p className="text-sm text-muted-foreground">No gaps in what has been recorded.</p>
  }

  return (
    <div className="space-y-1">
      {gaps.map((g, i) => (
        <div key={i} className="flex items-center gap-2 md:gap-3 px-3 py-1.5 rounded-md bg-muted/50 flex-wrap min-w-0">
          <GapKindBadge kind={g.kind} />
          {g.surface && <span className="text-sm text-foreground min-w-0 truncate" title={g.surface}>{g.surface}</span>}
          <span className="text-sm text-muted-foreground min-w-0 truncate" title={g.risk_area}>{riskLabel(g.risk_area)}</span>
        </div>
      ))}
    </div>
  )
}

function UnexaminedList({ items }: { items: string[] }) {
  if (items.length === 0) {
    return <p className="text-sm text-muted-foreground">Every risk class has at least one entry.</p>
  }

  return (
    <div className="flex flex-wrap gap-2">
      {items.map(item => (
        <span
          key={item}
          title={item}
          className="inline-flex items-center rounded-md border border-border bg-muted/50 px-2 py-0.5 text-sm text-foreground"
        >
          {riskLabel(item)}
        </span>
      ))}
    </div>
  )
}

function CollapsibleSection({ title, count, defaultOpen, children }: {
  title: string
  count: number
  defaultOpen?: boolean
  children: React.ReactNode
}) {
  const [open, setOpen] = useState(defaultOpen ?? count > 0)

  return (
    <div className="overflow-hidden rounded-lg border border-border bg-card">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(v => !v)}
        className="flex w-full items-center gap-2 px-3 py-2 text-left transition-colors duration-150 hover:bg-muted/50 -outline-offset-2"
      >
        <ChevronRight className={cn('size-4 text-muted-foreground transition-transform duration-150', open && 'rotate-90')} />
        <span className="text-sm font-medium text-foreground">{title}</span>
        <span className="ml-auto text-xs text-muted-foreground">{count.toLocaleString()}</span>
      </button>
      {open && <div className="border-t border-border p-1.5">{children}</div>}
    </div>
  )
}

function StructuralGaps({ gaps }: { gaps: CoverageGaps }) {
  // eslint-disable-next-line @typescript-eslint/no-explicit-any
  const sections: { title: string; total: number; items: any[]; render: (item: any) => string; link: (item: any) => string }[] = [
    { title: 'Untargeted assets', total: gaps.totals.untargeted_assets, items: gaps.untargeted_assets, render: (a: CoverageGaps['untargeted_assets'][0]) => `${a.type}: ${a.label}`, link: (a) => `/assets?id=${a.id}` },
    { title: 'Unresolved intents', total: gaps.totals.unresolved_intents, items: gaps.unresolved_intents, render: (n: CoverageGaps['unresolved_intents'][0]) => (n.payload.label as string) || `Intent #${n.id}`, link: (n) => `/graph?focus=${n.id}` },
    { title: 'Unproven goals', total: gaps.totals.unproven_goals, items: gaps.unproven_goals, render: (n: CoverageGaps['unproven_goals'][0]) => goalLabel(n), link: (n) => `/graph?focus=${n.id}` },
    { title: 'Unenriched services', total: gaps.totals.unenriched_services, items: gaps.unenriched_services, render: (a: CoverageGaps['unenriched_services'][0]) => a.label, link: (a) => `/assets?id=${a.id}` },
  ]

  const totalGaps = sections.reduce((sum, s) => sum + s.items.length, 0)
  if (totalGaps === 0) {
    return <p className="text-sm text-muted-foreground">No structural gaps found.</p>
  }

  return (
    <div className="space-y-3">
      {sections.map(({ title, total, items, render, link }) => (
        items.length > 0 && (
          <CollapsibleSection key={title} title={title} count={total}>
            <div className="space-y-1">
              {items.map((item, i) => (
                <Link
                  key={i}
                  to={link(item)}
                  className="flex items-center gap-2 px-2 py-1 text-sm text-foreground rounded-md hover:bg-muted transition-colors duration-150 group"
                >
                  <span className="min-w-0 truncate">{render(item)}</span>
                  <ArrowRight className="h-3 w-3 text-muted-foreground opacity-0 group-hover:opacity-100 group-focus-visible:opacity-100 transition-opacity duration-150 shrink-0" />
                </Link>
              ))}
              {total > items.length && (
                <p className="px-2 py-1 text-xs text-muted-foreground">
                  Showing the first {items.length.toLocaleString()} of {total.toLocaleString()}
                </p>
              )}
            </div>
          </CollapsibleSection>
        )
      ))}
    </div>
  )
}

export default function Coverage() {
  const [searchParams] = useSearchParams()
  const [outcomeFilter, setOutcomeFilter] = useState<string | null>(() => searchParams.get('outcome'))

  useParamSync({ outcome: outcomeFilter ?? '' })

  const { data: stats, isLoading: statsLoading, error: statsError, refetch: refetchStats } = useQuery({
    queryKey: ['coverage'],
    queryFn: getCoverage,
  })

  const { data: gaps, isLoading: gapsLoading, error: gapsError, refetch: refetchGaps } = useQuery({
    queryKey: ['coverage-gaps'],
    queryFn: getCoverageGaps,
  })

  const entries = stats?.entries ?? []
  const filteredEntries = useMemo(() => {
    if (!outcomeFilter) return entries
    return entries.filter(e => e.outcome === outcomeFilter)
  }, [entries, outcomeFilter])

  const gapCount = stats?.gaps.length ?? 0
  const unexaminedCount = stats?.unexamined.length ?? 0

  return (
    <Page className="space-y-6">
      <PageHeader
        title="Coverage"
        count={stats?.entries.length}
        actions={
          <Button
            variant="outline"
            size="sm"
            disabled={!entries.length}
            onClick={() => {
              exportCoverageCSV(filteredEntries)
              toast.success('Coverage exported')
            }}
          >
            <Download /> Export CSV
          </Button>
        }
      />

      {statsError && <ErrorNotice what="coverage" error={statsError} stale={!!stats} onRetry={() => refetchStats()} />}
      {statsLoading && <CoverageSkeleton />}

      {stats && (
        <>
          {entries.length === 0 ? (
            <EmptyState
              icon={Target}
              title="No coverage recorded yet"
              description="As agents test a surface for a risk class, the outcome shows up here so untested areas stand out."
              className="border"
            />
          ) : (
            <section aria-label="Coverage matrix" className="space-y-3">
              <OutcomeFilter entries={entries} active={outcomeFilter} onToggle={setOutcomeFilter} />
              {filteredEntries.length === 0 ? (
                <EmptyState
                  icon={SearchX}
                  title="No entries with this outcome"
                  className="border"
                  action={
                    <Button variant="outline" size="sm" onClick={() => setOutcomeFilter(null)}>
                      Show all outcomes
                    </Button>
                  }
                />
              ) : (
                <CoverageMatrix entries={filteredEntries} />
              )}
            </section>
          )}

          <div className="grid items-start gap-6 lg:grid-cols-2">
            <section className="min-w-0">
              <SectionTitle title="Gaps" count={gapCount} />
              <GapsList gaps={stats.gaps} />
            </section>
            <section className="min-w-0">
              <SectionTitle title="Unexamined risk classes" count={unexaminedCount} />
              <UnexaminedList items={stats.unexamined} />
            </section>
          </div>
        </>
      )}

      <section>
        <SectionTitle title="Structural gaps" />
        {gapsError && <ErrorNotice what="structural gaps" error={gapsError} stale={!!gaps} onRetry={() => refetchGaps()} className="mb-2" />}
        {gapsLoading && (
          <div role="status" aria-label="Loading structural gaps" className="space-y-2">
            <Skeleton className="h-9 rounded-lg" />
            <Skeleton className="h-9 rounded-lg" />
            <Skeleton className="h-9 rounded-lg" />
          </div>
        )}
        {gaps && <StructuralGaps gaps={gaps} />}
      </section>
    </Page>
  )
}

function SectionTitle({ title, count = 0 }: { title: string; count?: number }) {
  return (
    <h2 className="mb-2 flex items-center gap-2 text-sm font-semibold text-foreground">
      {title}
      {count > 0 && (
        <span className="rounded-md bg-amber-500/15 px-1.5 py-0.5 text-xs font-medium tabular-nums text-amber-700 dark:text-amber-400">{count}</span>
      )}
    </h2>
  )
}
