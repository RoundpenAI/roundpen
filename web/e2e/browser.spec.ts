import { expect, test } from '@playwright/test'
import { live, loginViaApi, skipIfNoLivePassword } from './helpers'

test('browser tasks show service configuration and link to CDP settings', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/browser')
  await expect(page.getByRole('heading', { name: 'Explore & verify' })).toBeVisible()
  if (live) {
    await expect(page.getByText(/Browser service (not )?configured/)).toBeVisible()
    return
  }
  await expect(page.getByText('Browser service not configured')).toBeVisible()
  await page.getByPlaceholder('https://…').fill('https://example.org')
  await expect(page.getByRole('button', { name: 'Start explore' })).toBeDisabled()
  await page.getByRole('link', { name: 'Browser settings' }).click()
  await expect(page).toHaveURL(/settings\/browser$/)
  await expect(page.getByPlaceholder('ws://browserless:3000')).toBeVisible()
})

test('a configured service can submit tasks and surface errors', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.route('**/v1/me/environments', (route) => route.fulfill({
    json: { environments: [{ slot: 'browser', status: 'configured', provider: 'remote' }] },
  }))
  await page.route('**/v1/browser-tasks', (route) => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { tasks: [] } })
    expect(route.request().postDataJSON()).toMatchObject({ kind: 'verify', url: 'https://example.org' })
    return route.fulfill({ status: 403, json: { error: 'Enable browser access' } })
  })
  await page.goto('/browser')
  await expect(page.getByText('Browser service configured')).toBeVisible()
  await page.getByRole('button', { name: 'Verify', exact: true }).click()
  await page.getByPlaceholder('https://…').fill('https://example.org')
  await page.getByRole('button', { name: 'Start verify' }).click()
  await expect(page.getByText('Enable browser access', { exact: true })).toBeVisible()
})
