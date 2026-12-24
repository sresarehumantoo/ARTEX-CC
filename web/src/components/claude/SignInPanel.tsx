import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { LogIn, RefreshCw, TerminalSquare } from 'lucide-react'
import { signInPath } from '../../lib/api/accounts'
import { Button } from '../ui/button'

function Panel({ icon, title, children }: { icon: ReactNode; title: string; children: ReactNode }) {
  return (
    <div className="flex animate-in flex-col items-center gap-3 text-center duration-200 fade-in">
      <div className="flex size-12 items-center justify-center rounded-full bg-primary/10 text-primary">{icon}</div>
      <h2 className="text-base font-medium">{title}</h2>
      {children}
    </div>
  )
}

function CheckAgain({ checking, onRecheck, variant }: { checking: boolean; onRecheck: () => void; variant: 'default' | 'ghost' }) {
  return (
    <Button size={variant === 'default' ? 'default' : 'sm'} variant={variant} disabled={checking} onClick={onRecheck}>
      <RefreshCw className={checking ? 'animate-spin' : undefined} />
      Check again
    </Button>
  )
}

export function SignInPanel({ account, checking, onRecheck }: { account: string; checking: boolean; onRecheck: () => void }) {
  return (
    <Panel icon={<LogIn className="size-6" />} title="Sign in to Claude to start">
      <p className="max-w-sm text-sm text-muted-foreground">
        Conversations run on a Claude account, and {account} is not signed in. Use a Claude subscription, an Anthropic
        Console account or SSO.
      </p>
      <Button asChild>
        <Link to={signInPath('chat')}>
          <LogIn />
          Sign in to Claude
        </Link>
      </Button>
      <div className="flex flex-wrap items-center justify-center gap-x-1 text-xs text-muted-foreground">
        Already signed in on the server?
        <CheckAgain checking={checking} onRecheck={onRecheck} variant="ghost" />
      </div>
    </Panel>
  )
}

export function NoBinaryPanel({ checking, onRecheck }: { checking: boolean; onRecheck: () => void }) {
  return (
    <Panel icon={<TerminalSquare className="size-6" />} title="Claude Code was not found">
      <p className="max-w-sm text-sm text-muted-foreground">
        Conversations run the <code className="font-mono">claude</code> command, and the server cannot find it. Install
        Claude Code there, or restart ARTEX with <code className="font-mono">ARTEX_CLAUDE_BIN</code> set to its path.
      </p>
      <CheckAgain checking={checking} onRecheck={onRecheck} variant="default" />
    </Panel>
  )
}
