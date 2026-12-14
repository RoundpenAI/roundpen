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
    assert.deepEqual(item.updates, [intro])
    assert.equal(item.otherTools.length, 1)
    assert.equal(item.decisions.length, 0)
  }
  assert.equal(live.state, 'running')
  assert.equal(stored.state, 'finished')
  assert.equal(collectRuns([row('user'), tool, row('assistant', {}, intro + answer)])[0].reply, intro + answer)
})

test('missing or failed answers preserve the failure signal without showing placeholders', () => {
  const [empty] = collectRuns([
    { ...row('user'), runStatus: 'finished' },
    row('assistant', { type: 'assistant' }, '(no response)'),
  ])
  assert.equal(empty.state, 'review')
  assert.equal(empty.reply, undefined)
  const [progress] = collectRuns([
    { ...row('user'), runStatus: 'finished' },
    row('assistant', { type: 'assistant', answerStart: 3 }, '检查中'),
  ])
  assert.equal(progress.state, 'review')
  assert.equal(progress.reply, undefined)
  assert.deepEqual(progress.updates, ['检查中'])
  const [failed] = collectRuns([
    row('user'), row('assistant', { type: 'agent_message' }, 'partial'),
    row('event', { type: 'error' }, 'upstream error'),
  ])
  assert.equal(failed.state, 'failed')
  assert.equal(failed.error, 'upstream error')
  assert.equal(failed.reply, undefined)
  assert.deepEqual(failed.updates, ['partial'])
})
