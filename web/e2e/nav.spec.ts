import { expect, test } from './fixtures'
import { loginViaApi, skipIfNoLivePassword } from './helpers'

test('settings page loads for admin', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/admin/settings/llmgw')
  await expect(page.getByRole('heading', { name: '模型服务' })).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
})

test('admin settings keeps a mobile path back to the primary menu', async ({
  page,
}) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/admin/settings/llmgw')
  // "/admin" must not be treated as "/a…" and hide the shell mobile bar.
  await page.getByRole('button', { name: '打开菜单' }).click()
  await expect(page.getByRole('button', { name: '助手', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: '系统管理' })).toBeVisible()
})

test('nav reaches settings from assistants', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/a')
  await page.getByRole('button', { name: '个人设置' }).first().click()
  await expect(page).toHaveURL(/\/settings/)
  await expect(page.getByRole('link', { name: '连接应用' })).toBeVisible()
})

test('platform settings bookmarks move admins to the admin area', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/settings/llmgw')
  await expect(page).toHaveURL(/\/admin\/settings\/llmgw$/)
  await expect(page.getByText('服务与默认值')).toBeVisible()
})
