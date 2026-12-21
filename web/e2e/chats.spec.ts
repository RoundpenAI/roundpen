import { expect, test } from './fixtures'
import { loginViaApi, skipIfNoLivePassword } from './helpers'

test('assistants create wizard is reachable', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.goto('/a/new')
  await expect(page.getByRole('heading', { name: '手动定制助手' })).toBeVisible()
  await expect(page.getByLabel('名称')).toBeVisible()
})
