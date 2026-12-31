import { api, apiErrorMessage, apiUrl, ApiError, noteIfUnauthorized } from './client'

export type AgentProvider = {
  id: string
  name: string
  description?: string
  enabled: boolean
  mode: string
  templateId?: string
}

export type AgentSession = {
  kind?: 'chat' | 'routine' | 'worker'
  defaultExecutor?: string
  openCodeServices?: OpenCodeService[]
  projectId?: string
  id: string
  userId: string
  title: string
  providerId: string
  sandboxId: string
  assistantId?: string
  status: string
  createdAt: string
  updatedAt: string
}

export type AgentMessageMeta = {
  routineKey?: string
  routineRunKey?: string
  summary?: string
  reviewOf?: string
  useRules?: boolean
  changes?: { path: string; line?: number; before?: string; after?: string }[]
  steps?: { content: string; status: string }[]
  executor?: string
  type?: string
  toolId?: string
  title?: string
  status?: string
  kind?: string
  input?: unknown
  output?: unknown
  stopReason?: string
  answerStart?: number
  progress?: string
  durationMs?: number
  requestId?: string
  optionId?: string
  outcome?: string
  options?: { optionId: string; name: string; kind?: string }[]
  // Skill commands persist the expanded instruction text as content; display
  // keeps what the user actually typed ("/review 关注并发").
  display?: string
  command?: string
  commandArgs?: string
  /** Echo of the client optimistic row id when the turn was sent. */
  clientMsgId?: string
}

export type AgentMessage = {
  id: string
  sessionId: string
  role: string
  content: string
  meta?: AgentMessageMeta | null
  createdAt: string
  /** Only the initial user prompt shares the Run ID. Follow-ups have their own message IDs. */
  runId?: string
  runNumber?: number
  runStatus?: import('./runs').StoredRunStatus
  repository?: string
}

export type AgentCommand = {
  name: string
  kind?: string
  source?: string
  description?: string
  args?: boolean
}

export type AgentBrowserStatus = {
  sessionId: string
  hubId: string
  pageId: string
  reopenUrl?: string
  attached: boolean
  url: string
  width: number
  height: number
  takeover: boolean
  reason?: 'login' | 'otp' | 'device' | 'challenge' | 'denied'
  temporary?: boolean
  saveFailed?: boolean
  tab?: number
  tabCount?: number
}

export type OpenCodeService = {
  executor: string
  name: string
  vendor: string
  label?: string
  model: string
  effective?: boolean
}

export type OpenCodePreferences = { routine: string; worker: string }

export type OpenCodeAccount = {
  connected: boolean
  usage: Record<'rolling' | 'weekly' | 'monthly', { status: string; percent: number }> | null
  models: string[]
}

export const agents = {
  codex: (method: 'GET' | 'PUT' | 'DELETE', auth?: string, signal?: AbortSignal) =>
    api<{ connected: boolean }>('/v1/me/codex', {
      method, signal, body: method === 'PUT' ? JSON.stringify({ auth }) : undefined,
    }),
  openCodeChat: (executor?: string, signal?: AbortSignal) =>
    api<{ executor: string; services?: OpenCodeService[] | null }>('/v1/me/opencode-chat', {
      method: executor === undefined ? 'GET' : 'PUT', signal,
      body: executor === undefined ? undefined : JSON.stringify({ executor }),
    }),
  openCodePreferences: (preferences?: OpenCodePreferences, signal?: AbortSignal) =>
    api<OpenCodePreferences>('/v1/me/opencode-preferences', {
      method: preferences ? 'PUT' : 'GET', signal, body: preferences && JSON.stringify(preferences),
    }),
  openCodeGo: (method: 'GET' | 'PUT' | 'DELETE', apiKey?: string, signal?: AbortSignal) =>
    api<OpenCodeAccount>('/v1/me/opencode-go', {
      method, signal, body: method === 'PUT' ? JSON.stringify({ apiKey }) : undefined,
    }),
  list: () => api<{ agents: AgentProvider[] }>('/v1/agents'),
  sessions: () => api<{ sessions: AgentSession[] }>('/v1/agent-sessions'),
  createSession: (body: {
    title?: string
    providerId?: string
    assistantId?: string
  }) =>
    api<AgentSession>('/v1/agent-sessions', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  getSession: (id: string) => api<AgentSession>(`/v1/agent-sessions/${id}`),
  renameSession: (id: string, title: string) =>
    api<AgentSession>(`/v1/agent-sessions/${id}`, {
      method: 'PATCH',
      body: JSON.stringify({ title }),
    }),
  deleteSession: (id: string) =>
    api<void>(`/v1/agent-sessions/${id}`, { method: 'DELETE' }),
  messages: (id: string, opts?: { limit?: number; before?: string }) => {
    const q = new URLSearchParams()
    if (opts?.limit != null) q.set('limit', String(opts.limit))
    if (opts?.before) q.set('before', opts.before)
    const qs = q.toString()
    return api<{ messages: AgentMessage[]; hasMore: boolean }>(
      `/v1/agent-sessions/${id}/messages${qs ? `?${qs}` : ''}`,
    )
  },
  commands: (id: string) =>
    api<{ commands: AgentCommand[] }>(`/v1/agent-sessions/${id}/commands`),
  /** SSE event stream for one chat session (server → client). */
  sessionEventsUrl: (id: string) =>
    apiUrl(`/v1/agent-sessions/${id}/events`),
  /** Client → server chat control (prompt / steer / cancel / …). */
  sessionAction: (id: string, body: Record<string, unknown>) =>
    api<{ ok?: boolean }>(`/v1/agent-sessions/${id}/actions`, {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  clearBrowserProfile: (id: string) =>
    api<{ ok: boolean }>(`/v1/agent-sessions/${id}/browser/profile`, { method: 'DELETE' }),
  browserStatus: (id: string) =>
    api<AgentBrowserStatus>(`/v1/agent-sessions/${id}/browser`),
  setBrowserTakeover: (id: string, pageId: string, enabled: boolean, reopen = false) =>
    api<AgentBrowserStatus>(`/v1/agent-sessions/${id}/browser/takeover`, {
      method: 'POST',
      body: JSON.stringify({ enabled, reopen, pageId }),
    }),
  browserScreenshotBlob: async (id: string, pageId: string): Promise<Blob> => {
    const shotPath = `/v1/agent-sessions/${id}/browser/screenshot?pageId=${encodeURIComponent(pageId)}&t=${Date.now()}`
    const res = await fetch(apiUrl(shotPath), {
      credentials: 'include',
    })
    noteIfUnauthorized(shotPath, res)
    if (!res.ok) {
      let message = res.statusText
      try {
        message = apiErrorMessage(await res.json(), message)
      } catch {
        /* ignore */
      }
      throw new ApiError(res.status, message)
    }
    return res.blob()
  },
  browserUpload: (id: string, pageId: string, target: string, file: File) => {
    const body = new FormData()
    body.append('file', file)
    return api<{ ok: boolean }>(`/v1/agent-sessions/${id}/browser/upload`, {
      method: 'POST', body, headers: { 'X-Browser-Page': pageId, 'X-Browser-Target': target },
    })
  },
  browserInput: (
    id: string,
    body:
      | { type: 'next_tab' }
      | { type: 'click' | 'move' | 'down' | 'up'; x: number; y: number }
      | { type: 'wheel'; x: number; y: number; deltaX: number; deltaY: number }
      | { type: 'type'; text: string }
      | { type: 'key'; key: string },
    pageId: string,
  ) =>
    api<{ ok: boolean; url?: string }>(`/v1/agent-sessions/${id}/browser/input`, {
      method: 'POST',
      body: JSON.stringify({ ...body, pageId }),
    }),
}
