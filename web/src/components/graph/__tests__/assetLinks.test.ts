import { expect, it } from 'vitest'
import type { Asset } from '../../../lib/types'
import { inferAssetLinks } from '../assetLinks'

const asset = (id: number, type: string, label: string, data: Record<string, unknown> = {}): Asset => ({ id, type, label, data })

it('links assets the way the server labels them', () => {
  const links = inferAssetLinks([
    asset(1, 'root_domain', 'acme.example'),
    asset(2, 'subdomain', 'api.acme.example'),
    asset(3, 'subdomain', 'v2.api.acme.example'),
    asset(4, 'ip', '203.0.113.11', { bound_domains: ['api.acme.example', 'gone.example'] }),
    asset(5, 'service', 'http://api.acme.example', { url: 'http://api.acme.example' }),
    asset(6, 'service', 'ssh', { ip: '203.0.113.11', port: 22 }),
    asset(7, 'endpoint', 'GET http://api.acme.example/users/{id}', { url: 'http://api.acme.example/users/{id}' }),
    asset(8, 'endpoint', 'GET https://api.acme.example/health', { url: 'https://api.acme.example/health' }),
    asset(9, 'service', 'smtp'),
    asset(10, 'app', 'com.acme.portal'),
  ])
  expect(links.map((l) => `${l.from}>${l.to}`)).toEqual(['1>2', '2>3', '2>4', '2>5', '4>6', '5>7', '2>8'])
})
