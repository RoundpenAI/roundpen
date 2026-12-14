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

export type StoredRun = {
  id: string
  sessionId: string
  assistantId: string
  assistantName: string
  number: number
  prompt: string
  display?: string
  status: StoredRunStatus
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

export const runsApi = {
  repositories: (sessionId: string, signal: AbortSignal) =>
    api<{ repos: WorkspaceRepo[] }>(repositoriesUrl(sessionId), { signal }),
  clone: (sessionId: string, host: string, fullName: string, signal: AbortSignal) =>
    api<{ path: string }>(repositoriesUrl(sessionId), {
      method: 'POST',
      body: JSON.stringify({ host, fullName }),
      signal,
    }),
  list: (q: string, status: string, before = '', signal?: AbortSignal) =>
    api<{ runs: StoredRun[]; next: string }>(
      '/v1/runs?' + new URLSearchParams({ q, status, before }),
      { signal },
    ),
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
