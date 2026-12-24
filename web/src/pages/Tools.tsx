import { Fragment, useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { ChevronRight, SearchX, Wrench } from 'lucide-react'
import { EmptyState, ErrorNotice } from '../components/DataStates'
import { Page, PageHeader } from '../components/layout/PageHeader'
import { ScrollTable } from '../components/ScrollTable'
import { SearchField } from '../components/SearchField'
import { TableSkeleton } from '../components/skeletons/TableSkeleton'
import { Button } from '../components/ui/button'
import { cn } from '../lib/utils'
import { getTools } from '../lib/api/tools'
import { Badge } from '../components/ui/badge'
import { Skeleton } from '../components/ui/skeleton'
import { Tabs, TabsList, TabsTrigger, TabsContent } from '../components/ui/tabs'
import { Table, TableBody, TableCell, TableHead, TableHeader, TableRow } from '../components/ui/table'
import Skills from './Skills'

function Catalog() {
  const { data, isLoading, error, refetch } = useQuery({ queryKey: ['tools'], queryFn: getTools })
  const [search, setSearch] = useState('')
  const [category, setCategory] = useState('all')
  const [expanded, setExpanded] = useState<string | null>(null)

  const categories = useMemo(() => {
    const counts = new Map<string, number>()
    for (const t of data ?? []) counts.set(t.category, (counts.get(t.category) ?? 0) + 1)
    return [...counts.entries()].sort((a, b) => a[0].localeCompare(b[0]))
  }, [data])

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase()
    return (data ?? []).filter(
      t =>
        (category === 'all' || t.category === category) &&
        (!q || t.name.toLowerCase().includes(q) || t.description.toLowerCase().includes(q)),
    )
  }, [data, search, category])

  return (
    <div className="space-y-3">
      {error && <ErrorNotice what="tools" error={error} stale={!!data} onRetry={() => refetch()} />}

      {isLoading && (
        <>
          <Skeleton className="h-8 w-full sm:max-w-sm" />
          <Skeleton className="h-7 w-full max-w-3xl" />
          <TableSkeleton label="Loading tools" columns={4} rows={12} />
        </>
      )}

      {data && data.length === 0 && (
        <EmptyState icon={Wrench} title="No tools registered" description="The server reported an empty tool catalog. The Logs page may say why." />
      )}

      {data && data.length > 0 && (
        <>
          <div className="flex flex-wrap items-center gap-3">
            <SearchField value={search} onChange={setSearch} placeholder="Search tools by name or description" />
            <span className="text-xs tabular-nums text-muted-foreground">
              {filtered.length} of {data.length} tools
            </span>
          </div>
          <div role="group" aria-label="Category" className="flex flex-wrap gap-1">
            {[['all', data.length] as const, ...categories].map(([c, n]) => (
              <Button
                key={c}
                size="sm"
                variant={category === c ? 'secondary' : 'ghost'}
                aria-pressed={category === c}
                onClick={() => setCategory(c)}
                className={cn('text-xs', category === c ? 'ring-1 ring-foreground/40' : 'text-muted-foreground')}
              >
                {c} <span className="tabular-nums text-muted-foreground">{n}</span>
              </Button>
            ))}
          </div>

          {filtered.length === 0 ? (
            <EmptyState
              icon={SearchX}
              title="No tools match these filters"
              className="border"
              action={
                <Button
                  variant="outline"
                  size="sm"
                  onClick={() => {
                    setSearch('')
                    setCategory('all')
                  }}
                >
                  Clear filters
                </Button>
              }
            />
          ) : (
            <ScrollTable>
              <Table className="text-xs">
                <TableHeader>
                  <TableRow>
                    <TableHead className="pl-9">Name</TableHead>
                    <TableHead className="hidden sm:table-cell">Description</TableHead>
                    <TableHead className="hidden md:table-cell">Category</TableHead>
                    <TableHead className="pr-3">Access</TableHead>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {filtered.map(t => {
                    const open = expanded === t.name
                    return (
                      <Fragment key={t.name}>
                        <TableRow className="cursor-pointer" onClick={() => setExpanded(open ? null : t.name)}>
                          <TableCell className="py-1 pl-3 max-sm:w-full max-sm:whitespace-normal">
                            <button type="button" aria-expanded={open} className="flex items-center gap-2 rounded py-1 text-left font-mono [overflow-wrap:anywhere]">
                              <ChevronRight className={cn('size-3.5 shrink-0 text-muted-foreground transition-transform duration-150', open && 'rotate-90')} />
                              {t.name}
                            </button>
                          </TableCell>
                          <TableCell className="hidden w-full max-w-0 truncate text-muted-foreground sm:table-cell">{t.description}</TableCell>
                          <TableCell className="hidden md:table-cell">
                            <Badge variant="outline">{t.category}</Badge>
                          </TableCell>
                          <TableCell className="pr-3">
                            {t.read_only ? <Badge variant="get">read-only</Badge> : <Badge variant="medium">write</Badge>}
                          </TableCell>
                        </TableRow>
                        {open && (
                          <TableRow className="hover:bg-transparent">
                            <TableCell colSpan={4} className="max-w-0 px-3 whitespace-normal sm:pl-9">
                              <p className="mb-2 text-muted-foreground">{t.description}</p>
                              <pre className="max-h-96 overflow-auto rounded-lg bg-muted p-3 font-mono text-xs leading-relaxed">
                                {JSON.stringify(t.schema ?? {}, null, 2)}
                              </pre>
                            </TableCell>
                          </TableRow>
                        )}
                      </Fragment>
                    )
                  })}
                </TableBody>
              </Table>
            </ScrollTable>
          )}
        </>
      )}
    </div>
  )
}

export default function Tools() {
  return (
    <Page>
      <PageHeader title="Tools" description="MCP tool catalog and skill files." />
      <Tabs defaultValue="catalog">
        <TabsList>
          <TabsTrigger value="catalog">Catalog</TabsTrigger>
          <TabsTrigger value="skills">Skills</TabsTrigger>
        </TabsList>
        <TabsContent value="catalog" className="pt-2">
          <Catalog />
        </TabsContent>
        <TabsContent value="skills" className="pt-2">
          <Skills />
        </TabsContent>
      </Tabs>
    </Page>
  )
}
