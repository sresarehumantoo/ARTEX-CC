import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render as rtlRender, screen } from '@testing-library/react'
import type { ReactElement } from 'react'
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
})
