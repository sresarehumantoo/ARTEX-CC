import { useSyncExternalStore, type ComponentType } from 'react'

type PageModule = Promise<{ default: ComponentType }>

const PENDING_DELAY = 150

let loading = 0
let pending = false
const listeners = new Set<() => void>()

function setPending(value: boolean) {
  if (pending === value) return
  pending = value
  for (const listener of listeners) listener()
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => { listeners.delete(listener) }
}

// Navigation is a React transition, so the old page stays up while a new page's
// chunk loads. Tracking the load is what lets the shell show that it is on its way.
function tracked(load: () => PageModule) {
  return () => {
    loading++
    const timer = setTimeout(() => setPending(true), PENDING_DELAY)
    return load().finally(() => {
      clearTimeout(timer)
      loading--
      if (loading === 0) setPending(false)
    })
  }
}

const imports = {
  '/tasks': () => import('../pages/Tasks'),
  '/commands': () => import('../pages/Commands'),
  '/usage': () => import('../pages/Usage'),
  '/workspace': () => import('../pages/Workspace'),
  '/graph': () => import('../pages/Graph'),
  '/findings': () => import('../pages/Findings'),
  '/traffic': () => import('../pages/Traffic'),
  '/activity': () => import('../pages/Activity'),
  '/assets': () => import('../pages/Assets'),
  '/coverage': () => import('../pages/Coverage'),
  '/report': () => import('../pages/Report'),
  '/credentials': () => import('../pages/Credentials'),
  '/search': () => import('../pages/Search'),
  '/chat': () => import('../pages/Chat'),
  '/agents': () => import('../pages/Agents'),
  '/mcp-servers': () => import('../pages/Mcp'),
  '/tools': () => import('../pages/Tools'),
  '/intercept': () => import('../pages/Intercept'),
  '/logs': () => import('../pages/Logs'),
  '/settings': () => import('../pages/Settings'),
  '/scope': () => import('../pages/Scope'),
  '/login': () => import('../pages/Login'),
  '/setup': () => import('../pages/Setup'),
} satisfies Record<string, () => PageModule>

export const pageLoaders = Object.fromEntries(
  Object.entries(imports).map(([path, load]) => [path, tracked(load)]),
) as Record<keyof typeof imports, () => PageModule>

export function preloadPage(path: string) {
  if (path in imports) imports[path as keyof typeof imports]().catch(() => undefined)
}

export function usePagePending() {
  return useSyncExternalStore(subscribe, () => pending)
}
