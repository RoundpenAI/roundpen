import { expect, test } from '@playwright/test'
import { loginViaUi, skipIfNoLivePassword } from './helpers'

test('login page renders', async ({ page }) => {
  await page.goto('/login')
  await expect(page.getByRole('heading', { name: 'Roundpen' })).toBeVisible()
  await expect(page.getByRole('button', { name: /^(登录|Sign in)$/ })).toBeVisible()
})

test('login failure surfaces API error field', async ({ page }) => {
  await page.goto('/login')
  await page.getByLabel(/^(密码|Password)$/).fill('wrong-password')
  await page.getByRole('button', { name: /^(登录|Sign in)$/ }).click()
  await expect(page.getByRole('alert').getByText('invalid user or password', { exact: true })).toBeVisible()
})

test('successful login reaches assistants', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaUi(page)
  await expect(page.getByText('新建助手').first()).toBeVisible({ timeout: 30_000 })
})
