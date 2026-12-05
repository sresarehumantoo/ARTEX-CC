export interface ClaudeAccount {
  id: string
  label: string
  kind: 'login' | 'api_key'
  logged_in: boolean
  auth_method?: string
  email?: string
  org_name?: string
  subscription_type?: string
  key_encrypted?: boolean
  status_error?: string
  created_at: string
  checked_at?: string
}

export interface ClaudeAccounts {
  accounts: ClaudeAccount[]
  encrypted: boolean
}

// The built-in account: the server's own Claude login and environment.
export const HOST_ACCOUNT = 'host'

export const claudeAccountsKey = ['claude-accounts'] as const

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  const res = await fetch(path, init)
  if (!res.ok) {
    let message = `${res.status} ${res.statusText}`
    try {
      const body = await res.json()
      if (body?.error) message = body.error
    } catch {
      // keep the status text
    }
    throw new Error(message)
  }
  if (res.status === 204) return undefined as T
  return (await res.json()) as T
}

export function getClaudeAccounts() {
  return request<ClaudeAccounts>('/api/claude/accounts')
}

export function addAPIKeyAccount(label: string, apiKey: string) {
  return request<ClaudeAccount>('/api/claude/accounts', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ label, api_key: apiKey }),
  })
}

export function removeClaudeAccount(id: string) {
  return request<void>(`/api/claude/accounts/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export function refreshClaudeAccount(id: string) {
  return request<ClaudeAccount>(`/api/claude/accounts/${encodeURIComponent(id)}/refresh`, { method: 'POST' })
}

export function accountLabel(accounts: ClaudeAccount[] | undefined, id: string | undefined) {
  if (!id) return 'Host login'
  return accounts?.find(a => a.id === id)?.label ?? id
}

export function accountStatus(a: ClaudeAccount) {
  if (!a.checked_at) return 'Not checked'
  if (a.status_error) return a.status_error
  if (!a.logged_in) return 'Not logged in'
  return [a.auth_method, a.subscription_type, a.email, a.org_name].filter(Boolean).join(' · ')
}
