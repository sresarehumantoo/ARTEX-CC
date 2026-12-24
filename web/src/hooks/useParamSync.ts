import { useEffect } from 'react'
import { useHref, useLocation, useSearchParams } from 'react-router-dom'

const DELAY_MS = 300

// Mirrors page state in the query string, leaving out empty values.
export function useParamSync(values: Record<string, string>) {
  const [searchParams, setSearchParams] = useSearchParams()
  const href = useHref(useLocation().pathname)
  const current = searchParams.toString()
  const query = new URLSearchParams(Object.entries(values).filter(([, v]) => v)).toString()

  useEffect(() => {
    if (query === current) return
    const timer = setTimeout(() => {
      // This page stays mounted while the next one loads. Writing then would
      // navigate back here.
      if (window.location.pathname === href) setSearchParams(query, { replace: true })
    }, DELAY_MS)
    return () => clearTimeout(timer)
  }, [query, current, href, setSearchParams])
}
