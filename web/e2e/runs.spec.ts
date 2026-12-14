import { expect, test, type Page, type WebSocketRoute } from '@playwright/test'
import { live, loginViaApi } from './helpers'

test.skip(live, 'Uses the local UI fixtures and a simulated agent stream')

const session = '/a/assistant-1/s/session-1'
const agent = {
  id: 'assistant-1', name: '代码助手', bio: '', status: 'active',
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
].map((row, i) => ({ id: 'msg-' + i, sessionId: 'session-1', createdAt: new Date().toISOString(), content: '', ...row }))

async function openRuns(page: Page, onConnect: (ws: WebSocketRoute) => void = () => {}) {
  await loginViaApi(page)
  await page.route('**/v1/assistants', r => r.fulfill({ json: { assistants: [agent] } }))
  await page.route('**/v1/agent-sessions/session-1/messages', r => r.fulfill({ json: { messages: rows } }))
  await page.routeWebSocket('**/v1/agent-sessions/session-1/ws', onConnect)
  await page.goto('/a')
  await expect(page.getByText('已连接', { exact: true })).toBeVisible()
}

test('new accounts can create an assistant instead of waiting indefinitely', async ({ page }) => {
  await loginViaApi(page)
  await page.goto('/a')
  await page.getByRole('link', { name: '新建助手' }).click()
  await expect(page.getByLabel('名称')).toBeVisible()
})

test('search and review a single run, including failed commands and file edits', async ({ page }) => {
  await openRuns(page)
  await page.getByRole('searchbox').fill('计数')
  await expect(page.getByText('查找最新文档')).toHaveCount(0)
  await page.getByRole('link', { name: /需检查.*修复计数器/ }).click()
  await expect(page).toHaveURL(session + '?run=1')
  await expect(page.getByText('见 README')).toHaveCount(0)
  await page.getByText('src/count.ts', { exact: true }).click()
  await expect(page.getByLabel('替换后')).toHaveText('let n = 1')
  await expect(page.getByRole('link', { name: /下载工作区/ })).toHaveAttribute('href', '/v1/me/workspace/files/content?path=src%2Fcount.ts')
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
  await page.getByRole('button', { name: '复制摘要' }).click()
  await expect(page.getByText('已复制交付摘要')).toBeVisible()
  const summary = await page.evaluate(() => navigator.clipboard.readText())
  expect(summary).toContain('src/count.ts')
  expect(summary).toContain('npm test (exit 1)')
  expect(summary).not.toContain('见 README')
  await page.getByRole('button', { name: '复用任务' }).click()
  await expect(page.getByLabel('任务描述')).toHaveValue('修复计数器')
  await page.getByRole('link', { name: '返回 Runs' }).click()
  await expect(page).toHaveURL(session)
  await expect(page.getByLabel('任务描述')).toHaveValue('修复计数器')
})

test('start, inspect and approve, check delivery, then draft a verification run', async ({ page }) => {
  let client: WebSocketRoute
  const sent: string[] = []
  await page.route('**/v1/assist-tickets/ticket-1/resolve', async r => {
    expect(r.request().postDataJSON()).toEqual({ resolution: 'allow_once', optionId: 'allow' })
    await r.fulfill({ json: {} })
    client.send(JSON.stringify({ type: 'permission_resolved', ticketId: 'ticket-1', message: 'allow' }))
    client.send(JSON.stringify({ type: 'event', event: { type: 'tool_call_update', toolId: 'write-1', status: 'completed' } }))
    client.send(JSON.stringify({ type: 'event', event: { type: 'agent_message', text: '已写入新文件' } }))
    client.send(JSON.stringify({ type: 'done', stopReason: 'end_turn' }))
  })
  await openRuns(page, ws => {
    client = ws
    ws.onMessage(data => {
      const frame = JSON.parse(String(data))
      sent.push(frame.text)
      const input = { file_path: 'new.ts', content: 'export default 1' }
      ws.send(JSON.stringify({ type: 'event', event: { type: 'tool_call', toolId: 'write-1', title: 'Write', status: 'pending', input } }))
      ws.send(JSON.stringify({ type: 'permission_request', ticketId: 'ticket-1', title: 'Write', event: input,
        options: [{ optionId: 'allow', name: 'Allow once', kind: 'allow_once' }] }))
    })
  })
  await page.getByRole('button', { name: '实现功能' }).click()
  await expect(page.getByLabel('任务描述')).toHaveValue(/实现以下功能/)
  expect(sent).toHaveLength(0)
  await page.getByLabel('任务描述').fill('写一个文件')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect(page).toHaveURL(session + '?run=3')
  await expect(page.getByRole('heading', { name: '写一个文件' })).toBeVisible()
  await expect(page.getByText('待审批', { exact: true })).toBeVisible()
  await expect(page.getByText(/"file_path": "new.ts"/)).toBeVisible()
  await expect(page.getByRole('link', { name: /下载工作区/ })).toHaveCount(0)
  await page.getByRole('button', { name: '允许一次', exact: true }).click()
  await expect(page.getByText('已结束', { exact: true })).toBeVisible()
  await page.getByText('new.ts', { exact: true }).click()
  await expect(page.getByLabel('写入内容')).toHaveText('export default 1')
  await page.getByRole('button', { name: '验证改动' }).click()
  await expect(page.getByLabel('任务描述')).toHaveValue(/只做验证/)
  expect(sent).toEqual(['写一个文件'])
})

test('narrow view supports menu, keyboard submission and cancellation', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 740 })
  await openRuns(page, ws => ws.onMessage(data => {
    if (JSON.parse(String(data)).type === 'cancel') ws.send(JSON.stringify({ type: 'done', stopReason: 'cancelled' }))
  }))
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
  await openRuns(page, ws => ws.onMessage(data => { sent.push(data) }))
  await page.getByLabel('任务描述').fill('审查这个文件')
  await page.getByRole('link', { name: '打开共享工作区' }).click()
  await page.getByRole('button', { name: '添加到 Run hello world.ts' }).click()
  await expect(page).toHaveURL(session)
  await expect(page.getByLabel('任务描述')).toHaveValue('审查这个文件\n"/workspace/hello world.ts"\n')
  expect(sent).toEqual([])
})

test('reconnect recovers the final response without replaying a prompt', async ({ page }) => {
  let connected = 0
  let prompts = 0
  await openRuns(page, ws => {
    connected++
    ws.onMessage(async () => {
      prompts++
      if (connected !== 1) return
      await page.route('**/v1/agent-sessions/session-1/messages', route => route.fulfill({
        json: { messages: [...rows,
          { ...rows[0], id: 'u3', content: '查看依赖' },
          { ...rows[3], id: 'a3', content: '已检查依赖' },
        ] },
      }))
      await ws.close()
    })
  })
  await page.getByLabel('任务描述').fill('查看依赖')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect(page.getByText('已检查依赖', { exact: true })).toBeVisible()
  expect(prompts).toBe(1)
})

test('a browser task hands off one prompt without replay on refresh', async ({ page }) => {
  const sent: string[] = []
  await loginViaApi(page)
  await page.routeWebSocket('**/v1/agent-sessions/session-1/ws', ws => {
    ws.onMessage(data => {
      sent.push(JSON.parse(String(data)).text)
      ws.send(JSON.stringify({ type: 'event', event: { type: 'agent_message', text: '完成检查' } }))
      ws.send(JSON.stringify({ type: 'done', stopReason: 'end_turn' }))
    })
  })
  await page.goto('/workspace')
  await page.evaluate(() => sessionStorage.setItem('roundpen.pendingPrompt.session-1', '检查首页'))
  await page.goto(session)
  await expect(page.getByText('完成检查', { exact: true })).toBeVisible()
  await page.reload()
  await expect(page.getByText('已连接', { exact: true })).toBeVisible()
  expect(sent).toEqual(['检查首页'])
})

const stored = {
  id: 'run-abc', number: 3, assistantId: agent.id, assistantName: agent.name, sessionId: 'session-1',
  prompt: '修复登录表单校验', repository: 'app', status: 'finished', patchBytes: 120,
  startedAt: '2026-01-09T04:00:00Z', finishedAt: '2026-01-09T04:01:00Z',
  git: { target: 'main', base: '1'.repeat(40), origin: 'https://github.com/example/app' },
}
const delta = 'diff --git a/app.ts b/app.ts\n--- a/app.ts\n+++ b/app.ts\n@@ -1 +1 @@\n-old\n+new\n'

async function mockRecord(page: Page) {
  await page.route('**/v1/runs/run-abc', r => r.fulfill({ json: { run: stored, messages: [
    { ...rows[0], content: stored.prompt, runId: stored.id, runNumber: stored.number, repository: stored.repository, runStatus: 'finished' },
    { ...rows[3], content: '完成校验和测试' },
  ] } }))
  await page.route('**/v1/runs/run-abc/patch', r => r.fulfill({ body: delta, contentType: 'text/plain' }))
}

test('select a repository, follow a stable ID, and retry with the original context', async ({ page }) => {
  await mockRecord(page)
  const sent: { text: string; repository?: string; retryOf?: string }[] = []
  await openRuns(page, ws => ws.onMessage(data => {
    const frame = JSON.parse(String(data))
    sent.push(frame)
    const runId = sent.length === 1 ? stored.id : 'run-def'
    ws.send(JSON.stringify({ type: 'event', runId, event: { type: 'run_started', number: sent.length + 2, text: frame.text, repository: frame.repository } }))
    ws.send(JSON.stringify({ type: 'event', runId, event: { type: 'agent_message', text: '完成校验和测试' } }))
    ws.send(JSON.stringify({ type: 'done', runId, runStatus: 'finished', stopReason: 'end_turn' }))
  }))
  await page.getByLabel('任务描述').fill(stored.prompt)
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  const repo = page.getByLabel('Git 仓库相对路径')
  await repo.fill('../outside')
  await expect(page.getByRole('button', { name: '开始 Run' })).toBeDisabled()
  await repo.fill('app')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect(page.getByRole('link', { name: 'Run #3' })).toHaveAttribute('href', '/runs/run-abc')
  await expect(page.getByText('+new', { exact: true })).toBeVisible()
  expect(sent[0]).toMatchObject({ text: stored.prompt, repository: 'app' })
  page.once('dialog', async d => { await d.accept() })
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
  await expect(page.getByRole('button', { name: '重新运行' })).toBeVisible()
  await expect(page.getByRole('heading', { name: stored.prompt })).toBeVisible()
})

test('a rejected submission restores the draft without inventing a Run', async ({ page }) => {
  await openRuns(page, ws => ws.onMessage(() => {
    ws.send(JSON.stringify({ type: 'error', rejected: true, message: 'Workspace busy' }))
  }))
  await page.getByLabel('任务描述').fill('检查改动')
  await page.getByRole('button', { name: /跟踪本次/ }).click()
  await page.getByLabel('Git 仓库相对路径').fill('app')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect(page.getByText('Workspace busy')).toBeVisible()
  await expect(page).toHaveURL(session)
  await expect(page.getByLabel('任务描述')).toHaveValue('检查改动')
  await expect(page.getByLabel('Git 仓库相对路径')).toHaveValue('app')
  await expect(page.locator('.run-row')).toHaveCount(2)
})
