import { describe, it, expect, vi } from 'vitest'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { ReactNode } from 'react'
import { HealthBar, fallbackSummary, healthSignals, resetTime } from '../HealthBar'
import { Transcript } from '../Transcript'
import type { ChatEvent, ChatHealth } from '../../../lib/chat-types'

vi.stubGlobal(
  'ResizeObserver',
  class {
    observe() {}
    unobserve() {}
    disconnect() {}
  },
)

const wrapper = ({ children }: { children: ReactNode }) => (
  <QueryClientProvider client={new QueryClient()}>{children}</QueryClientProvider>
)

const FIVE_HOUR_RESET = 4102462800
const SEVEN_DAY_RESET = 4102833600
const sameDay = new Date(FIVE_HOUR_RESET * 1000)
const longBefore = new Date((FIVE_HOUR_RESET - 30 * 24 * 60 * 60) * 1000)

const limited: ChatHealth = {
  requested_model: 'sonnet',
  model: 'claude-opus-5-5',
  model_mismatch: true,
  rate_limit: {
    status: 'rejected',
    rate_limit_type: 'five_hour',
    resets_at: FIVE_HOUR_RESET,
    windows: {
      five_hour: { utilization: 1, resets_at: FIVE_HOUR_RESET, status: 'rejected' },
      seven_day: { utilization: 0.3, resets_at: SEVEN_DAY_RESET, status: 'allowed' },
    },
  },
  terminal_reason: 'api_error',
  api_error: 'usage_limit_reached',
  error_results: 1,
}

describe('resetTime', () => {
  it('shows only the time on the same day and adds the date otherwise', () => {
    const time = new Date(FIVE_HOUR_RESET * 1000).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' })
    expect(resetTime(FIVE_HOUR_RESET, sameDay)).toBe(time)
    const date = new Date(FIVE_HOUR_RESET * 1000).toLocaleDateString([], { month: 'short', day: 'numeric' })
    expect(resetTime(FIVE_HOUR_RESET, longBefore)).toBe(`${date}, ${time}`)
  })
})

describe('HealthBar', () => {
  it('shows the usage limit with its reset time and labeled meters', () => {
    render(<HealthBar status="limited" health={limited} now={longBefore} />)
    expect(screen.getByRole('group', { name: 'Conversation health' })).toBeInTheDocument()
    expect(screen.getByText(`Usage limit, resets ${resetTime(FIVE_HOUR_RESET, longBefore)}`)).toBeInTheDocument()
    expect(screen.getByRole('progressbar', { name: '5h usage' })).toHaveAttribute('aria-valuenow', '100')
    expect(screen.getByRole('progressbar', { name: '7d usage' })).toHaveAttribute('aria-valuenow', '30')
    expect(screen.getByText('Model: claude-opus-5-5')).toHaveAttribute('title', 'Requested sonnet')
    expect(screen.queryByText(/^Stopped:/)).not.toBeInTheDocument()
  })

  it('opens the details that tooltips cannot show on touch', async () => {
    render(<HealthBar status="limited" health={limited} now={longBefore} />)
    await userEvent.click(screen.getByRole('button', { name: 'Health details' }))
    expect(screen.getByRole('progressbar', { name: '5-hour limit' })).toBeInTheDocument()
    expect(screen.getByText(`Resets ${resetTime(SEVEN_DAY_RESET, longBefore)}`)).toBeInTheDocument()
    expect(screen.getByText('Requested sonnet')).toBeInTheDocument()
  })

  it('ignores a rate limit whose reset time has passed', () => {
    const after = new Date((SEVEN_DAY_RESET + 60) * 1000)
    const { container } = render(<HealthBar status="idle" health={{ rate_limit: limited.rate_limit }} now={after} />)
    expect(container).toBeEmptyDOMElement()
  })

  it('renders nothing for a healthy conversation', () => {
    const { container } = render(<HealthBar status="idle" health={{ model: 'claude-sonnet-5-5', requested_model: 'sonnet' }} />)
    expect(container).toBeEmptyDOMElement()
  })
})

describe('healthSignals', () => {
  it('reports retries, refusals and repeated error stops', () => {
    const labels = healthSignals('idle', {
      api_retries: 2,
      last_retry_error: 'overloaded',
      refusal: 'cyber',
      terminal_reason: 'model_error',
      error_results: 3,
      rate_limit: { status: 'allowed_warning', utilization: 0.91, rate_limit_type: 'five_hour' },
    }).map(s => s.label)
    expect(labels).toEqual(['Near usage limit (91%)', 'Retrying (2)', 'Refused: cyber', 'Stopped: model_error x3'])
  })

  it('shows the background tasks an idle conversation still runs', () => {
    expect(healthSignals('idle', { background_tasks: 2 }).map(s => s.label)).toEqual(['2 background tasks'])
    expect(healthSignals('idle', { background_tasks: 1 }).map(s => s.label)).toEqual(['1 background task'])
    expect(healthSignals('running', { background_tasks: 2 })).toEqual([])
  })

  it('names the choices after a refusal instead of an API error', () => {
    const [badge, ...rest] = healthSignals('idle', { refusal: 'cyber', terminal_reason: 'api_error', error_results: 1 })
    expect(rest).toEqual([])
    expect(badge.label).toBe('Refused: cyber')
    expect(badge.title).toContain('Pick another model below')
    expect(badge.title).toContain('Start a new conversation')
    expect(badge.title).toContain('Cyber Verification Program')
    expect(healthSignals('idle', { refusal: 'bio' })[0].title).not.toContain('Cyber Verification')
  })

  it('shows a safeguard fallback without a requested model and hides the duplicate model badge', () => {
    const fallback = {
      original_model: 'claude-opus-5-5',
      fallback_model: 'claude-opus-4-8',
      category: 'cyber',
      scope: 'session',
      reason: 'Opus 4.8 is answering instead.',
    }
    const signals = healthSignals('idle', { model: 'claude-opus-4-8', fallback })
    expect(signals).toEqual([
      {
        label: 'Fallback: opus-4-8 (cyber)',
        variant: 'high',
        title: expect.stringMatching(
          /^Safeguards moved this conversation from claude-opus-5-5 to claude-opus-4-8 \(cyber\)\n\nOpus 4\.8 is answering instead\.\n\nTo go back to claude-opus-5-5, keep it picked, end Claude's process/,
        ),
      },
    ])
    const requested = healthSignals('idle', {
      requested_model: 'claude-opus-5-5',
      model: 'claude-opus-4-8',
      model_mismatch: true,
      fallback,
    })
    expect(requested.map(s => s.label)).toEqual(['Fallback: opus-4-8 (cyber)'])

    render(<HealthBar status="idle" health={{ model: 'claude-opus-4-8', fallback }} />)
    const badge = screen.getByText('Fallback: opus-4-8 (cyber)')
    expect(badge).not.toHaveClass('hidden')
    expect(badge.getAttribute('title')).toContain('Opus 4.8 is answering instead.')
  })

  it('words a subagent-only fallback as the subagent\'s', () => {
    const fb = { original_model: 'claude-opus-5-5', fallback_model: 'claude-opus-4-8', category: 'cyber', scope: 'local' }
    expect(fallbackSummary(fb)).toBe(
      "Safeguards moved a subagent's request from claude-opus-5-5 to claude-opus-4-8 (cyber). The conversation stays on its own model",
    )
  })

  it('shows no model badge when no model was requested', () => {
    expect(healthSignals('idle', { model: 'claude-opus-4-8' })).toEqual([])
  })

  it('flags a limited conversation even before health arrives', () => {
    expect(healthSignals('limited', undefined).map(s => s.label)).toEqual(['Usage limit reached'])
  })
})

describe('Transcript notices', () => {
  const retry = (seq: number, attempt: number): ChatEvent => ({
    seq,
    kind: 'api_retry',
    text: `API retry ${attempt}/10 in 1s`,
    api_error: 'overloaded',
    time: '2100-01-01T00:00:00Z',
  })

  it('shows the safeguard notice and where the model fell back', () => {
    render(
      <Transcript
        events={[
          { seq: 1, kind: 'user', text: 'go', time: '2100-01-01T00:00:00Z' },
          {
            seq: 2,
            kind: 'notice',
            text: "Opus 5.5's safeguards stopped the response above · continuing once with that noted",
            time: '2100-01-01T00:00:00Z',
          },
          {
            seq: 3,
            kind: 'model_fallback',
            text: 'Opus 4.8 is answering instead.',
            fallback: { original_model: 'claude-opus-5-5', fallback_model: 'claude-opus-4-8', category: 'cyber' },
            time: '2100-01-01T00:00:00Z',
          },
        ]}
      />,
      { wrapper },
    )
    expect(screen.getByText(/safeguards stopped the response above/)).toBeInTheDocument()
    expect(
      screen.getByText('Safeguards moved this conversation from claude-opus-5-5 to claude-opus-4-8 (cyber)'),
    ).toBeInTheDocument()
    expect(screen.getByText('Opus 4.8 is answering instead.')).toBeInTheDocument()
  })

  it('explains a refusal no other model answered and how its turn ended', () => {
    const time = '2100-01-01T00:00:00Z'
    render(
      <Transcript
        events={[
          { seq: 1, kind: 'user', text: 'go', time },
          { seq: 2, kind: 'refusal', refusal: { model: 'claude-opus-5-5', category: 'cyber' }, time },
          { seq: 3, kind: 'result', is_error: true, stop_reason: 'refusal', time },
        ]}
      />,
      { wrapper },
    )
    expect(screen.getByText('claude-opus-5-5 declined this request (cyber), and no other model answered it.')).toBeInTheDocument()
    expect(screen.getByText(/Pick another model below/)).toBeInTheDocument()
    expect(screen.getByRole('link', { name: /Cyber Verification Program/ })).toHaveAttribute('href', expect.stringContaining('support.claude.com'))
    expect(screen.getByText(/^Turn refused at/)).toBeInTheDocument()
  })

  it('marks a message a later one replaced and keeps both', () => {
    render(
      <Transcript
        events={[
          { seq: 1, kind: 'text', text: 'Partial answer', message_id: 'm1', time: '2100-01-01T00:00:00Z' },
          { seq: 2, kind: 'text', text: 'Full answer', message_id: 'm2', supersedes: ['m1'], time: '2100-01-01T00:00:00Z' },
        ]}
      />,
      { wrapper },
    )
    expect(screen.getByText('Partial answer')).toBeInTheDocument()
    expect(screen.getByText('Full answer')).toBeInTheDocument()
    expect(screen.getAllByText(/^Withdrawn:/)).toHaveLength(1)
  })

  it('keeps only the latest retry of a turn and is not a live region', () => {
    render(
      <Transcript
        events={[
          { seq: 1, kind: 'user', text: 'go', time: '2100-01-01T00:00:00Z' },
          retry(2, 1),
          retry(3, 2),
          { seq: 4, kind: 'user', text: 'again', time: '2100-01-01T00:00:00Z' },
          retry(5, 1),
        ]}
      />,
      { wrapper },
    )
    expect(screen.queryByText(/API retry 1\/10/, { selector: 'div' })).toBeInTheDocument()
    expect(screen.getByText(/API retry 2\/10/)).toBeInTheDocument()
    expect(screen.getAllByText(/API retry/)).toHaveLength(2)
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })
})
