import assert from 'node:assert/strict'
import { test } from 'node:test'
import type { AgentMessage, AgentMessageMeta } from '../api'
import { collectRuns } from './runs.ts'
import { agentMessagesToSemi } from './semiChatAdapter.ts'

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
  assert.match(JSON.stringify(agentMessagesToSemi([command])[0].content), /"status":"failed"/)
})

test('persisted ordinals and crash state survive truncation of session history', () => {
  const items = collectRuns([
    { ...row('user'), runNumber: 36, runStatus: 'interrupted' },
    row('assistant', { stopReason: 'end_turn' }), row('user'),
  ], 'queued')
  assert.deepEqual(items.map(r => [r.number, r.state]), [[36, 'interrupted'], [37, 'queued']])
})
