import { expect, test } from './fixtures'
import { loginViaApi, skipIfNoLivePassword } from './helpers'

test('store keeps a sample accessible and switches to the paid skill only after server sync', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  let paid = false
  await page.route('**/v1/me/skill-store', route => route.fulfill({ json: {
    payments: true, device: '12345678',
    products: [{
      sku: 'bid', name: '投标自查', category: '办公', summary: '逐项核对', amount: 9900, owned: paid,
      input: '提供材料', report: '对照表', samples: [{ title: '响应时间', detail: '测试条款', label: '缺件' }],
      skills: [{ title: '响应逐项核对' }],
    }],
  }}))
  await page.route('**/v1/admin/skill-store/bid/*', route => {
    paid = route.request().url().endsWith('/status')
    return route.fulfill({ json: {
      state: paid ? 'paid' : 'pending', number: 'test-order', amount: 9900, seller: '模拟商户',
      expires: Math.floor(Date.now() / 1000) + 600, codeUrl: paid ? undefined : 'weixin://test-only',
    }})
  })
  await page.goto('/store')
  await page.getByLabel('搜索技能').fill('响应')
  await page.locator('a[href="/store/bid"]').click()
  await expect(page.getByText('测试条款')).toBeVisible()
  await page.getByLabel('任务资料').fill('测试材料')
  await page.getByRole('button', { name: '微信支付 ¥99' }).click()
  await expect(page.getByAltText('微信支付二维码')).toBeVisible()
  await expect(page.getByText('本机已购')).toHaveCount(0)
  await page.getByRole('button', { name: '查询支付结果' }).click()
  await expect(page.getByText('本机已购')).toBeVisible()
  await expect(page.getByLabel('任务资料')).toHaveValue('测试材料')
  await expect(page.getByAltText('微信支付二维码')).toHaveCount(0)
  await expect(page.getByRole('button', { name: '使用「响应逐项核对」' })).toBeEnabled()
})
