import type { AgentMessage, StoredRunStatus } from '../api'
import { classifyTool, toolExitCode, toolFailed } from './toolStats.ts'

export const approvalLabels = {
  allow: 'run.allow', allow_tool: 'run.allow_tool', allow_all: 'run.allow_all',
  reject: 'run.reject', reject_tool: 'run.reject_tool',
} as const

export type RunState = StoredRunStatus | 'queued' | 'unknown'

type FileOperation = {
  id: string
  before?: string
  after?: string
  content?: string
  replaceAll: boolean
}

export type RunCommand = {
  id: string
  command: string
  workdir?: string
  exitCode?: number
  failed: boolean
  pending: boolean
  output: string
}

export type Run = {
  number: number
  request: AgentMessage
  events: AgentMessage[]
  state: RunState
  files: Map<string, FileOperation[]>
  commands: RunCommand[]
  failures: number
  reply?: string
  error?: string
}

function text(value: unknown) {
  return typeof value === 'string' ? value : undefined
}

function record(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' ? value as Record<string, unknown> : {}
}

function addTool(run: Run, message: AgentMessage) {
  const { id, meta } = message
  const call = {
    ...meta, title: meta?.title ?? '', status: meta?.status ?? '',
    output: meta?.output ?? message.content,
  }
  const kind = classifyTool(call)
  const failed = toolFailed(call)
  if (failed) run.failures++
  const input = record(call.input)
  if (kind === 'command') {
    const out = record(call.output)
    run.commands.push({
      id,
      command: text(input.command) ?? text(input.cmd) ?? call.title,
      workdir: text(input.workdir),
      exitCode: toolExitCode(call.output),
      pending: ['pending', 'in_progress', 'running'].includes(call.status),
      failed,
      output: [text(out.stdout), text(out.stderr)].filter(Boolean).join('\n') || text(call.output) || '',
    })
  }
  // Only completed file tools supply evidence of a write. Bash can also
  // touch files, but its command text is not a reliable file inventory.
  if (kind !== 'edit' || call.status !== 'completed' || failed) return
  const path = text(input.file_path ?? input.path)?.replace(/^(?:\/workspace\/|\.\/)+/, '')
  if (!path) return
  const changes = run.files.get(path) ?? []
  changes.push({
    id,
    before: text(input.old_string),
    after: text(input.new_string),
    content: text(input.content),
    replaceAll: input.replace_all === true,
  })
  run.files.set(path, changes)
}

/** The server persists one user row per turn, and one final assistant or error row.
 * Number within this session only. Live user IDs are replaced on history reload. */
export function collectRuns(messages: AgentMessage[], live?: 'queued' | 'running' | 'approval'): Run[] {
  const runs: Run[] = []
  let run: Run | undefined
  for (const message of messages) {
    const { role, meta, content } = message
    if (role === 'user') {
      run = {
        number: message.runNumber ?? (runs.at(-1)?.number ?? 0) + 1, request: message, events: [], state: 'unknown',
        files: new Map(), commands: [], failures: 0,
      }
      runs.push(run)
      continue
    }
    if (!run) continue
    run.events.push(message)
    if (role === 'tool' || meta?.type === 'tool_call') {
      addTool(run, message)
    } else if (meta?.type === 'error') {
      run.error = content
      run.state = 'failed'
    } else if (meta?.stopReason || (role === 'assistant' && (!meta?.type || meta.type === 'assistant'))) {
      if (meta?.stopReason === 'cancelled') {
        run.state = 'cancelled'
      } else {
        const incomplete = meta?.stopReason && meta.stopReason !== 'end_turn'
        run.state = run.failures || incomplete || !content || content === '(no response)' ? 'review' : 'finished'
      }
      run.reply = content
    }
  }
  for (const item of runs) {
    if (item.request.runStatus) item.state = item.request.runStatus
  }
  if (run && live && ['unknown', 'running', 'approval'].includes(run.state)) run.state = live
  return runs
}
