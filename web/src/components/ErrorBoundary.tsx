import { Component, type ErrorInfo, type ReactNode } from 'react'
import { Button } from './ui/button'

// How Chrome, Firefox and Safari word a page chunk that is gone, usually because the server was upgraded.
const CHUNK_ERROR = /dynamically imported module|Importing a module script failed/i

interface Props {
  children: ReactNode
  resetKey?: string
}

interface State {
  hasError: boolean
  error: Error | null
}

export class ErrorBoundary extends Component<Props, State> {
  constructor(props: Props) {
    super(props)
    this.state = { hasError: false, error: null }
  }

  static getDerivedStateFromError(error: Error): State {
    return { hasError: true, error }
  }

  componentDidCatch(error: Error, info: ErrorInfo) {
    console.error('ErrorBoundary caught:', error, info.componentStack)
  }

  componentDidUpdate(prevProps: Props, prevState: State) {
    // An error caught in the same update that changed resetKey must stay, or the new page would throw twice.
    if (prevState.hasError && prevProps.resetKey !== this.props.resetKey) {
      this.setState({ hasError: false, error: null })
    }
  }

  render() {
    if (this.state.hasError) {
      const message = this.state.error?.message
      const chunkFailed = CHUNK_ERROR.test(message ?? '')
      return (
        <div role="alert" className="flex h-full items-center justify-center p-6">
          <div className="flex flex-col items-center gap-4 text-center">
            <p className="text-lg font-medium text-foreground">
              {chunkFailed ? 'This page could not be loaded' : 'Something went wrong'}
            </p>
            <p className="max-w-md text-sm text-muted-foreground">
              {chunkFailed
                ? 'ARTEX-CC may have been updated since this tab was opened, or the server cannot be reached. Reload to get the current version.'
                : message || 'An unexpected error occurred.'}
            </p>
            {chunkFailed ? (
              <Button variant="secondary" onClick={() => window.location.reload()}>Reload</Button>
            ) : (
              <Button variant="secondary" onClick={() => this.setState({ hasError: false, error: null })}>Try again</Button>
            )}
          </div>
        </div>
      )
    }
    return this.props.children
  }
}
