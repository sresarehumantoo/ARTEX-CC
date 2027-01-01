import { beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { MemoryRouter, Route, Routes } from 'react-router-dom'

const checkAuthStatus = vi.hoisted(() => vi.fn())
const login = vi.hoisted(() => vi.fn())
const initAuth = vi.hoisted(() => vi.fn())
vi.mock('../../lib/auth', async original => ({ ...(await original<typeof import('../../lib/auth')>()), checkAuthStatus, login, initAuth }))

const { default: Login } = await import('../Login')
const { default: Setup } = await import('../Setup')

function renderAt(path: string) {
  return render(
    <MemoryRouter initialEntries={[path]}>
      <Routes>
        <Route path="/login" element={<Login />} />
        <Route path="/setup" element={<Setup />} />
        <Route path="/" element={<p>Home</p>} />
      </Routes>
    </MemoryRouter>,
  )
}

beforeEach(() => {
  window.location.hash = ''
  login.mockReset()
  initAuth.mockReset()
})

describe('Login', () => {
  beforeEach(() => checkAuthStatus.mockResolvedValue({ initialized: true, auth_required: true }))

  it('explains a wrong password and puts focus back on the field', async () => {
    const user = userEvent.setup()
    login.mockRejectedValue(new Error('invalid password'))
    renderAt('/login')
    const field = await screen.findByLabelText('Password')
    expect(field).toHaveFocus()

    await user.type(field, 'nope')
    await user.click(screen.getByRole('button', { name: 'Sign in' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Incorrect password. Try again.')
    expect(field).toHaveFocus()
    expect(field).toBeInvalid()
  })

  it('says the server is unreachable when no response arrives', async () => {
    const user = userEvent.setup()
    login.mockRejectedValue(new TypeError('Failed to fetch'))
    renderAt('/login')
    await user.type(await screen.findByLabelText('Password'), 'secret{Enter}')
    expect(await screen.findByRole('alert')).toHaveTextContent('Cannot reach the ARTEX-CC server')
  })

  it('shows and hides what was typed', async () => {
    const user = userEvent.setup()
    renderAt('/login')
    const field = await screen.findByLabelText('Password')
    expect(field).toHaveAttribute('type', 'password')
    await user.click(screen.getByRole('button', { name: 'Show characters' }))
    expect(field).toHaveAttribute('type', 'text')
    await user.click(screen.getByRole('button', { name: 'Hide characters' }))
    expect(field).toHaveAttribute('type', 'password')
  })
})

describe('Login with SSO', () => {
  const ssoLink = () => screen.queryByRole('link', { name: 'Sign in with SSO' })

  it('offers it beside the password only when the server has it', async () => {
    checkAuthStatus.mockResolvedValue({ initialized: true, auth_required: true, oidc: true })
    renderAt('/login')
    expect(await screen.findByLabelText('Password')).toHaveFocus()
    expect(ssoLink()).toHaveAttribute('href', '/oidc/login?next=%2F')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('is absent without a provider, whatever the address says', async () => {
    checkAuthStatus.mockResolvedValue({ initialized: true, auth_required: true, oidc: false })
    renderAt('/login?sso=failed')
    await screen.findByLabelText('Password')
    expect(ssoLink()).not.toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it.each([
    ['refused', 'not allowed to sign in here'],
    ['unavailable', 'or use the password'],
    ['canceled', 'canceled at the provider'],
    ['limited', 'Try again in 15 minutes'],
    ['failed', 'The server log has the reason'],
  ])('explains %s and leaves the password usable', async (reason, text) => {
    checkAuthStatus.mockResolvedValue({ initialized: true, auth_required: true, oidc: true })
    renderAt(`/login?sso=${reason}`)
    expect(await screen.findByRole('alert')).toHaveTextContent(text)
    expect(screen.getByLabelText('Password')).toBeValid()
  })

  it.each(['Call+this+number', 'constructor', '__proto__'])('shows nothing for %s', async reason => {
    checkAuthStatus.mockResolvedValue({ initialized: true, auth_required: true, oidc: true })
    renderAt(`/login?sso=${reason}`)
    await screen.findByLabelText('Password')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('keeps the page named in the address, and only one of this server', async () => {
    checkAuthStatus.mockResolvedValue({ initialized: true, auth_required: true, oidc: true })
    const { unmount } = renderAt('/login?next=%2Fgraph&sso=failed')
    await screen.findByLabelText('Password')
    expect(ssoLink()).toHaveAttribute('href', '/oidc/login?next=%2Fgraph')
    unmount()
    renderAt('/login?next=%2F%2Fevil.example')
    await screen.findByLabelText('Password')
    expect(ssoLink()).toHaveAttribute('href', '/oidc/login?next=%2F')
  })

  it('replaces its message by that of a wrong password', async () => {
    const user = userEvent.setup()
    checkAuthStatus.mockResolvedValue({ initialized: true, auth_required: true, oidc: true })
    login.mockRejectedValue(new Error('invalid password'))
    renderAt('/login?sso=failed')
    await user.type(await screen.findByLabelText('Password'), 'nope{Enter}')
    await screen.findByText('Incorrect password. Try again.')
    expect(screen.getAllByRole('alert')).toHaveLength(1)
  })

  it('comes back to the page that asked for the login', async () => {
    checkAuthStatus.mockResolvedValue({ initialized: true, auth_required: true, oidc: true })
    render(
      <MemoryRouter initialEntries={[{ pathname: '/login', state: { from: '/findings?id=3' } }]}>
        <Login />
      </MemoryRouter>,
    )
    await screen.findByLabelText('Password')
    expect(ssoLink()).toHaveAttribute('href', '/oidc/login?next=%2Ffindings%3Fid%3D3')
  })
})

describe('Setup', () => {
  beforeEach(() => checkAuthStatus.mockResolvedValue({ initialized: false, auth_required: true }))

  it('does not submit passwords that differ, and says so', async () => {
    const user = userEvent.setup()
    renderAt('/setup')
    await user.type(await screen.findByLabelText('Setup token'), 'tok')
    await user.type(screen.getByLabelText('Password'), 'longenough')
    await user.type(screen.getByLabelText('Confirm password'), 'longenouhg{Enter}')
    expect(screen.getByText('The passwords do not match.')).toBeInTheDocument()
    expect(initAuth).not.toHaveBeenCalled()

    await user.clear(screen.getByLabelText('Confirm password'))
    await user.type(screen.getByLabelText('Confirm password'), 'longenough{Enter}')
    expect(initAuth).toHaveBeenCalledWith('longenough', 'tok')
    expect(await screen.findByText('Home')).toBeInTheDocument()
  })

  it('starts on the password when the link carried the token', async () => {
    window.location.hash = '#token=abc'
    renderAt('/setup')
    expect(await screen.findByLabelText('Setup token')).toHaveValue('abc')
    expect(screen.getByLabelText('Password')).toHaveFocus()
  })

  it('says login is off instead of showing a form that cannot work', async () => {
    const user = userEvent.setup()
    checkAuthStatus.mockResolvedValue({ initialized: false, auth_required: false })
    renderAt('/setup')
    expect(await screen.findByRole('heading', { name: 'Login is off' })).toBeInTheDocument()
    expect(screen.getByText(/restart it with --auth/)).toBeInTheDocument()
    expect(screen.queryByLabelText('Password')).not.toBeInTheDocument()

    await user.click(screen.getByRole('link', { name: 'Go to the Dashboard' }))
    expect(await screen.findByText('Home')).toBeInTheDocument()
  })
})
