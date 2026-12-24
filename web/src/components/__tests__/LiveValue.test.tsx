import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { LiveValue } from '../LiveValue'

describe('LiveValue', () => {
  it('marks a change but not the first load or an equal value', () => {
    const { rerender } = render(<LiveValue value={undefined} />)
    rerender(<LiveValue value={3} />)
    expect(screen.queryByTestId('value-changed')).not.toBeInTheDocument()
    rerender(<LiveValue value={3} />)
    expect(screen.queryByTestId('value-changed')).not.toBeInTheDocument()
    rerender(<LiveValue value={4} />)
    expect(screen.getByText('4')).toBeInTheDocument()
    expect(screen.getByTestId('value-changed')).toBeInTheDocument()
  })
})
