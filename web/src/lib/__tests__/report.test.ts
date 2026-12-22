import { describe, it, expect } from 'vitest'
import { compareSeverity, generateFullReport, generateReport, goalLabel, inlineCode, sortBySeverity } from '../report'
import type { Activity, EngagementData, Finding } from '../types'

describe('generateFullReport', () => {
  it('handles activity entries the server sent without a summary', () => {
    const engagement: EngagementData = {
      task_id: 1,
      exploration_id: 1,
      description: '',
      goal: 'test',
      goals: [],
      open_intents: [],
      running_intents: [],
      recent_done_intents: [],
      done_intents_total: 0,
      frontier_open: 0,
      findings_total: 0,
      findings_dismissed: 0,
      findings_merged: 0,
      facts: 0,
      finding_list: [],
      recent_facts: [],
      coverage: {},
      task_credentials: [],
      hints: [],
    }
    const activity: Activity[] = [
      { id: 1, exploration_id: 1, kind: 'scan', created_at: '2026-01-01T00:00:00Z' },
      { id: 2, exploration_id: 1, kind: 'scan', summary: 'nmap | top ports', created_at: '2026-01-01T00:00:00Z' },
    ]
    const md = generateFullReport(engagement, [], [], activity)
    expect(md).toContain('nmap \\| top ports')
  })

  it('counts met goals and labels them by text', () => {
    const engagement = {
      task_id: 1, exploration_id: 1, description: '', goal: 'test',
      goals: [
        { id: 2, state: 'met', text: 'Domain admin', vulnclass: 'auth_bypass' },
        { id: 3, state: 'open', text: 'Read the HR share' },
        { id: 4, state: 'abandoned' },
      ],
      open_intents: [], running_intents: [], recent_done_intents: [], done_intents_total: 0,
      frontier_open: 0, findings_total: 0, findings_dismissed: 0, findings_merged: 0, facts: 0,
      finding_list: [], recent_facts: [], coverage: {}, task_credentials: [], hints: [],
    } as unknown as EngagementData
    const md = generateFullReport(engagement, [], [], [])
    expect(md).toContain('| Goals met / total | 1 / 3 |')
    expect(md).toContain('| Domain admin | met |')
    expect(md).toContain('| Goal #4 | abandoned |')
  })

  it('labels goal nodes from their payload text', () => {
    expect(goalLabel({ id: 7, kind: 'goal', state: 'open', payload: { text: 'Pivot to the DMZ' } })).toBe('Pivot to the DMZ')
    expect(goalLabel({ id: 8, kind: 'goal', state: 'open', payload: {} })).toBe('Goal #8')
  })

  it('lists every hint with its state', () => {
    const engagement = {
      goals: [], open_intents: [], running_intents: [], recent_done_intents: [], finding_list: [], recent_facts: [],
      task_credentials: [], coverage: {}, done_intents_total: 0,
      hints: [
        { id: 1, kind: 'hint', state: 'active', payload: { text: 'Try the admin panel' } },
        { id: 2, kind: 'hint', state: 'consumed', payload: { text: 'Check backups', consumed_by: 'qa-alice', consumed_at: '2026-11-25T12:00:00Z', consume_note: 'queued intent 9' } },
        { id: 3, kind: 'hint', state: 'active', payload: { text: 'Old lead', expires_at: '2020-01-01T00:00:00Z' }, expired: true },
        { id: 4, kind: 'hint', state: 'active', payload: { text: 'Clock skew', expires_at: '2000-01-01T00:00:00Z' } },
      ],
    } as unknown as EngagementData
    const md = generateFullReport(engagement, [], [], [])
    expect(md).toContain('- Try the admin panel (active)')
    expect(md).toContain('- Check backups (consumed by qa-alice at 2026-11-25T12:00:00Z: queued intent 9)')
    expect(md).toContain('- Old lead (expired at 2020-01-01T00:00:00Z)')
    expect(md).toContain('- Clock skew (active)')
  })
})

describe('generateReport', () => {
  it('keeps a superseded finding and marks it', () => {
    const findings: Finding[] = [
      { id: 1, node_id: 11, vulnclass: 'xss', severity: 'high', summary: 'Reflected XSS', state: 'confirmed', status: 'confirmed', merged_into: 0, dismissed: false, dismiss_reason: '', superseded_by_reopen: 7 },
      { id: 2, node_id: 12, vulnclass: 'sqli', severity: 'low', summary: 'Blind SQLi', state: 'confirmed', status: 'confirmed', merged_into: 0, dismissed: false, dismiss_reason: '' },
    ]
    const md = generateReport(findings)
    expect(md).toContain('Reflected XSS')
    expect(md.match(/\*\*Superseded:\*\* intent #7 was reopened for a redo/g)).toHaveLength(1)
  })

  it('shows the endpoint of a finding that has one', () => {
    const findings: Finding[] = [
      { id: 1, node_id: 11, vulnclass: 'idor', severity: 'high', summary: 'IDOR', state: 'confirmed', status: 'pending', merged_into: 0, dismissed: false, dismiss_reason: '', location: { method: 'GET', path: '/api/users/{id}', parameter: 'id' } },
      { id: 2, node_id: 12, vulnclass: 'xss', severity: 'low', summary: 'XSS', state: 'confirmed', status: 'pending', merged_into: 0, dismissed: false, dismiss_reason: '' },
    ]
    const engagement = {
      goals: [], open_intents: [], running_intents: [], recent_done_intents: [], finding_list: [], recent_facts: [],
      task_credentials: [], coverage: {}, done_intents_total: 0, hints: [],
    } as unknown as EngagementData
    for (const md of [generateReport(findings), generateFullReport(engagement, findings, [], [])]) {
      expect(md.match(/- \*\*Endpoint:\*\* `GET \/api\/users\/\{id\} \(parameter id\)`\n/g)).toHaveLength(1)
      expect(md.match(/Endpoint/g)).toHaveLength(1)
    }
  })
})

describe('inlineCode', () => {
  it('fences text so it cannot close the span or leave its line', () => {
    expect(inlineCode('GET /search')).toBe('`GET /search`')
    expect(inlineCode('GET /a`b')).toBe('``GET /a`b``')
    expect(inlineCode('GET /a``b')).toBe('```GET /a``b```')
    expect(inlineCode('`q')).toBe('`` `q ``')
    expect(inlineCode('q`')).toBe('`` q` ``')
    expect(inlineCode(' GET\n\n## x\t /y ')).toBe('`GET ## x /y`')
  })

  it('keeps a hostile endpoint inside one code span in both reports', () => {
    const findings: Finding[] = [
      {
        id: 1, node_id: 11, vulnclass: 'xss', severity: 'high', summary: 'XSS', state: 'confirmed', status: 'pending', merged_into: 0, dismissed: false, dismiss_reason: '',
        location: { method: 'GET', path: '/a`b', parameter: 'q` <img src=x onerror=alert(1)> [click](http://evil.test)\n\n## injected' },
      },
    ]
    const engagement = {
      goals: [], open_intents: [], running_intents: [], recent_done_intents: [], finding_list: [], recent_facts: [],
      task_credentials: [], coverage: {}, done_intents_total: 0, hints: [],
    } as unknown as EngagementData
    const want = '- **Endpoint:** ``GET /a`b (parameter q` <img src=x onerror=alert(1)> [click](http://evil.test) ## injected)``\n'
    for (const md of [generateReport(findings), generateFullReport(engagement, findings, [], [])]) {
      expect(md).toContain(want)
      expect(md).not.toMatch(/^## injected/m)
      expect(md.match(/<img/g)).toHaveLength(1)
    }
  })
})

describe('severity sorting', () => {
  const finding = (id: number, severity: string): Finding =>
    ({ id, node_id: id, vulnclass: 'x', severity, summary: '', state: 'confirmed', status: 'confirmed', merged_into: 0, dismissed: false, dismiss_reason: '' }) as Finding

  it('ranks an unknown severity last', () => {
    const sorted = sortBySeverity([finding(1, 'bogus'), finding(2, 'low'), finding(3, 'critical')])
    expect(sorted.map(f => f.id)).toEqual([3, 2, 1])
  })

  it('keeps an unknown severity last when sorting descending', () => {
    const list = [finding(1, 'bogus'), finding(2, 'low'), finding(3, 'critical'), finding(4, 'info')]
    const sorted = [...list].sort((a, b) => compareSeverity(a.severity, b.severity, -1))
    expect(sorted.map(f => f.id)).toEqual([4, 2, 3, 1])
  })

  it('never compares NaN', () => {
    expect(compareSeverity('bogus', 'nope')).toBe(0)
    expect(compareSeverity('', 'info')).toBeGreaterThan(0)
  })
})
