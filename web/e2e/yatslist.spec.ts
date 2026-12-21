import { expect, test } from './fixtures'
import { loginViaApi, skipIfNoLivePassword } from './helpers'

for (const owned of [false, true]) {
  test('Yat’s List free event access and opt-in alerts, owned=' + owned, async ({ page }) => {
    skipIfNoLivePassword()
    await loginViaApi(page)
    const base = '**/v1/me/skill-store'
    await page.route(base, (r) =>
      r.fulfill({
        json: {
          version: 3,
          payments: true,
          products: [
            {
              name: 'Yat’s List 活动雷达',
              sku: 'yatslist',
              runtime: { panel: 'yatslist' },
              amount: 990,
              owned,
              skills: [{ title: '日程' }],
            },
          ],
        },
      }),
    )
    const now = '2027-02-01T01:00:00Z'
    await page.route(base + '/yatslist/events', (r) =>
      r.fulfill({
        json: {
          now,
          synced: now,
          attribution: "Yat's List",
          events: [
            {
              id: '1',
              group: 'hackathons',
              title: '创新赛',
              area: '线上',
              deadline: '2027-02-02',
              cutoff: Date.parse(now) / 1000 + 5000,
              prize: '测试奖金',
              categories: ['艺术'],
              link: 'https://yatslist.com/h/1',
              url: 'https://example.org/join',
            },
            {
              id: '2',
              group: 'sz',
              title: '分享会',
              start: '2027-02-04',
              area: '深圳',
              link: 'https://yatslist.com/e/2',
              url: 'https://example.org/join2',
            },
          ],
        },
      }),
    )
    let saves = 0
    await page.route(base + '/yatslist/subscription', (r) => {
      const req = r.request()
      if (req.method() === 'GET')
        return r.fulfill({
          json: {
            enabled: owned,
            subscription: {
              active: !!saves,
              groups: owned ? ['sz', 'hk', 'hackathons'] : null,
              batch: owned ? ['1'] : [],
              sent: now,
            },
            destinations: [{ id: 'a', label: '飞书' }],
          },
        })
      expect(req.headers()['x-skill-tracking']).toBe('1')
      expect(req.postDataJSON()).toMatchObject({
        action: 'save',
        groups: ['sz', 'hk', 'hackathons'],
        consent: true,
        destination: 'a',
      })
      saves++
      return r.fulfill({ json: { ok: true } })
    })
    await page.goto('/store/yatslist')
    await expect(page.locator('.yat article')).toHaveCount(2)
    await page.getByLabel('搜索活动').fill('艺术')
    await expect(page.locator('.yat article')).toHaveCount(1)
    await expect(page.locator('.yat article h3 a')).toHaveAttribute('href', 'https://yatslist.com/h/1')
    await expect(page.getByText(/官方报名/)).toHaveAttribute('href', 'https://example.org/join')
    await expect(page.locator('.yat article')).toContainText('时刻未提供')
    await page.locator('.yat-prefs > summary').click()
    const start = page.getByRole('button', { name: '开启每日提醒' })
    if (owned) {
      await expect(start).toBeDisabled()
      await page.getByLabel(/我同意 NAS/).check()
      await page.getByLabel('接收方式').selectOption('a')
      await expect(start).toBeDisabled()
      await page.getByLabel(/我同意 NAS/).check()
      await start.click()
      await expect(page.getByText(/已保存，从下一个/)).toBeVisible()
      await page.getByRole('button', { name: /查看上次提醒/ }).click()
      await page.getByText('查看每场一行的提醒清单').click()
      await expect(page.getByLabel('提醒清单')).toHaveValue(/测试奖金.*https:\/\/example.org\/join/)
    } else {
      await expect(start).toHaveCount(0)
      await expect(page.getByRole('button', { name: '微信支付 ¥9.9' })).toBeVisible()
    }
    expect(saves).toBe(owned ? 1 : 0)
  })
}
