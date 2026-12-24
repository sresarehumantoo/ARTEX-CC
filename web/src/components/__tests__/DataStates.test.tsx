import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { ErrorNotice } from '../DataStates'

describe('ErrorNotice', () => {
  it('points at the logs when the server answered with an error', () => {
    render(<ErrorNotice what="findings" error={new Error('503 Service Unavailable')} />)
    expect(screen.getByRole('alert')).toHaveTextContent('Failed to load findings: 503 Service Unavailable')
    expect(screen.getByRole('alert')).toHaveTextContent('Logs page')
  })

  it('points at the server when there was no answer', () => {
    render(<ErrorNotice what="findings" error={new Error('Failed to fetch')} />)
    expect(screen.getByRole('alert')).toHaveTextContent('Check that the ARTEX server is running.')
  })

  it('says older data is still shown when a refresh failed', () => {
    render(<ErrorNotice what="findings" error={new Error('503')} stale />)
    expect(screen.getByRole('alert')).toHaveTextContent('Failed to refresh findings')
    expect(screen.getByRole('alert')).toHaveTextContent('Showing the last data that loaded.')
  })
})
