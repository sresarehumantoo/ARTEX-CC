import type { Asset } from '../../lib/types'

function parseUrl(value: unknown): URL | null {
  return typeof value === 'string' && URL.canParse(value) ? new URL(value) : null
}

// The asset list carries no edges, so they are read from what each asset says
// about itself: a domain's parent, an address's bound domains, a URL's host.
export function inferAssetLinks(assets: Asset[]): { from: number; to: number }[] {
  const hosts = new Map<string, Asset>()
  const services = new Map<string, Asset>()
  for (const a of assets) {
    if (a.type === 'root_domain' || a.type === 'subdomain' || a.type === 'ip') hosts.set(a.label.toLowerCase(), a)
    const url = a.type === 'service' ? parseUrl(a.data.url) : null
    if (url) services.set(url.origin, a)
  }

  function parentsOf(a: Asset): (Asset | undefined)[] {
    if (a.type === 'subdomain') {
      const labels = a.label.toLowerCase().split('.')
      return [labels.map((_, i) => hosts.get(labels.slice(i + 1).join('.'))).find(Boolean)]
    }
    if (a.type === 'ip') {
      const bound = Array.isArray(a.data.bound_domains) ? a.data.bound_domains : []
      return bound.map((d) => hosts.get(String(d).toLowerCase()))
    }
    if (a.type === 'service' || a.type === 'endpoint') {
      const url = parseUrl(a.data.url)
      const service = a.type === 'endpoint' && url ? services.get(url.origin) : undefined
      return [service ?? hosts.get(url?.hostname ?? String(a.data.ip ?? ''))]
    }
    return []
  }

  return assets.flatMap((a) => parentsOf(a).flatMap((p) => (p && p !== a ? [{ from: p.id, to: a.id }] : [])))
}
