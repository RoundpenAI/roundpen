import type { AgentMessage, ReviewReason, StoredRun, StoredRunStatus } from '../api'
import type { useT } from '../i18n'
import { classifyTool, toolExitCode, toolFailed, type ToolBucket } from './toolStats.ts'

export const approvalLabels = {
  allow_run_command: 'coding.allowRun',
  allow: 'run.allow', allow_once: 'run.allow', allow_tool: 'run.allow_tool', allow_all: 'run.allow_all',
  reject: 'run.reject', reject_tool: 'run.reject_tool',
} as const

export type RunState = StoredRunStatus | 'queued' | 'unknown'

export function runSessionUrl(run: StoredRun) {
  return `/a/${run.assistantId}/s/${run.sessionId}?run=${run.number}&record=${run.id}`
}

export type FileOperation = {
  id: string
  before?: string
  after?: string
  content?: string
  replaceAll: boolean
}

export type RunCommand = {
  started: string
  job?: string
  stale?: boolean
  recovered?: boolean
  id: string
  command: string
  workdir?: string
  exitCode?: number
  failed: boolean
  pending: boolean
  output: string
}

type ToolStep = { message: AgentMessage; kind: ToolBucket; failed: boolean }

export type WorkEntry =
  | { type: 'progress'; text: string; legacy?: boolean }
  | { type: 'steer'; text: string }
  | { type: 'commands'; first: number; commands: RunCommand[] }
  | { type: 'file'; path: string; edit: FileOperation }
  | { type: 'tool'; tool: ToolStep }
  | { type: 'decision'; message: AgentMessage }

export type RunWork = {
  started: string
  ended?: string
  entries: WorkEntry[]
  failures: number
}

function newWork(request: AgentMessage): RunWork {
  return { started: request.createdAt, entries: [], failures: 0 }
}

export type Run = {
  plan: { content: string; status: string }[]
  steers: string[]
  rules?: string
  number: number
  request: AgentMessage
  work: RunWork
  followUps: { request: AgentMessage; priorReply?: string; priorError?: string; priorWork: RunWork }[]
  issue?: { reason: ReviewReason; target?: string; step?: string }
  priorFailures: number
  state: RunState
  files: Map<string, FileOperation[]>
  commands: RunCommand[]
  otherTools: ToolStep[]
  decisions: AgentMessage[]
  updates: string[]
  model?: string
  pending?: ToolBucket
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

// Only use display text for UI and drafts. A retry uses the server's original run ID.
export function runPrompt(request: AgentMessage) {
  return request.meta?.display?.trim() || request.content
}

export function activityCounts(run: Run, t: ReturnType<typeof useT>) {
  return [
    run.files.size ? t('run.fileCount', { n: run.files.size }) : '',
    run.commands.length ? t('run.commandCount', { n: run.commands.length }) : '',
    run.otherTools.length && !run.files.size && !run.commands.length
      ? t('run.toolCalls', { n: run.otherTools.length }) : '',
  ].filter(Boolean).join(' · ')
}

// A tool row is often persisted before its permission decision. Resolve the
// pair after the turn is complete, using only decisions from that turn.
function reviewIssue(step: AgentMessage | undefined, decisions: AgentMessage[]): Run['issue'] {
  if (!step) return { reason: 'answerIncomplete' }
  const { title = '', status = '', toolId, output, kind } = step.meta ?? {}
  const question = title === 'AskUserQuestion' && output === 'error: user cancelled the question'
  const decision = decisions.findLast(({ meta }) => {
    const id = meta?.toolId || meta?.requestId
    return question ? id?.startsWith('ask-') && meta?.outcome === 'cancelled' : toolId && id === toolId
  })
  const d = decision?.meta
  const reason = question ? 'questionCancelled'
    : d?.outcome === 'cancelled' ? 'approvalCancelled'
    : d?.outcome === 'auto_deny' || d?.optionId === 'reject' || d?.optionId === 'reject_tool'
      || output === 'Permission rejected by user.' ? 'approvalRejected'
    : ['pending', 'in_progress', 'running'].includes(status) ? 'toolIncomplete'
    : classifyTool({ title, status, kind }) === 'command' ? 'commandFailed' : 'toolFailed'
  const useDecision = question || reason === 'approvalCancelled' || reason === 'approvalRejected'
  return { reason, target: (useDecision && decision?.id) || step.id, step: step.id }
}

// Match FinishRun's exact-input recovery rule, including cwd and flags.
function recoveredSteps(messages: AgentMessage[]) {
  const ok = new Set<string>()
  const recovered = new Set<AgentMessage>()
  for (let i = messages.length - 1; i >= 0; i--) {
    const m = messages[i]
    if (m.role === 'user' && m.meta?.type !== 'steer') ok.clear()
    if (m.role !== 'tool' || m.meta?.title?.split(' · ')[0] !== 'Bash') continue
    const input = record(m.meta.input)
    if (!text(input.command)) continue
    const key = JSON.stringify(Object.entries(input).sort(([a], [b]) => a.localeCompare(b)))
    const exit = toolExitCode(m.meta.output)
    if (exit === 0 && m.meta.status === 'completed') ok.add(key)
    if (exit != null && exit > 0 && ok.has(key)) recovered.add(m)
  }
  return recovered
}

export function editSnippets(raw: unknown) {
  const input = record(raw)
  return (Array.isArray(input.edits) ? input.edits : [input]).flatMap(value => {
    const entry = record(value)
    const path = text(entry.file_path ?? entry.path ?? entry.filePath ?? entry.file)?.replace(/^(?:\/workspace\/|\.\/)+/, '')
    if (!path) return []
    return [{
      path, before: text(entry.old_string ?? entry.oldString ?? entry.old_str ?? entry.oldText),
      after: text(entry.new_string ?? entry.newString ?? entry.new_str ?? entry.newText),
      content: text(entry.content ?? entry.contents ?? entry.patch ?? entry.diff ?? entry.unified_diff),
      replaceAll: entry.replace_all === true,
    }]
  })
}

function addTool(run: Run, message: AgentMessage, recovered: boolean) {
  const { id, meta } = message
  const call = {
    ...meta, title: meta?.title ?? '', status: meta?.status ?? '',
    output: meta?.output ?? message.content,
  }
  const kind = classifyTool(call)
  const failed = toolFailed(call)
  const pending = ['pending', 'in_progress', 'running'].includes(call.status)
  if (pending) run.pending = kind
  if (failed && !recovered) {
    run.failures++
    run.work.failures++
  }
  const input = record(call.input)
  const out = record(call.output)
  if (call.title === 'UpdatePlan' && call.status === 'completed' && Array.isArray(input.steps)) {
    run.plan = input.steps.map(record).map(s => ({content: text(s.content) ?? '', status: text(s.status) ?? ''}))
    return false
  }
  if (call.title === 'BashOutput' && text(input.bash_id)) {
    const start = run.commands.findLast(c => c.job === input.bash_id)
    if (start) {
      start.output = (start.output + (text(out.output) ?? '')).slice(-32768)
      start.exitCode = toolExitCode(out)
      start.pending = out.status === 'running'
      start.failed = failed || Boolean(start.exitCode)
    }
  }
  if (kind === 'command') {
    const command: RunCommand = {
      id, started: message.createdAt, recovered,
      job: input.run_in_background ? text(out.id) : undefined,
      command: text(input.command) ?? text(input.cmd) ?? call.title,
      workdir: text(input.workdir),
      exitCode: toolExitCode(call.output),
      pending: pending || out.status === 'running',
      failed,
      output: [text(out.stdout), text(out.stderr)].filter(Boolean).join('\n') || text(call.output) || '',
    }
    run.commands.push(command)
    const last = run.work.entries.at(-1)
    if (last?.type === 'commands') last.commands.push(command)
    else run.work.entries.push({ type: 'commands', first: run.commands.length, commands: [command] })
    return (failed && !recovered) || pending
  }
  const changes = meta?.changes?.filter(c => c.after != null).map(c => ({
    path: c.path.replace(/^\/workspace\//, ''), before: c.before, after: c.after, replaceAll: false,
  }))
  const edits = changes?.length ? changes : editSnippets(input)
  if ((kind !== 'edit' && !changes?.length) || call.status !== 'completed' || failed || !edits.length) {
    const tool = { message, kind, failed }
    run.otherTools.push(tool)
    run.work.entries.push({ type: 'tool', tool })
    return failed || pending
  }
  for (const cmd of run.commands) cmd.stale = true
  edits.forEach(({ path, ...change }, i) => {
    const rows = run.files.get(path) ?? []
    const edit = { id: id + '-' + i, ...change }
    rows.push(edit)
    run.work.entries.push({ type: 'file', path, edit })
    run.files.set(path, rows)
  })
}

function recordProgress(run: Run, message: AgentMessage) {
  const progress = message.meta?.progress?.trim() || run.reply?.trim()
  if (progress) {
    run.updates.push(progress)
    run.work.entries.push({ type: 'progress', text: progress })
  }
  run.reply = undefined
  run.work.ended = message.createdAt
}

/** Project only public assistant text into the answer. Never fall back to rendering
 * arbitrary event content, even if an adapter labels it as an assistant row. */
export function collectRuns(messages: AgentMessage[], live?: 'queued' | 'running' | 'approval'): Run[] {
  const runs: Run[] = []
  const recovered = recoveredSteps(messages)
  let run: Run | undefined
  let highest = 0
  let step: AgentMessage | undefined
  let decisionStart = 0
  const finish = () => {
    if (!run) return
    if (run.request.runStatus) run.state = run.request.runStatus
    if (run.state === 'finished' && (!run.reply || run.failures > run.priorFailures)) run.state = 'review'
    run.issue = run.state === 'review' ? reviewIssue(step, run.decisions.slice(decisionStart)) : undefined
    step = undefined
    decisionStart = 0
  }
  for (const message of messages) {
    const { role, meta, content } = message
    if (role === 'user' && meta?.type === 'steer') {
      if (run && run.request.runId === message.runId) {
        recordProgress(run, message)
        run.work.entries.push({ type: 'steer', text: content })
        run.steers.push(content)
      }
      continue
    }
    if (role === 'user') {
      finish()
      // A reply can revisit an earlier Run. Keep the original prompt and
      // audit trail, and put the most recently active conversation last.
      const index = meta?.type === 'follow_up' && message.runId
        ? runs.findIndex(item => item.request.runId === message.runId) : -1
      if (index >= 0) {
        run = runs.splice(index, 1)[0]
        run.followUps.push({ request: message, priorReply: run.reply, priorError: run.error, priorWork: run.work })
        run.work = newWork(message)
        run.plan = []
        run.request = { ...run.request, runStatus: message.runStatus }
        decisionStart = run.decisions.length
        run.priorFailures = run.failures
        run.reply = undefined
        run.error = undefined
        run.pending = undefined
        run.state = 'unknown'
        runs.push(run)
        continue
      }
      const number = message.runNumber ?? highest + 1
      highest = Math.max(highest, number)
      run = {
        number, request: message, state: 'unknown', work: newWork(message), followUps: [], priorFailures: 0,
        plan: [], steers: [], files: new Map(), commands: [], otherTools: [], decisions: [], updates: [], failures: 0,
      }
      runs.push(run)
      continue
    }
    if (!run) continue
    if (meta?.type === 'plan' && meta.steps) { run.plan = meta.steps; continue }
    if (meta?.type === 'repo_rules') { run.rules = content; continue }
    if (meta?.type === 'executor_model' && run.request.meta?.executor) {
      run.model = content
      continue
    }
    if (role === 'tool' || meta?.type === 'tool_call') {
      recordProgress(run, message)
      if (addTool(run, message, recovered.has(message))) step = message
      continue
    }
    if (meta?.type === 'error') {
      recordProgress(run, message)
      run.error = content
      run.state = 'failed'
      continue
    }
    if (role === 'permission' || meta?.type === 'permission') {
      if (meta?.outcome !== 'requested' && meta?.outcome !== 'auto') {
        run.decisions.push(message)
        run.work.entries.push({ type: 'decision', message })
        run.work.ended = message.createdAt
      }
      continue
    }
    if (meta?.type !== 'end') {
      if (role !== 'assistant' || meta?.toolId ||
        (meta?.type && meta.type !== 'assistant' && meta.type !== 'agent_message')) continue
      // Live activity and text arrive as separate rows. Persisted replies can
      // carry the same boundary in Unicode code points for history and reload.
      let answer = content
      if (meta?.answerStart && meta.answerStart > 0) {
        const chars = Array.from(content)
        if (meta.answerStart <= chars.length) {
          // Older histories have just one combined prefix and no action boundaries.
          if (!run.work.entries.some(e => e.type === 'progress')) {
            const prefix = chars.slice(0, meta.answerStart).join('').trim()
            run.updates.push(prefix)
            run.work.entries.unshift({ type: 'progress', text: prefix, legacy: true })
          }
          answer = chars.slice(meta.answerStart).join('')
        }
      }
      if (answer.trim() && answer.trim() !== '(no response)') {
        run.reply = run.reply ? run.reply + '\n\n' + answer : answer
      }
      if (meta?.type === 'agent_message' && !meta.stopReason) continue
    }
    run.work.ended = message.createdAt
    if (meta?.stopReason === 'cancelled') {
      run.state = 'cancelled'
    } else {
      const incomplete = meta?.stopReason && meta.stopReason !== 'end_turn'
      run.state = run.failures > run.priorFailures || incomplete || !run.reply ? 'review' : 'finished'
    }
  }
  finish()
  if (run && live && ['unknown', 'running', 'approval'].includes(run.state)) run.state = live
  return runs
}
