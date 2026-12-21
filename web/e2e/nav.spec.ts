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

test('adding an assistant opens the store, with custom setup available in either rail size', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.route('**/v1/me/skill-store', route => route.fulfill({
    json: { products: [], payments: false, device: '' },
  }))
  await page.goto('/a/new')
  const rail = page.locator('.rp-desktop')
  const add = rail.getByRole('button', { name: '添加助手' })
  const custom = rail.getByRole('button', { name: '手动定制' })
  await expect(add).toBeVisible()
  await expect(custom).toBeVisible()
  expect((await add.boundingBox())?.y).toEqual((await custom.boundingBox())?.y)
  await add.click()
  await expect(page.getByRole('heading', { name: '专业技能商店' })).toBeVisible()
  await page.getByRole('link', { name: '手动定制' }).click()
  await expect(page).toHaveURL(/\/a\/new$/)
  await rail.getByRole('button', { name: '收起一级菜单' }).click()
  await add.click()
  await expect(page).toHaveURL(/\/store$/)
  await custom.click()
  await expect(page.getByRole('heading', { name: '手动定制助手' })).toBeVisible()
})

test('mobile users can customize even if the store is unavailable', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.setViewportSize({ width: 360, height: 800 })
  await page.route('**/v1/me/skill-store', route => route.fulfill({ status: 503, json: { error: '加载失败' } }))
  await page.goto('/a/new')
  const menu = page.getByRole('button', { name: '打开菜单' })
  await menu.click()
  await page.getByRole('button', { name: '添加助手' }).click()
  await expect(page).toHaveURL(/\/store$/)
  await expect(page.locator('main [role="alert"]')).toBeVisible()
  await page.getByRole('link', { name: '手动定制' }).click()
  await expect(page).toHaveURL(/\/a\/new$/)
  await page.goto('/store')
  await menu.click()
  await page.getByRole('button', { name: '手动定制' }).click()
  await expect(page.getByRole('heading', { name: '手动定制助手' })).toBeVisible()
})
