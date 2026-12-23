import { api, apiUrl, noteIfUnauthorized, parseError } from './client'
import type { FileList, Sandbox } from './client'

export type PatchSandboxInput = {
  name?: string
  category?: string
  isDefault?: boolean
}

export const sandboxes = {
  get: (id: string) => api<Sandbox>(`/v1/sandboxes/${id}`),
  patch: (id: string, input: PatchSandboxInput) =>
    api<Sandbox>(`/v1/sandboxes/${id}`, {
      method: 'PATCH',
      body: JSON.stringify(input),
    }),
  stop: (id: string) =>
    api<void>(`/v1/sandboxes/${id}/stop`, { method: 'POST' }),
}

export const files = {
  list: (id: string, path = '.') =>
    api<FileList>(
      `/v1/sandboxes/${id}/files?path=${encodeURIComponent(path)}`,
    ),
  readText: async (id: string, path: string) => {
    const filePath = `/v1/sandboxes/${id}/files/content?path=${encodeURIComponent(path)}`
    const res = await fetch(apiUrl(filePath), { credentials: 'include' })
    noteIfUnauthorized(filePath, res)
    if (!res.ok) throw await parseError(res)
    return res.text()
  },
  writeText: (id: string, path: string, content: string) =>
    api<void>(`/v1/sandboxes/${id}/files?path=${encodeURIComponent(path)}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/octet-stream' },
      body: content,
    }),
}

export const meWorkspace = {
  list: (path = '.') =>
    api<FileList>(
      `/v1/me/workspace/files?path=${encodeURIComponent(path)}`,
    ),
  /** Forces a browser download (attachment) of the file. */
  downloadUrl: (path: string) =>
    apiUrl(
      `/v1/me/workspace/files/content?path=${encodeURIComponent(path)}&download=1`,
    ),
  /** Inline URL for previewing renderable types (images, text, pdf). */
  contentUrl: (path: string) =>
    apiUrl(`/v1/me/workspace/files/content?path=${encodeURIComponent(path)}`),
  upload: async (path: string, body: Blob) => {
    const uploadPath = `/v1/me/workspace/files?path=${encodeURIComponent(path)}`
    const res = await fetch(apiUrl(uploadPath), {
      method: 'POST',
      credentials: 'include',
      headers: { 'Content-Type': 'application/octet-stream' },
      body,
    })
    noteIfUnauthorized(uploadPath, res)
    if (!res.ok) throw await parseError(res)
  },
  remove: (path: string) =>
    api<void>(`/v1/me/workspace/files?path=${encodeURIComponent(path)}`, {
      method: 'DELETE',
    }),
  /** Moves (or renames) one entry; dest is a directory or the literal target. */
  move: (path: string, dest: string) =>
    api<void>(`/v1/me/workspace/files/move?path=${encodeURIComponent(path)}`, {
      method: 'POST',
      body: JSON.stringify({ dest }),
    }),
  copy: (path: string, dest: string) =>
    api<void>(`/v1/me/workspace/files/copy?path=${encodeURIComponent(path)}`, {
      method: 'POST',
      body: JSON.stringify({ dest }),
    }),
}

export type PreviewLink = {
  url: string
  port: number
  token: string
  expires_at: string
}

export const preview = {
  link: (id: string, port: number, path = '/') =>
    api<PreviewLink>(
      `/v1/sandboxes/${id}/preview-link?port=${port}&path=${encodeURIComponent(path)}`,
    ),
}

export type BrowserStatus = {
  sandboxID: string
  name: string
  category?: string
  profile?: string
  attached: boolean
  url?: string
  width?: number
  height?: number
  mcp: string
  tools: string[]
}

export type BrowserSnapshot = {
  url: string
  title: string
  text: string
  nodes: { ref: string; role: string; name: string; tag?: string; value?: string }[]
}

export const browser = {
  status: (id: string) => api<BrowserStatus>(`/v1/sandboxes/${id}/browser`),
}

export function terminalWsUrl(id: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss' : 'ws'
  return `${proto}://${window.location.host}${apiUrl(
    `/v1/sandboxes/${id}/terminal`,
  )}`
}
