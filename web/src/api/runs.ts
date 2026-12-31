import { api } from './client'
import type { AgentMessage } from './agents'

export type StoredRunStatus =
  | 'running'
  | 'approval'
  | 'finished'
  | 'review'
  | 'cancelled'
  | 'failed'
  | 'interrupted'

export type ReviewReason =
  | 'questionCancelled' | 'approvalCancelled' | 'approvalRejected'
  | 'commandFailed' | 'toolFailed' | 'toolIncomplete' | 'answerIncomplete'

export type StoredRun = {
  outputs?: Array<{
    name: string
    bytes: number
    downloadPath: string
    previewPath?: string
    media?: 'image' | 'video' | 'audio'
    inlinePath?: string
  }>
  projectKey?: string
  projectName?: string
  projectDetached?: boolean
  id: string
  sessionId: string
  assistantId: string
  assistantName: string
  number: number
  prompt: string
  display?: string
  status: StoredRunStatus
  reviewReason?: ReviewReason
  startedAt: string
  finishedAt?: string
  retryOf?: string
  repository?: string
  git: {
    base?: string
    target?: string
    origin?: string
    commit?: string
    branch?: string
    issue?: 'baseline' | 'snapshot' | 'large'
  }
  patchBytes: number
}

export type RunResult = { run: StoredRun; messages: AgentMessage[] }

export type WorkspaceRepo = { path: string; origin?: string }

const repositoriesUrl = (sessionId: string) =>
  '/v1/agent-sessions/' + encodeURIComponent(sessionId) + '/repositories'

export type DevTool = {
  id: string
  required: string
  source: string
  version?: string
  status: 'ready' | 'cached' | 'missing' | 'conflict'
  error?: string
}

export type DevProject = { path: string; tools: DevTool[]; dependencies?: string[] }
export type DevReport = {
  revision: string
  projects: DevProject[]
  bootstrap?: boolean
  partial?: boolean
  offline: boolean
  persistent: boolean
  mirror: 'cn' | 'official' | 'offline'
  freeMB: number
  error?: string
}

const developmentUrl = (session: string) =>
  '/v1/agent-sessions/' + encodeURIComponent(session) + '/development'

export const runsApi = {
  checkout: (session: string, repository: string) => api<{ path: string }>(
    '/v1/agent-sessions/' + encodeURIComponent(session) + '/worktrees',
    { method: 'POST', body: JSON.stringify({ repository }) }),
  files: (session: string, repository: string, q: string, signal: AbortSignal) => api<{files: string[]}>(
    '/v1/agent-sessions/' + encodeURIComponent(session) + '/repository-files?' + new URLSearchParams({ repository, q }), { signal }),
  inspect: (session: string, repository: string, template: string, signal: AbortSignal) =>
    api<DevReport>(developmentUrl(session) + '?' + new URLSearchParams({ repository, template }), { signal }),
  prepare: (session: string, body: {
    repository: string; template: string; revision: string; projects: string[]; bootstrap?: boolean
  }, signal: AbortSignal) =>
    api<DevReport>(developmentUrl(session), { method: 'POST', body: JSON.stringify(body), signal }),
  repositories: (sessionId: string, signal: AbortSignal) =>
    api<{ repos: WorkspaceRepo[] }>(repositoriesUrl(sessionId), { signal }),
  clone: (sessionId: string, host: string, fullName: string, signal: AbortSignal) =>
    api<{ path: string }>(repositoriesUrl(sessionId), {
      method: 'POST',
      body: JSON.stringify({ host, fullName }),
      signal,
    }),
  list: (q: string, status: string, before = '', signal?: AbortSignal, project = '') =>
    api<{ runs: StoredRun[]; next: string }>(
      '/v1/runs?' + new URLSearchParams({ q, status, before, ...(project && {project}) }),
      { signal },
    ),
  assign: (id: string, projectKey: string) =>
    api<StoredRun>('/v1/runs/' + encodeURIComponent(id) + '/project', {
      method: 'PATCH', body: JSON.stringify({ projectKey }),
    }),
  metadata: (id: string, signal?: AbortSignal) =>
    api<{ run: StoredRun }>('/v1/runs/' + encodeURIComponent(id) + '?messages=false', { signal }),
  get: (id: string, signal?: AbortSignal) =>
    api<RunResult>('/v1/runs/' + encodeURIComponent(id), { signal }),
  patchUrl: (id: string) =>
    '/v1/runs/' + encodeURIComponent(id) + '/patch',
  commit: (id: string, message: string) =>
    api<StoredRun>('/v1/runs/' + encodeURIComponent(id) + '/commit', {
      method: 'POST',
      body: JSON.stringify({ message }),
    }),
}
