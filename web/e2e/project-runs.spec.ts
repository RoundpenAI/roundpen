import { expect, test } from '@playwright/test'
import { installChatStreamMock, type ChatActionFrame } from './chatStreamMock'
import { live, loginViaApi } from './helpers'

test.skip(live, 'Uses the local UI fixtures and simulated Run results')

for (const width of [1280, 390]) {
  test('project to Run and back at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    await loginViaApi(page)
    const project = {
      id: 'p1',
      key: 'PRJ-1',
      name: '家庭相册',
      automatic: true,
      pinned: false,
      repoPath: 'repos/github.com/home/gallery',
      status: 'active',
      runCount: 2,
    }
    const assistant = {
      id: 'as-seed',
      name: '代码助手',
      status: 'active',
      kind: 'system',
      capabilities: { shell: true },
    }
    const run = {
      id: 'r1',
      projectName: project.name,
      projectKey: project.key,
      repository: project.repoPath,
      number: 1,
      status: 'finished',
      sessionId: 'sess-seed',
      assistantId: assistant.id,
      assistantName: assistant.name,
      startedAt: '2026-12-01T10:00:00Z',
      finishedAt: '2026-12-01T10:10:00Z',
      git: {},
      prompt: '修复重复导入',
      outputs: [
        { name: '样图.png', bytes: 68, media: 'image', inlinePath: '/output-fixtures/sample.png', downloadPath: '/output-fixtures/sample.png?save' },
        { name: 'demo.mp4', bytes: 4800, media: 'video', inlinePath: '/output-fixtures/demo.mp4', downloadPath: '/output-fixtures/demo.mp4?save' },
        { name: 'index.html', bytes: 1024, previewPath: '/output-fixtures/report', downloadPath: '/output-fixtures/index.html' },
        { name: '结果.csv', bytes: 128, downloadPath: '/output-fixtures/data.csv' },
      ],
    }
    await page.route('**/output-fixtures/sample.png', r => r.fulfill({
      contentType: 'image/png', body: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=', 'base64'),
    }))
    await page.route('**/output-fixtures/demo.mp4', r => r.fulfill({ status: 204 }))
    await page.route('**/output-fixtures/data.csv', r => r.fulfill({ body: 'name,score\n' }))
    const actions: ChatActionFrame[] = []
    await installChatStreamMock(page, { initialFrames: [], onAction: (frame) => actions.push(frame) })
    await page.route('**/v1/assistants', (r) => r.fulfill({ json: { assistants: [assistant] } }))
    await page.route('**/v1/projects?*', (r) => r.fulfill({ json: { projects: [project] } }))
    await page.route('**/v1/projects/p1', (r) => r.fulfill({ json: { project } }))
    await page.route('**/v1/projects/PRJ-1', (r) => {
      if (r.request().method() === 'PATCH') Object.assign(project, r.request().postDataJSON())
      return r.fulfill({ json: { project } })
    })
    await page.route('**/v1/projects/PRJ-1/hosting', r => r.fulfill({ json: {
      repoPath: project.repoPath, directory: 'dist', script: true, tools: ['ssh', 'rsync'],
      variables: [{ name: 'APP_DEPLOY_HOST', required: true }, { name: 'APP_DEPLOY_PORT', required: false }],
    } }))
    await page.route('**/v1/projects/PRJ-1/recap?*', (r) =>
      r.fulfill({ json: { summary: '去重已修复，等待验证。', notes: [] } }),
    )
    await page.route('**/v1/projects/PRJ-1/run-session', (r) => r.fulfill({ json: { sessionId: 'sess-seed' } }))
    await page.route('**/v1/agent-sessions/sess-seed', (r) =>
      r.fulfill({
        json: {
          id: 'sess-seed',
          assistantId: assistant.id,
          projectId: project.id,
        },
      }),
    )
    await page.route('**/v1/agent-sessions/sess-seed/messages', (r) => r.fulfill({ json: { messages: [] } }))
    await page.route('**/v1/runs?*', (r) => {
      const params = new URL(r.request().url()).searchParams
      return r.fulfill({ json: { runs: params.get('project') === run.projectKey ? [run] : [] } })
    })
    await page.route('**/v1/runs/r1', (r) =>
      r.fulfill({
        json: {
          run,
          messages: [
            { id: 'r1', runId: 'r1', runNumber: 1, role: 'user', content: run.prompt, runStatus: 'finished' },
            { role: 'assistant', content: '已修复。[打开预览](/v1/projects/PRJ-1/preview)', meta: { stopReason: 'end_turn' } },
          ],
        },
      }),
    )
    await page.route('**/v1/runs/r1/project', (r) => {
      run.projectKey = r.request().postDataJSON().projectKey
      return r.fulfill({ json: run })
    })
    await page.goto('/projects/PRJ-1')
    await expect(page.getByText('去重已修复，等待验证。')).toBeVisible()
    await expect(page.getByRole('link', {name: '快速预览'})).toHaveAttribute('href', '/v1/projects/PRJ-1/preview')
    await page.getByText('预览管理与发布命令', {exact: true}).click()
    const methods: string[] = []
    await page.route('**/v1/projects/PRJ-1/preview', route => {
      methods.push(route.request().method())
      return route.fulfill(route.request().method() === 'POST' ? { status: 201, json: { path: '/p/site/demo/' } } : { status: 204 })
    })
    await page.getByRole('button', { name: '生成独立分享链接' }).click()
    await expect(page.getByRole('button', { name: '复制分享链接' })).toBeVisible()
    page.once('dialog', dialog => void dialog.accept())
    await page.getByRole('button', { name: '撤销全部预览' }).click()
    await expect(page.getByRole('button', { name: '复制分享链接' })).toHaveCount(0)
    expect(methods).toEqual(['POST', 'DELETE'])
    await expect(page.getByText('复制发布命令')).toHaveCount(0)
    await page.getByLabel('APP_DEPLOY_HOST').fill('user@host')
    await expect(page.getByText('复制发布命令')).toBeVisible()
    await expect(page.locator('.release-config pre')).toHaveText("APP_DEPLOY_HOST='user@host' bash ./deploy.sh")
    await page.getByRole('button', { name: '在本机记住主机和端口' }).click()
    await page.reload()
    await page.getByText('预览管理与发布命令', {exact: true}).click()
    await expect(page.getByLabel('APP_DEPLOY_HOST')).toHaveValue('user@host')
    await page.getByRole('button', { name: /☆ 固定/ }).click()
    await expect(page.getByRole('button', { name: /取消固定/ })).toBeVisible()
    await expect(page.locator('.project-runs')).toHaveJSProperty(
      'scrollWidth',
      await page.locator('.project-runs').evaluate((el) => el.clientWidth),
    )
    await page.getByRole('button', { name: '继续工作' }).click()
    await expect(page.locator('.run-path')).toHaveText(project.name)
    await expect(page.locator('.run-path')).toHaveAttribute('title', project.repoPath)
    await expect(page.locator('.project-context')).toBeHidden()
    expect(await page.locator('.run-composer-actions').evaluate(bar =>
      bar.scrollWidth <= bar.clientWidth && bar.clientHeight < 42)).toBe(true)
    await expect(page.locator('.run-connection.open')).toBeAttached()
    await page.getByLabel('任务描述').fill('验证改名后再导入')
    await page.getByRole('button', { name: '开始 Run' }).click()
    await expect.poll(() => actions.find((a) => a.type === 'prompt')?.repository).toBe(project.repoPath)
    await page.locator('.project-header-link').click()
    await page.getByRole('link', { name: /修复重复导入/ }).click()
    await expect(page.locator('.run-project-link')).toContainText(project.name)
    const owner = page.getByRole('link', { name: '打开当前预览' })
    await expect(owner).toHaveAttribute('href', '/v1/projects/PRJ-1/preview')
    await expect(page.locator('.run-answer a', { hasText: '打开预览' })).toHaveAttribute('href', '/v1/projects/PRJ-1/preview')
    const outputs = page.getByRole('region', { name: '本次交付' })
    await expect(outputs.getByRole('link', { name: '快速预览' })).toHaveAttribute('href', '/output-fixtures/report')
    await expect(outputs.getByRole('img', { name: '样图.png' })).toHaveJSProperty('naturalWidth', 1)
    await expect(outputs.locator('video[controls]')).toHaveAttribute('src', '/output-fixtures/demo.mp4')
    const downloaded = page.waitForEvent('download')
    await outputs.getByRole('link', { name: '下载 结果.csv' }).click()
    expect((await downloaded).suggestedFilename()).toBe('结果.csv')
    expect(await outputs.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    expect(methods).toEqual(['POST', 'DELETE'])
    await page.getByRole('link', { name: '发布设置' }).click()
    await expect(page).toHaveURL(/PRJ-1#hosting$/)
    await expect(page.getByLabel('APP_DEPLOY_HOST')).toHaveValue('user@host')
    await expect(page.getByLabel('APP_DEPLOY_HOST')).toBeVisible()
    await page.goBack()
    await expect(owner).toBeVisible()
    await page.getByRole('button', { name: '更改归属' }).click()
    await page.getByLabel('关联项目').selectOption('')
    await expect(page.getByRole('button', { name: '关联项目' })).toBeVisible()
    expect(run.projectKey).toBe('')
    await expect(owner).toHaveCount(0)

    const created = {
      ...project,
      key: 'PRJ-2',
      id: 'p2',
      name: '导入验证',
      repoPath: 'projects/gallery-checks',
    }
    await page.route('**/v1/projects', (r) => {
      if (r.request().method() === 'POST') {
        expect(r.request().postDataJSON().name).toBe(created.name)
        return r.fulfill({ json: { project: created } })
      }
      return r.fulfill({ json: { projects: [project] } })
    })
    await page.route('**/v1/projects/PRJ-2', (r) => r.fulfill({ json: { project: created } }))
    await page.route('**/v1/projects/PRJ-2/recap?*', (r) => r.fulfill({ json: { summary: '', notes: [] } }))
    await page.getByRole('button', { name: '关联项目' }).click()
    await page.getByRole('link', { name: '新建项目并关联此 Run' }).click()
    await page.getByPlaceholder('例如：计费迁移').fill(created.name)
    await page.getByRole('dialog').getByRole('button', { name: 'confirm' }).click()
    await expect(page).toHaveURL(/projects\/PRJ-2$/)
    expect(run.projectKey).toBe(created.key)
  })
}

for (const width of [1280, 390]) {
  test('project sidebar includes new and single-run projects and scrolls at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    await loginViaApi(page)
    // The API orders pinned projects first, then by most recent activity.
    const projects = [1, 8, 7, 6, 5, 4, 3, 2].map(n => ({
      id: 'p' + n, key: 'PRJ-' + n, name: '工作区 ' + n, repoPath: 'projects/p' + n,
      status: 'active', pinned: n === 1, runCount: n === 8 ? 0 : n === 2 ? 3 : 1,
      parentKey: n === 5 ? 'PRJ-4' : undefined,
    }))
    await page.route('**/v1/projects?status=active', r => r.fulfill({ json: { projects } }))
    await page.route('**/v1/projects', r => r.fulfill({ json: { projects } }))
    await page.route('**/v1/projects/PRJ-2', r => r.fulfill({ json: { project: projects.at(-1) } }))
    await page.route('**/v1/projects/PRJ-2/recap?*', r => r.fulfill({ json: { summary: '', notes: [] } }))
    await page.goto('/projects')
    const mobile = width < 768
    if (mobile) await page.getByRole('button', { name: '打开菜单' }).click()
    const nav = page.locator('.rp-project-nav:visible')
    const rows = nav.locator('.rp-recent-project')
    await expect(rows.locator('.rp-truncate')).toHaveText([1, 8, 7, 6, 4, 3, 2].map(n => '工作区 ' + n))
    await expect(rows.first().locator('.project-pin')).toBeVisible()
    await expect(rows.nth(1)).toBeInViewport()
    await expect(rows.last()).not.toBeInViewport()
    await rows.last().click()
    await expect(page).toHaveURL(/projects\/PRJ-2$/)
    if (mobile) await page.getByRole('button', { name: '打开菜单' }).click()
    await expect(nav.locator('[aria-current="page"]')).toContainText('工作区 2')
    await expect(rows.last()).toBeInViewport()
  })
}

for (const width of [1280, 390]) {
  test('delete a project with confirmation and refresh navigation at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    await loginViaApi(page)
    const project = {
      id: 'p9', key: 'PRJ-9', name: '删除测试', repoPath: 'projects/to-delete',
      status: 'active', automatic: true,
    }
    let attempts = 0
    await page.route(/\/v1\/projects(\?.*)?$/, r =>
      r.fulfill({ json: { projects: attempts < 2 ? [project] : [] } }))
    await page.route('**/v1/projects/PRJ-9', r => {
      if (r.request().method() !== 'DELETE') return r.fulfill({ json: { project } })
      attempts++
      if (attempts === 1) return r.fulfill({ status: 409, json: { error: 'busy' } })
      return r.fulfill({ status: 204 })
    })
    await page.route('**/v1/projects/PRJ-9/recap?*', r =>
      r.fulfill({ json: { summary: '', notes: [] } }))
    await page.goto('/projects')
    const trigger = page.getByRole('button', { name: '删除项目「删除测试」' })
    const dialog = page.getByRole('dialog')
    await trigger.click()
    await expect(dialog).toContainText('projects/to-delete')
    await expect(dialog).toContainText('Run 历史')
    await dialog.getByText('取消', { exact: true }).click()
    await expect(dialog).toBeHidden()
    expect(attempts).toBe(0)
    await expect(page).toHaveURL(/\/projects$/)
    await trigger.click()
    await dialog.getByText('删除', { exact: true }).click()
    await expect(dialog).toContainText('请先结束或取消任务')
    if (width < 768) {
      await dialog.getByText('取消', { exact: true }).click()
      await page.locator('.rp-projects-table').getByText(project.name, { exact: true }).click()
      await page.getByText('管理项目', { exact: true }).click()
      await trigger.click()
    }
    await dialog.getByText('删除', { exact: true }).click()
    await expect(page).toHaveURL(/\/projects$/)
    await expect(page.locator('.rp-projects-table')).toContainText('还没有项目')
    await expect(page.locator('.rp-recent-project').filter({ hasText: project.name })).toHaveCount(0)
    expect(attempts).toBe(2)
  })
}

for (const width of [1280, 390]) {
  test('repository project opens its own issue and links new tasks to the plan at ' + width, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    await loginViaApi(page)
    const project = {
      id: 'repo2', key: 'PRJ-2', name: 'chess', automatic: true, repoPath: 'repos/test/chess', status: 'active',
    }
    const issue = {
      id: 'i3', key: 'ISS-3', projectId: project.id, title: '棋盘交互重构', status: 'running',
      origin: 'console', updatedAt: '2026-12-30T12:00:00Z',
    }
    const plan = { id: 'd5', key: 'DOC-5', kind: 'plan', status: 'draft', version: 1, contentMd: '先验证棋钟' }
    const tasks: object[] = []
    await page.route(/\/v1\/projects(\?.*)?$/, r => r.fulfill({ json: { projects: [project] } }))
    await page.route('**/v1/projects/PRJ-2', r => r.fulfill({ json: { project } }))
    await page.route('**/v1/runs?*', r => r.fulfill({ json: { runs: [] } }))
    await page.route('**/v1/issues/board?projectId=repo2', r =>
      r.fulfill({ json: { columns: [{ status: issue.status, issues: [issue] }] } }))
    await page.route('**/v1/issues/ISS-3', r =>
      r.fulfill({ json: { issue, docs: [plan], tasks } }))
    await page.route('**/v1/issues/ISS-3/docs/DOC-5', r => r.fulfill({ json: { doc: plan } }))
    await page.route('**/v1/issues/ISS-3/tasks', r => {
      const body = r.request().postDataJSON()
      const task = { ...body, id: 't1', key: 'TSK-1', position: 1, status: 'todo', planDocId: plan.id }
      tasks.push(task)
      return r.fulfill({ json: { task } })
    })
    await page.goto('/projects/PRJ-2')
    await page.getByRole('link', { name: /ISS-3.*棋盘交互重构/ }).click()
    await expect(page).toHaveURL(/issues\/ISS-3$/)
    await page.getByText('Plan', { exact: true }).first().click()
    await expect(page.getByText('先验证棋钟')).toBeVisible()
    await page.getByRole('button', { name: '新增任务' }).click()
    await page.getByPlaceholder('标题', { exact: true }).fill('验收切页')
    await page.getByRole('button', { name: '创建', exact: true }).click()
    await expect(page.getByText('验收切页', { exact: true })).toBeVisible()
    expect(tasks).toMatchObject([{ title: '验收切页', planDocKey: 'DOC-5' }])
    await page.locator('a[href="/projects/PRJ-2"]').filter({ hasText: 'PRJ-2' }).click()
    await expect(page.getByRole('link', { name: /ISS-3/ })).toBeVisible()
    await expect(page.locator('.project-runs')).toHaveJSProperty(
      'scrollWidth', await page.locator('.project-runs').evaluate(el => el.clientWidth))
  })
}
