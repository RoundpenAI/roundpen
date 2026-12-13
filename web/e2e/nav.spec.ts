import { expect, test } from '@playwright/test'
import { loginViaApi, skipIfNoLivePassword } from './helpers'

test('images registry lists templates', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/registry')
  await expect(page.getByRole('grid').getByText('code-agent', { exact: true })).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
})

test('settings page loads for admin', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/settings/general')
  await expect(page.getByText('允许公开注册')).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
})

test('nav reaches settings from assistants', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/a')
  await page.getByRole('button', { name: '设置' }).click()
  await expect(page.getByRole('heading', { name: 'Git 个人令牌' })).toBeVisible()
  await page.getByRole('button', { name: '通用' }).click()
  await expect(page).toHaveURL(/\/settings\/general$/)
  await expect(page.getByText('允许公开注册')).toBeVisible()
})
