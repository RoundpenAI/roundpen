import { useEffect, useEffectEvent, useRef, useState } from 'react'
import {
  agents,
  assistantsApi,
  type AgentMessage,
  type AgentSession,
  type StoredRunStatus,
  ApiError,
} from '../api'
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
  detachSocket,
  shouldApplySocketOpen,
  socketLooksOpen,
} from '../lib/sessionWsConnect'

type PermReq = {
  title: string
  options: { optionId: string; name: string; kind?: string }[]
  ticketId: string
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

type RunOptions = { repository?: string; retryOf?: string }

function finishTurn(prev: AgentMessage[], stopReason: string, status?: StoredRunStatus): AgentMessage[] {
  const last = prev.at(-1)
  const start = prev.findLastIndex(m => m.role === 'user')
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
    rows[rows.length - 1] = { ...last, meta: { type: 'assistant', stopReason } }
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
    toolId: string
    title?: string
    status?: string
    kind?: string
    input?: unknown
    output?: unknown
  },
): AgentMessage[] {
  const idx = prev.findLastIndex(m => m.role === 'tool' && m.meta?.toolId === patch.toolId)
  if (idx >= 0 && idx > prev.findLastIndex(m => m.role === 'user')) {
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
      id: `tool-${patch.toolId}`,
      sessionId,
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

function appendThoughtMessage(
  prev: AgentMessage[],
  sessionId: string,
  text: string,
): AgentMessage[] {
  for (let i = prev.length - 1; i >= 0; i--) {
    const m = prev[i]
    const typ = m.meta?.type || m.role
    if (
      m.role === 'user' ||
      typ === 'agent_message' ||
      (m.role === 'assistant' && typ !== 'thought' && typ !== 'reasoning')
    ) {
      break
    }
    if (typ === 'thought' || m.role === 'thought') {
      const next = [...prev]
      next[i] = {
        ...m,
        content: m.content + text,
        meta: { ...m.meta, type: 'thought', status: 'in_progress' },
      }
      return next
    }
  }
  return [
    ...prev,
    {
      id: `thought-${Date.now()}`,
      sessionId,
      role: 'assistant',
      content: text,
      meta: { type: 'thought', status: 'in_progress' },
      createdAt: nowIso(),
    },
  ]
}

export function useRunSession(id: string, refreshPending: () => Promise<void>, onRejected: (text: string, options: RunOptions) => void) {
  const restoreDraft = useEffectEvent(onRejected)
  const submitted = useRef<AgentMessage | null>(null)
  const [retry, setRetry] = useState(0)
  const [queued, setQueued] = useState(false)
  const [session, setSession] = useState<AgentSession | null>(null)
  const [messages, setMessages] = useState<AgentMessage[]>([])
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [perm, setPerm] = useState<PermReq | null>(null)
  const [browserSeen, setBrowserSeen] = useState(false)
  const wsRef = useRef<WebSocket | null>(null)
  const optionsRef = useRef<RunOptions>({})
  const outboxRef = useRef<string[]>([])
  const version = useRef(0)
  const localTurn = useRef(false)
  const [histReady, setHistReady] = useState(false)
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

  useEffect(() => {
    if (!id || !histReady) return
    let disposed = false
    let attempt = 0
    let retryTimer: number | null = null
    let openTimer: number | null = null
    let pollTimer: number | null = null
    let announcedOpen = false
    let openedBefore = false
    let observing = false

    // The socket only replays the active approval/running state. Recover
    // missed messages from storage without sending the user's prompt again.
    const syncHistory = async (socket: WebSocket) => {
      const snapshot = version.current
      try {
        const hist = await agents.messages(id)
        if (disposed || socket !== wsRef.current || snapshot !== version.current) return
        const saved = hist.messages ?? []
        setMessages(prev => {
          // A locally accepted request may not have reached storage yet.
          const previous = prev.findLast(m => m.role === 'user')
          const current = saved.findLast(m => m.role === 'user')
          if (current?.runNumber && previous?.runNumber) {
            return current.runNumber >= previous.runNumber ? saved : prev
          }
          const count = (rows: AgentMessage[]) => rows.filter(m => m.role === 'user').length
          return count(saved) >= count(prev) ? saved : prev
        })
      } catch (e) {
        if (!disposed && socket === wsRef.current) setError(e instanceof Error ? e.message : String(e))
      }
    }
    let ws: WebSocket | null = null
    const clearOpenTimer = () => {
      if (openTimer != null) {
        window.clearTimeout(openTimer)
        openTimer = null
      }
    }

    const clearPollTimer = () => {
      if (pollTimer != null) {
        window.clearInterval(pollTimer)
        pollTimer = null
      }
    }

    /** @returns true only on the connecting → open transition */
    const markOpen = (socket: WebSocket) => {
      if (!shouldApplySocketOpen(disposed, wsRef.current, socket)) return false
      if (!socketLooksOpen(socket)) return false
      clearOpenTimer()
      clearPollTimer()
      attempt = 0
      setWsDetail(null)
      setWsStatus('open')
      if (announcedOpen) return false
      setAutoMode(false)
      announcedOpen = true
      if (openedBefore && !outboxRef.current.length) void syncHistory(socket)
      openedBefore = true
      return true
    }

    const scheduleReconnect = (detail: string) => {
      setWsStatus('error')
      setWsDetail(detail)
      setBusy(false)
      const delay = wsReconnectDelayMs(attempt)
      attempt += 1
      if (retryTimer != null) {
        window.clearTimeout(retryTimer)
      }
      retryTimer = window.setTimeout(connect, delay)
    }

    const flushOutbox = (socket: WebSocket) => {
      const { remaining, items } = drainOutbox(outboxRef.current)
      outboxRef.current = remaining
      setQueued(false)
      for (const text of items) {
        localTurn.current = true
        setBusy(true)
        setError(null)
        socket.send(JSON.stringify({ type: 'prompt', text, ...optionsRef.current }))
      }
    }

    const bind = (socket: WebSocket) => {
      socket.onmessage = (ev) => {
        // Any server frame means the upgrade completed — sync UI even if
        // onopen was missed (seen with Vite proxy + slow ACP Start).
        if (markOpen(socket)) {
          flushOutbox(socket)
        }
        try {
          const msg = JSON.parse(String(ev.data)) as {
            type: string
            rejected?: boolean
            runId?: string
            runStatus?: StoredRunStatus
            event?: {
              number?: number
              startedAt?: string
              repository?: string
              type?: string
              text?: string
              title?: string
              status?: string
              kind?: string
              toolId?: string
              input?: unknown
              output?: unknown
            }
            message?: string
            stopReason?: string
            ticketId?: string
            title?: string
            options?: { optionId: string; name: string; kind?: string }[]
          }
          if (msg.type === 'hello') {
            return
          }
          version.current++
          if (!localTurn.current && !observing &&
            (msg.type === 'running' || msg.type === 'event' || msg.type === 'permission_request')) {
            observing = true
            void syncHistory(socket)
          }
          if (msg.type === 'running') {
            setBusy(true)
            return
          }
          if (msg.type === 'event' && msg.event) {
            setBusy(true)
            const e = msg.event
            if (e.type === 'run_started' && msg.runId) {
              const user: AgentMessage = {
                role: 'user', id: msg.runId, sessionId: id, runId: msg.runId, runNumber: e.number,
                content: e.text ?? '', createdAt: e.startedAt ?? nowIso(), repository: e.repository,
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
            if (e.type === 'agent_message' && e.text) {
              setMessages((prev) => {
                const last = prev[prev.length - 1]
                const lastTyp = last?.meta?.type
                if (
                  last &&
                  last.role === 'assistant' &&
                  (lastTyp === 'agent_message' || !lastTyp) &&
                  isStreamingMessage(last) &&
                  !last.meta?.toolId
                ) {
                  return [
                    ...prev.slice(0, -1),
                    { ...last, content: last.content + e.text },
                  ]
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
            if (e.type === 'agent_thought' && e.text) {
              setMessages((prev) => appendThoughtMessage(prev, id, e.text ?? ''))
              return
            }
            if (e.type === 'permission') {
              if ((e.status || 'auto') === 'auto') return
              setMessages((prev) => [
                ...prev,
                {
                  id: `perm-${Date.now()}`,
                  sessionId: id,
                  role: 'permission',
                  content:
                    [e.title, e.text].filter(Boolean).join(' · ') ||
                    'permission',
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
              if (isBrowserTool(title)) {
                setBrowserSeen(true)
              }
              setMessages((prev) =>
                upsertToolMessage(prev, id, {
                  toolId,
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
                meta: { type: 'event' },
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
              title: msg.title ?? 'Permission',
              options: msg.options ?? [],
              ticketId: msg.ticketId,
              input: msg.event,
            })
          } else if (msg.type === 'permission_resolved') {
            void refreshPending()
            setPerm((current) => current?.ticketId === msg.ticketId ? null : current)
            setDeciding((current) => current === msg.ticketId ? null : current)
            setMessages((prev) => [
              ...prev,
              {
                id: `perm-${msg.ticketId}`,
                sessionId: id,
                role: 'permission',
                content: msg.message ? `协助单已处理 · ${msg.message}` : '协助单已取消',
                meta: {
                  type: 'permission',
                  title: msg.title,
                  optionId: msg.message,
                  outcome: msg.message ? 'selected' : 'cancelled',
                },
                createdAt: nowIso(),
              },
            ])
          } else if (msg.type === 'done') {
            setBusy(false)
            setPerm(null)
            setDeciding(null)
            setMessages(prev => finishTurn(prev, msg.stopReason || 'end_turn', msg.runStatus))
            if (!localTurn.current) void syncHistory(socket)
            observing = false
            localTurn.current = false
          } else if (msg.type === 'error' && msg.rejected) {
            setError(msg.message || 'error')
            if (localTurn.current) {
              setBusy(false)
              localTurn.current = false
              const optimistic = submitted.current
              setMessages(prev => prev.filter(m => m.id !== optimistic?.id))
              restoreDraft(optimistic?.content || '', optionsRef.current)
              void syncHistory(socket)
            }
          } else if (msg.type === 'error') {
            setBusy(false)
            if (observing) void syncHistory(socket)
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
      socket.onerror = () => {
        if (!disposed && wsRef.current === socket) {
          setWsDetail('WebSocket 错误')
        }
      }
      socket.onclose = (ev) => {
        clearOpenTimer()
        if (disposed) return
        if (wsRef.current !== socket) return
        wsRef.current = null
        localTurn.current = false
        observing = false
        setDeciding(null)
        setPerm(null)
        setAutoMode(false)
        scheduleReconnect(wsCloseDetail(ev.code, ev.reason || ''))
      }
    }

    const connect = () => {
      if (disposed) return
      if (retryTimer != null) {
        window.clearTimeout(retryTimer)
        retryTimer = null
      }
      clearOpenTimer()
      clearPollTimer()
      announcedOpen = false
      setPerm(null)
      setAutoMode(false)
      setWsStatus('connecting')
      if (attempt === 0) setWsDetail(null)

      const prev = ws
      ws = null
      if (wsRef.current === prev) {
        wsRef.current = null
      }
      detachSocket(prev)

      const socket = new WebSocket(agents.sessionWsUrl(id))
      ws = socket
      wsRef.current = socket

      const onBecameOpen = () => {
        if (!markOpen(socket)) return
        flushOutbox(socket)
      }

      socket.onopen = onBecameOpen
      bind(socket)

      if (socketLooksOpen(socket)) {
        onBecameOpen()
      }
      pollTimer = window.setInterval(() => {
        if (disposed || wsRef.current !== socket) {
          clearPollTimer()
          return
        }
        if (socketLooksOpen(socket)) {
          onBecameOpen()
        }
      }, 100)

      openTimer = window.setTimeout(() => {
        openTimer = null
        clearPollTimer()
        if (disposed || wsRef.current !== socket) return
        // Heal: socket is live but UI missed onopen.
        if (socketLooksOpen(socket)) {
          onBecameOpen()
          return
        }
        detachSocket(socket)
        if (wsRef.current === socket) {
          wsRef.current = null
        }
        if (ws === socket) {
          ws = null
        }
        scheduleReconnect(wsConnectTimeoutDetail())
      }, WS_CONNECT_TIMEOUT_MS)
    }

    const reconnectNowIfNeeded = () => {
      if (disposed) return
      if (document.visibilityState === 'hidden') return
      const cur = wsRef.current ?? ws
      if (
        cur &&
        (cur.readyState === WebSocket.OPEN ||
          cur.readyState === WebSocket.CONNECTING)
      ) {
        return
      }
      attempt = 0
      connect()
    }

    document.addEventListener('visibilitychange', reconnectNowIfNeeded)

    connect()
    return () => {
      disposed = true
      document.removeEventListener('visibilitychange', reconnectNowIfNeeded)
      clearOpenTimer()
      clearPollTimer()
      if (retryTimer != null) {
        window.clearTimeout(retryTimer)
        retryTimer = null
      }
      const s = ws
      ws = null
      if (wsRef.current === s) {
        wsRef.current = null
      }
      detachSocket(s)
    }
  }, [id, histReady, refreshPending])

  const toggleAuto = () => {
    const next = !autoMode
    const ws = wsRef.current
    if (ws && ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify({ type: 'auto', enabled: next }))
      setAutoMode(next)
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
    }
    submitted.current = user
    setMessages(prev => [...prev, user])
    const ws = wsRef.current
    if (ws && ws.readyState === WebSocket.OPEN) {
      setBusy(true)
      ws.send(JSON.stringify({ type: 'prompt', text, ...optionsRef.current }))
    } else {
      outboxRef.current = enqueueOutbox(outboxRef.current, text)
      setQueued(true)
    }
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
    const ws = wsRef.current
    if (ws?.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ type: 'cancel' }))
  }

  const answerPerm = async (option: PermReq['options'][number]) => {
    if (!perm || deciding === perm.ticketId) return
    const ticketId = perm.ticketId
    const resolution = option.kind === 'allow_always'
      ? 'allow_session'
      : option.kind === 'allow_once' ? 'allow_once' : 'reject'
    setDeciding(ticketId)
    setApprovalError(null)
    try {
      await assistantsApi.resolveTicket(ticketId, { resolution, optionId: option.optionId })
      // All tabs, including this one, consume the same permission_resolved event.
    } catch (e) {
      setApprovalError(e instanceof Error ? e.message : '提交失败，请重试')
      setDeciding((current) => current === ticketId ? null : current)
    }
  }

  return {
    session, messages, busy, queued, error, perm, browserSeen,
    histReady, reload: () => { setError(null); setRetry(n => n + 1) }, wsStatus, wsDetail,
    wsOpen, autoMode, deciding, approvalError, toggleAuto, submit, cancel, answerPerm,
  }
}
