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
    // Boot also syncs the assistant's permission mode.
    onAction: f => { if (f.type !== 'auto') frames.push(f) },
  })
  await page.goto('/a/as-seed/s/sess-seed?run=1')
  await expect(page.getByRole('button', { name: '撤回' })).toBeVisible()
  return frames
}

test('queue, steer and interrupt while sampling or executing a tool', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 770 })
  const frames = await busyRun(page, true)
  const box = page.getByLabel('任务描述')
  const composer = page.locator('.run-composer')
  const queue = composer.getByRole('list', { name: '待执行' })
  await pushChatFrame(page, { type: 'queue', version: 5, items: [] })
  await expect(queue).toHaveCount(0)
  await expect(composer).not.toContainText(/Run #|排到下一轮|补充到本轮|中断并发送/)
  await expect(composer.getByRole('button', { name: '加入队列' })).toHaveCount(0)
  await pushChatFrame(page, { type: 'event', runId: 'r1', event: { type: 'agent_thought' } })
  await box.fill('先处理布局')
  await box.press('Enter')
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'enqueue', runId: 'r1', text: '先处理布局' })
  await expect(box).toHaveValue('')
  const first = { id: 'q-2', text: '先处理布局' }
  await pushChatFrame(page, { type: 'queue', version: 6, items: [first] })
  await pushChatFrame(page, { type: 'event', runId: 'r1',
    event: { type: 'tool_call', toolId: 'tool-1', title: 'Bash', status: 'in_progress' } })
  await box.fill('跑回归')
  await composer.getByRole('button', { name: '加入队列' }).click()
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'enqueue', runId: 'r1', text: '跑回归' })
  await expect(box).toHaveValue('')
  const second = { id: 'q-3', text: '跑回归' }
  await pushChatFrame(page, { type: 'queue', version: 7, items: [first, second] })
  await pushChatFrame(page, { type: 'queue', version: 6, items: [] })
  await expect(queue.getByRole('listitem')).toHaveCount(2)
  await box.fill('尚未发送的草稿')
  for (const el of [composer, queue, composer.locator('.run-composer-actions')]) {
    expect(await el.evaluate(node => node.scrollWidth <= node.clientWidth)).toBe(true)
  }
  await queue.getByRole('listitem').filter({ hasText: second.text }).getByRole('button', { name: '补充到本轮' }).click()
  await expect.poll(() => frames.at(-1)).toEqual({ type: 'steer_queued', runId: 'r1', id: second.id })
  await pushChatFrame(page, { type: 'queue', version: 8, items: [first] })
  await expect(queue.getByRole('listitem')).toHaveText([/先处理布局/])
  await queue.getByRole('button', { name: '中断并发送' }).click()
  await expect.poll(() => frames.at(-1)).toEqual({ type: 'interrupt_queued', runId: 'r1', id: first.id })
  await expect(box).toHaveValue('尚未发送的草稿')
  expect(frames.map(f => f.type)).toEqual(['enqueue', 'enqueue', 'steer_queued', 'interrupt_queued'])
})

test('a rejected queue action keeps both the pending message and the draft', async ({ page }) => {
  await busyRun(page, true)
  const box = page.getByLabel('任务描述')
  await box.fill('新草稿')
  await page.route('**/v1/agent-sessions/*/actions', route => route.fulfill({ status: 409, json: { error: '当前任务或队列已变化' } }), { times: 1 })
  await page.getByRole('button', { name: '补充到本轮' }).click()
  await expect(page.getByText('当前任务或队列已变化')).toBeVisible()
  await expect(page.getByRole('list', { name: '待执行' })).toContainText('原定工作')
  await expect(box).toHaveValue('新草稿')
  await page.getByRole('button', { name: '撤回' }).click()
  await expect(box).toHaveValue('新草稿\n原定工作')
})

test('queue stays available without steer and follows the next live Run', async ({ page }) => {
  const frames = await busyRun(page, false)
  const box = page.getByLabel('任务描述')
  await expect(page.getByRole('button', { name: '补充到本轮' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '中断并发送' })).toBeVisible()
  await box.fill('稍后检查')
  await box.press('Control+Enter')
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'enqueue', runId: 'r1', text: '稍后检查' })
  await expect(box).toHaveValue('')
  await pushChatFrame(page, { type: 'done', runId: 'r1', runStatus: 'finished', stopReason: 'end_turn' })
  await pushChatFrame(page, { type: 'event', runId: 'r2', event: { type: 'run_started', number: 2, text: '原定工作' } })
  await pushChatFrame(page, { type: 'status', runId: 'r2', busy: true, steer: false, queueVersion: 5 })
  await page.getByRole('button', { name: '停止运行' }).click()
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'interrupt', runId: 'r2' })
})

test('a full queue allows steering and a failed dequeue returns the text alongside the draft', async ({ page }) => {
  const frames = await busyRun(page, true)
  const box = page.getByLabel('任务描述')
  const items = Array.from({ length: 8 }, (_, i) => ({ id: 'q-' + i, text: '排队任务 ' + i }))
  items[7].text += '很长的内容'.repeat(40)
  await pushChatFrame(page, { type: 'queue', version: 5, items })
  await box.fill('进行中')
  await expect(page.getByText(/队列已满/)).toBeVisible()
  await expect(page.getByRole('button', { name: '加入队列' })).toBeDisabled()
  const last = page.getByRole('button', { name: items[7].text })
  await expect(last).toBeInViewport()
  await last.click()
  await expect(last).toHaveAttribute('aria-expanded', 'true')
  await last.click()
  const row = page.getByRole('list', { name: '待执行' }).getByRole('listitem').filter({ hasText: items[5].text })
  await expect(row.getByRole('button', { name: '中断并发送' })).toBeEnabled()
  await expect(page.getByRole('button', { name: '停止运行' })).toBeEnabled()
  await box.press('Control+Enter')
  await box.press('Enter')
  await expect(box).toHaveValue('进行中')
  expect(frames).toHaveLength(0)
  await row.getByRole('button', { name: '补充到本轮' }).click()
  await expect.poll(() => frames.at(-1)).toMatchObject({ type: 'steer_queued', id: items[5].id })
  await expect(box).toHaveValue('进行中')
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
  await expect(page.getByRole('button', { name: '补充到本轮' })).toHaveCount(0)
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
