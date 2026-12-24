import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { LogIn, X } from 'lucide-react'
import { useClaudeSignIn } from '../../hooks/useClaudeSignIn'
import { signInPath } from '../../lib/api/accounts'
import { Button } from '../ui/button'

const DISMISSED_KEY = 'artex-claude-sign-in-dismissed'

export function DashboardSignInNotice() {
  const { signedOutEverywhere, signedIn } = useClaudeSignIn()
  const [dismissed, setDismissed] = useState(() => localStorage.getItem(DISMISSED_KEY) !== null)
  const anySignedIn = signedIn.length > 0

  useEffect(() => {
    if (!anySignedIn) return
    localStorage.removeItem(DISMISSED_KEY)
    setDismissed(false)
  }, [anySignedIn])

  if (!signedOutEverywhere || dismissed) return null

  return (
    <div
      role="status"
      className="flex animate-in items-center gap-3 rounded-lg border border-border bg-card px-3 py-2 text-sm duration-200 fade-in"
    >
      <LogIn className="size-4 shrink-0 text-muted-foreground" />
      <p className="min-w-0 flex-1">Claude is not signed in, so chat conversations cannot run yet.</p>
      <Button size="sm" asChild>
        <Link to={signInPath()}>Sign in</Link>
      </Button>
      <Button
        size="icon-sm"
        variant="ghost"
        aria-label="Dismiss the sign-in notice"
        onClick={() => {
          localStorage.setItem(DISMISSED_KEY, '1')
          setDismissed(true)
        }}
      >
        <X />
      </Button>
    </div>
  )
}
