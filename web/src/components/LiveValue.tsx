import { useEffect, useRef, useState } from 'react'

// Marks a number that changed while the page was open. Pass undefined until the
// first value has loaded, so loading does not count as a change.
export function LiveValue({ value }: { value: number | string | undefined }) {
  const last = useRef(value)
  const [changes, setChanges] = useState(0)

  useEffect(() => {
    if (value === undefined || value === last.current) return
    if (last.current !== undefined) setChanges(n => n + 1)
    last.current = value
  }, [value])

  return (
    <span className="relative tabular-nums">
      {value ?? <span className="text-muted-foreground">-</span>}
      {changes > 0 && (
        <span
          key={changes}
          aria-hidden="true"
          data-testid="value-changed"
          className="pointer-events-none absolute -inset-x-1.5 inset-y-0 animate-out rounded-md bg-emerald-500/25 duration-1000 fade-out fill-mode-forwards"
        />
      )}
    </span>
  )
}
