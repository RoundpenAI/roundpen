import { api } from './client'

export type EnvironmentView = {
  slot: string
  sandboxId?: string
  templateId?: string
  status: string
  name?: string
  provider?: string
  image?: string
}

export type LiveLink = {
  mode: 'managed' | 'remote' | 'cloud' | 'host'
  url: string
  hint?: string
}

export type WorkspaceRoot = {
  enabled: boolean
  bound: boolean
  displayPath?: string
  rebuildError?: string
}

export type AccessibleFolders = {
  enabled: boolean
  folders: { path: string; displayPath: string }[]
}

export const workspaceRoot = {
  get: () => api<WorkspaceRoot>('/v1/me/workspace-root'),
  set: (path: string) =>
    api<WorkspaceRoot>('/v1/me/workspace-root', {
      method: 'PUT',
      body: JSON.stringify({ path }),
    }),
  clear: () =>
    api<WorkspaceRoot>('/v1/me/workspace-root', { method: 'DELETE' }),
  accessibleFolders: () =>
    api<AccessibleFolders>('/v1/me/accessible-folders'),
}

export const environments = {
  list: () =>
    api<{ environments: EnvironmentView[] }>('/v1/me/environments'),
  ensureBrowser: () =>
    api<{
      slot: string
      provider?: string
      managed?: boolean
      sandboxId?: string
      status?: string
    }>('/v1/me/environments/browser/ensure', { method: 'POST' }),
  ensureAgent: () =>
    api<{ slot: string; sandboxId: string; status: string; name: string }>(
      '/v1/me/environments/agent/ensure',
      { method: 'POST', body: '{}' },
    ),
  browserAgentSession: () =>
    api<{ sessionId: string }>('/v1/me/environments/browser/agent-session'),
  browserLive: () =>
    api<LiveLink>('/v1/me/environments/browser/live-link'),
  upgradeAgent: (force = false) =>
    api<{ status: string; image: string; digest: string; environment: EnvironmentView }>(
      '/v1/me/environments/agent/upgrade',
      { method: 'POST', body: JSON.stringify({ force }) },
    ),
}

export type ModelSource = 'gateway' | 'own'

export const modelSource = {
  get: () => api<{ modelSource: ModelSource }>('/v1/me/model-source'),
  set: (source: ModelSource) =>
    api<{
      modelSource: ModelSource
      status?: string
      environment?: EnvironmentView
      rebuildError?: string
    }>('/v1/me/model-source', {
      method: 'PUT',
      body: JSON.stringify({ modelSource: source }),
    }),
}

export type SetupPrivilege = 'auto' | 'manual'

export type SetupActionRun = {
  actionId: string
  title: string
  reason: string
  status: string
  privilege?: SetupPrivilege
  command: string
  error?: string
  log?: string
}

export type SetupPlan = {
  id: string
  summary: string
  context: {
    name: string
    bio: string
    identityMode: string
    preset: string
  }
  actions: SetupActionRun[] | null
  createdAt: string
}

export type LlmReady = {
  ready: boolean
  mode: 'free' | 'byok' | 'none' | string
  reason?: string
  freeAvailable: boolean
}

export const setupApi = {
  llmReady: () => api<LlmReady>('/v1/setup/llm-ready'),
  enableFreeLlm: () =>
    api<LlmReady>('/v1/setup/llm-free', { method: 'POST' }),
  createPlan: (body: {
    name: string
    bio: string
    identityMode: string
    preset: string
  }) =>
    api<SetupPlan>('/v1/setup/plans', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
  getPlan: (id: string) => api<SetupPlan>(`/v1/setup/plans/${id}`),
  confirm: (planId: string, actionId: string) =>
    api<SetupPlan>(
      `/v1/setup/plans/${planId}/actions/${actionId}/confirm`,
      { method: 'POST' },
    ),
  recheck: (planId: string, actionId: string) =>
    api<SetupPlan>(
      `/v1/setup/plans/${planId}/actions/${actionId}/recheck`,
      { method: 'POST' },
    ),
  retry: (planId: string, actionId: string) =>
    api<SetupPlan>(`/v1/setup/plans/${planId}/actions/${actionId}/retry`, {
      method: 'POST',
    }),
}

export type BrowserTask = {
  id: string
  userId: string
  kind: 'explore' | 'verify' | string
  url: string
  brief: string
  sessionId?: string
  assistantId?: string
  report?: { matched?: boolean; expectedText?: string; url?: string; http?: number; controls: number; observedAt: string; note?: string }
  status: string
  createdAt: string
  updatedAt: string
}

export const browserTasks = {
  list: () => api<{ tasks: BrowserTask[] }>('/v1/browser-tasks'),
  create: (body: { requestId: string; expectedText?: string; temporary?: boolean; kind: 'explore' | 'verify'; url: string; brief?: string }) =>
    api<{
      task: BrowserTask
      sessionId: string
      assistantId: string
    }>('/v1/browser-tasks', {
      method: 'POST',
      body: JSON.stringify(body),
    }),
}

/** Suggested categories for agent resolve (e.g. open Browser → default). */
export const SUGGESTED_CATEGORIES = ['Browser', 'Code', 'Shell'] as const
