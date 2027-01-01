import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { AuthChecking, AuthError, AuthShell } from '../components/AuthShell'
import { PasswordInput } from '../components/PasswordInput'
import { Button } from '../components/ui/button'
import { Label } from '../components/ui/label'
import { Spinner } from '../components/ui/spinner'
import { checkAuthStatus, login, returnPath } from '../lib/auth'
import { authErrorText, SERVER_UNREACHABLE } from '../lib/authError'

const SSO_ERRORS = new Map([
  ['refused', 'Your account is not allowed to sign in here. Ask the operator of this server to add it.'],
  ['unavailable', 'The sign-in provider cannot be reached. Try again later, or use the password.'],
  ['canceled', 'The sign-in was canceled at the provider, or the provider does not allow it. Try again, or use the password.'],
  ['limited', 'Too many single sign-on attempts failed. Try again in 15 minutes, or use the password.'],
  ['failed', 'Single sign-on did not work. Try again. The server log has the reason.'],
])

export default function Login() {
  const navigate = useNavigate()
  const location = useLocation()
  const query = new URLSearchParams(location.search)
  const from = (location.state as { from?: string } | null)?.from ?? returnPath(query.get('next'))
  const [password, setPassword] = useState('')
  const ssoError = SSO_ERRORS.get(query.get('sso') ?? '')
  const [error, setError] = useState('')
  const [oidc, setOidc] = useState(false)
  const [loading, setLoading] = useState(false)
  const [checking, setChecking] = useState(true)
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    checkAuthStatus()
      .then(({ initialized, auth_required, oidc }) => {
        setOidc(!!oidc)
        if (!auth_required) navigate('/', { replace: true })
        else if (!initialized) navigate('/setup', { replace: true })
      })
      .catch(() => setError(SERVER_UNREACHABLE))
      .finally(() => setChecking(false))
  }, [navigate])

  async function handleSubmit(e: FormEvent) {
    e.preventDefault()
    setLoading(true)
    setError('')
    try {
      await login(password)
      navigate(from, { replace: true })
    } catch (err) {
      setError(authErrorText(err))
      setLoading(false)
      inputRef.current?.focus()
      inputRef.current?.select()
    }
  }

  if (checking) return <AuthChecking label="Checking sign-in status" />

  return (
    <AuthShell title="Sign in" description={oidc ? 'Use your password or single sign-on to continue to ARTEX-CC.' : 'Enter your password to continue to ARTEX-CC.'}>
      <form onSubmit={handleSubmit} className="flex flex-col gap-4">
        <div className="space-y-1.5">
          <Label htmlFor="password">Password</Label>
          <PasswordInput
            ref={inputRef}
            id="password"
            value={password}
            onChange={e => setPassword(e.target.value)}
            className="h-10"
            autoFocus
            autoComplete="current-password"
            aria-invalid={error ? true : undefined}
            aria-describedby={error ? 'login-error' : undefined}
          />
        </div>
        {error && <AuthError id="login-error">{error}</AuthError>}
        <Button type="submit" className="h-10 w-full" disabled={loading || !password}>
          {loading && <Spinner aria-hidden="true" />}
          {loading ? 'Signing in' : 'Sign in'}
        </Button>
      </form>
      {oidc && (
        <div className="flex flex-col gap-4">
          {ssoError && !error && <AuthError id="sso-error">{ssoError}</AuthError>}
          <Button variant="outline" className="h-10 w-full" asChild>
            <a href={`/oidc/login?next=${encodeURIComponent(from)}`}>Sign in with SSO</a>
          </Button>
        </div>
      )}
    </AuthShell>
  )
}
