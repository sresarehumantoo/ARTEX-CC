import { memo, useMemo } from 'react'
import type { NodeProps } from '@xyflow/react'
import { AppWindow, Box, Building2, Globe, Link2, Network, Radio, Server, type LucideIcon } from 'lucide-react'
import { inferAssetLinks } from './graph/assetLinks'
import { GraphCanvas } from './graph/GraphCanvas'
import { FilterBar } from './graph/GraphToolbar'
import { CardFrame } from './graph/NodeCard'
import { Empty, EmptyDescription, EmptyHeader, EmptyMedia, EmptyTitle } from './ui/empty'
import type { Asset } from '../lib/types'

const TYPES: Record<string, { label: string; plural: string; icon: LucideIcon }> = {
  root_domain: { label: 'Root domain', plural: 'Root domains', icon: Globe },
  subdomain: { label: 'Subdomain', plural: 'Subdomains', icon: Network },
  ip: { label: 'IP', plural: 'IPs', icon: Server },
  service: { label: 'Service', plural: 'Services', icon: Radio },
  endpoint: { label: 'Endpoint', plural: 'Endpoints', icon: Link2 },
  app: { label: 'App', plural: 'Apps', icon: AppWindow },
  company: { label: 'Company', plural: 'Companies', icon: Building2 },
}

function typeMeta(type: string) {
  return TYPES[type] ?? { label: type, plural: type, icon: Box }
}

function toneOf(type: string) {
  return type in TYPES ? type : 'other'
}

// A service without a URL is labeled only "ssh" or "smtp", which says nothing without its address.
function assetText(asset: Asset): string {
  const { ip, port } = asset.data
  return asset.type === 'service' && !asset.data.url && ip ? `${asset.label} ${ip}${port ? `:${port}` : ''}` : asset.label
}

const AssetCard = memo(function AssetCard({ data }: NodeProps & { data: Asset }) {
  const { label, icon: Icon } = typeMeta(data.type)
  return <CardFrame className={`tone-${toneOf(data.type)}`} icon={<Icon />} meta={label} text={assetText(data)} />
})

export function AssetGraph({
  assets,
  onSelectAsset,
}: {
  assets: Asset[]
  onSelectAsset: (asset: Asset) => void
}) {
  const nodes = useMemo(
    () => assets.map((a) => ({ id: String(a.id), data: a, label: `${typeMeta(a.type).label}: ${assetText(a)}`, tone: toneOf(a.type) })),
    [assets],
  )
  const edges = useMemo(
    () => inferAssetLinks(assets).map((e) => ({ id: `${e.from}-${e.to}`, source: String(e.from), target: String(e.to) })),
    [assets],
  )
  const home = useMemo(() => {
    const first = assets.find((a) => a.type === 'root_domain') ?? assets[0]
    return first ? [String(first.id)] : []
  }, [assets])
  const counts = useMemo(() => {
    const byType = new Map<string, number>()
    for (const a of assets) byType.set(a.type, (byType.get(a.type) ?? 0) + 1)
    return [...byType]
  }, [assets])

  if (assets.length === 0) {
    return (
      <Empty className="h-full">
        <EmptyHeader>
          <EmptyMedia variant="icon"><Server /></EmptyMedia>
          <EmptyTitle>No assets to map</EmptyTitle>
          <EmptyDescription>Hosts, services and endpoints appear here as agents find them. If a filter is set, try clearing it.</EmptyDescription>
        </EmptyHeader>
      </Empty>
    )
  }

  return (
    <div className="@container/graph h-full w-full">
      <GraphCanvas
        nodes={nodes}
        edges={edges}
        card={AssetCard}
        home={home}
        lit={null}
        selectedId={null}
        onSelect={(id) => {
          const asset = assets.find((a) => String(a.id) === id)
          if (asset) onSelectAsset(asset)
        }}
        legend={(
          <FilterBar label="Asset types" className="overflow-x-auto">
            {counts.map(([type, count]) => {
              const { label, plural, icon: Icon } = typeMeta(type)
              return (
                <span key={type} className="flex h-8 items-center gap-1.5 px-2.5 whitespace-nowrap text-muted-foreground">
                  <Icon className={`tone-${toneOf(type)} size-3.5 text-(--tone)`} />
                  {count === 1 ? label : plural}
                  <span className="tabular-nums">{count}</span>
                </span>
              )
            })}
          </FilterBar>
        )}
      />
    </div>
  )
}
