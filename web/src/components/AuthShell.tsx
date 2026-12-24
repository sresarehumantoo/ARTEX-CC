import type { ReactNode } from 'react'
import { BrandMark } from './BrandMark'
import { Spinner } from './ui/spinner'

interface AuthShellProps {
  title: string
  description: string
  children: ReactNode
}

export function AuthShell({ title, description, children }: AuthShellProps) {
  return (
    <div className="flex min-h-dvh bg-background text-foreground">
      <div className="hidden flex-col items-center justify-center bg-slate-950 p-12 text-center lg:flex lg:w-1/3">
        <div className="relative flex items-center justify-center">
          <div className="absolute size-80 rounded-full border border-sky-400/10" />
          <div className="absolute size-60 rounded-full border border-sky-400/15" />
          <div className="absolute size-40 rounded-full border border-sky-400/20" />
          <BrandMark className="relative size-24" />
        </div>
        <p className="relative mt-24 text-2xl font-bold tracking-tight text-slate-50">
          ARTEX<span className="text-sky-400">-CC</span>
        </p>
      </div>
      <main className="flex w-full items-center justify-center px-6 py-12 lg:w-2/3">
        <div className="w-full max-w-sm space-y-8">
          <div className="space-y-3 text-center">
            <BrandMark className="mx-auto mb-6 size-14 lg:hidden" />
            <h1 className="text-2xl font-medium tracking-tight">{title}</h1>
            <p className="text-muted-foreground">{description}</p>
          </div>
          {children}
        </div>
      </main>
    </div>
  )
}

export function AuthChecking({ label }: { label: string }) {
  return (
    <div className="flex min-h-dvh items-center justify-center bg-background text-muted-foreground">
      <Spinner aria-label={label} className="size-5 animate-in fade-in delay-300 duration-200 fill-mode-backwards" />
    </div>
  )
}

export function AuthError({ id, children }: { id: string; children: string }) {
  return (
    <p id={id} role="alert" className="rounded-lg border border-destructive/30 bg-destructive/10 px-3 py-2 text-sm text-red-700 dark:text-red-300">
      {children}
    </p>
  )
}
