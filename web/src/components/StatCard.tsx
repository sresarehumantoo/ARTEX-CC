import type { LucideIcon } from 'lucide-react'
import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { cn } from '../lib/utils'
import { LiveValue } from './LiveValue'
import { Card, CardContent, CardHeader, CardTitle } from './ui/card'

export function StatCard({
  icon: Icon,
  title,
  value,
  valueClass,
  to,
  children,
}: {
  icon: LucideIcon
  title: string
  value: string | number | undefined
  valueClass?: string
  to?: string
  children?: ReactNode
}) {
  const card = (
    <Card className={cn('h-full gap-2', to && 'transition-colors duration-150 group-hover/stat:bg-muted/50')}>
      <CardHeader>
        <div className="flex items-center gap-2">
          <Icon className="size-4 shrink-0 text-muted-foreground" />
          <CardTitle className="min-w-0 text-sm">{title}</CardTitle>
        </div>
      </CardHeader>
      <CardContent>
        <div className={cn('text-2xl font-semibold text-foreground', valueClass)}>
          <LiveValue value={value} />
        </div>
        {children && <div className="mt-1.5 text-sm text-muted-foreground">{children}</div>}
      </CardContent>
    </Card>
  )
  if (!to) return card
  return (
    <Link to={to} className="group/stat block rounded-xl">
      {card}
    </Link>
  )
}
