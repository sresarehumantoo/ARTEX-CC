import { Link } from 'react-router-dom'
import { AlertTriangle } from 'lucide-react'
import { HOST_ACCOUNT, accountsPath, signInPath } from '../../lib/api/accounts'
import type { useClaudeSignIn } from '../../hooks/useClaudeSignIn'
import type { Conversation, ConversationStatus } from '../../lib/chat-types'
import { Button } from '../ui/button'

// Shown over the composer when the conversation's account has no login or its
// last turn failed on the credential. It never blocks sending: the status may
// be out of date.
export function ConversationSignInNotice({
  conversation,
  status,
  signIn,
  onUseAccount,
}: {
  conversation: Conversation
  status: ConversationStatus | null
  signIn: ReturnType<typeof useClaudeSignIn>
  onUseAccount: (id: string) => void
}) {
  const id = conversation.account_id || HOST_ACCOUNT
  const signedOut = signIn.stateOf(id) === 'signed_out'
  const authFailed = conversation.health?.auth_failed ?? false
  if (status === 'running' || !(signedOut || authFailed || signIn.noBinary)) return null

  // claude keeps a session's transcript with the account that started it.
  const locked = Boolean(conversation.session_id)
  const label = signIn.labelOf(id)
  const other = signIn.signedIn.find(a => a !== id)
  const login = signedOut || signIn.usesLogin(id)

  let text = `${label} is not signed in to Claude, so messages will fail.`
  if (signIn.noBinary) text = 'The server cannot find the claude command, so messages will fail.'
  else if (!signedOut) text = `The last turn failed because Claude did not accept the credentials of ${label}.`

  let hint = ''
  if (signIn.noBinary) hint = 'Install Claude Code on the server, or restart ARTEX with ARTEX_CLAUDE_BIN set to its path.'
  else if (!login) hint = 'Check the key, token or provider it runs with, then send again.'
  else if (locked) hint = 'A new sign-in adds an account. This conversation keeps its own, so continue in a new one.'

  return (
    <div
      role="status"
      className="flex animate-in flex-wrap items-center gap-x-3 gap-y-2 border-t border-amber-500/30 bg-amber-500/10 px-3 py-2 text-sm duration-200 fade-in"
    >
      <AlertTriangle className="size-4 shrink-0 text-amber-600 dark:text-amber-400" />
      <div className="min-w-0 flex-1 basis-64">
        <p>{text}</p>
        {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
      </div>
      <div className="flex flex-wrap gap-2">
        {(signedOut || signIn.noBinary) && (
          <Button size="sm" variant="ghost" disabled={signIn.recheck.isPending} onClick={() => signIn.recheck.mutate(signIn.noBinary ? HOST_ACCOUNT : id)}>
            Check again
          </Button>
        )}
        {!signIn.noBinary && (
          <>
            <Button size="sm" variant={other ? 'outline' : 'default'} asChild>
              {login ? (
                <Link to={signInPath('chat', locked ? undefined : conversation.id)}>Sign in to Claude</Link>
              ) : (
                <Link to={accountsPath}>Open Claude accounts</Link>
              )}
            </Button>
            {other && (
              <Button size="sm" onClick={() => onUseAccount(other)}>
                {locked ? 'New conversation with' : 'Switch to'} {signIn.labelOf(other)}
              </Button>
            )}
          </>
        )}
      </div>
    </div>
  )
}
