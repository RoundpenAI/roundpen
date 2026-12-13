import {
  createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode,
} from 'react'
import { Navigate } from 'react-router-dom'
import { Spin } from '@douyinfe/semi-ui-19'
import { assistantsApi, type Assistant, type AssistTicket } from '../api'
import { pickHomeAssistant } from '../lib/assistants'
import { DraftContext, RunDrafts } from '../lib/runDrafts'
import { RunWelcome } from './RunHome'

type AssistantLayoutValue = {
  assistants: Assistant[]
  pending: AssistTicket[]
  ready: boolean
  error: string | null
  pendingError: string | null
  refresh: () => Promise<void>
  refreshPending: () => Promise<void>
}

const AssistantLayoutContext = createContext<AssistantLayoutValue | null>(null)

export function useAssistantLayout(): AssistantLayoutValue {
  const ctx = useContext(AssistantLayoutContext)
  if (!ctx) throw new Error('useAssistantLayout must be used inside AssistantLayout')
  return ctx
}

export function AssistantLayout({ children }: { children: ReactNode }) {
  const [assistants, setAssistants] = useState<Assistant[]>([])
  const [pending, setPending] = useState<AssistTicket[]>([])
  const [error, setError] = useState<string | null>(null)
  const [pendingError, setPendingError] = useState<string | null>(null)
  const [ready, setReady] = useState(false)
  const pendingRequest = useRef(0)
  const [drafts] = useState(() => new RunDrafts())

  const refreshPending = useCallback(async () => {
    const request = ++pendingRequest.current
    try {
      const res = await assistantsApi.pendingTickets()
      if (request !== pendingRequest.current) return
      setPending(res.tickets ?? [])
      setPendingError(null)
    } catch (e) {
      if (request === pendingRequest.current) setPendingError(String(e))
    }
  }, [])

  const refresh = useCallback(async () => {
    try {
      const res = await assistantsApi.list()
      setAssistants((res.assistants ?? []).filter(a => a.status !== 'disabled'))
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      setReady(true)
    }
  }, [])

  useEffect(() => {
    void refresh()
    void refreshPending()
    const onFocus = () => { void refreshPending() }
    window.addEventListener('focus', onFocus)
    return () => window.removeEventListener('focus', onFocus)
  }, [refresh, refreshPending])

  const value = useMemo(() => ({
    assistants, pending, ready, error, pendingError, refresh, refreshPending,
  }), [assistants, pending, ready, error, pendingError, refresh, refreshPending])

  return (
    <AssistantLayoutContext.Provider value={value}>
      <DraftContext.Provider value={drafts}>{children}</DraftContext.Provider>
    </AssistantLayoutContext.Provider>
  )
}

export function AssistantsIndexRedirect() {
  const { assistants, ready, error, refresh } = useAssistantLayout()
  if (!ready) return <div className="rp-loading"><Spin /></div>
  const home = pickHomeAssistant(assistants)
  if (!home) return <RunWelcome error={error} retry={refresh} />
  return <Navigate to={`/a/${home.id}/chat`} replace />
}
