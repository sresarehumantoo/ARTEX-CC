import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { KeyRound, LogIn, RefreshCw, Server, Trash2 } from 'lucide-react'
import { toast } from 'sonner'
import {
  accountStatus,
  addAPIKeyAccount,
  claudeAccountsKey,
  getClaudeAccounts,
  refreshClaudeAccount,
  removeClaudeAccount,
} from '../lib/api/accounts'
import type { ClaudeAccount } from '../lib/api/accounts'
import ClaudeLoginCard from './ClaudeLoginCard'
import { Badge } from '../components/ui/badge'
import { Button } from '../components/ui/button'
import { Card, CardHeader, CardTitle, CardDescription, CardContent } from '../components/ui/card'
import { Input } from '../components/ui/input'
import { Label } from '../components/ui/label'
import { Skeleton } from '../components/ui/skeleton'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '../components/ui/alert-dialog'

async function getDataDir(): Promise<{ data_dir: string }> {
  const res = await fetch('/api/system')
  if (!res.ok) throw new Error(`${res.status} ${res.statusText}`)
  return res.json()
}

function StatusDot({ ok }: { ok: boolean }) {
  return <span className={`size-1.5 shrink-0 rounded-full ${ok ? 'bg-emerald-500' : 'bg-rose-500'}`} />
}

function AccountRow({ account, onRemove }: { account: ClaudeAccount; onRemove: () => void }) {
  const queryClient = useQueryClient()
  const refresh = useMutation({
    mutationFn: () => refreshClaudeAccount(account.id),
    onSuccess: () => queryClient.invalidateQueries({ queryKey: claudeAccountsKey }),
    onError: (err: Error) => toast.error(err.message),
  })
  return (
    <li className="flex flex-col gap-2 rounded-md border border-border p-3 sm:flex-row sm:items-center">
      <div className="min-w-0 flex-1 space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          {account.kind === 'api_key' ? <KeyRound className="size-4 text-muted-foreground" /> : <LogIn className="size-4 text-muted-foreground" />}
          <span className="text-sm font-medium">{account.label}</span>
          <span className="font-mono text-xs text-muted-foreground">{account.id}</span>
          <Badge variant="outline">{account.kind === 'api_key' ? 'API key' : 'Login'}</Badge>
          {account.kind === 'api_key' && !account.key_encrypted && <Badge variant="medium">Key in plaintext</Badge>}
        </div>
        <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
          <StatusDot ok={account.logged_in && !account.status_error} />
          <span className="truncate">{accountStatus(account)}</span>
          {account.checked_at && <span>· checked {new Date(account.checked_at).toLocaleString()}</span>}
        </p>
      </div>
      <div className="flex gap-2">
        <Button variant="outline" size="sm" disabled={refresh.isPending} onClick={() => refresh.mutate()}>
          <RefreshCw className={refresh.isPending ? 'animate-spin' : undefined} />
          Check
        </Button>
        <Button variant="ghost" size="icon-sm" aria-label={`Remove ${account.label}`} onClick={onRemove}>
          <Trash2 />
        </Button>
      </div>
    </li>
  )
}

function AddAPIKeyForm({ encrypted }: { encrypted: boolean }) {
  const queryClient = useQueryClient()
  const [label, setLabel] = useState('')
  const [apiKey, setAPIKey] = useState('')
  const add = useMutation({
    mutationFn: () => addAPIKeyAccount(label.trim(), apiKey.trim()),
    onSuccess: a => {
      queryClient.invalidateQueries({ queryKey: claudeAccountsKey })
      toast.success(`Added ${a.label}`)
      setLabel('')
      setAPIKey('')
    },
    onError: (err: Error) => toast.error(err.message),
  })
  return (
    <form
      className="space-y-4"
      onSubmit={e => {
        e.preventDefault()
        add.mutate()
      }}
    >
      <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
        <div className="space-y-1.5">
          <Label htmlFor="account-label">Label</Label>
          <Input id="account-label" value={label} onChange={e => setLabel(e.target.value)} maxLength={100} required />
        </div>
        <div className="space-y-1.5">
          <Label htmlFor="account-key">Console API key</Label>
          <Input
            id="account-key"
            type="password"
            autoComplete="new-password"
            spellCheck={false}
            className="font-mono"
            value={apiKey}
            onChange={e => setAPIKey(e.target.value)}
            required
          />
        </div>
      </div>
      <p className="text-xs text-muted-foreground">
        The key is write-only: it is never shown or sent back.{' '}
        {encrypted
          ? 'It is stored encrypted with ARTEX_CREDENTIAL_KEY.'
          : 'ARTEX_CREDENTIAL_KEY is not set, so it is stored in plaintext in the data directory.'}
      </p>
      <Button type="submit" size="sm" disabled={add.isPending}>
        {add.isPending ? 'Adding...' : 'Add API key account'}
      </Button>
    </form>
  )
}

export default function ClaudeAccountsTab() {
  const queryClient = useQueryClient()
  const { data, isLoading, error, refetch, isFetching } = useQuery({ queryKey: claudeAccountsKey, queryFn: getClaudeAccounts })
  const { data: system } = useQuery({ queryKey: ['system'], queryFn: getDataDir })
  const [pendingRemove, setPendingRemove] = useState<ClaudeAccount | null>(null)
  const remove = useMutation({
    mutationFn: (id: string) => removeClaudeAccount(id),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: claudeAccountsKey })
      toast.success('Account removed')
      setPendingRemove(null)
    },
    onError: (err: Error) => {
      toast.error(err.message)
      setPendingRemove(null)
    },
  })
  const dataDir = system?.data_dir || './pentest'

  return (
    <div className="space-y-4 md:space-y-6">
      <Card>
        <CardHeader>
          <CardTitle>Claude accounts</CardTitle>
          <CardDescription>
            Conversations run as the host login, the server's own, unless they choose one of these accounts when
            they start. Each account keeps its login and transcripts in its own directory under the data directory.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          {error && <p className="text-sm text-destructive">Failed to load accounts: {(error as Error).message}</p>}
          <ul className="space-y-2">
            <li className="flex items-center gap-2 rounded-md border border-dashed border-border p-3">
              <Server className="size-4 text-muted-foreground" />
              <span className="text-sm font-medium">Host login</span>
              <span className="font-mono text-xs text-muted-foreground">host</span>
              <Badge variant="secondary">Built-in</Badge>
              <span className="text-xs text-muted-foreground">The login and environment the server runs with.</span>
            </li>
            {isLoading ? (
              <Skeleton className="h-16 rounded-md" />
            ) : (
              data?.accounts.map(a => <AccountRow key={a.id} account={a} onRemove={() => setPendingRemove(a)} />)
            )}
          </ul>
          <p className="text-xs text-muted-foreground">
            Wrap-up still follows usage across the whole engagement, whichever account a conversation uses. Without
            the executor privilege drop (serve as root on Linux), chat agents' commands can read every account's
            login and key, so accounts separate billing there, not secrets.
          </p>
        </CardContent>
      </Card>

      <ClaudeLoginCard />

      <Card>
        <CardHeader>
          <CardTitle>Sign in from a terminal</CardTitle>
          <CardDescription>
            Or run the sign-in yourself in a terminal on the server, attached to the real claude CLI. It adds the same
            kind of account.
          </CardDescription>
        </CardHeader>
        <CardContent className="space-y-3">
          <div className="space-y-1.5">
            <Label>Native install</Label>
            <pre className="overflow-x-auto rounded-md bg-muted p-3 font-mono text-xs">{`artex-cc claude-account add "Work" --data ${dataDir}`}</pre>
          </div>
          <div className="space-y-1.5">
            <Label>In Docker</Label>
            <pre className="overflow-x-auto rounded-md bg-muted p-3 font-mono text-xs">
              docker compose exec -it claude-login artex-cc claude-account add "Work" --callback-relay --data /app/data
            </pre>
          </div>
          <p className="text-xs text-muted-foreground">
            Add <code className="font-mono">--console</code> for an Anthropic Console account,{' '}
            <code className="font-mono">--sso</code> for SSO, or <code className="font-mono">--email you@example.com</code>{' '}
            to fill in the login page. In Docker this needs the claude-login service (<code className="font-mono">COMPOSE_PROFILES=login</code>);
            open the address it prints in a browser on the Docker host. Under Podman, use <code className="font-mono">podman compose exec</code>.
          </p>
          <Button variant="outline" size="sm" disabled={isFetching} onClick={() => refetch()}>
            <RefreshCw className={isFetching ? 'animate-spin' : undefined} />
            Reload accounts
          </Button>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Add an API key account</CardTitle>
          <CardDescription>A Console API key, billed to its Console organization.</CardDescription>
        </CardHeader>
        <CardContent>
          <AddAPIKeyForm encrypted={data?.encrypted ?? false} />
        </CardContent>
      </Card>

      <AlertDialog open={pendingRemove !== null} onOpenChange={o => !o && setPendingRemove(null)}>
        <AlertDialogContent>
          <AlertDialogHeader>
            <AlertDialogTitle>Remove {pendingRemove?.label}?</AlertDialogTitle>
            <AlertDialogDescription>
              This signs the account out and deletes its directory, its login and its transcripts. Conversations that
              used it can no longer resume.
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>Cancel</AlertDialogCancel>
            <AlertDialogAction onClick={() => pendingRemove && remove.mutate(pendingRemove.id)}>Remove</AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
