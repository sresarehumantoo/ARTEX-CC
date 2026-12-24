import { createContext, useContext, type ReactNode } from 'react'
import { cn } from '../../lib/utils'

const Embedded = createContext(false)

export function EmbeddedPage({ children }: { children: ReactNode }) {
  return <Embedded value={true}>{children}</Embedded>
}

export function useEmbeddedPage() {
  return useContext(Embedded)
}

export function Page({ className, children }: { className?: string; children: ReactNode }) {
  const embedded = useContext(Embedded)
  return <div className={cn('space-y-4', !embedded && 'p-3 md:p-6', className)}>{children}</div>
}

export function PageHeader({
  title,
  description,
  count,
  status,
  actions,
  className,
}: {
  title: string
  description?: ReactNode
  count?: number
  status?: ReactNode
  actions?: ReactNode
  className?: string
}) {
  const embedded = useContext(Embedded)
  if (embedded) {
    if (!actions && !status) return null
    return (
      <div className={cn('flex flex-wrap items-center justify-end gap-2', className)}>
        {status && <div className="mr-auto">{status}</div>}
        {actions}
      </div>
    )
  }
  return (
    <div className={cn('flex flex-wrap items-center gap-x-4 gap-y-2', className)}>
      <div className="min-w-0 flex-1 basis-40">
        <div className="flex items-center gap-2">
          <h1 className="text-lg font-semibold text-foreground md:text-2xl">{title}</h1>
          {count !== undefined && (
            <span className="rounded-md bg-muted px-1.5 py-0.5 text-xs font-medium tabular-nums text-muted-foreground">{count}</span>
          )}
          {status}
        </div>
        {description && <p className="max-w-prose text-sm text-muted-foreground">{description}</p>}
      </div>
      {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
    </div>
  )
}
