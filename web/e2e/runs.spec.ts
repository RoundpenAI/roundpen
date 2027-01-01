import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { live, loginViaApi } from './helpers'
import { installChatStreamMock, pushChatFrame, type ChatActionFrame } from './chatStreamMock'

test.skip(live, 'Uses the local UI fixtures and a simulated agent stream')

const session = '/a/as-seed/s/sess-seed'
const agent = {
  id: 'as-seed', name: '代码助手', bio: '', status: 'active',
  kind: 'system', capabilities: { shell: true },
}
const rows = [
  { role: 'user', content: '修复计数器' },
  { role: 'tool', meta: { title: 'Edit', type: 'tool_call', toolId: 'edit-1', status: 'completed',
    input: { file_path: '/workspace/src/count.ts', old_string: 'let n = 0', new_string: 'let n = 1' } } },
  { role: 'tool', meta: { title: 'Bash', type: 'tool_call', toolId: 'cmd-1', status: 'completed',
    input: { command: 'npm test' }, output: { exitCode: 1, stderr: 'assertion failed' } } },
  { role: 'assistant', content: '请核对计数器测试', meta: { type: 'assistant', stopReason: 'end_turn' } },
  { role: 'user', content: '查找最新文档' },
  { role: 'assistant', content: '见 README', meta: { type: 'assistant', stopReason: 'end_turn' } },
].map((row, i) => ({ id: 'msg-' + i, sessionId: 'sess-seed', createdAt: new Date().toISOString(), content: '', ...row }))

async function openRuns(page: Page, onAction: (action: ChatActionFrame) => void = () => {}) {
  await loginViaApi(page)
  await page.route('**/v1/assistants', r => r.fulfill({ json: { assistants: [agent] } }))
  await page.route('**/v1/assistants/as-seed/ensure-session', r => r.fulfill({ json: { sessionId: 'sess-seed' } }))
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: rows } }))
  await installChatStreamMock(page, { initialFrames: [], onAction })
  await page.goto('/a')
  await expect(page.locator('.run-connection.open')).toBeAttached()
}

test('new accounts can create an assistant instead of waiting indefinitely', async ({ page }) => {
  await loginViaApi(page)
  await page.route('**/v1/assistants', r => r.fulfill({ json: { assistants: [] } }))
  await page.goto('/a')
  await expect(page.getByRole('link', { name: '手动定制' })).toHaveAttribute('href', '/a/new')
  await page.getByRole('link', { name: '添加助手' }).click()
  await expect(page).toHaveURL(/\/store$/)
  await page.getByRole('link', { name: '手动定制' }).click()
  await expect(page.getByLabel('名称')).toBeVisible()
})

test('search and review a single run, including failed commands and file edits', async ({ page }) => {
  await openRuns(page)
  await page.getByRole('searchbox').fill('计数')
  await expect(page.getByText('查找最新文档')).toHaveCount(0)
  await expect(page.getByRole('link', { name: '部分命令失败' })).toBeVisible()
  await page.getByRole('link', { name: /修复计数器/ }).click()
  await expect(page).toHaveURL(session + '?run=1')
  await expect(page.getByText('见 README')).toHaveCount(0)
  await expect(page.getByText('请核对计数器测试')).toBeVisible()
  await expect(page.getByText('1 次失败')).toBeVisible()
  await expect(page.getByText('src/count.ts')).toHaveCount(0)
  await page.locator('.run-work-bar').click()
  await expect(page.getByText('npm test')).toHaveCount(0)
  await expect(page.getByText('assertion failed')).toHaveCount(0)
  await page.getByText('src/count.ts', { exact: true }).click()
  await expect(page.getByLabel('替换后')).toHaveText('let n = 1')
  await expect(page.getByRole('link', { name: /下载工作区/ })).toHaveAttribute('href', '/v1/me/workspace/files/content?path=src%2Fcount.ts&download=1')
  await page.getByText('exit 1').click()
  await expect(page.getByText('assertion failed')).toBeVisible()
  await page.evaluate(() => {
    let contents = ''
    Object.defineProperty(navigator, 'clipboard', {
      value: {
        writeText: async (text: string) => { contents = text },
        readText: async () => contents,
      },
    })
  })
  await page.getByRole('button', { name: '复制回答' }).click()
  await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe('请核对计数器测试')
  await page.getByRole('button', { name: '更多操作' }).click()
  await page.getByRole('button', { name: '复制摘要' }).click()
  await expect(page.getByText('已复制交付摘要')).toBeVisible()
  const summary = await page.evaluate(() => navigator.clipboard.readText())
  expect(summary).toContain('1 个文件 · 1 条命令')
  expect(summary).toContain('1 次失败')
  expect(summary).not.toMatch(/src\/count|npm test|assertion failed/)
  expect(summary).not.toContain('见 README')
  await page.getByRole('button', { name: '更多操作' }).click()
  await page.getByRole('button', { name: '复用任务' }).click()
  await expect(page.getByLabel('任务描述')).toHaveValue('修复计数器')
  await page.getByRole('link', { name: '返回 Runs' }).click()
  await expect(page).toHaveURL(session)
  await expect(page.getByLabel('任务描述')).toHaveValue('修复计数器')
})

test('start, inspect and approve, check delivery, then draft a verification run', async ({ page }) => {
  const sent: string[] = []
  await page.route('**/v1/assist-tickets/ticket-1/resolve', async r => {
    expect(r.request().postDataJSON()).toEqual({ resolution: 'allow_once', note: 'Allow once' })
    await r.fulfill({ json: {} })
    await pushChatFrame(page, { type: 'permission_resolved', ticketId: 'ticket-1', message: 'allow' })
    await pushChatFrame(page, { type: 'event', event: { type: 'tool_call_update', toolId: 'write-1', status: 'completed' } })
    await pushChatFrame(page, { type: 'event', event: { type: 'agent_message', text: '已写入新文件' } })
    await pushChatFrame(page, { type: 'done', stopReason: 'end_turn' })
    await pushChatFrame(page, { type: 'event', event: { type: 'run_finished' } })
  })
  await openRuns(page, frame => {
    if (frame.type === 'prompt') sent.push(frame.text!)
  })
  await page.getByRole('button', { name: '实现功能' }).click()
  await expect(page.getByLabel('任务描述')).toHaveValue(/实现以下功能/)
  expect(sent).toHaveLength(0)
  await page.getByLabel('任务描述').fill('写一个文件')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect(page).toHaveURL(session + '?run=3')
  await expect(page.getByRole('heading', { name: '写一个文件' })).toBeVisible()
  const input = { file_path: 'new.ts', content: 'export default 1' }
  await pushChatFrame(page, { type: 'event', event: { type: 'agent_thought', text: 'internal thought' } })
  await pushChatFrame(page, { type: 'event', event: { type: 'tool_call', toolId: 'write-1', title: 'Write', status: 'pending', input } })
  await expect(page.getByText('正在修改文件')).toBeVisible()
  await expect(page.getByText('internal thought')).toHaveCount(0)
  await expect(page.getByText('new.ts')).toHaveCount(0)
  await pushChatFrame(page, { type: 'permission_request', ticketId: 'ticket-1', requestId: 'write-1', title: 'Write',
    options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' }] })
  await expect(page.getByRole('dialog').getByRole('region', { name: 'Run #3 · 请确认工具请求' })).toBeVisible()
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: '待审批' }).click()
  await expect(page.getByRole('dialog').getByRole('region', { name: 'Run #3 · 请确认工具请求' })).toBeVisible()
  await expect(page.getByText('new.ts', { exact: true })).toBeVisible()
  await expect(page.getByText(/"file_path": "new.ts"/)).toBeHidden()
  await page.getByText('查看完整参数').click()
  await expect(page.getByText(/"file_path": "new.ts"/)).toBeVisible()
  await expect(page.getByRole('link', { name: /下载工作区/ })).toHaveCount(0)
  await page.getByRole('button', { name: '允许一次', exact: true }).click()
  await expect(page.getByText('已结束', { exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '发送', exact: true })).toBeVisible()
  await expect(page.getByText('new.ts')).toHaveCount(0)
  await page.locator('.run-work-bar').click()
  await page.getByText('new.ts', { exact: true }).click()
  await expect(page.getByLabel('写入内容')).toHaveText('export default 1')
  await page.getByRole('button', { name: '验证改动' }).click()
  await expect(page.getByLabel('任务描述')).toHaveValue(/只做验证/)
  expect(sent).toEqual(['写一个文件'])
})

test('Enter sends a message, Shift+Enter inserts a line and IME confirmation keeps the draft', async ({ page }) => {
  const sent: string[] = []
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame.text!) })
  await page.goto(session + '?run=2')
  const input = page.getByLabel('任务描述')
  await input.fill('查看文档')
  await expect(page.getByRole('button', { name: '发送', exact: true })).toBeEnabled()
  await input.dispatchEvent('keydown', { key: 'Enter', isComposing: true })
  await input.dispatchEvent('keydown', { key: 'Enter', keyCode: 229 })
  await input.press('Shift+Enter')
  await input.pressSequentially('README')
  await expect(input).toHaveValue('查看文档\nREADME')
  expect(sent).toEqual([])
  await input.press('Enter')
  await expect.poll(() => sent).toEqual(['查看文档\nREADME'])
})

test('narrow view supports menu, keyboard submission and cancellation', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 740 })
  await openRuns(page, frame => {
    if (frame.type === 'cancel') void pushChatFrame(page, { type: 'done', stopReason: 'cancelled' })
  })
  await expect(page.getByRole('button', { name: '打开菜单' })).toBeVisible()
  expect(await page.locator('.run-scroll').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  await page.getByLabel('任务描述').fill('检查工作区')
  await page.getByLabel('任务描述').press('Control+Enter')
  await page.getByRole('button', { name: '停止运行' }).click()
  await expect(page.getByText('已停止', { exact: true })).toBeVisible()
  expect(await page.locator('.run-scroll').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
})

test('workspace can add a file to the current draft without sending it', async ({ page }) => {
  const sent: unknown[] = []
  await page.route('**/v1/me/workspace/files?*', route => route.fulfill({
    json: { entries: [{ name: 'hello world.ts', is_dir: false, size: 16 }] },
  }))
  await openRuns(page, f => { if (f.type === 'prompt') sent.push(f) })
  await page.getByLabel('任务描述').fill('审查这个文件')
  await page.getByRole('link', { name: '打开共享工作区' }).click()
  await page.getByRole('row').filter({ hasText: 'hello world.ts' }).locator('.semi-checkbox').click()
  await page.getByRole('button', { name: '加入会话草稿' }).click()
  await expect(page).toHaveURL(session)
  await expect(page.getByLabel('任务描述')).toHaveValue('审查这个文件\n"/workspace/hello world.ts"\n')
  expect(sent).toEqual([])
})

test('reconnect recovers the final response without replaying a prompt', async ({ page }) => {
  let prompts = 0
  await openRuns(page, frame => {
    if (frame.type === 'prompt') prompts++
  })
  await page.getByLabel('任务描述').fill('查看依赖')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => prompts).toBe(1)
  await page.route('**/v1/agent-sessions/sess-seed/messages', route => route.fulfill({
    json: { messages: [...rows,
      { ...rows[0], id: 'u3', content: '查看依赖' },
      { ...rows[3], id: 'a3', content: '已检查依赖' },
    ] },
  }))
  await page.evaluate(() => window.__rpSseClose?.())
  await expect(page.getByText('已检查依赖', { exact: true })).toBeVisible()
  expect(prompts).toBe(1)
})

test('replying from Run 2 keeps its number, approval and transcript even after Run 3', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  const request = { ...rows[4], id: 'second', runId: 'second', runNumber: 2, runStatus: 'review' }
  const reply = { ...rows[4], id: 'follow', runId: 'second', runNumber: 2, runStatus: 'finished',
    content: '继续', meta: { type: 'follow_up' } }
  const history = [request, rows[5], { ...rows[0], id: 'third', runId: 'third', runNumber: 3, runStatus: 'finished' }, rows[3]]
  let answered = false
  await openRuns(page, frame => { if (frame.type !== 'auto') sent.push(frame) })
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: {
    messages: answered ? [...history, reply, { ...rows[5], id: 'answer', content: '继续完成' }] : history,
  } }))
  await page.route('**/v1/assist-tickets/decision/resolve', async r => {
    answered = true
    await r.fulfill({ json: {} })
    await pushChatFrame(page, { type: 'permission_resolved', ticketId: 'decision', message: 'allow' })
    await pushChatFrame(page, { type: 'event', runId: 'second', event: { type: 'agent_message', text: '继续完成' } })
    await pushChatFrame(page, { type: 'done', runId: 'second', runStatus: 'finished', stopReason: 'end_turn' })
  })
  await page.setViewportSize({ width: 390, height: 740 })
  await page.goto(session + '?run=2')
  await page.getByLabel('任务描述').fill('继续')
  await expect(page.getByRole('button', { name: '继续 Run #2' })).toBeEnabled()
  await page.getByLabel('任务描述').press('Enter')
  await expect.poll(() => sent).toEqual([{ type: 'follow_up', runId: 'second', text: '继续' }])
  await pushChatFrame(page, { type: 'event', runId: 'second', event: { type: 'run_follow_up', id: 'follow', number: 2, text: '继续' } })
  await pushChatFrame(page, { type: 'permission_request', runId: 'second', ticketId: 'decision', requestId: 'tool', title: 'Bash',
    options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' }] })
  await expect(page).toHaveURL(session + '?run=2')
  await expect(page.getByText('见 README', { exact: true })).toBeVisible()
  await expect(page.getByText('请核对计数器测试')).toHaveCount(0)
  await expect(page.getByRole('dialog').getByRole('button', { name: '允许一次' })).toBeVisible()
  expect(sent).toHaveLength(1)
  await page.getByRole('dialog').getByRole('button', { name: '允许一次' }).click()
  await expect(page.getByText('继续完成')).toBeVisible()
  expect(sent[1]).toMatchObject({ type: 'permission', requestId: 'tool', optionId: 'allow' })
  await page.reload()
  await expect(page.getByText('见 README', { exact: true })).toBeVisible()
  await expect(page.getByText('继续完成')).toBeVisible()
  // Session pagination can cut off the opening question on a later visit.
  const answer = { ...rows[5], id: 'answer', content: '继续完成' }
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({
    json: { messages: [...history.slice(2), reply, answer], hasMore: true },
  }))
  await page.route('**/v1/runs/second', r => r.fulfill({
    json: { run: { ...stored, id: 'second', number: 2 }, messages: [request, rows[5], reply, answer] },
  }))
  await page.reload()
  await expect(page.getByText('见 README', { exact: true })).toBeVisible()
  await expect(page.getByText('继续完成')).toHaveCount(1)
  await expect(page.getByRole('link', { name: 'Run #2' })).toHaveAttribute('href', '/runs/second')
  await page.getByRole('link', { name: '返回 Runs' }).click()
  await expect(page.locator('.run-row')).toHaveCount(2)
  await page.getByLabel('任务描述').fill('另一个任务')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect(page).toHaveURL(session + '?run=4')
})

test('a rejected reply stays in the draft and never queues a new prompt', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  await openRuns(page)
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [
    { ...rows[4], id: 'second', runId: 'second', runNumber: 2, runStatus: 'review' }, rows[5],
  ] } }))
  await page.route('**/v1/agent-sessions/*/actions', r => {
    const frame = r.request().postDataJSON()
    if (frame.type === 'auto') return r.fulfill({ json: {} })
    sent.push(frame)
    return r.fulfill({ status: 409, json: { error: '正在等待审批' } })
  })
  await page.goto(session + '?run=2')
  await page.getByLabel('任务描述').fill('继续')
  await page.getByRole('button', { name: '继续 Run #2' }).click()
  await expect(page.getByText('正在等待审批')).toBeVisible()
  await expect(page.getByLabel('任务描述')).toHaveValue('继续')
  await expect(page).toHaveURL(session + '?run=2')
  expect(sent).toEqual([{ type: 'follow_up', runId: 'second', text: '继续' }])
})

test('a browser task opens the exact session without client replay', async ({ page }) => {
  const sent: string[] = []
  await openRuns(page, frame => {
    if (frame.type === 'prompt') sent.push(frame.text!)
  })
  let count = 0
  await page.route('**/v1/browser-tasks', async route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { tasks: [] } })
    count++
    expect(route.request().postDataJSON().requestId).toBeTruthy()
    return route.fulfill({ json: { sessionId: 'sess-seed', assistantId: agent.id } })
  })
  await page.goto('/browser')
  await page.getByRole('button', { name: 'Start explore' }).click()
  await expect(page).toHaveURL(session + '?browser=1')
  await expect(page.locator('.agent-browser-panel')).toBeVisible()
  await page.reload()
  await expect(page.locator('.run-connection.open')).toBeAttached()
  expect(count).toBe(1)
  expect(sent).toEqual([])
})

const stored = {
  id: 'run-abc', number: 3, assistantId: agent.id, assistantName: agent.name, sessionId: 'sess-seed',
  prompt: '修复登录表单校验', repository: 'app', status: 'finished', patchBytes: 120,
  startedAt: '2026-01-09T04:00:00Z', finishedAt: '2026-01-09T04:01:00Z',
  git: { target: 'main', base: '1'.repeat(40), origin: 'https://github.com/example/app' },
}
const delta = 'diff --git a/app.ts b/app.ts\n--- a/app.ts\n+++ b/app.ts\n@@ -1 +1 @@\n-old\n+new\n'

const bashTitle = 'Bash · high_side_effect — this tool can change the system or an authenticated browser session; confirm before running'

test('a problem link opens the exact failed command, including after collapsing the log', async ({ page }) => {
  await openRuns(page)
  await page.getByRole('link', { name: '部分命令失败' }).click()
  await expect(page.getByText('assertion failed')).toBeInViewport()
  await expect(page.getByText('let n = 0')).toHaveCount(0)
  await page.locator('.run-work-bar').click()
  await expect(page.getByText('assertion failed')).toHaveCount(0)
  await page.getByRole('button', { name: '部分命令失败' }).click()
  await expect(page.getByText('npm test')).toBeInViewport()
})

test('a cancelled question highlights the unanswered question, not a permission action', async ({ page }) => {
  await openRuns(page)
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [
    { ...rows[0], runNumber: 1, runStatus: 'review', runId: 'one' },
    { ...rows[1], meta: { title: 'AskUserQuestion', status: 'failed', output: 'error: user cancelled the question' } },
    { ...rows[2], role: 'permission', meta: { title: '选择哪个目录？', requestId: 'ask-1', outcome: 'cancelled' } },
    rows[3],
  ] } }))
  await page.goto(session)
  await page.getByRole('link', { name: '提问已取消' }).click()
  await expect(page.locator('.run-decision[data-issue]')).toContainText('选择哪个目录？')
  await expect(page.getByText('提问已取消，助手没有收到回答。')).toBeInViewport()
  await expect(page.getByRole('button', { name: '继续执行' })).toBeEnabled()
  await expect(page.locator('.run-evidence').getByRole('button', { name: '审批' })).toHaveCount(0)
  await expect(page.getByRole('button', { name: '待审批', exact: true })).toHaveCount(0)
})

test('mobile history and session link to the cancelled approval and continue only its original Run', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  const run = { ...stored, number: 2, status: 'review', reviewReason: 'approvalCancelled', repository: '' }
  const messages = [
    { ...rows[4], id: run.id, runNumber: 2, runStatus: run.status, runId: run.id, content: run.prompt },
    { ...rows[2], meta: { title: 'Bash', toolId: 'b', status: 'failed', output: 'Permission rejected by user.' } },
    { ...rows[1], role: 'permission', meta: { title: bashTitle, toolId: 'b', outcome: 'cancelled' } },
    { ...rows[3], content: '还有一条命令未执行。'.repeat(80) },
  ]
  await page.setViewportSize({ width: 375, height: 680 })
  await openRuns(page, frame => { if (frame.type !== 'auto') sent.push(frame) })
  await page.route('**/v1/runs?*', r => r.fulfill({ json: { runs: [run] } }))
  await page.route('**/v1/runs/run-abc', r => r.fulfill({ json: { run, messages } }))
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages } }))
  const decision = page.locator('.run-decision[data-issue]')
  for (const path of ['/runs', session]) {
    await page.goto(path)
    await page.getByRole('link', { name: '审批已取消' }).click()
    await expect(decision).toBeInViewport()
    await expect(decision).toContainText('已取消')
    await expect(decision).toContainText('此工具可能改动系统')
    await expect(decision).toContainText('操作未执行')
    await expect(page.getByRole('button', { name: '允许一次' })).toHaveCount(0)
    expect(await page.locator('.run-detail').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  }
  await expect(page.getByRole('button', { name: '继续执行' })).toBeInViewport()
  expect(sent).toEqual([])
  await page.getByRole('button', { name: '继续执行' }).click()
  await expect.poll(() => sent).toEqual([{ type: 'follow_up', runId: run.id, text: '继续' }])
})

test('review a long command in place from history, saved Run and the session list', async ({ page }) => {
  const run = { ...stored, number: 2, status: 'approval', finishedAt: undefined, repository: '' }
  const request = { ...rows[4], runNumber: 2, runStatus: run.status, runId: run.id, content: run.prompt }
  const sent: ChatActionFrame[] = []
  let resolved = false
  let resolution: string | undefined
  await loginViaApi(page)
  await page.setViewportSize({ width: 375, height: 560 })
  await page.route('**/v1/runs?*', r => r.fulfill({ json: { runs: [resolved ? stored : run] } }))
  await page.route('**/v1/runs/run-abc', r => r.fulfill({ json: { run, messages: [request] } }))
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [request] } }))
  await page.route('**/v1/assist-tickets/ticket-2/resolve', async r => {
    resolution = r.request().postDataJSON().resolution
    resolved = true
    await r.fulfill({ json: {} })
    await pushChatFrame(page, { type: 'permission_resolved', ticketId: 'ticket-2', message: 'allow_all' })
  })
  await installChatStreamMock(page, {
    initialFrames: [{ type: 'status', busy: true, perm: {
      runId: run.id, ticketId: 'ticket-2', requestId: 'bash-2', title: bashTitle,
      input: { command: 'echo example\n'.repeat(30) },
      options: ['allow', 'allow_tool', 'allow_all', 'reject', 'reject_tool'].map(optionId => ({
        optionId, name: optionId,
        kind: optionId === 'allow' ? 'allow_once' : optionId === 'reject' ? 'reject_once'
          : optionId === 'reject_tool' ? 'reject_always' : 'allow_always',
      })),
    } }],
    onAction: frame => sent.push(frame),
  })
  const dialog = page.getByRole('dialog', { name: '请确认工具请求' })
  await page.goto(session)
  await expect(dialog).toBeVisible()
  await expect(page).toHaveURL(session)
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await page.locator('.run-row').getByRole('button', { name: '审批', exact: true }).click()
  await expect(dialog).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  const pending = page.getByRole('button', { name: /待审批 Run #2/ })
  await expect(pending).toBeInViewport({ ratio: 1 })
  await pending.click()
  await expect(dialog.getByRole('button', { name: '允许一次', exact: true })).toBeInViewport({ ratio: 1 })
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  sent.length = 0
  await page.goto('/runs/run-abc')
  await page.getByRole('button', { name: '待审批' }).click()
  await expect(dialog.getByText(/此工具可能改动系统/)).toBeVisible()
  await expect(page).toHaveURL('/runs/run-abc')
  await dialog.getByRole('button', { name: '关闭' }).click()
  await page.getByRole('button', { name: '审批', exact: true }).click()
  await expect(dialog).toBeVisible()
  await page.goto('/runs')
  await page.getByRole('button', { name: '审批', exact: true }).click()
  await expect(dialog.getByText(/echo example/).first()).toBeVisible()
  await expect(dialog.getByRole('button', { name: '拒绝', exact: true })).toBeInViewport({ ratio: 1 })
  await expect(page).toHaveURL('/runs')
  expect(sent).toEqual([])
  await expect(dialog.getByText(/本会话/)).toHaveCount(0)
  for (const name of ['允许一次', '本次 Run 允许此工具', '本次 Run 拒绝此工具', '本次 Run 允许所有工具']) {
    await expect(dialog.getByRole('button', { name, exact: true })).toBeInViewport({ ratio: 1 })
  }
  await dialog.getByRole('button', { name: '本次 Run 允许所有工具', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(page.getByRole('button', { name: '待审批' })).toHaveCount(0)
  expect(sent).toEqual([{ type: 'permission', requestId: 'bash-2', optionId: 'allow_all' }])
  expect(resolution).toBe('allow_once')
})

test('inbox lists an approval button and opens the confirmation dialog', async ({ page }) => {
  const run = { ...stored, number: 2, status: 'approval', finishedAt: undefined, repository: '' }
  const request = { ...rows[4], runNumber: 2, runStatus: run.status, runId: run.id, content: run.prompt }
  await loginViaApi(page)
  await page.route('**/v1/assistants', r => r.fulfill({ json: { assistants: [agent] } }))
  await page.route('**/v1/me/assist-tickets/pending', r => r.fulfill({ json: { count: 1, tickets: [{
    id: 'ticket-2', userId: 'admin', assistantId: agent.id, sessionId: 'sess-seed',
    kind: 'permission', status: 'pending', title: bashTitle, reason: '', contextSummary: bashTitle,
    askHuman: '', createdAt: new Date().toISOString(), updatedAt: new Date().toISOString(),
    payload: { runId: run.id, requestId: 'bash-2', toolTitle: bashTitle, input: { command: 'git status --short' },
      options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' },
        { optionId: 'reject', name: 'Reject', kind: 'reject_once' }] },
  }] } }))
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [request] } }))
  await installChatStreamMock(page, {
    initialFrames: [{ type: 'status', busy: true, perm: {
      runId: run.id, ticketId: 'ticket-2', requestId: 'bash-2', title: bashTitle,
      input: { command: 'git status --short' },
      options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' },
        { optionId: 'reject', name: 'Reject', kind: 'reject_once' }],
    } }],
    onAction: () => {},
  })
  const dialog = page.getByRole('dialog', { name: '请确认工具请求' })
  await page.goto(session)
  await expect(dialog).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await page.getByRole('button', { name: '待处理' }).click()
  await expect(page.locator('.rp-inbox-item').getByRole('button', { name: '审批', exact: true })).toBeVisible()
  await page.locator('.rp-inbox-item').getByRole('button', { name: '审批', exact: true }).click()
  await expect(dialog).toBeVisible()
  await expect(dialog.getByRole('button', { name: '允许一次', exact: true })).toBeInViewport({ ratio: 1 })
  await expect(dialog.getByRole('button', { name: '拒绝', exact: true })).toBeInViewport({ ratio: 1 })
  await expect(page).toHaveURL(session)
})

test('approval stays usable when the event stream never delivers its status', async ({ page }) => {
  const run = { ...stored, number: 2, status: 'approval', finishedAt: undefined, repository: '' }
  const request = { ...rows[4], runNumber: 2, runStatus: run.status, runId: run.id, content: run.prompt }
  const sent: ChatActionFrame[] = []
  await loginViaApi(page)
  await page.setViewportSize({ width: 390, height: 740 })
  await page.route('**/v1/assistants', r => r.fulfill({ json: { assistants: [agent] } }))
  await page.route('**/v1/runs?*', r => r.fulfill({ json: { runs: [run] } }))
  await page.route('**/v1/agent-sessions/sess-seed', r => r.fulfill({ json: {
    id: 'sess-seed', assistantId: agent.id, title: '审批', providerId: 'sysadmin',
  } }))
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [request] } }))
  await page.route('**/v1/me/assist-tickets/pending', r => r.fulfill({ json: { count: 1, tickets: [{
    id: 'ticket-2', userId: 'admin', assistantId: agent.id, sessionId: 'sess-seed',
    kind: 'permission', status: 'pending', title: bashTitle, reason: '', contextSummary: bashTitle,
    askHuman: '', createdAt: new Date().toISOString(), updatedAt: new Date().toISOString(),
    payload: { runId: run.id, requestId: 'bash-2', toolTitle: bashTitle, input: { command: 'git status --short' },
      options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' },
        { optionId: 'reject', name: 'Reject', kind: 'reject_once' }] },
  }] } }))
  await page.route('**/v1/assist-tickets/ticket-2/resolve', r => r.fulfill({ json: {} }))
  await installChatStreamMock(page, {
    initialFrames: [],
    onAction: frame => { if (frame.type !== 'auto') sent.push(frame) },
  })
  const dialog = page.getByRole('dialog', { name: '请确认工具请求' })
  await page.goto(session)
  await expect(dialog.getByRole('button', { name: '允许一次', exact: true })).toBeVisible()
  await page.keyboard.press('Escape')
  await page.getByRole('button', { name: '打开菜单' }).click()
  await page.getByRole('button', { name: '待处理' }).click()
  await page.locator('.rp-inbox-item').getByRole('button', { name: '审批', exact: true }).click()
  await expect(dialog.getByRole('button', { name: '允许一次', exact: true })).toBeInViewport({ ratio: 1 })
  await page.goto('/runs')
  await page.getByRole('button', { name: '审批', exact: true }).click()
  await expect(dialog.getByText('git status --short', { exact: true })).toBeVisible()
  await expect(dialog.getByRole('button', { name: '允许一次', exact: true })).toBeInViewport({ ratio: 1 })
  await dialog.getByRole('button', { name: '允许一次', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  expect(sent).toEqual([{ type: 'permission', requestId: 'bash-2', optionId: 'allow' }])
})

test('an old history row cannot approve a different Run in the same session', async ({ page }) => {
  await loginViaApi(page)
  await page.route('**/v1/runs?*', r => r.fulfill({ json: { runs: [{ ...stored, status: 'approval' }] } }))
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({
    json: { messages: [{ ...rows[0], runId: stored.id, runNumber: stored.number }] },
  }))
  await installChatStreamMock(page, {
    initialFrames: [{ type: 'status', busy: true, perm: {
      runId: 'different', ticketId: 'new', requestId: 'bash-new', title: 'Bash',
      options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' }],
    } }],
    onAction: () => {},
  })
  await page.goto('/runs')
  await page.getByRole('button', { name: '待审批', exact: true }).click()
  await expect(page.getByRole('dialog')).toContainText('这次运行已没有待审批的请求')
  await expect(page.getByRole('button', { name: '允许一次' })).toHaveCount(0)
})

test('phone approval history localizes a cancelled request and a later decision', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 740 })
  await openRuns(page)
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [
    rows[4],
    { ...rows[1], role: 'permission', meta: { title: bashTitle, outcome: 'cancelled' } },
    { ...rows[2], role: 'permission', meta: { title: bashTitle, outcome: 'selected', optionId: 'allow' } },
    rows[5],
  ] } }))
  await page.goto(session + '?run=1')
  await page.locator('.run-work-bar').click()
  const log = page.locator('.run-evidence')
  await expect(log.getByText('已取消', { exact: true })).toBeVisible()
  await expect(log.getByText('允许一次', { exact: true })).toBeVisible()
  await expect(log).toContainText('此工具可能改动系统')
  await expect(log).not.toContainText('high_side_effect')
  await expect(log.getByRole('button', { name: '审批' })).toHaveCount(0)
  expect(await log.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
})

async function mockRecord(page: Page) {
  await page.route(/\/v1\/runs\/run-abc(?:\?messages=false)?$/, r => r.fulfill({ json: { run: stored, messages: [
    { ...rows[0], content: stored.prompt, runId: stored.id, runNumber: stored.number, repository: stored.repository, runStatus: 'finished' },
    { ...rows[3], content: '完成校验和测试' },
  ] } }))
  await page.route('**/v1/runs/run-abc/patch', r => r.fulfill({ body: delta, contentType: 'text/plain' }))
}

test('select a repository, follow a stable ID, and retry with the original context', async ({ page }) => {
  await mockRecord(page)
  const sent: ChatActionFrame[] = []
  await openRuns(page, async frame => {
    if (frame.type !== 'prompt') return
    sent.push(frame)
    const runId = sent.length === 1 ? stored.id : 'run-def'
    await pushChatFrame(page, { type: 'event', runId, event: { type: 'run_started', number: sent.length + 2, text: frame.text, repository: frame.repository } })
    await pushChatFrame(page, { type: 'event', runId, event: { type: 'agent_message', text: '完成校验和测试' } })
    await pushChatFrame(page, { type: 'done', runId, runStatus: 'finished', stopReason: 'end_turn' })
  })
  await page.getByLabel('任务描述').fill(stored.prompt)
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await page.getByRole('button', { name: '手动输入路径' }).click()
  const repo = page.getByLabel('Git 仓库相对路径')
  await repo.fill('../outside')
  await expect(page.getByRole('button', { name: '开始 Run' })).toBeDisabled()
  await repo.fill('app')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect(page.getByRole('link', { name: 'Run #3' })).toHaveAttribute('href', '/runs/run-abc')
  await expect(page.getByText('完成校验和测试')).toBeVisible()
  await expect(page.getByText('+new', { exact: true })).toHaveCount(0)
  await page.getByText('Git Diff', { exact: true }).click()
  await expect(page.getByText('+new', { exact: true })).toBeVisible()
  expect(sent[0]).toMatchObject({ text: stored.prompt, repository: 'app' })
  page.once('dialog', async d => { await d.accept() })
  await page.getByRole('button', { name: '更多操作' }).click()
  await page.getByRole('button', { name: '重新运行' }).click()
  await expect(page).toHaveURL(session + '?run=4')
  await expect(page.getByRole('link', { name: 'Run #4' })).toBeVisible()
  expect(sent[1]).toMatchObject({ retryOf: 'run-abc', repository: 'app', text: stored.prompt })
})

test('review a saved diff, confirm local delivery, and prepare a pull request without pushing', async ({ page }) => {
  await mockRecord(page)
  const commits: string[] = []
  await page.route('**/v1/runs/run-abc/commit', async r => {
    commits.push(r.request().postDataJSON().message)
    await r.fulfill({ status: 201, json: { ...stored, git: { ...stored.git, commit: 'd'.repeat(40), branch: 'roundpen-run-abc' } } })
  })
  await page.route('**/v1/runs?*', r => {
    const params = new URL(r.request().url()).searchParams
    const match = params.get('q') === 'app' && params.get('status') === 'finished'
    return r.fulfill({ json: { runs: match ? [stored] : [] } })
  })
  await openRuns(page)
  await page.getByRole('button', { name: '运行历史' }).click()
  await page.getByLabel('搜索任务、助手或仓库').fill('app')
  await page.getByLabel('筛选状态').selectOption('finished')
  await expect(page.getByText(stored.prompt)).toBeVisible()
  await page.getByText(stored.prompt).click()
  await expect(page.getByText('完成校验和测试')).toBeVisible()
  await expect(page.getByText('+new', { exact: true })).toHaveCount(0)
  await page.getByText('Git Diff', { exact: true }).click()
  await expect(page.getByText('+new', { exact: true })).toBeVisible()
  await expect(page.getByRole('link', { name: '下载补丁' })).toHaveAttribute('href', '/v1/runs/run-abc/patch')
  await page.getByRole('button', { name: '创建本地分支并提交' }).click()
  expect(commits).toEqual([])
  await page.getByLabel('提交说明').fill('Fix validation')
  await page.getByRole('button', { name: '确认本地提交' }).click()
  await expect(page.getByText(/push origin/)).toBeVisible()
  expect(commits).toEqual(['Fix validation'])
  await expect(page.getByRole('link', { name: /合并请求/ })).toHaveAttribute('href',
    'https://github.com/example/app/compare/main...roundpen-run-abc?expand=1')
  await page.setViewportSize({ width: 375, height: 780 })
  expect(await page.locator('.run-scroll').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  await page.getByRole('link', { name: '运行历史' }).click()
  await expect(page.getByLabel('搜索任务、助手或仓库')).toHaveValue('app')
  await page.getByText(stored.prompt).click()
  await page.getByRole('link', { name: '回到会话' }).click()
  await page.getByRole('button', { name: '更多操作' }).click()
  await expect(page.getByRole('button', { name: '重新运行' })).toBeVisible()
  await expect(page.getByRole('heading', { name: stored.prompt })).toBeVisible()
})

test('a rejected submission restores the draft without inventing a Run', async ({ page }) => {
  await openRuns(page, frame => {
    if (frame.type === 'prompt') void pushChatFrame(page, { type: 'error', rejected: true, message: 'Workspace busy' })
  })
  await page.getByLabel('任务描述').fill('检查改动')
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await page.getByRole('button', { name: '手动输入路径' }).click()
  await page.getByLabel('Git 仓库相对路径').fill('app')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect(page.getByText('Workspace busy')).toBeVisible()
  await expect(page).toHaveURL(session)
  await expect(page.getByLabel('任务描述')).toHaveValue('检查改动')
  await expect(page.getByRole('button', { name: '/workspace/app' })).toBeVisible()
  await expect(page.locator('.run-row')).toHaveCount(2)
})

test('reading a plain answer never reveals internal messages, even from history', async ({ page }) => {
  await openRuns(page)
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [
    { ...rows[0], content: 'expanded skill text', meta: { display: '/review 登录流程' } },
    { ...rows[3], id: 'think', role: 'thought', content: 'internal scratch', meta: { type: 'thought' } },
    { ...rows[3], id: 'sys', role: 'event', content: 'internal event', meta: { type: 'plan' } },
    { ...rows[3], content: '结论很简单。' },
  ] } }))
  await page.goto(session + '?run=1')
  await expect(page.getByRole('heading', { name: '/review 登录流程' })).toBeVisible()
  await expect(page.getByText('结论很简单。')).toBeVisible()
  await expect(page.locator('.run-detail')).not.toContainText(/internal|expanded skill|执行记录/)
  await page.getByRole('button', { name: '更多操作' }).click()
  await page.keyboard.press('Escape')
  await expect(page.getByRole('button', { name: '复用任务' })).toHaveCount(0)
  await page.getByRole('link', { name: '返回 Runs' }).click()
  await expect(page.getByText('/review 登录流程')).toBeVisible()
  await expect(page.getByText('expanded skill text')).toHaveCount(0)
})

test('live activity is flat beside a running timer and folds only after completion on a narrow screen', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 760 })
  await openRuns(page)
  const text = '测试任务\n' + '示例'.repeat(100) + '结尾'
  await page.getByLabel('任务描述').fill(text)
  await page.getByLabel('任务描述').press('Control+Enter')
  await expect(page.getByText('展开全文')).toBeVisible()
  await expect(page.getByText(/结尾/).and(page.locator('h1'))).toHaveCount(0)
  await page.getByText('展开全文').click()
  await expect(page.locator('h1')).toHaveText(text)
  await page.getByRole('button', { name: '收起', exact: false }).last().click()
  const timer = page.locator('.run-progress').getByText(/已运行 \d+s/)
  await expect(timer).toBeVisible()
  const initial = await timer.textContent()
  await expect(timer).not.toHaveText(initial!)
  await pushChatFrame(page, { type: 'event', event: { type: 'agent_message', text: '检查 **偏好设置**' } })
  for (const id of ['one', 'two']) {
    await pushChatFrame(page, { type: 'event', event: { type: 'tool_call', title: 'Bash', toolId: id,
      status: 'in_progress', input: { command: 'private command ' + id } } })
  }
  await expect(page.getByText('正在执行命令')).toBeVisible()
  await expect(page.locator('.run-work-bar, .work-batch')).toHaveCount(0)
  await expect(page.locator('.work-note strong')).toHaveText('偏好设置')
  await expect(page.getByText('命令 2', { exact: true })).toBeVisible()
  await expect(page.getByText(/private command/)).toHaveCount(0)
  await page.getByText('命令 1', { exact: true }).click()
  await expect(page.getByText('private command one')).toBeVisible()
  await expect(page.getByText('private command two')).toHaveCount(0)
  await pushChatFrame(page, { type: 'event', event: { type: 'tool_call_update', toolId: 'one',
    status: 'completed', output: { stdout: 'ok', exitCode: 0 } } })
  await expect(page.getByText('private command one')).toBeVisible()
  expect(await page.locator('.run-scroll').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  await page.getByRole('link', { name: '返回 Runs' }).click()
  await page.getByText('查找最新文档').click()
  await expect(page.getByText('见 README')).toBeVisible()
  await expect(page.getByText(/private command/)).toHaveCount(0)
  await page.getByText('查看当前 Run').click()
  await expect(page.getByText('命令 2', { exact: true })).toBeVisible()
  await expect(page.getByText(/private command/)).toHaveCount(0)
  await pushChatFrame(page, { type: 'event', event: { type: 'tool_call_update', toolId: 'two',
    status: 'completed', output: { stdout: 'ok', exitCode: 0 } } })
  await pushChatFrame(page, { type: 'event', event: { type: 'agent_message', text: '检查完成' } })
  await pushChatFrame(page, { type: 'done', stopReason: 'end_turn' })
  await pushChatFrame(page, { type: 'event', event: { type: 'run_finished' } })
  await expect(timer).toHaveCount(0)
  await expect(page.locator('.run-work-bar')).toContainText('用时')
  await expect(page.locator('.work-tree')).toHaveCount(0)
  await expect(page.getByText('检查完成')).toBeVisible()
  await page.locator('.run-work-bar').click()
  await expect(page.locator('.work-note strong')).toHaveText('偏好设置')
  await expect(page.getByText('已执行 2 条命令')).toBeVisible()
  await page.getByLabel('任务描述').fill('保留展开状态')
  await expect(page.locator('.work-note')).toBeVisible()
})

test('late errors stay behind the failed run disclosure when switching runs', async ({ page }) => {
  await openRuns(page)
  await page.getByLabel('任务描述').fill('检查依赖')
  await page.getByLabel('任务描述').press('Control+Enter')
  const runId = 'failed-run'
  await pushChatFrame(page, { type: 'event', runId, event: { type: 'run_started', number: 3, text: '检查依赖' } })
  await pushChatFrame(page, { type: 'done', runId, runStatus: 'failed', stopReason: 'end_turn' })
  await pushChatFrame(page, { type: 'event', event: { type: 'run_finished', id: runId } })
  await pushChatFrame(page, { type: 'error', runId, runStatus: 'failed', message: 'internal diagnostic' })
  await expect(page.locator('.run-byline')).toContainText('失败')
  await expect(page.getByText('internal diagnostic')).not.toBeVisible()
  await page.getByText('查看错误详情').click()
  await expect(page.getByText('internal diagnostic')).toBeVisible()
  await page.getByRole('link', { name: '返回 Runs' }).click()
  await page.getByText('查找最新文档').click()
  await expect(page.getByText('见 README')).toBeVisible()
  await expect(page.getByText('internal diagnostic')).toHaveCount(0)
})

const localRepos = '**/v1/agent-sessions/sess-seed/repositories'

test('a ready checkout uses one row and keeps its full path and environment accessible', async ({ page }) => {
  const path = 'repos/git.example.com/team/' + 'long-'.repeat(12) + 'app'
  await page.route('**/v1/me/git-hosts', r => r.fulfill({ json: { hosts: [] } }))
  await page.route(localRepos, r => r.fulfill({ json: { repos: [{ path }] } }))
  await page.route('**/v1/agent-sessions/sess-seed/development*', r => r.fulfill({ json: {
    revision: 'f'.repeat(64), mirror: 'cn', freeMB: 5000, persistent: true, offline: false,
    projects: [{ path: '.', tools: [{ id: 'node', status: 'ready', version: '22.24.0', required: '*' }] }],
  } }))
  await openRuns(page)
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await page.getByRole('button', { name: path }).click()
  const repo = page.getByRole('button', { name: '/workspace/' + path })
  const env = page.getByRole('button', { name: '开发环境 · 已就绪' })
  await expect(env).toHaveText('环境就绪')
  await expect(repo).toHaveText(path.split('/').at(-1)!)
  await expect(page.getByText(/运行期间请勿同时修改仓库/)).not.toBeVisible()
  for (const width of [1280, 320]) {
    await page.setViewportSize({ width, height: 760 })
    const row = page.locator('.repo-summary')
    await expect(row).toBeVisible()
    expect(await row.evaluate(el => el.scrollWidth <= el.clientWidth && el.clientHeight <= 36)).toBe(true)
    await expect(env).toBeInViewport()
  }
  await env.click()
  const panel = page.getByRole('dialog')
  await expect(panel).toContainText('/workspace/' + path)
  await expect(panel).toContainText('22.24.0')
  await panel.getByRole('button', { name: '完成' }).click()
  await repo.click()
  await expect(page.getByLabel('搜索仓库名称或路径')).toBeVisible()
})

test('offer Git connections without blocking a local workspace root', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 740 })
  await page.route('**/v1/me/git-hosts', r => r.fulfill({ json: { hosts: [] } }))
  await page.route(localRepos, r => r.fulfill({ json: { repos: [{ path: '.' }, { path: 'projects/demo' }] } }))
  const sent: ChatActionFrame[] = []
  await openRuns(page, f => { if (f.type === 'prompt') sent.push(f) })
  await page.getByLabel('任务描述').fill('检查这个仓库')
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await expect(page.getByRole('button', { name: '开始 Run' })).toBeDisabled()
  await expect(page.getByRole('link', { name: '连接 GitHub 或 GitLab' })).toHaveAttribute('href', '/settings/apps?category=git')
  await expect(page.getByRole('button', { name: 'projects/demo' })).toBeVisible()
  expect(await page.locator('.repo-picker').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  await page.getByRole('button', { name: '工作区根目录 /workspace' }).click()
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => sent[0]?.repository).toBe('.')
})

test('filter connected repositories, reuse a checkout and clone a nested GitLab project', async ({ page }) => {
  const clones: unknown[] = []
  await page.route(localRepos, r => {
    if (r.request().method() === 'GET') return r.fulfill({ json: { repos: [
      { path: 'existing app', origin: 'https://github.com/example/app' },
      { path: 'another', origin: 'https://github.com/example/app' },
    ] } })
    clones.push(r.request().postDataJSON())
    if (clones.length === 1) return r.fulfill({ status: 409, json: { error: 'conflict' } })
    return r.fulfill({ json: { path: 'repos/gitlab.com/team/tools/demo' } })
  })
  await page.route('**/v1/me/git-hosts', r => r.fulfill({ json: { hosts: [
    { provider: 'github', host: 'github.com' }, { provider: 'gitlab', host: 'gitlab.com' },
    { provider: 'gitea', host: 'git.example.com' },
  ] } }))
  await page.route('**/v1/me/git-repos?host=*', r => {
    const host = new URL(r.request().url()).searchParams.get('host')
    if (host === 'git.example.com') return r.fulfill({ status: 502, json: {} })
    const fullName = host === 'github.com' ? 'example/app' : 'team/tools/demo'
    return r.fulfill({ json: { host, connected: true, repos: [{ fullName }] } })
  })
  const sent: ChatActionFrame[] = []
  await openRuns(page, f => { if (f.type === 'prompt') sent.push(f) })
  await page.getByLabel('任务描述').fill('检查这个仓库')
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await expect(page.getByText(/无法读取远程仓库/)).toBeVisible()
  await page.getByRole('button', { name: /example\/app.*existing app.*使用本地副本/ }).click()
  expect(clones).toHaveLength(0)
  await page.getByRole('button', { name: '/workspace/existing app' }).click()
  await page.getByLabel('仓库来源').selectOption('gitlab.com')
  await expect(page.getByRole('button', { name: 'another', exact: true })).toHaveCount(0)
  await page.getByLabel('搜索仓库名称或路径').fill('TOOLS')
  await expect(page.getByRole('button', { name: /example\/app/ })).toHaveCount(0)
  const clone = page.getByRole('button', { name: /team\/tools\/demo.*克隆到工作区/ })
  await clone.click()
  await expect(page.getByRole('alert')).toContainText('目标目录已被占用')
  await expect(page.getByRole('button', { name: '开始 Run' })).toBeDisabled()
  await clone.click()
  await expect(page.getByRole('button', { name: '/workspace/repos/gitlab.com/team/tools/demo' })).toBeVisible()
  expect(clones).toEqual(Array(2).fill({ host: 'gitlab.com', fullName: 'team/tools/demo' }))
  expect(sent).toHaveLength(0)
  await page.getByLabel('任务描述').press('Control+Enter')
  await expect.poll(() => sent[0]?.repository).toBe('repos/gitlab.com/team/tools/demo')
})

test('returning from connection settings refreshes repositories and keeps the draft', async ({ page }) => {
  let connected = false
  await page.route('**/v1/me/git-hosts', r => r.fulfill({
    json: { hosts: connected ? [{ provider: 'github', host: 'github.com' }] : [] },
  }))
  await page.route('**/v1/me/git-repos?host=github.com', r => r.fulfill({
    json: { connected: true, repos: [{ fullName: 'example/connected' }] },
  }))
  await page.route(localRepos, r => r.fulfill({ json: { repos: [] } }))
  await openRuns(page)
  await page.getByLabel('任务描述').fill('新任务')
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  const popup = page.waitForEvent('popup')
  await page.getByRole('link', { name: '连接 GitHub 或 GitLab' }).click()
  const settings = await popup
  await expect(settings).toHaveURL(/\/settings\/apps\?category=git$/)
  connected = true
  await Promise.all([
    settings.waitForEvent('close'),
    settings.getByRole('button', { name: '返回选择仓库' }).click(),
  ])
  await page.bringToFront()
  await page.evaluate(() => window.dispatchEvent(new Event('focus')))
  await expect(page.getByRole('button', { name: /example\/connected/ })).toBeVisible()
  await expect(page.getByLabel('任务描述')).toHaveValue('新任务')
})

test('configured starter questions appear in a new task without submitting it', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  await page.route('**/v1/assistants/as-seed/suggested-prompts?configuredOnly=true', r =>
    r.fulfill({ json: { prompts: ['项目如何启动？'], source: 'config' } }))
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  await page.getByRole('button', { name: '项目如何启动？' }).click()
  await expect(page.getByLabel('任务描述')).toHaveValue('项目如何启动？')
  expect(sent).toHaveLength(0)
})

test('inline code keeps padding and wraps long paths in narrow run answers', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 680 })
  await openRuns(page)
  const content = '运行 `go test` 检查结果。\n\n- 文件 `src/' + 'long-path-'.repeat(8) + 'test.go`'
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({
    json: { messages: [rows[0], { ...rows[3], content }] },
  }))
  await page.reload()
  await page.getByRole('link', { name: /修复计数器/ }).click()
  const answer = page.locator('.run-markdown').last()
  const spans = answer.locator('.semi-markdownRender-simple-code')
  await expect(spans).toHaveCount(2)
  for (const span of await spans.all()) {
    const padding = await span.evaluate(el => {
      const style = getComputedStyle(el)
      return [parseFloat(style.paddingTop), parseFloat(style.paddingLeft)]
    })
    expect(padding[0]).toBeGreaterThan(0)
    expect(padding[1]).toBeGreaterThan(padding[0])
  }
  expect(await answer.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
})

test('prepare only the chosen project, retry and keep the Run draft on a phone', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 710 })
  await page.route('**/v1/me/git-hosts', r => r.fulfill({ json: { hosts: [] } }))
  await page.route(localRepos, r => r.fulfill({ json: { repos: [{ path: 'demo' }] } }))
  const posts: unknown[] = []
  const report = { revision: 'c'.repeat(64), mirror: 'cn', freeMB: 2010, persistent: true, offline: false }
  await page.route('**/v1/agent-sessions/sess-seed/development*', r => {
    if (r.request().method() === 'POST') posts.push(r.request().postDataJSON())
    const ready = posts.length === 3
    return r.fulfill({ json: posts.length === 0 ? { ...report, bootstrap: true, projects: [] } : {
      ...report, projects: [
        { path: '.', tools: [{ id: 'go', required: '>=1.24', source: 'go.mod', status: 'cached', version: '1.25.0' }] },
        { path: 'web', tools: [{ id: 'node', required: '>=20.2.0 & <23', source: '.nvmrc, package.json',
          status: ready ? 'ready' : 'missing', error: posts.length === 2 ? 'download' : undefined }],
          dependencies: ['npm ci'] },
      ],
    } })
  })
  const sent: ChatActionFrame[] = []
  await openRuns(page, f => { if (f.type === 'prompt') sent.push(f) })
  await page.getByLabel('任务描述').fill('只运行前端测试')
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await page.getByRole('button', { name: 'demo' }).click()
  await page.getByRole('button', { name: /首次使用需启用/ }).click()
  expect(posts).toHaveLength(0)
  const panel = page.getByRole('dialog')
  await panel.getByRole('button', { name: '启用并检查' }).click()
  await panel.getByLabel('web').check()
  await expect(panel).toContainText('npm ci')
  await panel.getByRole('button', { name: '准备所选环境' }).click()
  await expect(panel.getByRole('alert')).toContainText('下载或安装失败')
  expect(await panel.locator('.dev-body').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  await panel.getByRole('button', { name: '重试准备' }).click()
  await expect(panel).toContainText('已就绪')
  expect(posts.slice(1)).toEqual(Array(2).fill({ repository: 'demo', template: '', revision: report.revision, projects: ['web'] }))
  await panel.getByRole('button', { name: '关闭开发环境' }).click()
  await expect(page.locator('.repo-summary')).toBeVisible()
  await expect(page.getByLabel('任务描述')).toHaveValue('只运行前端测试')
  expect(sent).toHaveLength(0)
})

test('offline toolchains allow cached projects and keep blocked projects out of the request', async ({ page }) => {
  await page.route(localRepos, r => r.fulfill({ json: { repos: [{ path: 'demo' }] } }))
  await page.route('**/v1/agent-sessions/sess-seed/development*', r => r.fulfill({ json: {
    revision: 'a'.repeat(64), mirror: 'offline', freeMB: 4567, persistent: true, offline: true, projects: [
      { path: 'ui', tools: [{ id: 'node', required: '18 & >=22', source: '.nvmrc, package.json', status: 'conflict' }] },
      { path: 'native', tools: [{ id: 'rust', required: 'stable', source: 'Cargo.toml', status: 'missing' }] },
      { path: 'ml', tools: [{ id: 'python', required: '3.12', source: '.python-version', status: 'cached' }] },
    ],
  } }))
  await openRuns(page)
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await page.getByRole('button', { name: 'demo' }).click()
  await page.getByRole('button', { name: /版本要求冲突/ }).click()
  const panel = page.getByRole('dialog')
  await expect(panel).toContainText('已离线')
  await expect(panel.getByLabel('ui')).toBeDisabled()
  await expect(panel.getByLabel('native')).toBeDisabled()
  await expect(panel.getByLabel('ml')).toBeChecked()
  await expect(panel.getByRole('button', { name: '准备所选环境' })).toBeEnabled()
})

const goService = {
  executor: 'opencode-system/opencode-go/office/glm-5.4', vendor: 'opencode-go',
  model: 'glm-5.4', name: '团队 Go', effective: true,
}
const meteredService = {
  executor: 'opencode-system/opencode/console/kimi-k3', vendor: 'opencode',
  model: 'kimi-k3', name: '工作区 Console', effective: false,
}

async function mockChatDefault(page: Page, services: typeof goService[] = []) {
  const writes: unknown[] = []
  let executor = ''
  await page.route('**/v1/me/opencode-chat', async route => {
    if (route.request().method() === 'PUT') {
      const body = route.request().postDataJSON()
      writes.push(body)
      executor = body.executor
    }
    await route.fulfill({ json: { executor, services } })
  })
  await page.route('**/v1/agent-sessions/sess-seed', async route => {
    const response = await route.fetch()
    await route.fulfill({ response, json: { ...await response.json(), defaultExecutor: executor, openCodeServices: services } })
  })
  return writes
}

const deepSeek = {
  executor: 'model-system/deepseek/ds/deepseek-flash', vendor: 'deepseek', name: '工作区 DeepSeek',
  label: 'DeepSeek Flash', model: 'deepseek-flash', effective: true,
}
const freeModel = {
  executor: 'model-system/roundpen/roundpen-free/roundpen-free', vendor: 'roundpen', name: 'Roundpen FREE',
  label: 'Roundpen FREE', model: 'roundpen-free', effective: false,
}

test('new Run shows DeepSeek on mobile and pins the selected model without changing preferences', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  const writes = await mockChatDefault(page, [freeModel, deepSeek, meteredService])
  await page.setViewportSize({ width: 375, height: 740 })
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  const picker = page.getByRole('combobox', { name: '选择模型' })
  await expect(picker).toHaveValue(deepSeek.executor)
  await expect(picker.locator('optgroup').first().locator('option')).toHaveCount(3)
  await expect(page.locator('.run-model > span').first()).toHaveText('DeepSeek Flash')
  await expect(page.locator('.run-model > span').first().evaluate(el => el.scrollWidth <= el.clientWidth)).resolves.toBe(true)
  await picker.selectOption('opencode')
  await expect(picker).toHaveValue('opencode')
  await picker.selectOption(freeModel.executor)
  await picker.selectOption(deepSeek.executor)
  await expect(page.getByLabel('OpenCode 个人 API Key')).toHaveCount(0)
  await expect(page.locator('.run-policy')).toBeVisible()
  await page.getByLabel('任务描述').fill('查看文件')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => sent[0]?.executor).toBe(deepSeek.executor)
  expect(writes).toEqual([])
})

test('model settings opens in place and refreshes configured choices without losing the task', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  await page.setViewportSize({ width: 390, height: 780 })
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  const task = page.getByLabel('任务描述')
  await task.fill('待发送的任务')
  const url = page.url()
  await page.getByRole('button', { name: '更多设置' }).click()
  await page.getByRole('button', { name: '模型配置' }).click()
  const modal = page.getByRole('dialog').first()
  await modal.getByRole('button', { name: '添加模型服务' }).click()
  await page.getByText('DeepSeek', { exact: true }).last().click()
  const editor = page.getByRole('dialog').last()
  await editor.locator('input').first().fill('临时模型')
  await editor.locator('input[type=password]').fill('test-key')
  await editor.getByRole('button', { name: '保存', exact: true }).click()
  await expect(modal.getByRole('group', { name: '临时模型' })).toBeVisible()
  await modal.getByRole('button', { name: '完成', exact: true }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const picker = page.getByRole('combobox', { name: '选择模型' })
  const choice = picker.locator('option').filter({ hasText: '临时模型' })
  await expect(choice).toContainText('deepseek-flash')
  const executor = (await choice.getAttribute('value'))!
  await picker.selectOption(executor)
  await expect(task).toHaveValue('待发送的任务')
  await expect(page).toHaveURL(url)
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => sent[0]?.executor).toBe(executor)
  const removed = await page.request.delete('/v1/admin/setting-items/llm/' + executor.split('/')[2])
  expect(removed.ok()).toBe(true)
})

test('a saved DeepSeek Run follows up in place and refuses to silently switch a disabled service', async ({ page }) => {
  const services = [freeModel, deepSeek]
  const sent: ChatActionFrame[] = []
  await mockChatDefault(page, services)
  await openRuns(page, frame => { if (frame.type !== 'auto') sent.push(frame) })
  const request = { ...rows[4], id: 'second', runId: 'second', runNumber: 2, runStatus: 'finished', meta: { executor: deepSeek.executor } }
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [request, rows[5]] } }))
  await page.goto(session + '?run=2')
  await expect(page.getByRole('combobox', { name: '选择模型' })).toHaveValue(deepSeek.executor)
  await page.getByLabel('任务描述').fill('继续')
  await page.getByRole('button', { name: '继续 Run #2' }).click()
  await expect.poll(() => sent).toEqual([{ type: 'follow_up', runId: 'second', text: '继续' }])
  services.pop()
  await page.reload()
  await expect(page.locator('.run-external-note [role=alert]')).toBeVisible()
  await page.getByLabel('任务描述').fill('重试')
  await expect(page.getByRole('button', { name: '继续 Run #2' })).toBeDisabled()
})

test('OpenCode uses configured Go and metered services without connecting a personal account', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  const personal: string[] = []
  page.on('request', req => { if (req.url().includes('/v1/me/opencode-go')) personal.push(req.method()) })
  const writes = await mockChatDefault(page, [goService, meteredService])
  await page.setViewportSize({ width: 375, height: 740 })
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  const picker = page.getByRole('combobox', { name: '选择模型' })
  await expect(picker).toHaveValue(goService.executor)
  await picker.selectOption(meteredService.executor)
  await picker.selectOption(goService.executor)
  await expect(picker.locator('option:checked')).toContainText('团队 Go · glm-5.4 · 共享订阅')
  await expect(page.getByText(/消耗工作区 Go 共享订阅额度/)).toBeVisible()
  await expect(page.getByLabel('OpenCode 个人 API Key')).toHaveCount(0)
  await expect(picker.locator('option[value="opencode-go/"]')).toHaveText('OpenCode Go（个人）')
  await picker.selectOption('opencode')
  await expect(picker).toHaveValue('opencode')
  await picker.selectOption(meteredService.executor)
  await expect(page.getByText(/按用量扣除工作区余额/)).toBeVisible()
  await page.getByLabel('任务描述').fill('检查项目')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => sent[0]?.executor).toBe(meteredService.executor)
  expect(writes).toEqual([])
  expect(personal).toEqual([])
})

test('OpenCode chat default links to the selected system service and fails closed when disabled', async ({ page }) => {
  const services = [goService]
  const writes = await mockChatDefault(page, services)
  await loginViaApi(page)
  await page.goto('/settings/slots')
  const defaults = page.getByRole('group', { name: '我的对话默认设置' })
  await defaults.getByRole('button', { name: /团队 Go/ }).click()
  await defaults.getByRole('button', { name: '设为我的对话默认' }).click()
  await expect(defaults.getByRole('status')).toContainText('已保存')
  expect(writes).toEqual([{ executor: goService.executor }])
  const sent: ChatActionFrame[] = []
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  await expect(page.getByRole('combobox', { name: '选择模型' })).toHaveValue(goService.executor)
  await page.getByLabel('任务描述').fill('总结')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => sent[0]?.executor).toBe(goService.executor)
  services.pop()
  await page.goto(session)
  await expect(page.getByRole('alert').filter({ hasText: /系统服务或模型已更改或停用/ })).toBeVisible()
  await page.getByLabel('任务描述').fill('再试')
  await expect(page.getByRole('button', { name: '开始 Run' })).toBeDisabled()
  await page.getByRole('combobox', { name: '选择模型' }).selectOption('opencode')
  await expect(page.getByRole('button', { name: '开始 Run' })).toBeEnabled()
  expect(sent).toHaveLength(1)
})

test('OpenCode Free in Model services saves a personal chat default without a key', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  const unexpected: string[] = []
  const writes = await mockChatDefault(page)
  page.on('request', req => {
    if (req.url().includes('/v1/me/opencode-go') ||
      (req.method() !== 'GET' && req.url().includes('/v1/admin/'))) unexpected.push(req.url())
  })
  await loginViaApi(page)
  await page.setViewportSize({ width: 375, height: 740 })
  await page.goto('/admin/settings/llmgw')
  await page.getByRole('button', { name: '添加模型服务' }).click()
  await page.getByText('OpenCode 免费', { exact: true }).last().click()
  const modal = page.getByRole('dialog', { name: '我的对话默认设置' })
  await expect(modal).toContainText('无需 OpenCode 账号或 API Key')
  await expect(modal.locator('input')).toHaveCount(0)
  await modal.getByRole('button', { name: '设为我的对话默认' }).click()
  await expect(modal).toBeHidden()
  expect(writes).toEqual([{ executor: 'opencode' }])
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  const free = page.getByRole('combobox', { name: '选择模型' })
  await expect(free).toHaveValue('opencode')
  await page.getByLabel('任务描述').fill('免费对话')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => sent[0]?.executor).toBe('opencode')
  await pushChatFrame(page, { type: 'event', runId: 'free', event: { type: 'run_started', number: 3, text: '免费对话', executor: 'opencode' } })
  await pushChatFrame(page, { type: 'done', runId: 'free', runStatus: 'finished', stopReason: 'end_turn' })
  await expect(free).toHaveValue('opencode')
  await page.goto('/settings/slots')
  const defaults = page.getByRole('group', { name: '我的对话默认设置' })
  await expect(defaults.getByRole('button', { name: 'OpenCode 免费' })).toHaveAttribute('aria-pressed', 'true')
  await defaults.getByRole('button', { name: '默认助手' }).click()
  await defaults.getByRole('button', { name: '设为我的对话默认' }).click()
  await expect(defaults.getByRole('status')).toContainText('已保存')
  expect(writes).toEqual([{ executor: 'opencode' }, { executor: '' }])
  expect(unexpected).toEqual([])
})

test('a personal Go default requires a model and ignores obsolete browser prompts', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  const meter = { percent: 12, status: 'ok' }
  const writes = await mockChatDefault(page)
  await page.route('**/v1/me/opencode-go', route => route.fulfill({ json: {
    connected: true, models: ['kimi-k3'], usage: { rolling: meter, weekly: meter, monthly: meter },
  } }))
  await loginViaApi(page)
  await page.goto('/settings/slots')
  const defaults = page.getByRole('group', { name: '我的对话默认设置' })
  await defaults.getByRole('button', { name: 'OpenCode Go（个人）' }).click()
  const save = defaults.getByRole('button', { name: '设为我的对话默认' })
  await expect(save).toBeDisabled()
  await defaults.getByLabel('选择 Go 模型').selectOption('kimi-k3')
  await save.click()
  await expect(defaults.getByRole('status')).toContainText('已保存')
  expect(writes).toEqual([{ executor: 'opencode-go/kimi-k3' }])
  await page.evaluate(() => sessionStorage.setItem('roundpen.pendingPrompt.sess-seed', '检查网页'))
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  await expect(page.getByLabel('任务描述')).toHaveValue('')
  await page.getByLabel('任务描述').fill('检查网页')
  await expect(page.getByLabel('选择 Go 模型')).toHaveValue('kimi-k3')
  expect(sent).toHaveLength(0)
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => sent[0]?.executor).toBe('opencode-go/kimi-k3')
})

test('OpenCode is a one-Run opt-in and keeps its executor on retry', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  await mockChatDefault(page, [goService])
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  const toggle = page.getByRole('combobox', { name: '选择模型' })
  await expect(toggle).toHaveValue(goService.executor)
  await toggle.selectOption('opencode')
  await expect(page.getByText(/请勿提交敏感信息/)).toBeVisible()
  await expect(page.getByRole('button', { name: '按需审批' })).toHaveCount(0)
  await page.getByLabel('任务描述').fill('修复加法')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => sent[0]?.executor).toBe('opencode')
  await pushChatFrame(page, { type: 'event', runId: 'oc1',
    event: { type: 'run_started', number: 3, text: '修复加法', executor: 'opencode' } })
  await pushChatFrame(page, { type: 'event', runId: 'oc1', event: { type: 'executor_model', text: 'deepseek-v4.1-flash-free' } })
  await pushChatFrame(page, { type: 'event', event: { type: 'agent_message', text: '修复完成' } })
  await pushChatFrame(page, { type: 'done', runId: 'oc1', runStatus: 'finished', stopReason: 'end_turn' })
  await expect(page.getByText('OpenCode 免费 · deepseek-v4.1-flash-free')).toBeVisible()
  await expect(toggle).toHaveValue(goService.executor)
  await page.getByRole('button', { name: '更多操作' }).click()
  page.once('dialog', dialog => dialog.accept())
  await page.getByRole('button', { name: '重新运行' }).click()
  await expect.poll(() => sent[1]).toMatchObject({ retryOf: 'oc1', executor: 'opencode' })
})

test('Go requires a verified personal subscription and sends only the chosen model', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  const calls: string[] = []
  const meter = { percent: 22, status: 'ok' }
  await page.route('**/v1/me/opencode-go', async route => {
    const method = route.request().method()
    calls.push(method)
    if (method === 'PUT') expect(route.request().postDataJSON()).toEqual({ apiKey: 'fixture-only' })
    await route.fulfill({ json: {
      connected: method === 'PUT', models: ['kimi-k3', 'glm-5.4'],
      usage: method === 'PUT' ? { rolling: meter, weekly: meter, monthly: meter } : null,
    } })
  })
  await openRuns(page, action => { if (action.type === 'prompt') sent.push(action) })
  await page.getByLabel('任务描述').fill('检查加法')
  await page.getByRole('combobox', { name: '选择模型' }).selectOption('opencode-go/')
  const submit = page.getByRole('button', { name: '开始 Run' })
  await expect(submit).toBeDisabled()
  await expect(page.getByText(/Use balance/)).toBeVisible()
  await page.getByLabel('OpenCode 个人 API Key').fill('fixture-only')
  await page.getByRole('button', { name: '验证并绑定' }).click()
  await expect(page.getByText(/22% · 22% · 22%/)).toBeVisible()
  await expect(submit).toBeDisabled()
  await page.getByLabel('选择 Go 模型').selectOption('glm-5.4')
  await submit.click()
  await expect.poll(() => sent[0]?.executor).toBe('opencode-go/glm-5.4')
  expect(JSON.stringify(sent)).not.toContain('fixture-only')
  expect(calls).toContain('GET')
  expect(calls.filter(method => method !== 'GET')).toEqual(['PUT'])
})

test('Go limits block submission and disconnect clears the account', async ({ page }) => {
  let disconnected = false
  const meter = { percent: 100, status: 'rate-limited' }
  await page.route('**/v1/me/opencode-go', async route => {
    disconnected ||= route.request().method() === 'DELETE'
    await route.fulfill({ json: {
      connected: !disconnected, models: ['kimi-k3'],
      usage: disconnected ? null : { rolling: meter, weekly: meter, monthly: meter },
    } })
  })
  await openRuns(page)
  await page.getByLabel('任务描述').fill('检查代码')
  await page.getByRole('combobox', { name: '选择模型' }).selectOption('opencode-go/')
  await expect(page.getByText('订阅额度已用完')).toBeVisible()
  await expect(page.getByLabel('选择 Go 模型')).toBeDisabled()
  await expect(page.getByRole('button', { name: '开始 Run' })).toBeDisabled()
  page.once('dialog', dialog => dialog.accept())
  await page.getByRole('button', { name: '断开', exact: true }).click()
  await expect(page.getByLabel('OpenCode 个人 API Key')).toBeVisible()
  expect(disconnected).toBeTruthy()
})

test('OpenCode continues a conversation only while selected', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  await mockChatDefault(page, [goService])
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  const toggle = page.getByRole('combobox', { name: '选择模型' })
  await toggle.selectOption('opencode')
  await page.getByLabel('连续对话').check()
  await expect(page.getByText(/最近 12 轮/)).toBeVisible()
  await page.getByLabel('任务描述').fill('我准备去苏州')
  await page.getByLabel('任务描述').press('Control+Enter')
  await expect.poll(() => sent[0]).toMatchObject({ executor: 'opencode', continueChat: true })
  await pushChatFrame(page, { type: 'event', runId: 'oc2',
    event: { type: 'run_started', number: 3, text: '我准备去苏州', executor: 'opencode' } })
  await pushChatFrame(page, { type: 'event', event: { type: 'agent_message', text: '可以逛园林。' } })
  await pushChatFrame(page, { type: 'done', runId: 'oc2', runStatus: 'finished', stopReason: 'end_turn' })
  await expect(page.getByRole('status')).toContainText('已结束')
  await expect(page.getByLabel('连续对话')).toBeChecked()
  await page.getByLabel('任务描述').fill('推荐哪家？')
  await expect(page.getByRole('button', { name: '新建 Run' })).toBeEnabled()
  await page.getByLabel('任务描述').press('Control+Enter')
  await expect.poll(() => sent[1]).toMatchObject({ executor: 'opencode', continueChat: true })
  await pushChatFrame(page, { type: 'done', runId: 'oc3', runStatus: 'finished', stopReason: 'end_turn' })
  await toggle.selectOption(goService.executor)
  await toggle.selectOption('opencode')
  await expect(page.getByLabel('连续对话')).not.toBeChecked()
})

test('account background preferences are independent, explicit and reversible', async ({ page }) => {
  let prefs = { routine: '', worker: 'opencode-go/kimi-k3' }
  const puts: unknown[] = []
  await page.route('**/v1/me/opencode-preferences', async route => {
    if (route.request().method() === 'PUT') {
      prefs = route.request().postDataJSON()
      puts.push(prefs)
    }
    await route.fulfill({ json: prefs })
  })
  await openRuns(page)
  await page.getByRole('combobox', { name: '选择模型' }).selectOption('opencode')
  await page.getByText('定时任务与后台 Agent').click()
  const routine = page.getByRole('combobox', { name: '定时任务' })
  const worker = page.getByRole('combobox', { name: '项目后台 Agent' })
  await expect(routine).toHaveValue('')
  await expect(worker).toHaveValue('opencode-go/kimi-k3')
  await routine.selectOption('opencode')
  expect(puts).toHaveLength(0)
  const save = page.getByRole('button', { name: '保存后台设置' })
  await save.click()
  await expect(page.getByText('后台设置已保存')).toBeVisible()
  expect(puts[0]).toEqual({ routine: 'opencode', worker: 'opencode-go/kimi-k3' })
  await worker.selectOption('')
  await routine.selectOption('')
  await save.click()
  await expect.poll(() => puts[1]).toEqual({ routine: '', worker: '' })
})

test('a writing assistant can chat with OpenCode without a project workspace', async ({ page }) => {
  await loginViaApi(page)
  await page.route('**/v1/assistants', route => route.fulfill({
    json: { assistants: [{ ...agent, capabilities: { shell: false }, networkTier: 'dev_sites' }] },
  }))
  await page.route('**/v1/assistants/as-seed/ensure-session', r => r.fulfill({ json: { sessionId: 'sess-seed' } }))
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [] } }))
  await installChatStreamMock(page, { initialFrames: [], onAction: () => {} })
  await page.goto('/a')
  await page.getByRole('combobox', { name: '选择模型' }).selectOption('opencode')
  await expect(page.getByText(/无法读取或修改项目工作区/)).toBeVisible()
  await page.getByLabel('连续对话').check()
  await expect(page.locator('.run-track')).toHaveCount(0)
})

test('coding Run keeps mentions, steering, queue and live diff on the selected checkout', async ({ page }) => {
  const actions: ChatActionFrame[] = []
  const runId = 'coding-run'
  await page.route('**/v1/me/git-hosts', r => r.fulfill({ json: { hosts: [] } }))
  await page.route(localRepos, r => r.fulfill({ json: { repos: [{ path: 'demo' }] } }))
  await page.route('**/repository-files?*', r => r.fulfill({ json: { files: ['src/count.ts'] } }))
  await page.route('**/v1/runs/coding-run/patch?preview=1', r => r.fulfill({
    contentType: 'text/plain', body: 'diff --git a/count.ts b/count.ts\n@@ -1 +1 @@\n-old\n+verified\n',
  }))
  await openRuns(page, frame => actions.push(frame))
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await page.getByRole('button', { name: 'demo' }).click()
  const box = page.getByLabel('任务描述')
  await box.fill('修改 @count')
  await page.getByRole('button', { name: 'src/count.ts' }).click()
  await expect(box).toHaveValue('修改 @"src/count.ts" ')
  await page.getByRole('button', { name: '更多设置' }).click()
  await page.getByRole('checkbox', { name: /AGENTS.md/ }).check()
  await box.press('Control+Enter')
  await expect.poll(() => actions.find(f => f.type === 'prompt')).toMatchObject({ repository: 'demo', useRules: true })
  await pushChatFrame(page, { type: 'event', runId, event: { type: 'run_started', number: 3, repository: 'demo', text: '修改计数器' } })
  await pushChatFrame(page, { type: 'status', busy: true, steer: true })
  await pushChatFrame(page, { type: 'event', runId, event: { type: 'plan', steps: [{ content: '检查旧逻辑', status: 'in_progress' }] } })
  await expect(page.getByText(/检查旧逻辑/)).toBeVisible()
  await box.fill('保留接口')
  await box.press('Enter')
  await expect.poll(() => actions.find(f => f.type === 'enqueue')).toMatchObject({ runId, text: '保留接口' })
  await pushChatFrame(page, { type: 'queue', version: 1, items: [{ id: 'q-api', text: '保留接口' }] })
  await page.getByRole('button', { name: '补充到本轮' }).click()
  await expect.poll(() => actions.at(-1)).toMatchObject({ type: 'steer_queued', runId, id: 'q-api' })
  await pushChatFrame(page, { type: 'event', runId, event: { type: 'steer', id: 's', text: '保留接口' } })
  await expect(page.getByText(/本轮补充 · 保留接口/)).toBeVisible()
  await box.fill('更新文档')
  await page.getByRole('button', { name: '加入队列' }).click()
  await expect.poll(() => actions.at(-1)).toMatchObject({ type: 'enqueue', runId, text: '更新文档' })
  await pushChatFrame(page, { type: 'queue', version: 2, items: [{ id: 'q-test', text: '更新文档' }] })
  await pushChatFrame(page, { type: 'queue', version: 1, items: [] })
  await page.getByRole('button', { name: '撤回' }).click()
  await expect.poll(() => actions.find(f => f.type === 'unqueue')).toMatchObject({ id: 'q-test' })
  await page.getByText('查看当前 Git 差异').click()
  await expect(page.getByText('+verified')).toBeAttached()
  await expect(page).toHaveURL(session + '?run=3')
})

test('saved patch review submits only selected findings for a separate fix Run', async ({ page }) => {
  await mockRecord(page)
  const sent: ChatActionFrame[] = []
  await openRuns(page, async frame => {
    if (frame.type !== 'prompt') return
    sent.push(frame)
    const review = sent.length === 2
    const runId = [stored.id, 'review', 'fix'][sent.length - 1]
    await pushChatFrame(page, { type: 'event', runId, event: { type: 'run_started', number: sent.length + 2,
      text: frame.text, repository: frame.repository, reviewOf: review ? stored.id : undefined } })
    const text = review ? JSON.stringify({ summary: '有两处需核对', findings: [
      { path: 'app.ts', line: 12, severity: 'error', note: '处理空值' },
      { path: 'app.ts', line: 20, severity: 'warning', note: '提取常量' },
    ] }) : '完成校验和测试'
    await pushChatFrame(page, { type: 'event', runId, event: { type: 'agent_message', text } })
    await pushChatFrame(page, { type: 'done', runId, runStatus: 'finished', stopReason: 'end_turn' })
  })
  await page.getByLabel('任务描述').fill(stored.prompt)
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await page.getByRole('button', { name: '手动输入路径' }).click()
  await page.getByLabel('Git 仓库相对路径').fill('app')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await page.getByRole('button', { name: '仅审查本轮差异' }).click()
  await expect(page.getByText('有两处需核对')).toBeVisible()
  expect(sent[1]).toMatchObject({ reviewOf: stored.id, repository: 'app' })
  const fix = page.getByRole('button', { name: '修复所选问题并复验' })
  await expect(fix).toBeDisabled()
  await page.getByRole('checkbox', { name: /处理空值/ }).check()
  await fix.click()
  await expect(page).toHaveURL(session + '?run=5')
  await expect.poll(() => sent[2]?.text).toContain('app.ts:12')
  expect(sent[2].text).not.toContain('提取常量')
  expect(sent[2]).not.toHaveProperty('reviewOf')
})

test('Codex imports a private login, disconnects, and sends only the executor', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  const uploads: string[] = []
  let connected = false
  await page.route('**/v1/me/codex', async route => {
    const request = route.request()
    if (request.method() === 'PUT') {
      uploads.push(request.postDataJSON().auth)
      connected = true
    }
    if (request.method() === 'DELETE') connected = false
    await route.fulfill({ json: { connected } })
  })
  await openRuns(page, frame => { if (frame.type === 'prompt') sent.push(frame) })
  const input = page.getByLabel('任务描述')
  await input.fill('检查说明')
  await page.getByRole('combobox', { name: '选择模型' }).selectOption('codex')
  const submit = page.getByRole('button', { name: '开始 Run' })
  await expect(submit).toBeDisabled()
  const auth = '{"tokens":{"access_token":"private-fixture"}}'
  await page.getByLabel('粘贴 auth.json 内容').fill(auth)
  await page.getByRole('button', { name: '导入并加密保存' }).click()
  await expect(submit).toBeEnabled()
  page.once('dialog', dialog => dialog.accept())
  await page.getByRole('button', { name: /断开/ }).click()
  await expect(submit).toBeDisabled()
  await page.locator('.codex-account input[type=file]').setInputFiles({
    name: 'auth.json', mimeType: 'application/json', buffer: Buffer.from(auth),
  })
  await page.getByRole('button', { name: '导入并加密保存' }).click()
  await expect(submit).toBeEnabled()
  await input.press('Enter')
  await expect.poll(() => sent[0]).toMatchObject({ text: '检查说明', executor: 'codex' })
  expect(uploads).toEqual([auth, auth])
  expect(JSON.stringify(sent)).not.toContain('private-fixture')
})

test('a dropped stream retries while the login is still valid', async ({ page }) => {
  await openRuns(page)
  await page.evaluate(() => window.__rpSseClose?.())
  await expect(page.locator('.run-connection.open')).toBeAttached({ timeout: 10_000 })
  await expect(page).toHaveURL(/\/a\/as-seed\/s\/sess-seed/)
  await expect(page.getByRole('button', { name: '登录', exact: true })).toHaveCount(0)
})

test('an expired login leaves the session page instead of retrying', async ({ page }) => {
  await openRuns(page)
  await page.evaluate(() => window.__rpSseExpire?.())
  await expect(page).toHaveURL(/\/login/)
  await expect(page.getByRole('button', { name: '登录', exact: true })).toBeVisible()
  await expect(page.getByText('连接中断，正在重试')).toHaveCount(0)
})

test('browser takeover delivers focus, text and Enter in order and stops on disconnect', async ({ page }) => {
  const calls: string[] = []
  let takeover = false
  let attached = true
  let inFlight = 0
  let peak = 0
  const status = () => ({ sessionId: 'sess-seed', hubId: 'browser-alice', pageId: 'main-live', attached, takeover,
    width: 1280, height: 800, url: 'https://example.test/' })
  const path = '**/v1/agent-sessions/sess-seed/browser'
  await page.route(path, route => route.fulfill({ json: status() }))
  await page.route(path + '/takeover', route => {
    expect(route.request().postDataJSON()).toMatchObject({ pageId: 'main-live', reopen: false })
    takeover = route.request().postDataJSON().enabled
    return route.fulfill({ json: status() })
  })
  await page.route(path + '/screenshot*', route => route.fulfill({
    contentType: 'image/svg+xml',
    body: '<svg xmlns="http://www.w3.org/2000/svg" width="1280" height="800"><rect width="1280" height="800"/></svg>',
  }))
  await page.route(path + '/input', async route => {
    const action = route.request().postDataJSON()
    expect(action.pageId).toBe('main-live')
    peak = Math.max(peak, ++inFlight)
    if (action.type === 'click') await new Promise(resolve => setTimeout(resolve, 180))
    calls.push(action.key ?? action.text ?? action.type)
    inFlight--
    await route.fulfill({ json: { ok: true } })
  })
  await openRuns(page)
  await page.getByRole('button', { name: '浏览器', exact: true }).click()
  const frame = page.getByRole('img', { name: 'Agent browser' })
  await expect(frame).toBeVisible()
  await page.getByRole('button', { name: '接管当前页', exact: true }).click()
  await expect(page.getByRole('button', { name: '交还助手' })).toBeVisible()
  await frame.hover()
  await expect.poll(() => calls.includes('move')).toBe(true)
  await frame.click()
  await page.keyboard.type('test')
  await page.keyboard.press('Enter')
  await expect.poll(() => calls.filter(c => c !== 'move').join('')).toBe('clicktestEnter')
  await page.locator('.agent-browser-panel').evaluate(panel => {
    const data = new DataTransfer()
    data.setData('text/plain', '中文')
    panel.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true }))
  })
  await expect.poll(() => calls.includes('中文')).toBe(true)
  expect(peak).toBe(1)
  attached = false
  await expect(frame).toHaveCount(0)
  await page.getByRole('button', { name: '交还助手' }).click()
  await expect.poll(() => takeover).toBe(false)
})

test('browser takeover requires an explicit reopen after losing the preview', async ({ page }) => {
  const path = '**/v1/agent-sessions/sess-seed/browser'
  const target = 'https://example.test/form'
  let status = { sessionId: 'sess-seed', hubId: 'browser-alice', pageId: '', attached: false,
    url: '', reopenUrl: '', width: 1280, height: 800, takeover: false }
  const requests: unknown[] = []
  const frames: string[] = []
  await page.route(path, route => route.fulfill({ json: status }))
  await page.route(path + '/screenshot*', route => {
    frames.push(new URL(route.request().url()).searchParams.get('pageId') ?? '')
    return route.fulfill({ contentType: 'image/svg+xml',
      body: '<svg xmlns="http://www.w3.org/2000/svg" width="1280" height="800"/>' })
  })
  await page.route(path + '/takeover', route => {
    requests.push(route.request().postDataJSON())
    if (requests.length === 1) {
      status = { ...status, attached: false, url: '', reopenUrl: target }
      return route.fulfill({ status: 409, json: { error: '页面已断开' } })
    }
    status = { ...status, pageId: 'new', attached: true, url: target, reopenUrl: '', takeover: true }
    return route.fulfill({ json: status })
  })
  await openRuns(page)
  await page.getByRole('button', { name: '浏览器', exact: true }).click()
  await expect(page.getByText(/当前对话暂无可接管的页面/)).toBeVisible()
  await expect(page.getByRole('button', { name: /接管/ })).toHaveCount(0)
  expect(frames).toEqual([])
  status = { ...status, pageId: 'old', attached: true, url: target }
  const frame = page.getByRole('img', { name: 'Agent browser' })
  await expect(frame).toBeVisible()
  await frame.click()
  const reopen = page.getByRole('button', { name: '重新打开并接管' })
  await expect(reopen).toBeVisible()
  await expect(frame).toHaveCount(0)
  await expect(page.getByText(/未提交的内容可能丢失/)).toBeVisible()
  await expect(page.locator('.agent-browser-panel')).toContainText(target)
  expect(requests).toEqual([{ pageId: 'old', enabled: true, reopen: false }])
  await reopen.click()
  await expect(frame).toBeVisible()
  await expect(page.getByRole('button', { name: '交还助手' })).toBeVisible()
  expect(frames.at(-1)).toBe('new')
  expect(requests[1]).toEqual({ pageId: 'old', enabled: true, reopen: true })
})

for (const width of [1280, 390]) {
  test('browser takeover clicks the first field, types and submits after resizing at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 820 })
    const target = await page.context().newPage()
    await target.setViewportSize({ width: 1280, height: 800 })
    await target.setContent(`<style>
        input, button { position:absolute; left:240px; top:160px; width:160px; height:80px }
        button { top:560px; left:880px }
      </style>
      <form onsubmit="event.preventDefault(); document.title=this.elements.entry.value">
      <input name="entry"><button>Submit</button></form>`)
    let takeover = false
    const status = () => ({ sessionId: 'sess-seed', hubId: 'browser-a', pageId: 'test-page',
      attached: true, takeover, width: 1280, height: 800, url: 'https://example.test/form' })
    const path = '**/v1/agent-sessions/sess-seed/browser'
    await page.route(path, route => route.fulfill({ json: status() }))
    await page.route(path + '/screenshot*', async route =>
      route.fulfill({ contentType: 'image/png', body: await target.screenshot() }))
    await page.route(path + '/takeover', async route => {
      await new Promise(resolve => setTimeout(resolve, 200))
      takeover = route.request().postDataJSON().enabled
      await route.fulfill({ json: status() })
    })
    await page.route(path + '/input', async route => {
      expect(takeover).toBe(true)
      const action = route.request().postDataJSON()
      if (action.type === 'click') await target.mouse.click(action.x, action.y)
      if (action.type === 'type') await target.keyboard.type(action.text)
      if (action.type === 'key') await target.keyboard.press(action.key)
      await route.fulfill({ json: { ok: true } })
    })
    await openRuns(page)
    await page.bringToFront()
    await page.getByRole('button', { name: '浏览器', exact: true }).click()
    const frame = page.getByRole('img', { name: 'Agent browser' })
    await expect(frame).toBeVisible()
    const clickPoint = async (fraction: number) => {
      const box = (await frame.boundingBox())!
      const scale = Math.min(box.width / 1280, box.height / 800)
      await page.mouse.click(box.x + box.width / 2 + (fraction - 0.5) * 1280 * scale,
        box.y + box.height / 2 + (fraction - 0.5) * 800 * scale)
    }
    if (width > 1024) {
      const divider = page.getByRole('separator', { name: '调整浏览器宽度' })
      const before = (await frame.boundingBox())!.width
      await divider.hover()
      await page.mouse.down()
      await page.mouse.move((await divider.boundingBox())!.x - 120, 350, { steps: 5 })
      await page.mouse.up()
      await expect.poll(async () => (await frame.boundingBox())!.width).toBeGreaterThan(before + 95)
    }
    await clickPoint(0.25)
    await page.keyboard.type('hello')
    await page.keyboard.insertText('中文')
    await expect(target.locator('input')).toHaveValue('hello中文')
    await page.getByRole('button', { name: '全屏', exact: true }).click()
    await expect.poll(async () => (await frame.boundingBox())!.width).toBeGreaterThan(width - 6)
    await clickPoint(0.75)
    await expect(target).toHaveTitle('hello中文')
    if (width > 1024) await page.keyboard.press('Escape')
    else await page.getByRole('button', { name: '退出全屏' }).click()
    await expect(page.getByRole('button', { name: '全屏', exact: true })).toBeVisible()
    await page.getByRole('button', { name: '交还助手' }).click()
    await expect.poll(() => takeover).toBe(false)
    await expect(target.locator('input')).toHaveValue('hello中文')
  })
}

test('Markdown in work notes and answers opens previews without losing the conversation', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 800 })
  await openRuns(page)
  const intro = '先查看偏好设置页是如何提交的：这个报错通常是因为在沙箱 iframe 里，`<form>` 触发了原生提交。' +
    '\n\n- **检查** [示例](/preview-example)\n- [已完成](color:green)'
  const reply = '[打开预览](/preview-example) 和 https://example.com/docs\n\n> [!WARNING]\n> 请先**确认**。\n\n' +
    '[异常](color:red) [未知](color:invalid) `[示例](color:red)` [无效](javascript:alert%281%29)'
  const output = '**原始日志** [示例](/preview-example)'
  const messages = [rows[0],
    { ...rows[2], meta: { ...rows[2].meta, progress: intro, output: { exitCode: 0, stdout: output } } },
    { ...rows[3], content: intro + reply, meta: { ...rows[3].meta, answerStart: Array.from(intro).length } }]
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages } }))
  await page.context().route('**/preview-example', r => r.fulfill({ contentType: 'text/html; charset=utf-8', body: '<h1>预览内容</h1>' }))
  await page.goto(session + '?run=1')
  const chatURL = page.url()
  const answer = page.locator('.run-answer > .run-markdown')
  await expect(answer.locator('.md-alert')).toContainText('警告')
  await expect(answer.locator('.md-alert strong').last()).toHaveText('确认')
  await expect(answer.locator('a')).toHaveCount(2)
  await expect(answer.locator('.semi-markdownRender-simple-code')).toHaveText('[示例](color:red)')
  await expect(answer.locator('[data-color=red].md-color')).toHaveText('异常')
  await page.getByLabel('任务描述').fill('下一条草稿')
  await page.locator('.run-work-bar').click()
  const note = page.locator('.work-note')
  await expect(note.locator('.semi-markdownRender-simple-code')).toHaveText('<form>')
  await expect(note.locator('form')).toHaveCount(0)
  await expect(note.locator('li strong')).toHaveText('检查')
  const green = note.locator('.md-color[data-color=green]')
  await expect(green).toHaveText('已完成')
  await page.evaluate(() => document.body.removeAttribute('theme-mode'))
  await expect(green).toHaveCSS('color', 'rgb(8, 121, 84)')
  await page.evaluate(() => document.body.setAttribute('theme-mode', 'dark'))
  await expect(green).toHaveCSS('color', 'rgb(104, 212, 168)')
  await page.locator('.work-tree details summary').first().click()
  await expect(page.locator('.run-preview pre').last()).toContainText(output)
  await expect(page.locator('.run-preview a')).toHaveCount(0)
  for (const link of await page.locator('.rp-markdown a').all()) {
    await expect(link).toHaveAttribute('target', '_blank')
    await expect(link).toHaveAttribute('rel', /noopener/)
  }
  for (const link of [note.getByRole('link'), answer.getByRole('link', { name: '打开预览' })]) {
    const opened = page.waitForEvent('popup')
    await link.click()
    const preview = await opened
    await expect(preview.getByRole('heading')).toHaveText('预览内容')
    expect(await preview.evaluate(() => window.opener === null)).toBe(true)
    await preview.close()
    await expect(page).toHaveURL(chatURL)
    await expect(page.getByLabel('任务描述')).toHaveValue('下一条草稿')
    await expect(note).toBeVisible()
  }
})

test('legacy progress renders Markdown separately from the final answer', async ({ page }) => {
  await openRuns(page)
  const intro = '查看 **偏好** 和 `<form>`'
  const messages = [rows[0], { ...rows[3], content: intro + '已检查',
    meta: { ...rows[3].meta, answerStart: Array.from(intro).length } }]
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages } }))
  await page.goto(session + '?run=1')
  await page.locator('.run-work-bar').click()
  await expect(page.locator('.work-note strong')).toHaveText('偏好')
  await expect(page.locator('.work-note .semi-markdownRender-simple-code')).toHaveText('<form>')
  await expect(page.locator('.run-answer > .run-markdown')).toHaveText('已检查')
})

test('work tree interleaves explanations with command groups before the answer', async ({ page }) => {
  await openRuns(page)
  const time = '2026-12-31T21:32:10'
  const intro = '先确认工作目录'
  const next = '然后修复计数'
  const messages = [
    { ...rows[0], createdAt: time },
    { ...rows[2], id: 'a', meta: { ...rows[2].meta, progress: intro, input: { command: 'pwd' }, output: { exitCode: 0 } } },
    rows[2], { ...rows[1], meta: { ...rows[1].meta, progress: next } },
    { ...rows[3], createdAt: '2026-12-31T21:53:00', content: intro + next + '完成修复',
      meta: { ...rows[3].meta, answerStart: Array.from(intro + next).length } },
  ]
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages } }))
  await page.goto(session + '?run=1')
  await expect(page.getByText('完成修复')).toBeVisible()
  const bar = page.locator('.run-work-bar')
  await expect(bar).toContainText('20m 50s')
  await expect(bar).toContainText('21:53')
  await expect(page.getByText('执行记录')).toHaveCount(0)
  await bar.click()
  const tree = page.locator('.work-tree')
  await expect(tree.locator(':scope > .work-note')).toHaveText([intro, next])
  await expect(tree.locator(':scope > *').nth(1)).toContainText('已执行 2 条命令')
  await expect(page.getByText('assertion failed')).toHaveCount(0)
  await page.getByRole('button', { name: '部分命令失败' }).click()
  await expect(page.getByText('assertion failed')).toBeInViewport()
  await bar.click()
  await expect(tree).toHaveCount(0)
  await expect(page.getByText('完成修复')).toBeVisible()
})

test('paste previews locally and retries a failed image upload without losing text', async ({ page }) => {
  const sent: ChatActionFrame[] = []
  const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+sZfoAAAAASUVORK5CYII=', 'base64')
  const paths: string[] = []
  await page.route('**/v1/me/workspace/files?*', async route => {
    const req = route.request()
    if (req.method() !== 'POST') return route.fallback()
    paths.push(new URL(req.url()).searchParams.get('path')!)
    expect(req.postDataBuffer()).toEqual(png)
    await route.fulfill({ status: paths.length === 1 ? 500 : 204 })
  })
  await page.route('**/v1/me/workspace/files/content?*', r => r.fulfill({ contentType: 'image/png', body: png }))
  await openRuns(page, f => { if (f.type === 'prompt') sent.push(f) })
  const box = page.getByLabel('任务描述')
  await box.fill('确认图中内容')
  const paste = () => box.evaluate((el, bytes) => {
    const data = new DataTransfer()
    data.items.add(new File([new Uint8Array(bytes)], 'paste.png', { type: 'image/png' }))
    el.dispatchEvent(new ClipboardEvent('paste', { clipboardData: data, bubbles: true, cancelable: true }))
  }, [...png])
  await paste()
  await expect(page.getByAltText('图片 1')).toBeVisible()
  await page.getByRole('button', { name: '移除图片 1' }).click()
  expect(paths).toEqual([])
  await paste()
  await box.press('Enter')
  await expect(page.getByText(/图片上传失败/)).toBeVisible()
  await expect(box).toHaveValue('确认图中内容')
  expect(sent).toEqual([])
  await box.press('Enter')
  await expect.poll(() => sent.length).toBe(1)
  expect(paths[0]).toMatch(/^attachments\/rp-[0-9a-f]{32}\.png$/)
  expect(paths[1]).toBe(paths[0])
  expect(sent[0].text).toBe('确认图中内容\n\n[Image #1] /workspace/' + paths[0])
  await expect(page.locator('.run-request h1')).toHaveText('确认图中内容')
  await expect(page.locator('.run-request img')).toBeVisible()
  await pushChatFrame(page, { type: 'done', stopReason: 'end_turn' })
  await page.getByRole('button', { name: '更多操作' }).click()
  await page.getByRole('button', { name: '复用任务' }).click()
  await expect(box).toHaveValue('确认图中内容')
  await expect(page.locator('.run-dock .run-images img')).toBeVisible()
  await box.fill('确认图中内容\n再检查一下布局')
  await box.press('Enter')
  await expect.poll(() => sent.length).toBe(2)
  expect(sent[1].text).toBe('确认图中内容\n再检查一下布局\n\n[Image #1] /workspace/' + paths[0])
  expect(paths).toHaveLength(2)
})

test('scheduled results stay on the source chat home and outside the Run answer', async ({ page }) => {
  await openRuns(page)
  await page.setViewportSize({ width: 375, height: 640 })
  const notice = '定时检查 · 失败 · Agent 环境没有就绪'
  const event = { ...rows[5], role: 'event', content: notice, meta: { type: 'routine_result', routineKey: 'RTN-3', routineRunKey: 'RUN-36', title: '定时检查', status: 'failed', summary: 'Agent 环境没有就绪' } }
  await page.route('**/v1/agent-sessions/sess-seed/messages', r => r.fulfill({ json: { messages: [
    ...rows, { ...event, id: 'first', content: 'older notice' }, { ...event, id: 'latest' },
  ] } }))
  await page.route('**/v1/routines/RTN-3', r => r.fulfill({ json: {
    routine: { key: 'RTN-3', title: '定时检查', status: 'active', state: {}, timezone: 'UTC' },
    runs: [{ id: 'run', key: 'RUN-36', status: 'failed', summary: 'Agent 环境没有就绪', error: 'unauthorized', deliverError: 'no IM engine' }],
  } }))
  await page.route('**/v1/routines/RTN-3/runs/RUN-31', r => r.fulfill({ json: {
    run: { id: 'older', key: 'RUN-31', status: 'failed', summary: '较早的运行结果' },
  } }))
  await page.goto(session + '?run=2')
  await expect(page.locator('.run-detail')).toContainText('见 README')
  await expect(page.getByText(notice)).toHaveCount(0)
  await page.goto(session)
  await expect(page.locator('.routine-notices a')).toHaveCount(1)
  expect(await page.locator('.routine-notices').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
  await expect(page.locator('.routine-notices')).not.toContainText('RTN-3')
  await page.getByRole('link', { name: /定时检查.*失败/ }).click()
  await expect(page.locator('#routine-run-RUN-36')).toHaveAttribute('aria-current', 'true')
  await expect(page.getByText(/Agent 环境鉴权失败/)).toBeVisible()
  await expect(page.getByText(/IM 通知未送达/)).toBeVisible()
  await page.goto('/a/as-seed/routines/RTN-3?run=RUN-31')
  await expect(page.locator('#routine-run-RUN-31[aria-current=true]')).toContainText('较早的运行结果')
})
