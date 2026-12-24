import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react'
import { cn } from '../lib/utils'

// Owns the scroller in place of ui/table's container, so a table can keep a
// sticky header and show a fade on the side that has more columns.
export function ScrollTable({
  framed = true,
  stickyHeader = false,
  className,
  children,
}: {
  framed?: boolean
  stickyHeader?: boolean
  className?: string
  children: ReactNode
}) {
  const scroller = useRef<HTMLDivElement>(null)
  const [more, setMore] = useState({ left: false, right: false })

  const measure = useCallback(() => {
    const el = scroller.current
    if (!el) return
    const left = el.scrollLeft > 1
    const right = el.scrollLeft + el.clientWidth < el.scrollWidth - 1
    setMore(m => (m.left === left && m.right === right ? m : { left, right }))
  }, [])

  useEffect(measure)

  useEffect(() => {
    const el = scroller.current
    if (!el) return
    const ro = new ResizeObserver(measure)
    ro.observe(el)
    return () => ro.disconnect()
  }, [measure])

  const fade = 'pointer-events-none absolute inset-y-0 z-20 w-10 transition-opacity duration-150 print:hidden'
  const from = framed ? 'from-card' : 'from-background'

  return (
    <div className={cn('relative min-w-0', framed && 'overflow-hidden rounded-lg border border-border bg-card', className)}>
      <div
        ref={scroller}
        onScroll={measure}
        className={cn(
          'h-full overflow-auto [&_[data-slot=table-container]]:overflow-visible',
          stickyHeader &&
            '[&_thead_th]:sticky [&_thead_th]:top-0 [&_thead_th]:z-10 [&_thead_th]:bg-card [&_thead_th]:shadow-[inset_0_-1px_0_var(--border)]',
        )}
      >
        {children}
      </div>
      <div aria-hidden="true" className={cn(fade, 'left-0 bg-linear-to-r to-transparent', from, more.left ? 'opacity-100' : 'opacity-0')} />
      <div aria-hidden="true" className={cn(fade, 'right-0 bg-linear-to-l to-transparent', from, more.right ? 'opacity-100' : 'opacity-0')} />
    </div>
  )
}
