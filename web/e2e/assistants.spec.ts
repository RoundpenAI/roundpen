import { expect, test } from '@playwright/test'
import { ADMIN, live, loginViaUi, skipIfNoLivePassword } from './helpers'

test.describe('assistants', () => {
  test.skip(!live && !ADMIN.password, 'needs local or live credentials')

  test('create assistant and open chat', async ({ page }) => {
    skipIfNoLivePassword()
    if (!live) await page.routeWebSocket('**/v1/agent-sessions/session-1/ws', () => {})
    await loginViaUi(page)
    await page.goto('/a/new')
    await page.getByLabel('名称').fill('测试助手')
    await page.getByRole('button', { name: '下一步' }).click()
    await page.getByText('代理我', { exact: true }).click()
    await page.getByRole('button', { name: '下一步' }).click()
    await page.getByText('代码（含终端）').click()
    const [created] = await Promise.all([
      page.waitForRequest((req) => req.method() === 'POST' && req.url().endsWith('/v1/assistants')),
      page.getByRole('button', { name: '下一步：准备工位' }).click(),
    ])
    expect(created.postDataJSON()).toMatchObject({
      name: '测试助手', identityMode: 'proxy_user', preset: 'code',
    })
    await expect(page).toHaveURL(/\/a\/.+\/s\//, { timeout: 120_000 })
    await expect(page.getByRole('link', { name: '助手详情' })).toBeVisible()
    await expect(page.getByText('已连接', { exact: true })).toBeVisible()
  })
})
