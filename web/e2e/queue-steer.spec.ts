import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { installChatStreamMock, pushChatFrame, type ChatActionFrame } from './chatStreamMock'
import { live, loginViaApi } from './helpers'

test.skip(live, 'Uses a local stream with deterministic Run and queue IDs')

async function busyRun(page: Page, steer: boolean) {
  await loginViaApi(page)
  const frames: ChatActionFrame[] = []
  const user = { role: 'user', createdAt: new Date().toISOString(), sessionId: 'sess-seed',
    id: 'r1', content: '核对棋盘', runId: 'r1', runNumber: 1, runStatus: 'running' }
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [user] } }))
  await installChatStreamMock(page, {
    initialFrames: [{ type: 'status', runId: 'r1', busy: true, steer, queueVersion: 4,
      pending: [{ id: 'q-1', text: '原定工作' }] }],
    onAction: f => frames.push(f),
  })
  await page.goto('/a/as-seed/s/sess-seed?run=1')
  await expect(page.getByRole('button', { name: '撤回' })).toBeVisible()
  return frames
}

test('queue, steer and interrupt while sampling or executing a tool', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 770 })
  const frames = await busyRun(page, true)
  const box = page.getByLabel('任务描述')
  await pushChatFrame(page, { type: 'event', runId: 'r1', event: { type: 'agent_thought' } })
  await box.fill('先处理布局')
  await box.press('Enter')
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'steer', runId: 'r1', text: '先处理布局' })
  await expect(box).toHaveValue('')
  await pushChatFrame(page, { type: 'event', runId: 'r1',
    event: { type: 'tool_call', toolId: 'tool-1', title: 'Bash', status: 'in_progress' } })
  await box.fill('跑回归')
  await box.press('Control+Enter')
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'enqueue', runId: 'r1', text: '跑回归' })
  await expect(box).toHaveValue('')
  await pushChatFrame(page, { type: 'queue', version: 2, items: [] })
  await page.getByRole('button', { name: '撤回' }).click()
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'unqueue', id: 'q-1' })
  await expect(box).toHaveValue('原定工作')
  await page.getByRole('button', { name: '中断并发送' }).click()
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'interrupt', runId: 'r1', text: '原定工作' })
  await expect(box).toHaveValue('')
  expect(await page.locator('.run-composer').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
})

test('queue stays available without steer and follows the next live Run', async ({ page }) => {
  const frames = await busyRun(page, false)
  const box = page.getByLabel('任务描述')
  await expect(page.getByRole('button', { name: '补充到本轮' })).toHaveCount(0)
  await box.fill('稍后检查')
  await box.press('Enter')
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'enqueue', runId: 'r1', text: '稍后检查' })
  await expect(box).toHaveValue('')
  await pushChatFrame(page, { type: 'done', runId: 'r1', runStatus: 'finished', stopReason: 'end_turn' })
  await pushChatFrame(page, { type: 'event', runId: 'r2', event: { type: 'run_started', number: 2, text: '原定工作' } })
  await pushChatFrame(page, { type: 'status', runId: 'r2', busy: true, steer: false, queueVersion: 5 })
  await page.getByRole('button', { name: '停止运行' }).click()
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'interrupt', runId: 'r2', text: '' })
})

test('a full queue allows steering and a failed dequeue returns the text alongside the draft', async ({ page }) => {
  const frames = await busyRun(page, true)
  const box = page.getByLabel('任务描述')
  const items = Array.from({ length: 8 }, (_, i) => ({ id: 'q-' + i, text: '排队任务 ' + i }))
  await pushChatFrame(page, { type: 'queue', version: 5, items })
  await expect(page.getByText(/队列已满/)).toBeVisible()
  await box.fill('进行中')
  await expect(page.getByRole('button', { name: '排到下一轮' })).toBeDisabled()
  await expect(page.getByRole('button', { name: '中断并发送' })).toBeDisabled()
  await expect(page.getByRole('button', { name: '停止运行' })).toBeEnabled()
  await box.press('Control+Enter')
  await expect(box).toHaveValue('进行中')
  await box.press('Enter')
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'steer', text: '进行中' })
  await expect(box).toHaveValue('')
  await box.fill('草稿')
  await pushChatFrame(page, { type: 'queue_failed', message: '仓库不可用', event: items[0] })
  await expect(page.getByText('仓库不可用')).toBeVisible()
  await expect(box).toHaveValue('草稿\n排队任务 0')
})

test('queueing during approval does not answer the permission or lose the draft on rejection', async ({ page }) => {
  const frames = await busyRun(page, true)
  await pushChatFrame(page, { type: 'permission_request', runId: 'r1', ticketId: 'ticket-1', requestId: 'write-1', title: 'Write',
    options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' }] })
  await expect(page.getByRole('dialog')).toBeVisible()
  await page.keyboard.press('Escape')
  const box = page.getByLabel('任务描述')
  await box.fill('等待确认')
  await box.press('Enter')
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'enqueue', text: '等待确认' })
  await expect(box).toHaveValue('')
  expect(frames.some(f => f.type === 'permission')).toBe(false)
  await page.route('**/v1/agent-sessions/*/actions', route => route.fulfill({ status: 409, json: { error: '队列已满' } }))
  await box.fill('稍后重试')
  await box.press('Enter')
  await expect(page.getByText('队列已满')).toBeVisible()
  await expect(box).toHaveValue('稍后重试')
})
