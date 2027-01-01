import { expect, test } from './fixtures'
import { hasSmokeHooks, live, loginViaApi, resetSmoke, skipIfNoLivePassword } from './helpers'

test.describe.configure({ mode: 'serial' })

test('browser start / resume is idempotent in the UI', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await resetSmoke(page)
  await page.goto('/browser')
  await expect(page.getByRole('heading', { name: 'Browser' })).toBeVisible()
  await expect(page.getByRole('heading', { name: 'Explore & verify' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Start explore' })).toBeVisible()
  if (!live) {
    await expect(page.locator('dt', { hasText: 'Status' }).locator('+ dd')).toHaveText('absent')
  }

  await page.getByRole('button', { name: 'Start / resume' }).click()
  await expect(page.locator('dt', { hasText: 'Status' }).locator('+ dd')).toHaveText('running', {
    timeout: live ? 120_000 : 10_000,
  })
  await expect(page.getByRole('alert')).toHaveCount(0)

  await page.getByRole('button', { name: 'Start / resume' }).click()
  await expect(page.locator('dt', { hasText: 'Status' }).locator('+ dd')).toHaveText('running', {
    timeout: live ? 120_000 : 10_000,
  })
  await expect(page.getByRole('alert')).toHaveCount(0)
})

test('browser start surfaces {error} from the API', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  test.skip(!(await hasSmokeHooks(page)), 'ensure-error hook is only on uismoke-api')
  await page.request.put('/v1/test/ensure-error', {
    data: { error: 'conflict: sandbox name already exists' },
  })
  await page.goto('/browser')
  await page.getByRole('button', { name: 'Start / resume' }).click()
  await expect(page.getByRole('alert').first()).toContainText(
    'conflict: sandbox name already exists',
  )
  await page.request.put('/v1/test/ensure-error', { data: { error: '' } })
})

test('browser page exposes the live view entry', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/browser')
  await expect(page.getByRole('button', { name: 'Open live view' })).toBeVisible()
})

test('browser live view shows the agent session inline without starting a debugger', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  const opened: string[] = []
  page.on('popup', p => opened.push(p.url()))
  await page.route('**/v1/me/environments/browser/agent-session', route =>
    route.fulfill({ json: { sessionId: 'current' } }))
  const path = '**/v1/agent-sessions/current/browser'
  await page.route(path, route => route.fulfill({ json: { sessionId: 'current', pageId: 'existing',
    hubId: 'browser-alice', url: 'https://example.test/live', width: 1280, height: 800, attached: true, takeover: false } }))
  await page.route(path + '/screenshot?pageId=existing*', route => route.fulfill({
    contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="1280" height="800"/>',
  }))
  await page.goto('/browser')
  await page.getByRole('button', { name: 'Open live view' }).click()
  await expect(page.getByRole('img', { name: 'Agent browser' })).toBeVisible()
  await expect(page.locator('.agent-browser-panel')).toContainText('https://example.test/live')
  expect(opened).toEqual([])
})
