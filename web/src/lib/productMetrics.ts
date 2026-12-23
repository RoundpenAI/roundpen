import { createContext, useCallback, useEffect, useRef, useState } from 'react'
import { useLocation } from 'react-router-dom'
import { api } from '../api/client'

type Participation = { analyticsAvailable?: boolean; analytics?: boolean }
export const MetricsContext = createContext<Participation & { setEnabled?: (enabled: boolean) => void; visit?: (name: 'browser') => void }>({})

// Only fixed feature names cross the network. Never send a pathname, a
// route parameter, a query, a referrer, or text from the page.
function feature(path: string) {
  if (/^\/a\/[^/]+\/s\//.test(path)) return 'chat'
  if (/^\/a\/[^/]+\/routines\//.test(path)) return 'routines'
  if (path.endsWith('/chat')) return
  switch (path.split('/')[1]) {
    case 'a': return 'assistants'
    case 'runs': return 'history'
    case 'workspace': return 'workspace'
    case 'projects': return 'projects'
    case 'issues': return 'issues'
    case 'store': return 'store'
    case 'feedback': return 'feedback'
    case 'settings': return 'settings'
    case 'admin': return 'admin'
  }
}

export function useProductMetrics() {
  const { pathname, search } = useLocation()
  const [preference, setPreference] = useState<Participation>({})
  const seen = useRef('')
  useEffect(() => {
    const controller = new AbortController()
    api<Participation>('/v1/me/product-metrics', { signal: controller.signal })
      .then(value => { if (!controller.signal.aborted) setPreference(prev => ({ ...value, ...prev })) })
      .catch(() => {})
    return () => controller.abort()
  }, [])
  const enabled = preference.analyticsAvailable && preference.analytics
  const visit = useCallback((module: 'approvals' | 'browser' | NonNullable<ReturnType<typeof feature>>) => {
    if (!enabled || document.hidden) return
    void api<void>('/v1/me/product-metrics', {
      method: 'POST', headers: { 'X-Product-Metrics': '1' }, body: JSON.stringify({ module }),
    }).catch(() => {})
  }, [enabled])
  const module = feature(pathname)
  const key = pathname + (module === 'chat' ? '?' + new URLSearchParams(search).get('run') : '')
  useEffect(() => {
    if (!enabled || !module) return
    function record() {
      if (!module || document.hidden || seen.current === key) return
      seen.current = key
      visit(module)
    }
    record()
    document.addEventListener('visibilitychange', record)
    return () => document.removeEventListener('visibilitychange', record)
  }, [key, enabled, module, visit])
  return { ...preference, visit, setEnabled: (analytics: boolean) => setPreference({ analyticsAvailable: true, analytics }) }
}
