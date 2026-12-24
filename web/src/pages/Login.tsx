import { useEffect, useRef, useState, type FormEvent } from 'react'
import { useLocation, useNavigate } from 'react-router-dom'
import { AuthChecking, AuthError, AuthShell } from '../components/AuthShell'
import { PasswordInput } from '../components/PasswordInput'
import { Button } from '../components/ui/button'
import { Label } from '../components/ui/label'
import { Spinner } from '../components/ui/spinner'
import { checkAuthStatus, login } from '../lib/auth'
import { authErrorText, SERVER_UNREACHABLE } from '../lib/authError'

export default function Login() {
  const navigate = useNavigate()
  const location = useLocation()
  const from = (location.state as { from?: string } | null)?.from ?? '/'
  const [password, setPassword] = useState('')
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(false)
  const [checking, setChecking] = useState(true)
  const inputRef = useRef<HTMLInputElement>(null)

  useEffect(() => {
    checkAuthStatus()
      .then(({ initialized, auth_required }) => {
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
    <AuthShell title="Sign in" description="Enter your password to continue to ARTEX-CC.">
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
    </AuthShell>
  )
}
