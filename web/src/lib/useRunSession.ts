import { useEffect, useEffectEvent, useRef, useState } from 'react'
import {
  agents,
  assistantsApi,
  auth,
  noteIfStreamUnauthorized,
  type AgentMessage,
  type AgentMessageMeta,
  type AgentSession,
  type AssistTicket,
  type StoredRunStatus,
  ApiError,
} from '../api'
import { pendingPermForSession } from './pendingPerm'
import {
  WS_CONNECT_TIMEOUT_MS,
  wsCloseDetail,
  wsConnectTimeoutDetail,
  wsReconnectDelayMs,
  type WsUiStatus,
} from '../lib/sessionWsUi'
import {
  drainOutbox,
  enqueueOutbox,
} from '../lib/sessionOutbox'
import {
  detachStream,
  shouldApplyStreamOpen,
  streamLooksOpen,
  STREAM_CLOSED,
  STREAM_CONNECTING,
  STREAM_OPEN,
  type ChatStreamHandle,
} from '../lib/sessionStreamConnect'
import { readPermMode } from '../pages/chat/sessionChatHelpers'
import { responseLooksUnauthorized } from './sessionAuth'

type PermReq = {
  runId?: string
  title: string
  options: { optionId: string; name: string; kind?: string }[]
  ticketId: string
  requestId?: string
  input?: unknown
}

function isBrowserTool(title: string): boolean {
  return title.startsWith('browser_')
}

function nowIso(): string {
  return new Date().toISOString()
}

function isStreamingMessage(m: AgentMessage): boolean {
  return m.meta?.status === 'in_progress' || m.meta?.status === 'pending'
}

export type RunAction =
  | { type: 'enqueue'; text: string }
  | { type: 'interrupt' }
  | { type: 'steer_queued' | 'interrupt_queued' | 'unqueue'; id: string }

type RunOptions = { reviewOf?: string; useRules?: boolean; executor?: string; continueChat?: boolean; repository?: string; retryOf?: string }

function finishTurn(prev: AgentMessage[], stopReason: string, status?: StoredRunStatus): AgentMessage[] {
  const last = prev.at(-1)
  const start = prev.findLastIndex(m => m.role === 'user' && m.meta?.type !== 'steer')
  if (!last || start < 0) return prev
  if (status) prev = prev.with(start, { ...prev[start], runStatus: status })
  if (last.meta?.stopReason) return prev
  const rows = prev.map((m, i) => {
    if (i <= start || !isStreamingMessage(m)) return m
    // A missing tool result is not evidence that a write succeeded.
    const status = m.role !== 'tool' ? 'completed'
      : stopReason === 'cancelled' ? 'cancelled' : 'failed'
    return { ...m, meta: { ...m.meta, status } }
  })
  if (last.meta?.type === 'agent_message') {
    rows[rows.length - 1] = { ...last, createdAt: nowIso(), meta: { type: 'assistant', stopReason } }
  } else {
    rows.push({
      id: 'end-' + last.id, sessionId: last.sessionId, role: 'event', content: '',
      meta: { type: 'end', stopReason }, createdAt: nowIso(),
    })
  }
  return rows
}

function upsertToolMessage(
  prev: AgentMessage[],
  sessionId: string,
  patch: {
    changes?: AgentMessageMeta['changes']
    runId?: string
    toolId: string
    title?: string
    status?: string
    kind?: string
    input?: unknown
    output?: unknown
  },
): AgentMessage[] {
  const start = prev.findLastIndex(m => m.role === 'user' && m.meta?.type !== 'steer')
  if (patch.runId && prev[start]?.runId && prev[start].runId !== patch.runId) return prev
  const idx = prev.findLastIndex(m => m.role === 'tool' && m.meta?.toolId === patch.toolId)
  if (idx >= 0 && idx > start) {
    const cur = prev[idx]
    const next = [...prev]
    next[idx] = {
      ...cur,
      content:
        typeof patch.output === 'string'
          ? patch.output
          : patch.output !== undefined
            ? formatUnknown(patch.output)
            : cur.content,
      meta: {
        ...cur.meta,
        changes: patch.changes ?? cur.meta?.changes,
        type: 'tool_call',
        toolId: patch.toolId,
        title: patch.title || cur.meta?.title,
        status: patch.status || cur.meta?.status,
        kind: patch.kind || cur.meta?.kind,
        input: patch.input !== undefined ? patch.input : cur.meta?.input,
        output: patch.output !== undefined ? patch.output : cur.meta?.output,
      },
    }
    return next
  }
  return [
    ...prev,
    {
      id: `tool-${prev.length}-${patch.toolId}`,
      sessionId,
      runId: patch.runId,
      role: 'tool',
      content:
        typeof patch.output === 'string'
          ? patch.output
          : patch.output !== undefined
            ? formatUnknown(patch.output)
            : '',
      meta: {
        type: 'tool_call',
        toolId: patch.toolId,
        title: patch.title || patch.toolId,
        status: patch.status || 'pending',
        kind: patch.kind,
        changes: patch.changes,
        input: patch.input,
        output: patch.output,
      },
      createdAt: nowIso(),
    },
  ]
}

function formatUnknown(value: unknown): string {
  if (value == null) return ''
  if (typeof value === 'string') return value
  try {
    return JSON.stringify(value, null, 2)
  } catch {
    return String(value)
  }
}

/** Parse one SSE chunk buffer; returns leftover incomplete text. */
function consumeSSE(chunk: string, onData: (json: string) => void): string {
  const parts = chunk.split('\n\n')
  const rest = parts.pop() ?? ''
  for (const block of parts) {
    const dataLines: string[] = []
    for (const line of block.split('\n')) {
      if (line.startsWith('data:')) {
        dataLines.push(line.slice(5).trimStart())
      }
    }
    if (dataLines.length) onData(dataLines.join('\n'))
  }
  return rest
}

export function useRunSession(id: string, refreshPending: () => Promise<void>, client: 'review' | { onRejected: (text: string, options: RunOptions) => void; onQueueFailure: (text: string) => void }) {
  const reviewing = client === 'review'
  const restoreDraft = useEffectEvent((text: string, options: RunOptions) => {
    if (client !== 'review') client.onRejected(text, options)
  })
  const restoreQueued = useEffectEvent((text: string) => {
    if (client !== 'review') client.onQueueFailure(text)
  })
  const submitted = useRef<AgentMessage | null>(null)
  const [retry, setRetry] = useState(0)
  const [queued, setQueued] = useState(false)
  const [session, setSession] = useState<AgentSession | null>(null)
  const [messages, setMessages] = useState<AgentMessage[]>([])
  const [busy, setBusy] = useState(false)
  const [activeRunId, setActiveRunId] = useState('')
  const [canSteer, setCanSteer] = useState(false)
  const [pendingRuns, setPendingRuns] = useState<{id: string; text: string}[]>([])
  const [directing, setDirecting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [perm, setPerm] = useState<PermReq | null>(null)
  const [browserSeen, setBrowserSeen] = useState(false)
  const wsRef = useRef<ChatStreamHandle | null>(null)
  const optionsRef = useRef<RunOptions>({})
  const outboxRef = useRef<string[]>([])
  const version = useRef(0)
  const localTurn = useRef(false)
  const [histReady, setHistReady] = useState(false)
  const [statusReady, setStatusReady] = useState(false)
  const [pendingReady, setPendingReady] = useState(false)
  const statusReadyRef = useRef(false)
  const answeredTickets = useRef(new Set<string>())
  const [wsStatus, setWsStatus] = useState<WsUiStatus>('connecting')
  const [wsDetail, setWsDetail] = useState<string | null>(null)
  const wsOpen = wsStatus === 'open'
  const [autoMode, setAutoMode] = useState(false)
  const [deciding, setDeciding] = useState<string | null>(null)
  const [approvalError, setApprovalError] = useState<string | null>(null)

  useEffect(() => {
    let cancelled = false
    ;(async () => {
      try {
        const [sess, hist] = await Promise.all([
          agents.getSession(id),
          agents.messages(id),
        ])
        if (cancelled) return
        setSession(sess)
        setMessages(hist.messages ?? [])
        setHistReady(true)
      } catch (e) {
        if (!cancelled) setError(e instanceof ApiError ? e.message : String(e))
      }
    })()
    return () => {
      cancelled = true
    }
  }, [id, retry])

  // The phone WebView can open the event stream without delivering its body.
  // Pending tickets already carry the request id and options, so approval
  // can be shown and answered from REST while the stream stays silent.
  useEffect(() => {
    if (!id || !histReady) return
    let disposed = false
    let restTicket: string | null = null
    const apply = (tickets: AssistTicket[]) => {
      if (disposed || statusReadyRef.current) return
      const next = pendingPermForSession(tickets, id)
      setPendingReady(true)
      if (next) {
        if (answeredTickets.current.has(next.ticketId)) return
        restTicket = next.ticketId
        setPerm(next)
        return
      }
      if (restTicket) {
        const gone = restTicket
        restTicket = null
        setPerm((current) => current?.ticketId === gone ? null : current)
      }
    }
    const load = async () => {
      try {
        const res = await assistantsApi.pendingTickets()
        apply(res.tickets ?? [])
      } catch {
        if (!disposed) setPendingReady(true)
      }
    }
    void load()
    const timer = window.setInterval(() => { void load() }, 3000)
    return () => {
      disposed = true
      window.clearInterval(timer)
    }
  }, [id, histReady])

  useEffect(() => {
    if (!id || !histReady) return
    let disposed = false
    let attempt = 0
    let retryTimer: number | null = null
    let openTimer: number | null = null
    let announcedOpen = false
    let openedBefore = false
    let observing = false
    let queueVersion = -1
    let stream: ChatStreamHandle | null = null
    let abort: AbortController | null = null

    const syncHistory = async (handle: ChatStreamHandle) => {
      const snapshot = version.current
      try {
        const hist = await agents.messages(id)
        if (disposed || handle !== wsRef.current || snapshot !== version.current) return
        const saved = hist.messages ?? []
        setMessages(prev => {
          const previous = prev.findLast(m => m.role === 'user')
          const current = saved.findLast(m => m.role === 'user')
          if (current?.runNumber && previous?.runNumber) {
            // Resuming an earlier Run can lower the ordinal.
            if (current.meta?.type === 'follow_up' || previous.meta?.type === 'follow_up') {
              return Date.parse(current.createdAt) >= Date.parse(previous.createdAt) ? saved : prev
            }
            return current.runNumber >= previous.runNumber ? saved : prev
          }
          const count = (rows: AgentMessage[]) => rows.filter(m => m.role === 'user').length
          return count(saved) >= count(prev) ? saved : prev
        })
      } catch (e) {
        if (!disposed && handle === wsRef.current) setError(e instanceof Error ? e.message : String(e))
      }
    }

    const clearOpenTimer = () => {
      if (openTimer != null) {
        window.clearTimeout(openTimer)
        openTimer = null
      }
    }

    const markOpen = (handle: ChatStreamHandle) => {
      if (!shouldApplyStreamOpen(disposed, wsRef.current, handle)) return false
      if (!streamLooksOpen(handle)) return false
      clearOpenTimer()
      attempt = 0
      setWsDetail(null)
      setWsStatus('open')
      if (announcedOpen) return false
      setAutoMode(false)
      announcedOpen = true
      if (openedBefore && !outboxRef.current.length) void syncHistory(handle)
      openedBefore = true
      return true
    }

    const abandonUnauthorized = () => {
      disposed = true
      clearOpenTimer()
      if (retryTimer != null) {
        window.clearTimeout(retryTimer)
        retryTimer = null
      }
      if (abort) {
        abort.abort()
        abort = null
      }
    }

    const loginStillValid = async () => {
      try {
        await auth.me()
        return true
      } catch (e) {
        return !(e instanceof ApiError && e.status === 401)
      }
    }

    const scheduleReconnect = (detail: string) => {
      void (async () => {
        if (disposed) return
        if (!(await loginStillValid())) {
          abandonUnauthorized()
          return
        }
        if (disposed) return
        setWsStatus('error')
        setWsDetail(detail)
        setBusy(false)
        const delay = wsReconnectDelayMs(attempt)
        attempt += 1
        if (retryTimer != null) window.clearTimeout(retryTimer)
        retryTimer = window.setTimeout(connect, delay)
      })()
    }

    const flushOutbox = () => {
      const { remaining, items } = drainOutbox(outboxRef.current)
      outboxRef.current = remaining
      setQueued(false)
      for (const text of items) {
        localTurn.current = true
        setBusy(true)
        setError(null)
        void agents.sessionAction(id, { type: 'prompt', text, ...optionsRef.current }).catch(() => {
          outboxRef.current = enqueueOutbox(outboxRef.current, text)
          setQueued(true)
        })
      }
    }

    const handleFrame = (handle: ChatStreamHandle, raw: string) => {
      if (disposed || wsRef.current !== handle) return
      if (markOpen(handle)) flushOutbox()
      try {
        const msg = JSON.parse(raw) as {
          type: string
          rejected?: boolean
          runId?: string
          runStatus?: StoredRunStatus
          event?: {
            number?: number
            startedAt?: string
            repository?: string
            executor?: string
            type?: string
            text?: string
            title?: string
            status?: string
            kind?: string
            changes?: AgentMessageMeta['changes']
            steps?: AgentMessageMeta['steps']
            reviewOf?: string
            useRules?: boolean
            toolId?: string
            input?: unknown
            output?: unknown
            id?: string
          }
          message?: string
          stopReason?: string
          ticketId?: string
          requestId?: string
          title?: string
          options?: { optionId: string; name: string; kind?: string }[]
          steer?: boolean
          queueVersion?: number
          version?: number
          pending?: {id: string; text: string}[]
          items?: {id: string; text: string}[]
          busy?: boolean
          perm?: PermReq
        }
        // 'done' already unlocked the composer. The subsequent Git metadata
        // event must not make the session busy again or refresh over a new turn.
        if (msg.type === 'hello' || (msg.type === 'event' && msg.event?.type === 'run_finished')) return
        version.current++
        if (!localTurn.current && !observing &&
          (msg.type === 'status' || msg.type === 'event' || msg.type === 'permission_request')) {
          observing = true
          void syncHistory(handle)
        }
        if (msg.type === 'queue_failed') {
          if (msg.event?.text) restoreQueued(msg.event.text)
          setError(msg.message || 'error')
          return
        }
        if (msg.type === 'queue') {
          if (msg.version != null && msg.version < queueVersion) return
          queueVersion = msg.version ?? queueVersion
          setPendingRuns(msg.items ?? [])
          return
        }
        if (msg.type === 'status') {
          setActiveRunId(msg.busy ? msg.runId ?? '' : '')
          setCanSteer(!!msg.steer)
          if ((msg.queueVersion ?? 0) >= queueVersion) {
            queueVersion = msg.queueVersion ?? 0
            setPendingRuns(msg.pending ?? [])
          }
          statusReadyRef.current = true
          setStatusReady(true)
          if (msg.busy || !localTurn.current) setBusy(!!msg.busy)
          if (msg.perm?.ticketId) {
            setPerm(msg.perm)
            setApprovalError(null)
          } else {
            setPerm(null)
          }
          return
        }
        if (msg.type === 'event' && msg.event) {
          setBusy(true)
          const e = msg.event
          const runId = msg.runId || e.id
          if ((e.type === 'run_started' || e.type === 'run_follow_up') && runId) {
            setActiveRunId(runId)
            const followUp = e.type === 'run_follow_up'
            const user: AgentMessage = {
              role: 'user', id: followUp && e.id ? e.id : runId, sessionId: id, runId, runNumber: e.number,
              content: e.text ?? '', createdAt: e.startedAt ?? nowIso(), repository: e.repository,
              runStatus: followUp ? 'running' : undefined,
              meta: followUp ? { type: 'follow_up', executor: e.executor } : { executor: e.executor, reviewOf: e.reviewOf, useRules: e.useRules },
            }
            const local = localTurn.current
            setMessages(prev => {
              if (prev.some(m => m.id === user.id)) return prev
              const last = prev.at(-1)
              if (local && last?.role === 'user' && !last.runId) return [...prev.slice(0, -1), user]
              return [...prev, user]
            })
            return
          }
          if (e.type === 'steer' && e.id && runId) {
            setMessages(prev => prev.some(m => m.id === e.id) ? prev : [...prev, {
              id: e.id!, runId, sessionId: id, role: 'user', content: e.text ?? '',
              createdAt: nowIso(), meta: { type: 'steer' },
            }])
            return
          }
          if (e.type === 'agent_message' && e.text) {
            setMessages((prev) => {
              const last = prev[prev.length - 1]
              const lastTyp = last?.meta?.type
              if (
                last && last.role === 'assistant' &&
                (lastTyp === 'agent_message' || !lastTyp) &&
                isStreamingMessage(last) && !last.meta?.toolId
              ) {
                return [...prev.slice(0, -1), { ...last, content: last.content + e.text }]
              }
              return [
                ...prev,
                {
                  id: `stream-${Date.now()}`,
                  sessionId: id,
                  role: 'assistant',
                  content: e.text ?? '',
                  meta: { type: 'agent_message', status: 'in_progress' },
                  createdAt: nowIso(),
                },
              ]
            })
            return
          }
          // Reasoning is neither an answer nor an activity log entry.
          if (e.type === 'agent_thought') return
          if (e.type === 'permission') {
            if ((e.status || 'auto') === 'auto') return
            setMessages((prev) => [
              ...prev,
              {
                id: `perm-${Date.now()}`,
                sessionId: id,
                role: 'permission',
                content: [e.title, e.text].filter(Boolean).join(' · ') || 'permission',
                meta: {
                  type: 'permission',
                  title: e.title,
                  optionId: e.text,
                  outcome: e.status || 'auto',
                },
                createdAt: nowIso(),
              },
            ])
            return
          }
          if (e.type === 'tool_call' || e.type === 'tool_call_update') {
            const toolId = (e.toolId ?? '').trim() || `anon-${Date.now()}`
            const title = (e.title ?? '').trim()
            const status = (e.status ?? '').trim()
            if (isBrowserTool(title)) setBrowserSeen(true)
            if (
              status === 'completed' &&
              /^openhostpath\b/i.test(title.split(/[·—-]/)[0]?.trim() || title)
            ) {
              void import('./fnosHost').then(async ({ parseFnosClientAction, fulfillFnosOpen }) => {
                const action = parseFnosClientAction(e.output)
                if (!action) return
                try { await fulfillFnosOpen(action) } catch { /* standalone */ }
              })
            }
            setMessages((prev) =>
              upsertToolMessage(prev, id, {
                runId: msg.runId, changes: e.changes, toolId,
                title: title || undefined,
                status: status || undefined,
                kind: e.kind,
                input: e.input,
                output: e.output,
              }),
            )
            return
          }
          setMessages((prev) => [
            ...prev,
            {
              id: `${Date.now()}-${prev.length}`,
              sessionId: id,
              role: 'system',
              content: e.text ?? e.type ?? '',
              meta: { type: ['executor_model','plan','repo_rules'].includes(e.type ?? '') ? e.type : 'event', steps: e.steps },
              createdAt: nowIso(),
            },
          ])
        } else if (msg.type === 'permission_request') {
          if (!msg.ticketId) {
            setError('审批请求缺少协助单 ID，请重新连接')
            return
          }
          void refreshPending()
          setApprovalError(null)
          setBusy(true)
          setPerm({
            runId: msg.runId,
            title: msg.title ?? 'Permission',
            options: msg.options ?? [],
            ticketId: msg.ticketId,
            requestId: msg.requestId,
            input: msg.event,
          })
        } else if (msg.type === 'permission_resolved') {
          void refreshPending()
          setPerm((current) =>
            !current || current.ticketId === msg.ticketId || !msg.ticketId ? null : current,
          )
          setDeciding((current) => current === msg.ticketId ? null : current)
          setMessages((prev) => [
            ...prev,
            {
              id: `perm-${msg.ticketId || msg.requestId || Date.now()}`,
              sessionId: id,
              role: 'permission',
              content: msg.message ? `协助单已处理 · ${msg.message}` : '协助单已取消',
              meta: {
                type: 'permission',
                toolId: msg.requestId,
                title: msg.title,
                optionId: msg.message,
                outcome: msg.message ? 'selected' : 'cancelled',
              },
              createdAt: nowIso(),
            },
          ])
        } else if (msg.type === 'done') {
          setActiveRunId('')
          setBusy(false)
          setPerm(null)
          setDeciding(null)
          setMessages(prev => finishTurn(prev, msg.stopReason || 'end_turn', msg.runStatus))
          if (!localTurn.current) void syncHistory(handle)
          observing = false
          localTurn.current = false
          flushOutbox()
        } else if (msg.type === 'error' && msg.rejected) {
          setError(msg.message || 'error')
          if (localTurn.current) {
            setBusy(false)
            localTurn.current = false
            const optimistic = submitted.current
            setMessages(prev => prev.filter(m => m.id !== optimistic?.id))
            restoreDraft(optimistic?.content || '', optionsRef.current)
            void syncHistory(handle)
          }
        } else if (msg.type === 'error') {
          // A tracked failure may arrive after done, even after a new prompt.
          // Keep diagnostics on that run and leave the composer to done.
          if (msg.runId && msg.runStatus) {
            setMessages(prev => {
              const start = prev.findLastIndex(m => m.role === 'user' && m.meta?.type !== 'steer' && m.runId === msg.runId)
              if (start < 0) return prev
              const next = prev.findIndex((m, i) => i > start && m.role === 'user')
              const end = next < 0 ? prev.length : next
              if (prev.slice(start, end).some(m => m.meta?.type === 'error')) return prev
              return [
                ...prev.slice(0, start), { ...prev[start], runStatus: msg.runStatus },
                ...prev.slice(start + 1, end),
                { id: 'error-' + msg.runId, sessionId: id, role: 'event', content: msg.message || 'error',
                  meta: { type: 'error' }, createdAt: nowIso() },
                ...prev.slice(end),
              ]
            })
            return
          }
          setBusy(false)
          if (observing) void syncHistory(handle)
          observing = false
          localTurn.current = false
          const message = msg.message || 'error'
          setError(message)
          setMessages(prev => {
            const last = prev.at(-1)
            if (!last || last.meta?.stopReason || last.meta?.type === 'error') return prev
            return [...finishTurn(prev, 'error', msg.runStatus), {
              id: 'error-' + last.id, sessionId: id, role: 'event', content: message,
              meta: { type: 'error' }, createdAt: nowIso(),
            }]
          })
        }
      } catch {
        /* ignore */
      }
    }

    const connect = () => {
      if (disposed) return
      if (retryTimer != null) {
        window.clearTimeout(retryTimer)
        retryTimer = null
      }
      clearOpenTimer()
      announcedOpen = false
      statusReadyRef.current = false
      setStatusReady(false)
      setAutoMode(false)
      setWsStatus('connecting')
      if (attempt === 0) setWsDetail(null)

      const prev = stream
      stream = null
      if (wsRef.current === prev) wsRef.current = null
      if (abort) {
        abort.abort()
        abort = null
      }
      detachStream(prev)

      const ac = new AbortController()
      queueVersion = -1
      abort = ac
      const handle: ChatStreamHandle = {
        readyState: STREAM_CONNECTING,
        close: () => {
          handle.readyState = STREAM_CLOSED
          ac.abort()
        },
      }
      stream = handle
      wsRef.current = handle

      openTimer = window.setTimeout(() => {
        openTimer = null
        if (disposed || wsRef.current !== handle) return
        if (streamLooksOpen(handle)) return
        detachStream(handle)
        if (wsRef.current === handle) wsRef.current = null
        if (stream === handle) stream = null
        scheduleReconnect(wsConnectTimeoutDetail())
      }, WS_CONNECT_TIMEOUT_MS)

      void (async () => {
        try {
          const eventsUrl = agents.sessionEventsUrl(id)
          const res = await fetch(eventsUrl, {
            credentials: 'include',
            headers: { Accept: 'text/event-stream' },
            signal: ac.signal,
          })
          noteIfStreamUnauthorized(res)
          if (responseLooksUnauthorized(res)) {
            abandonUnauthorized()
            return
          }
          if (!res.ok || !res.body) throw new Error(`events HTTP ${res.status}`)
          handle.readyState = STREAM_OPEN
          if (markOpen(handle)) {
            flushOutbox()
            if (!reviewing) void agents.sessionAction(id, { type: 'auto', mode: readPermMode() }).catch(() => undefined)
          }
          const reader = res.body.getReader()
          const dec = new TextDecoder()
          let buf = ''
          for (;;) {
            const { done, value } = await reader.read()
            if (done) break
            buf += dec.decode(value, { stream: true })
            buf = consumeSSE(buf, (json) => handleFrame(handle, json))
          }
          if (disposed || wsRef.current !== handle) return
          handle.readyState = STREAM_CLOSED
          wsRef.current = null
          if (stream === handle) stream = null
          localTurn.current = false
          observing = false
          setDeciding(null)
          statusReadyRef.current = false
          setStatusReady(false)
          setAutoMode(false)
          scheduleReconnect(wsCloseDetail(1000, 'stream ended'))
        } catch (err) {
          if (ac.signal.aborted || disposed) return
          if (wsRef.current !== handle) return
          handle.readyState = STREAM_CLOSED
          wsRef.current = null
          if (stream === handle) stream = null
          localTurn.current = false
          observing = false
          setDeciding(null)
          statusReadyRef.current = false
          setStatusReady(false)
          setAutoMode(false)
          const detail = err instanceof Error && err.message ? err.message : '事件流连接失败'
          scheduleReconnect(detail)
        }
      })()
    }

    const reconnectNowIfNeeded = () => {
      if (disposed) return
      if (document.visibilityState === 'hidden') return
      const cur = wsRef.current ?? stream
      if (cur && (cur.readyState === STREAM_OPEN || cur.readyState === STREAM_CONNECTING)) return
      attempt = 0
      connect()
    }

    document.addEventListener('visibilitychange', reconnectNowIfNeeded)
    connect()
    return () => {
      disposed = true
      document.removeEventListener('visibilitychange', reconnectNowIfNeeded)
      clearOpenTimer()
      if (retryTimer != null) {
        window.clearTimeout(retryTimer)
        retryTimer = null
      }
      const s = stream
      stream = null
      if (wsRef.current === s) wsRef.current = null
      if (abort) {
        abort.abort()
        abort = null
      }
      detachStream(s)
    }
  }, [id, histReady, refreshPending, reviewing])

  const toggleAuto = () => {
    const next = !autoMode
    if (streamLooksOpen(wsRef.current)) {
      void agents.sessionAction(id, { type: 'auto', enabled: next, mode: next ? 'all' : 'edit' })
        .then(() => setAutoMode(next))
        .catch(() => undefined)
    }
  }

  const submit = (text: string, options: RunOptions = {}) => {
    if (!text.trim() || busy || outboxRef.current.length || !histReady) return
    version.current++
    optionsRef.current = options
    localTurn.current = true
    setError(null)
    const user = {
      id: Date.now() + '-u', sessionId: id, role: 'user', content: text, createdAt: nowIso(), repository: options.repository,
      meta: { executor: options.executor, reviewOf: options.reviewOf, useRules: options.useRules },
    }
    submitted.current = user
    setMessages(prev => [...prev, user])
    if (streamLooksOpen(wsRef.current)) {
      setBusy(true)
      void agents.sessionAction(id, { type: 'prompt', text, ...optionsRef.current }).catch(() => {
        outboxRef.current = enqueueOutbox(outboxRef.current, text)
        setQueued(true)
        setBusy(false)
      })
    } else {
      outboxRef.current = enqueueOutbox(outboxRef.current, text)
      setQueued(true)
    }
  }

  // The server admits the reply to this Run or rejects it. Never put it
  // into the new-prompt outbox, even when the connection drops mid-request.
  const followUp = async (runId: string, text: string) => {
    if (!text.trim() || busy || perm || queued || !histReady || !wsOpen) return false
    version.current++
    setError(null)
    setBusy(true)
    localTurn.current = true
    try {
      await agents.sessionAction(id, { type: 'follow_up', runId, text })
      return true
    } catch (e) {
      localTurn.current = false
      setBusy(false)
      setError(e instanceof Error ? e.message : String(e))
      return false
    }
  }

  const direct = async (runId: string, action: RunAction) => {
    if (!wsOpen || directing || (action.type === 'enqueue' && !action.text.trim())) return false
    setDirecting(true)
    setError(null)
    try {
      await agents.sessionAction(id, action.type === 'unqueue' ? action : { ...action, runId })
      return true
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
      return false
    } finally { setDirecting(false) }
  }

  const cancel = () => {
    if (outboxRef.current.length) {
      const [text] = outboxRef.current
      localTurn.current = false
      outboxRef.current = []
      setQueued(false)
      setMessages(prev => prev.slice(0, -1))
      return text
    }
    if (streamLooksOpen(wsRef.current)) {
      void agents.sessionAction(id, { type: 'cancel' }).catch(e => setError(String(e)))
    }
  }

  const answerPerm = async (option: PermReq['options'][number]) => {
    if (!perm || deciding === perm.ticketId) return
    const ticketId = perm.ticketId
    // The runtime remembers Run decisions. The ticket only resolves this request.
    const runGrant = option.optionId === 'allow_tool' || option.optionId === 'allow_all'
    const resolution = runGrant || option.kind === 'allow_once'
      ? 'allow_once'
      : option.kind === 'allow_always' ? 'permanent' : 'reject'
    setDeciding(ticketId)
    setApprovalError(null)
    try {
      if (perm.requestId) {
        await agents.sessionAction(id, {
          type: 'permission',
          requestId: perm.requestId,
          optionId: option.optionId,
        })
      }
      await assistantsApi.resolveTicket(ticketId, {
        resolution,
        note: option.name || option.optionId,
      })
      answeredTickets.current.add(ticketId)
      setPerm((current) => current?.ticketId === ticketId ? null : current)
      setDeciding((current) => current === ticketId ? null : current)
      void refreshPending()
    } catch (e) {
      setApprovalError(e instanceof Error ? e.message : '提交失败，请重试')
      setDeciding((current) => current === ticketId ? null : current)
    }
  }

  return {
    session, messages, busy, queued, error, perm, browserSeen,
    histReady, statusReady, pendingReady, reload: () => { setError(null); setRetry(n => n + 1) }, wsStatus, wsDetail,
    wsOpen, autoMode, deciding, approvalError, toggleAuto, submit, followUp, cancel, answerPerm,
    direct, activeRunId, canSteer, pendingRuns, directing,
  }
}
