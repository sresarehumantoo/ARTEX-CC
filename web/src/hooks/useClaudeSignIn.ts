import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { toast } from 'sonner'
import {
  HOST_ACCOUNT,
  accountLabel,
  accountState,
  accountStatus,
  claudeAccountsKey,
  claudeHostKey,
  getClaudeAccounts,
  getHostClaude,
  hostStatusText,
  refreshClaudeAccount,
  refreshHostClaude,
} from '../lib/api/accounts'
import type { SignInState } from '../lib/api/accounts'

const KEY_METHODS = ['api_key', 'api_key_helper', 'oauth_token', 'third_party']

// Which Claude accounts are signed in, by id, with HOST_ACCOUNT for the
// server's own login. An account that is loading or cannot be checked is
// unknown, which is never a reason to ask for a sign-in.
export function useClaudeSignIn() {
  const qc = useQueryClient()
  const { data: accountsData } = useQuery({ queryKey: claudeAccountsKey, queryFn: getClaudeAccounts })
  const { data: host } = useQuery({
    queryKey: claudeHostKey,
    queryFn: getHostClaude,
    staleTime: 30_000,
    refetchOnWindowFocus: true,
  })
  const accounts = accountsData?.accounts ?? []

  function stateOf(id: string): SignInState {
    if (id === HOST_ACCOUNT) return host?.state ?? 'unknown'
    const account = accounts.find(a => a.id === id)
    return account ? accountState(account) : 'unknown'
  }

  function labelOf(id: string) {
    return accountLabel(accounts, id === HOST_ACCOUNT ? undefined : id)
  }

  // False for an account that runs on a key, token or cloud provider, which a
  // sign-in would not repair.
  function usesLogin(id: string) {
    if (id === HOST_ACCOUNT) return host?.reason !== 'environment' && !KEY_METHODS.includes(host?.auth_method ?? '')
    return accounts.find(a => a.id === id)?.kind !== 'api_key'
  }

  const ids = [HOST_ACCOUNT, ...accounts.map(a => a.id)]

  const recheck = useMutation({
    mutationFn: async (id: string) => {
      if (id === HOST_ACCOUNT) {
        const status = await refreshHostClaude()
        qc.setQueryData(claudeHostKey, status)
        return { state: status.state, text: hostStatusText(status) }
      }
      const account = await refreshClaudeAccount(id)
      await qc.invalidateQueries({ queryKey: claudeAccountsKey })
      return { state: accountState(account), text: accountStatus(account) }
    },
    onSuccess: ({ state, text }, id) => {
      if (state === 'signed_in') toast.success(`${labelOf(id)} is signed in`)
      else toast.error(`${labelOf(id)}: ${text}`)
    },
    onError: (err: Error) => toast.error(err.message),
  })

  return {
    accounts,
    host,
    stateOf,
    labelOf,
    usesLogin,
    recheck,
    signedIn: ids.filter(id => stateOf(id) === 'signed_in'),
    signedOutEverywhere: accountsData !== undefined && ids.every(id => stateOf(id) === 'signed_out'),
    noBinary: host?.reason === 'no_binary',
  }
}
