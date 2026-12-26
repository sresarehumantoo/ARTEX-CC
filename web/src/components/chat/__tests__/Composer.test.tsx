import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render as rtlRender, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { type ReactElement, useState } from 'react'
import { describe, expect, it, vi } from 'vitest'
import { Composer } from '../Composer'

function render(ui: ReactElement) {
  return rtlRender(<QueryClientProvider client={new QueryClient()}>{ui}</QueryClientProvider>)
}

const base = {
  text: '',
  onTextChange: vi.fn(),
  onSubmit: vi.fn(),
  onStop: vi.fn(),
  models: [],
  model: 'sonnet',
  onModelChange: vi.fn(),
  status: null,
}

describe('Composer', () => {
  it('shows the account picker when accounts are given', () => {
    render(
      <Composer
        {...base}
        accounts={[
          { id: 'host', label: 'Host login' },
          { id: 'work', label: 'Work' },
        ]}
        account="work"
        onAccountChange={vi.fn()}
      />,
    )
    expect(screen.getByRole('combobox', { name: 'Claude account' })).toHaveTextContent('Work')
  })

  it('has no account picker without accounts', () => {
    render(<Composer {...base} />)
    expect(screen.queryByRole('combobox', { name: 'Claude account' })).toBeNull()
  })

  it('announces a picked model that is not running yet', () => {
    render(<Composer {...base} modelNote="Your next message restarts Claude on Opus." />)
    expect(screen.getByRole('status')).toHaveTextContent('restarts Claude on Opus')
  })

  it('sends with Enter, also while Claude works', async () => {
    const onSubmit = vi.fn()
    render(<Composer {...base} text="also check port 8443" status="running" onSubmit={onSubmit} />)
    await userEvent.type(screen.getByRole('textbox', { name: 'Message' }), '{Enter}')
    expect(onSubmit).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('button', { name: 'Stop' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Send' })).toBeEnabled()
  })

  it('does not send an empty message or one already on its way', async () => {
    const onSubmit = vi.fn()
    const { unmount } = render(<Composer {...base} onSubmit={onSubmit} />)
    await userEvent.type(screen.getByRole('textbox', { name: 'Message' }), '{Enter}')
    unmount()
    render(<Composer {...base} text="hello" sending onSubmit={onSubmit} />)
    await userEvent.type(screen.getByRole('textbox', { name: 'Message' }), '{Enter}')
    expect(onSubmit).not.toHaveBeenCalled()
  })

  it('inserts a mention where scrollIntoView returns a promise, as in Chrome', async () => {
    Element.prototype.scrollIntoView = (() => Promise.resolve()) as never
    const results = [
      { type: 'asset', id: 4, title: 'api.example.com' },
      { type: 'finding', id: 2, title: 'IDOR on api' },
    ]
    vi.stubGlobal('fetch', () => Promise.resolve(new Response(JSON.stringify({ results }))))
    function Controlled() {
      const [text, setText] = useState('')
      return <Composer {...base} text={text} onTextChange={setText} />
    }
    render(<Controlled />)
    const box = screen.getByRole('textbox', { name: 'Message' })
    await userEvent.type(box, 'see @api')
    await screen.findByRole('listbox')
    await userEvent.keyboard('{ArrowDown}{Enter}')
    expect(box).toHaveValue('see @finding:2 ')
    vi.unstubAllGlobals()
  })
})
