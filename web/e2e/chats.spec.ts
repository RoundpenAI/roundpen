import { expect, test } from '@playwright/test'
import { live, loginViaApi, skipIfNoLivePassword } from './helpers'

test('assistant wizard guides browser setup when CDP is missing', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/a/new')
  await expect(page.getByRole('heading', { name: '新建助手' })).toBeVisible()
  await expect(page.getByLabel('名称')).toBeVisible()

  // The smoke server starts without a CDP endpoint. A live deployment may already have one.
  if (!live) {
    await page.getByLabel('名称').fill('浏览器助手')
    await page.getByRole('button', { name: '下一步' }).click()
    await page.getByRole('button', { name: '下一步' }).click()
    await page.getByText('代码 + 浏览器', { exact: true }).click()
    await page.getByRole('button', { name: '下一步：准备工位' }).click()
    await expect(page.getByText(/请管理员在浏览器设置中填写 CDP 地址/)).toBeVisible()
    await expect(page.getByRole('button', { name: '复制命令' })).toHaveCount(0)
    await expect(page.getByRole('link', { name: '浏览器设置' })).toHaveAttribute('href', '/settings/browser')
    const [recheck] = await Promise.all([
      page.waitForResponse('**/actions/configure_browser/recheck'),
      page.getByRole('button', { name: '重新检测' }).click(),
    ])
    expect(await recheck.json()).toMatchObject({
      actions: [{ actionId: 'configure_browser', status: 'pending_manual' }],
    })
    await expect(page).toHaveURL(/\/a\/new$/)
  }
})
