import { expect, test } from './fixtures'
import { loginViaApi, skipIfNoLivePassword } from './helpers'
import { analyze, profiles } from '../src/skills/tracker/analysis'

test('local work sheets keep source boundaries, dates, missing figures and duplicate leads', () => {
  expect(analyze('video', profiles.video.sample)).toMatchObject([
    { status: '13 秒 · 提问' },
    { status: '14 秒 · 叙述' },
  ])
  expect(analyze('bid', '投标截止 2028年2月29日 14:30')[0].due).toBe('2028-02-29T14:30')
  expect(analyze('bid', '投标截止 2027年2月29日')[0].due).toBeUndefined()
  expect(analyze('office', '东区\t0\t20\t2026-02-01')[0].detail).toContain('达成率 0.0%')
  expect(analyze('office', '东区,,20,2026-02-01')[0].status).toBe('待补报')
  expect(analyze('insurance', 'A1,2032-03-01,寿险,200')[0].due).toBe('2032-03-01T09:00')
  expect(analyze('sales', profiles.sales.sample).filter((x) => x.detail.includes('重复代号'))).toHaveLength(2)
  expect(analyze('sales', 'A3,2030-03-01,"新,品",确认')[0].detail).toContain('新,品')
})

for (const sku of Object.keys(profiles)) {
  test('source, file analysis and entitlement on mobile ' + sku, async ({ page }) => {
    skipIfNoLivePassword()
    await loginViaApi(page)
    await page.setViewportSize({ width: 375, height: 830 })
    const owned = sku === 'bid'
    await page.route('**/v1/me/skill-store', (r) =>
      r.fulfill({
        json: {
          products: [
            {
              sku,
              name: 'test',
              amount: 4900,
              owned,
              preview: !owned,
              skills: [{ title: '业务分析' }],
              runtime: { panel: 'tracker' },
            },
          ],
          payments: false,
          version: 1,
        },
      }),
    )
    let saves = 0
    const leaks: string[] = []
    page.on('request', (r) => {
      if ((r.postData() ?? '').includes('only-in-tab') || r.url().includes('only-in-tab')) leaks.push(r.method())
    })
    await page.route('**/' + sku + '/tracking', (route) => {
      const req = route.request()
      if (req.method() === 'GET')
        return route.fulfill({
          json: { enabled: owned, rules: [], destinations: [{ id: 'chat', label: '飞书' }] },
        })
      expect(req.headers()['x-skill-tracking']).toBe('1')
      expect(req.postDataJSON()).toMatchObject({
        action: 'add',
        label: 'X42',
        kind: 'keyword',
        consent: true,
        destination: 'chat',
      })
      saves++
      return route.fulfill({ json: { ok: true } })
    })
    await page.route('**/' + sku + '/sources', (route) =>
      route.fulfill({
        json: {
          fetched: '2026-12-21T10:20:00Z',
          name: '测试数据源',
          url: 'https://example.invalid/',
          items: [{ title: '[X42] 测试条目', date: '2026-12-21', url: 'https://example.invalid/item' }],
        },
      }),
    )
    await page.goto('/store/' + sku)
    await page.getByRole('button', { name: profiles[sku].lookup }).click()
    await expect(page.getByText('[X42] 测试条目', { exact: false })).toBeVisible()
    await page.getByRole('button', { name: '选入草稿' }).click()
    await page
      .locator('.tr-file input')
      .setInputFiles({
        name: 'demo.txt',
        mimeType: 'text/plain',
        buffer: Buffer.from(profiles[sku].sample + ' only-in-tab'),
      })
    await expect(page.locator('.tr-scroll article').first()).toBeVisible()
    await expect(page.getByText('草稿已选 1 项', { exact: false })).toBeVisible()
    if (owned) {
      await page.getByRole('button', { name: '跟踪项目' }).click()
      const save = page.getByRole('button', { name: '确认开启跟踪' })
      await expect(save).toBeDisabled()
      await page.getByLabel('我同意按以上条件').check()
      await page.getByLabel('通知渠道').selectOption('chat')
      await expect(save).toBeDisabled()
      await page.getByLabel('我同意按以上条件').check()
      await save.click()
      await expect(page.getByText(/已开启跟踪/)).toBeVisible()
    } else {
      await page.getByRole('button', { name: '设置提醒', exact: true }).first().click()
      await expect(page.getByLabel('约定时间（北京时间）')).toBeVisible()
      await expect(page.getByRole('button', { name: '确认开启跟踪' })).toHaveCount(0)
    }
    expect(saves).toBe(owned ? 1 : 0)
    expect(leaks).toEqual([])
    expect(await page.locator('.tracker').evaluate((el) => el.scrollWidth <= el.clientWidth)).toBeTruthy()
  })
}
