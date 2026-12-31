import { expect, test } from './fixtures'
import { installChatStreamMock, type ChatActionFrame } from './chatStreamMock'
import { live, loginViaApi, resetSmoke } from './helpers'

test.skip(live, 'Uses a disposable settings catalog and simulated failures')
test.beforeEach(async ({ page }) => {
  await loginViaApi(page)
  await resetSmoke(page)
  await page.setViewportSize({ width: 375, height: 740 })
})

test('mobile directory, deep links and readable environment values', async ({ page }) => {
  await page.route('**/v1/admin/settings/env', (r) =>
    r.fulfill({
      json: {
        vars: [
          {
            name: 'ROUNDPEN_DEFAULT_TTL',
            group: 'sandbox',
            default: '1800',
            value: '900',
            hintZh: '默认时长',
          },
          {
            name: 'DATABASE_URL',
            group: 'core',
            secret: true,
            default: '',
            value: '●●●●',
            hintZh: '地址',
          },
        ],
      },
    }),
  )
  await page.goto('/admin/settings')
  await page.getByRole('link', { name: /环境变量/ }).click()
  await expect(page.getByRole('heading', { name: /环境变量/ })).toBeVisible()
  const variable = page.locator('summary').filter({ hasText: 'ROUNDPEN_DEFAULT_TTL' })
  await expect(variable).toContainText('900')
  for (const width of [320, 375, 430, 768]) {
    await page.setViewportSize({ width, height: 740 })
    await expect(variable).toBeInViewport()
    const bounds = await page
      .locator('.settings-scroll')
      .evaluate((el) => [el.clientWidth, el.scrollWidth])
    expect(bounds).toEqual([width, width])
  }
  await variable.click()
  await expect(page.getByText(/默认值.*1800/)).toBeVisible()
  await page.getByPlaceholder('搜索变量名或说明').fill('时长')
  await expect(page.getByText('DATABASE_URL')).toHaveCount(0)
  await page.getByRole('link', { name: '系统管理' }).click()
  await expect(page.getByRole('link', { name: '模型服务' })).toBeVisible()
})

test('changing pages protects a profile draft and keeps save within the viewport', async ({
  page,
}) => {
  await page.goto('/settings/profile')
  const name = page.locator('.settings-page input:not(:disabled)').first()
  await name.fill('修改称呼')
  await page.setViewportSize({ width: 375, height: 430 })
  await expect(page.getByRole('button', { name: '保存', exact: true })).toBeInViewport()
  await page.getByRole('link', { name: '个人设置' }).click()
  await page.getByRole('button', { name: '继续编辑' }).click()
  await expect(name).toHaveValue('修改称呼')
  await page.getByRole('link', { name: '个人设置' }).click()
  await page.getByRole('button', { name: '放弃修改' }).click()
  await expect(page.getByRole('link', { name: '个人资料' })).toBeVisible()
})

test('newlines survive editing, excess prompts stay visible, valid prompts round-trip', async ({
  page,
}) => {
  await page.goto('/admin/settings/prompts')
  const text = page.locator('textarea').first()
  await text.fill('first question')
  await text.press('Enter')
  await text.pressSequentially('second question')
  await expect(text).toHaveValue('first question\nsecond question')
  await text.fill('a\nb\nc\nd\ne\nf')
  await expect(text).toHaveValue('a\nb\nc\nd\ne\nf')
  const save = page.getByRole('button', { name: '保存设置' })
  await expect(save).toBeDisabled()
  await text.fill('  first question\n\nsecond question  ')
  await save.click()
  await expect(save).toBeDisabled()
  await page.reload()
  await expect(text).toHaveValue('first question\nsecond question')
})

test('a failed connector preserves Git accounts and can be retried independently', async ({
  page,
}) => {
  let broken = true
  await page.route('**/v1/me/connectors', (r) =>
    r.fulfill(broken ? { status: 503, json: { error: 'offline' } } : { json: { connectors: [] } }),
  )
  await page.goto('/settings/apps?category=git')
  const row = page.getByTestId('app-installed-oauth-gitea-git-eaxi-com')
  await expect(row).toContainText('octocat')
  await expect(page.getByText(/已连接 0 个/)).toHaveCount(0)
  await expect(page.getByTestId('app-available-git-gitlab')).toBeVisible()
  await expect(page.getByTestId('app-available-git-gitea')).toHaveCount(0)
  broken = false
  await page.getByRole('button', { name: '重试' }).click()
  await expect(page.getByText(/已连接 1 个/)).toBeVisible()
  await row.getByRole('button', { name: '管理' }).click()
  await expect(page.getByRole('dialog')).toContainText('octocat')
})

test('a failed personal save keeps the retry next to the setting', async ({ page }) => {
  const path = '**/v1/me/setting-bindings/proxy.agent'
  await page.route(path, (r) => r.fulfill({ status: 503, json: { error: 'unavailable' } }))
  await page.goto('/settings/slots')
  const card = page.getByRole('group', { name: '助手网络代理' })
  await card.locator('.semi-select').click()
  await page.getByRole('option', { name: /JP egress/ }).click()
  await expect(card.getByRole('alert')).toContainText('未能保存')
  await page.unroute(path)
  await card.getByRole('button', { name: '重试' }).click()
  await expect(card.getByRole('status')).toContainText('已保存')
  await expect(card.locator('.semi-select')).toContainText('JP egress')
  await card.locator('.semi-select').click()
  await expect(page.getByRole('option', { name: /跟随系统/ })).not.toContainText('JP egress')
})

test('same platform can be added twice and the default updates in one request', async ({
  page,
}) => {
  await page.goto('/admin/settings/llmgw')
  for (const name of ['研发组', '测试组']) {
    await page.getByRole('button', { name: '添加模型服务' }).click()
    await page.getByText('DeepSeek', { exact: true }).last().click()
    const modal = page.getByRole('dialog')
    await modal.locator('input').first().fill(name)
    await modal.locator('input[type="password"]').fill('ui-fixture-key')
    await page.setViewportSize({ width: 375, height: 430 })
    const save = modal.getByRole('button', { name: '保存', exact: true })
    await expect(save).toBeInViewport()
    const body = modal.locator('.semi-modal-body')
    await body.locator('summary').last().scrollIntoViewIfNeeded()
    await expect(save).toBeInViewport()
    await save.click()
    await expect(modal).toBeHidden()
    await page.setViewportSize({ width: 375, height: 740 })
  }
  await expect(page.getByRole('group', { name: '研发组' })).toContainText('deepseek')
  const next = page.getByRole('group', { name: '测试组' })
  await expect(next).toContainText('deepseek-2')
  const writes: string[] = []
  page.on('request', (req) => {
    if (req.method() === 'PUT' && req.url().includes('/setting-bindings/')) writes.push(req.url())
  })
  page.once('dialog', (d) => d.accept())
  await next.getByRole('button', { name: '设为默认' }).click()
  await expect(next).toContainText('系统默认')
  expect(writes).toHaveLength(1)
  const res = await page.request.get('/v1/admin/setting-bindings')
  const { bindings } = await res.json()
  for (const slot of ['llm.default', 'llm.agent', 'llm.sysagent']) {
    expect(bindings).toContainEqual(expect.objectContaining({ slot, itemId: 'deepseek-2' }))
  }
})

test('Roundpen trial shows the device allowance before activation and on existing installs', async ({ page }) => {
  const trial = {
    kind: 'llm', id: 'roundpen-free', enabled: true, name: 'Roundpen FREE',
    description: "Built-in free cloud entry (100 sessions per device, lifetime). Uses this install's signed identity.",
    config: { authMode: 'install_identity', defaultModel: 'roundpen-free' },
  }
  await page.route('**/v1/admin/setting-items?kind=llm', r => r.fulfill({ json: { items: [trial] } }))
  let activations = 0
  await page.route('**/v1/setup/llm-free', r => {
    activations++
    return r.fulfill({ json: { ready: true, mode: 'free', freeAvailable: true } })
  })
  await page.goto('/admin/settings/llmgw')
  const card = page.getByRole('group', { name: 'Roundpen 免费体验', exact: true })
  await expect(card).toContainText('所有用户终身共享 100 轮')
  await expect(card).toContainText('同一轮内调用工具不额外计次')
  await expect(card).not.toContainText('Built-in free cloud entry')
  const prompts: string[] = []
  page.on('dialog', async d => {
    prompts.push(d.message())
    await d.dismiss()
  })
  await card.getByRole('button', { name: '设为默认' }).click()
  await page.getByRole('button', { name: '添加模型服务' }).click()
  await expect(page.getByText('OpenCode 免费', { exact: true }).last()).toBeVisible()
  const limit = page.getByText('每台设备终身 100 轮', { exact: true })
  await expect(limit).toBeInViewport({ ratio: 1 })
  await limit.click()
  expect(prompts).toHaveLength(2)
  for (const prompt of prompts) {
    expect(prompt).toContain('Roundpen 免费体验')
    expect(prompt).toContain('终身共享 100 轮，不按天重置')
  }
  expect(activations).toBe(0)
  await card.getByRole('button', { name: '编辑' }).click()
  const editor = page.getByRole('dialog', { name: '编辑服务' })
  await expect(editor).toContainText('终身共享 100 轮')
  await expect(editor.getByRole('textbox').first()).toHaveValue('Roundpen 免费体验')
  await editor.getByRole('button', { name: '取消' }).click()

  trial.name = '团队试用'
  trial.description = '内部演示'
  await page.reload()
  const custom = page.getByRole('group', { name: '团队试用' })
  await expect(custom).toContainText('内部演示')
  await expect(custom).toContainText('终身共享 100 轮')
})

test('the Roundpen trial menu explains lifetime turns in English', async ({ page }) => {
  await page.addInitScript(() => {
    localStorage.setItem('roundpen.ui', JSON.stringify({ locale: 'en', theme: 'light' }))
  })
  await page.goto('/admin/settings/llmgw')
  await page.getByRole('button', { name: 'Add model service' }).click()
  await expect(page.getByText('Roundpen Free Trial', { exact: true }).last()).toBeVisible()
  await expect(page.getByText('100 lifetime turns per device')).toBeInViewport({ ratio: 1 })
})

test('OpenCode providers use workspace billing and leave Run accounts alone', async ({ page }) => {
  const personal: string[] = []
  page.on('request', (req) => {
    if (req.url().includes('/v1/me/opencode-')) personal.push(req.url())
  })
  await page.goto('/admin/settings/llmgw')
  const bindings = async () => {
    const response = await page.request.get('/v1/admin/setting-bindings')
    expect(response.ok()).toBeTruthy()
    return (await response.json()).bindings
  }
  const original = await bindings()
  for (const [provider, hint, model, id] of [
    ['OpenCode', '共享工作区余额', 'DeepSeek V4 Pro', 'deepseek-v4-pro'],
    ['OpenCode Go', '共享订阅额度', 'GLM-5.4', 'glm-5.4'],
  ]) {
    await page.getByRole('button', { name: '添加模型服务' }).click()
    await page.getByText(provider, { exact: true }).last().click()
    const modal = page.getByRole('dialog', { name: '添加模型服务' })
    await expect(modal).toContainText(hint)
    const modelPicker = modal.getByRole('combobox').nth(1)
    await modelPicker.click()
    await page.getByRole('listbox').getByText(model, { exact: true }).click()
    await expect(modelPicker).toContainText(model)
    await modal.locator('input[type="password"]').fill('fixture-workspace-key')
    const create = page.waitForRequest(
      (req) => req.method() === 'POST' && req.url().endsWith('/v1/admin/setting-items'),
    )
    await modal.getByRole('button', { name: '保存', exact: true }).click()
    expect((await create).postDataJSON().config.defaultModel).toBe(id)
    await expect(modal).toBeHidden()
    await expect(page.getByRole('group', { name: provider, exact: true })).toContainText(id)
  }
  expect(await bindings()).toEqual(original)
  const go = page.getByRole('group', { name: 'OpenCode Go', exact: true })
  page.once('dialog', (d) => d.accept())
  await go.getByRole('button', { name: '设为默认' }).click()
  await expect(go).toContainText('系统默认')
  const enabled = await bindings()
  for (const slot of ['llm.default', 'llm.agent', 'llm.sysagent']) {
    const entry = enabled.find((b: { slot: string }) => b.slot === slot)
    expect(entry.itemId).toEqual('opencode-go')
    expect(entry.params?.model).toBeUndefined()
  }
  await go.getByRole('button', { name: '编辑' }).click()
  const editor = page.getByRole('dialog', { name: '编辑服务' })
  const modelPicker = editor.getByRole('combobox').nth(1)
  await expect(modelPicker).toContainText('GLM-5.4')
  await modelPicker.click()
  await page.getByRole('listbox').getByText('Qwen4 Max', { exact: true }).click()
  await expect(modelPicker).toContainText('Qwen4 Max')
  await editor.getByRole('button', { name: '保存', exact: true }).click()
  await expect(editor).toBeHidden()
  await page.reload()
  await expect(go).toContainText('系统默认')
  await expect(go).toContainText('qwen4-max')
  expect(await bindings()).toEqual(enabled)
  expect(personal).toEqual([])

  // Use the same catalog the admin just edited, including the updated model.
  const sent: ChatActionFrame[] = []
  await installChatStreamMock(page, { initialFrames: [], onAction: frame => {
    if (frame.type === 'prompt') sent.push(frame)
  } })
  await page.route('**/v1/assistants', r => r.fulfill({ json: { assistants: [
    { id: 'as-seed', name: '助手', kind: 'system', status: 'active', networkTier: 'all' },
  ] } }))
  await page.goto('/a/as-seed/s/sess-seed')
  await page.getByRole('button', { name: '更多设置' }).click()
  await page.getByRole('button', { name: 'OpenCode', exact: true }).click()
  await expect(page.getByRole('button', { name: /OpenCode Go · qwen4-max · 共享订阅/ })).toHaveAttribute('aria-pressed', 'true')
  await expect(page.getByRole('button', { name: /OpenCode · deepseek-v4-pro · 按量计费/ })).toBeVisible()
  await expect(page.getByLabel('OpenCode 个人 API Key')).toHaveCount(0)
  await page.getByLabel('任务描述').fill('测试系统订阅')
  await page.getByRole('button', { name: '开始 Run' }).click()
  await expect.poll(() => sent[0]?.executor).toBe('opencode-system/opencode-go/opencode-go/qwen4-max')
  expect(JSON.stringify(sent)).not.toContain('fixture-workspace-key')
  expect(personal.every(url => url.endsWith('/v1/me/opencode-chat'))).toBeTruthy()
})

test('notification loading failure offers a working retry', async ({ page }) => {
  let broken = true
  await page.route('**/v1/me/push/status', (r) =>
    r.fulfill(broken ? { status: 503, json: {} } : { json: { configured: false } }),
  )
  await page.goto('/settings/notifications')
  await expect(page.getByRole('alert')).toContainText('503')
  broken = false
  await page.getByRole('button', { name: '重试' }).click()
  await expect(page.getByRole('button', { name: '重试' })).toHaveCount(0)
  await expect(page.locator('.settings-page .semi-banner')).toBeVisible()
})

test('English NAS switch fits a 320px viewport and download fields stay labelled', async ({
  page,
}) => {
  await page.addInitScript(() => {
    localStorage.setItem('roundpen.ui', JSON.stringify({ locale: 'en', theme: 'light' }))
  })
  await page.setViewportSize({ width: 320, height: 680 })
  await page.route('**/v1/me/nas-scene', (r) => r.fulfill({ json: { enabled: true, members: [] } }))
  await page.route('**/v1/me/download-backends', (r) => r.fulfill({ json: { backends: [] } }))
  await page.goto('/settings/nas')
  await expect(page.locator('.semi-switch')).toBeInViewport({ ratio: 1 })
  await expect(page.locator('input[type="password"]')).toHaveCount(0)
  await page.getByRole('button', { name: 'Add qBittorrent' }).click()
  await expect(page.locator('label.settings-field')).toHaveCount(5)
  expect(
    await page.locator('.settings-scroll').evaluate((el) => el.scrollWidth <= el.clientWidth),
  ).toBe(true)
})
