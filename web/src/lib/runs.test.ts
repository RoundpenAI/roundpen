import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { AgentMessage, AgentMessageMeta } from '../api'
import { collectRuns } from './runs.ts'

function row(role: string, meta?: AgentMessageMeta, content = 'text'): AgentMessage {
  return { id: role, role, content, meta, sessionId: 's', createdAt: '2026-01-01' }
}

test('runs stay within their turn, live state applies only to the latest turn', () => {
  const rows = [row('user'), row('assistant', { stopReason: 'end_turn' }),
    row('user'), row('assistant', { type: 'thought' }), row('permission', { outcome: 'requested' })]
  const [first, last] = collectRuns(rows, 'approval')
  assert.equal(first.state, 'finished')
  assert.equal(last.state, 'approval')
  assert.equal(last.number, 2)
  assert.equal(collectRuns(rows).at(-1)?.state, 'unknown')
  assert.equal(collectRuns([...rows, row('event', { type: 'error' })]).at(-1)?.state, 'failed')
  assert.equal(collectRuns([...rows, row('assistant', { stopReason: 'cancelled' })]).at(-1)?.state, 'cancelled')
})

test('only successful edits count, repeated writes keep both snippets', () => {
  const edit = { title: 'Edit', status: 'completed', input: { file_path: '/workspace/a.ts', old_string: 'a', new_string: '' } }
  const [run] = collectRuns([
    row('user'), row('tool', edit),
    row('tool', { title: 'Write', status: 'completed', input: { file_path: './a.ts', content: 'b' } }),
    row('tool', { ...edit, status: 'failed', input: { path: 'failed.ts' } }),
    row('tool', { ...edit, status: 'pending', input: { path: 'pending.ts' } }),
    row('assistant'),
  ])
  assert.equal(run.files.size, 1)
  assert.equal(run.files.get('a.ts')?.[0].after, '')
  assert.equal(run.files.get('a.ts')?.[1].content, 'b')
  assert.equal(run.state, 'review')
})

test('nonzero exit is a failure even if the tool call completed', () => {
  const command = row('tool', { title: 'Bash', status: 'completed', input: { command: 'npm test' }, output: { exitCode: 1, stderr: 'failed' } })
  const [run] = collectRuns([row('user'), command, row('assistant')])
  assert.equal(run.state, 'review')
  assert.equal(run.commands[0].failed, true)
  assert.equal(run.commands[0].output, 'failed')
})

test('persisted ordinals and crash state survive truncation of session history', () => {
  const items = collectRuns([
    { ...row('user'), runNumber: 36, runStatus: 'interrupted' },
    row('assistant', { stopReason: 'end_turn' }), row('user'),
  ], 'queued')
  assert.deepEqual(items.map(r => [r.number, r.state]), [[36, 'interrupted'], [37, 'queued']])
})

test('only public answer text reaches the reply for a live or stored run', () => {
  const intro = '先查一下 🔍'
  const answer = '这里是结论。'
  const tool = row('tool', { title: 'Read', status: 'completed' }, 'file contents')
  const internal = [
    row('assistant', { type: 'thought' }, 'thought'),
    row('assistant', { type: 'reasoning' }, 'reasoning'),
    row('event', { type: 'plan' }, 'plan'),
    row('assistant', { type: 'event' }, 'diagnostic'),
    row('permission', { type: 'permission', outcome: 'requested' }),
    row('permission', { type: 'permission', outcome: 'auto' }),
  ]
  const [live] = collectRuns([
    row('user'), ...internal, row('assistant', { type: 'agent_message' }, intro),
    tool, row('assistant', { type: 'agent_message' }, answer),
  ], 'running')
  const [stored] = collectRuns([
    row('user'), ...internal, tool,
    row('assistant', { type: 'assistant', answerStart: Array.from(intro).length }, intro + answer),
  ])
  for (const item of [live, stored]) {
    assert.equal(item.reply, answer)
    assert.deepEqual(item.work.entries.filter(e => e.type === 'progress').map(e => e.text), [intro])
    assert.equal(item.otherTools.length, 1)
    assert.equal(item.decisions.length, 0)
  }
  assert.equal(live.state, 'running')
  assert.equal(stored.state, 'finished')
  assert.equal(collectRuns([row('user'), tool, row('assistant', {}, intro + answer)])[0].reply, intro + answer)
})

test('missing or failed answers preserve the failure signal without showing placeholders', () => {
  const [empty] = collectRuns([
    { ...row('user'), runStatus: 'review' },
    row('assistant', { type: 'assistant' }, '(no response)'),
  ])
  assert.equal(empty.state, 'review')
  assert.equal(empty.reply, undefined)
  assert.equal(empty.issue?.reason, 'answerIncomplete')
  // A partial transcript must not override the server's final state.
  assert.equal(collectRuns([{ ...row('user'), runStatus: 'finished' }])[0].state, 'finished')
  assert.equal(collectRuns([row('user'), row('assistant', {}, '(no response)')])[0].state, 'review')
  const [progress] = collectRuns([
    { ...row('user'), runStatus: 'review' },
    row('assistant', { type: 'assistant', answerStart: 3 }, '检查中'),
  ])
  assert.equal(progress.state, 'review')
  assert.equal(progress.reply, undefined)
  assert.deepEqual(progress.work.entries.filter(e => e.type === 'progress').map(e => e.text), ['检查中'])
  const [failed] = collectRuns([
    row('user'), row('assistant', { type: 'agent_message' }, 'partial'),
    row('event', { type: 'error' }, 'upstream error'),
  ])
  assert.equal(failed.state, 'failed')
  assert.equal(failed.error, 'upstream error')
  assert.equal(failed.reply, undefined)
  assert.deepEqual(failed.work.entries.filter(e => e.type === 'progress').map(e => e.text), ['partial'])
})

test('replying to an older Run keeps its prompt, previous answer and audit trail under one number', () => {
  const rows: AgentMessage[] = [
    { ...row('user', undefined, 'original'), id: 'r2', runId: 'r2', runNumber: 2, runStatus: 'review' },
    row('permission', { outcome: 'cancelled' }),
    row('tool', { title: 'Bash', status: 'failed' }),
    row('assistant', { stopReason: 'end_turn' }, 'earlier answer'),
    { ...row('user', undefined, 'other'), id: 'r3', runId: 'r3', runNumber: 3, runStatus: 'finished' },
    row('assistant', { stopReason: 'end_turn' }, 'other answer'),
    { ...row('user', { type: 'follow_up' }, '继续'), id: 'u4', runId: 'r2', runNumber: 2, runStatus: 'running' },
  ]
  const [other, resumed] = collectRuns(rows, 'approval')
  assert.equal(other.number, 3)
  assert.equal(other.reply, 'other answer')
  assert.equal(resumed.request.content, 'original')
  assert.equal(resumed.followUps[0].request.content, '继续')
  assert.equal(resumed.followUps[0].priorReply, 'earlier answer')
  assert.equal(resumed.reply, undefined)
  assert.equal(resumed.state, 'approval')
  assert.equal(resumed.decisions.length, 1)
  rows[6].runStatus = 'finished'
  rows.push(row('assistant', { stopReason: 'end_turn' }, 'done'), row('user'))
  const saved = collectRuns(rows)
  assert.deepEqual(saved.map(r => r.number), [3, 2, 4])
  assert.equal(saved[1].state, 'finished')
  assert.equal(saved[1].reply, 'done')
  assert.equal(saved[1].failures, 1)
})

test('cancelled questions and approvals point to the corresponding decision, even when a tool was recorded first', () => {
  const question = row('tool', { title: 'AskUserQuestion', toolId: 'q', status: 'failed', output: 'error: user cancelled the question' })
  const [asked] = collectRuns([row('user'), question,
    { ...row('permission', { outcome: 'cancelled', requestId: 'ask-123' }), id: 'answer' }, row('assistant')])
  assert.deepEqual(asked.issue, { reason: 'questionCancelled', target: 'answer', step: 'tool' })

  const bash = row('tool', { title: 'Bash', toolId: 'b', status: 'failed', output: 'Permission rejected by user.' })
  const cancelled = { ...row('permission', { outcome: 'cancelled', toolId: 'b' }), id: 'cancelled' }
  const denied = { ...row('permission', { outcome: 'selected', toolId: 'c', optionId: 'reject' }), id: 'denied' }
  const [run] = collectRuns([row('user'), bash, cancelled, denied, row('assistant')])
  assert.deepEqual(run.issue, { reason: 'approvalCancelled', target: 'cancelled', step: 'tool' })
  const [rejected] = collectRuns([row('user'), { ...bash, meta: { ...bash.meta, toolId: 'c' } }, cancelled, denied, row('assistant')])
  assert.deepEqual(rejected.issue, { reason: 'approvalRejected', target: 'denied', step: 'tool' })
})

test('only the latest turn determines the reason, even when it repeats a tool id', () => {
  const original = { ...row('user'), runId: 'r2', runStatus: 'review' as const }
  const bash = row('tool', { title: 'Bash', toolId: 'b', status: 'failed' })
  const previous = [original, bash, row('permission', { outcome: 'cancelled', toolId: 'b' }), row('assistant')]
  const next = { ...original, id: 'new', meta: { type: 'follow_up' } }
  const [run] = collectRuns([...previous, next, { ...bash, id: 'last' }, row('assistant')])
  assert.deepEqual(run.issue, { reason: 'commandFailed', target: 'last', step: 'last' })
  assert.equal(collectRuns([...previous, next, row('assistant')])[0].issue?.reason, 'answerIncomplete')
  assert.equal(collectRuns([...previous, { ...next, runStatus: 'finished' }, row('assistant')])[0].issue, undefined)
  assert.equal(collectRuns([...previous, next, row('tool', { status: 'pending' })])[0].issue?.reason, 'toolIncomplete')
})

test('steering, plan events and patch results stay inside one Run', () => {
  const runs = collectRuns([
    { ...row('user'), runId: 'a' },
    row('event', { type: 'plan', steps: [{ content: 'scan', status: 'completed' }] }),
    { ...row('user', { type: 'steer' }, 'skip docs'), runId: 'a' },
    row('tool', { title: 'ApplyPatch', status: 'completed', input: { edits: [
      { file_path: '/workspace/demo/a', old_string: 'before', new_string: 'after' },
      { file_path: '/workspace/demo/b', new_string: 'created', create: true },
    ] } }),
    row('tool', { title: 'external', status: 'completed', changes: [{ path: '/workspace/demo/c', after: 'c' }] }),
    row('assistant'),
  ])
  assert.equal(runs.length, 1)
  assert.deepEqual(runs[0].work.entries.filter(e => e.type === 'steer').map(e => e.text), ['skip docs'])
  assert.equal(runs[0].plan[0].content, 'scan')
  assert.deepEqual([...runs[0].files.keys()], ['demo/a', 'demo/b', 'demo/c'])
})

test('only identical reruns recover failed commands, edits mark earlier checks stale', () => {
  const cmd = (workdir: string, exitCode: number) => row('tool', {
    title: 'Bash', status: 'completed', input: { workdir, command: 'go test ./...' }, output: { exitCode },
  })
  const start = [row('user'), cmd('a', 1)]
  assert.equal(collectRuns([...start, cmd('b', 0), row('assistant')])[0].state, 'review')
  const [run] = collectRuns([...start, cmd('a', 0), row('tool', {
    title: 'Edit', status: 'completed', input: { file_path: 'a/x' },
  }), row('assistant')])
  assert.equal(run.commands[0].recovered, true)
  assert.equal(run.commands[1].stale, true)
  assert.equal(run.failures, 0)
})

test('ordered public work is identical live and after reload, grouped within each turn', () => {
  const command = (id: string, progress?: string) => ({ ...row('tool', { title: 'Bash', status: 'completed', progress, input: { command: id } }), id })
  const prompt = { ...row('user'), runId: 'r' }
  const intro = '先检查 🔍'
  const again = '再验证'
  const message = (s: string) => row('assistant', { type: 'agent_message' }, s)
  const live = collectRuns([prompt, message(intro), command('one'), command('two'),
    row('assistant', { type: 'reasoning' }, 'hidden'), message(again), command('three'), row('assistant', {}, '完成')])[0]
  const [history] = collectRuns([prompt, command('one', intro), command('two'), command('three', again),
    row('assistant', { answerStart: Array.from(intro + again).length }, intro + again + '完成'),
    { ...row('user', { type: 'follow_up' }), runId: 'r' }, command('four')])
  assert.equal(history.followUps[0].priorReply, live.reply)
  assert.deepEqual(history.followUps[0].priorWork, live.work)
  assert.deepEqual(live.work.entries.map(e => e.type === 'commands' ? e.commands.map(c => c.command) :
    e.type === 'progress' ? e.text : e.type), [intro, ['one','two'], again, ['three']])
  assert.equal(history.work.entries.length, 1)
  assert.equal(history.work.entries[0].type, 'commands')
})
