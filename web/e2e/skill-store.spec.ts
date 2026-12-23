import { expect, test } from './fixtures'
import { loginViaApi, skipIfNoLivePassword } from './helpers'

const stockRuntime = {
  panel:'stock', features:['personal'],
  credentials:[{id:'tickflow', name:'TickFlow', register:'https://tickflow.org/auth/register?ref=P87YTB7R96',manage:'https://tickflow.org/dashboard/keys/',help:'仅用于查询行情'}],
}

test('store keeps a sample accessible and switches to the paid skill only after server sync', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  let paid = false
  await page.route('**/v1/me/skill-store', route => route.fulfill({ json: {
    payments: true, version: 12, device: '12345678',
    products: [{
      sku: 'bid', name: '投标自查', category: '办公', summary: '逐项核对', amount: 9900, owned: paid,
      input: '提供材料', report: '对照表', samples: [{ title: '响应时间', detail: '测试条款', label: '缺件' }],
      skills: [{ title: '响应逐项核对' }],
    }],
  }}))
  await page.route('**/v1/admin/skill-store/bid/*', route => {
    paid = route.request().url().endsWith('/status')
    if (!paid) expect(route.request().postDataJSON()).toEqual({ amount: 9900, version: 12 })
    return route.fulfill({ json: {
      state: paid ? 'paid' : 'pending', number: 'test-order', amount: 9900, seller: '模拟商户',
      expires: Math.floor(Date.now() / 1000) + 600, codeUrl: paid ? undefined : 'weixin://test-only',
    }})
  })
  await page.goto('/store')
  await page.getByLabel('搜索技能').fill('响应')
  await page.locator('a[href="/store/bid"]').click()
  await expect(page.getByText('测试条款')).toBeVisible()
  await expect(page.getByRole('link', { name: /TickFlow/ })).toHaveCount(0)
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

test('stock trial isolates search terms, clears old reports and hides stale order QR', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.route('**/v1/me/skill-store', route => route.fulfill({ json: {
    payments: true, version: 3, device: 'test',
    products: [{ sku: 'stock', runtime: stockRuntime, name: '股票研究', amount: 4900, skills: [{ title: '周报' }], owned: false }],
  }}))
  await page.route('**/v1/admin/skill-store/stock/status', route => route.fulfill({ json: {
    state: 'pending', number: 'old', amount: 3900, seller: '模拟商户',
    expires: Math.floor(Date.now() / 1000) + 600, codeUrl: 'weixin://test-only',
  }}))
  await page.route('**/v1/me/skill-store/stock/research', route => {
    expect(route.request().postDataJSON()).toEqual({ query: 'AAPL' })
    return route.fulfill({ json: { report: {
      name: '苹果', code: 'AAPL', market: 'NASDAQ', fetched: '2026-10-12',
      quote: { price: 12, currency: 'USD', time: '2026-10-12', rsi: 72, history: [
        { date: '10-09', close: 11, average: 10 }, { date: '10-12', close: 12, average: 11 },
      ] },
    } } })
  })
  await page.route('**/credentials/tickflow', route=>route.fulfill({json:{bound:false}}))
  await page.goto('/store/stock')
  await page.getByLabel('任务资料').fill('私有资料')
  const invite = 'https://tickflow.org/auth/register?ref=P87YTB7R96'
  await page.context().route(invite, route => route.fulfill({ contentType: 'text/html', body: 'TickFlow' }))
  const opened = page.waitForEvent('popup')
  await page.getByRole('link', { name: '免费注册 TickFlow' }).click()
  const registration = await opened
  await expect(registration).toHaveURL(invite)
  expect(await registration.evaluate(() => [window.opener === null, document.referrer])).toEqual([true, ''])
  await registration.close()
  await expect(page.getByLabel('任务资料')).toHaveValue('私有资料')
  await page.getByRole('button', { name: '美股 · 苹果' }).click()
  await expect(page.locator('.stock-chart svg')).toBeVisible()
  await expect(page.getByText(/RSI 处于较高区间/)).toBeVisible()
  await expect(page.getByText(/财务数据暂缺/)).toBeVisible()
  await expect(page.getByRole('button', { name: '生成解读草稿' })).toBeVisible()
  await page.getByLabel('股票代码或公司简称').fill('00700')
  await expect(page.locator('.stock-chart')).toHaveCount(0)
  await expect(page.getByRole('button', { name: '生成解读草稿' })).toHaveCount(0)
  await page.getByRole('button', { name: '查询订单与恢复购买' }).click()
  await expect(page.getByText(/原订单金额与现价不同/)).toBeVisible()
  await expect(page.getByAltText('微信支付二维码')).toHaveCount(0)
  await expect(page.getByRole('button', { name: /微信支付/ })).toHaveCount(0)
})

test('personal watch requires consent, pins a chat and keeps notes local', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.setViewportSize({ width: 375, height: 840 })
  await page.route('**/v1/me/skill-store', route => route.fulfill({ json: {
    version: 3, payments: true,
    products: [{ sku: 'stock', runtime: {...stockRuntime,features:['personal','watch']}, name: '股票研究', amount: 4900, skills: [{ title: '周报' }], owned: true }],
  }}))
  let saves = 0
  await page.route('**/v1/me/skill-store/stock/watches', route => {
    if (route.request().method() === 'GET') {
      return route.fulfill({ json: {
        items: saves ? [{ code: '00700', name:'腾讯控股', checked: '2026-10-09T08:00:00Z', above:105, reason:'研究备注' }] : [],
        destinations:[{id:'chat1',label:'飞书 · 测试助手'}], push:false,
      } })
    }
    expect(route.request().postDataJSON()).toMatchObject({ action:'save', consent:true, destination:'chat1', above:105, reason:'研究备注', push:false })
    saves++
    return route.fulfill({ json:{ok:true} })
  })
  await page.route('**/v1/me/skill-store/stock/research', route => {
    expect(route.request().postDataJSON()).toEqual({query:'00700'})
    return route.fulfill({json:{report:{
      code:'00700', market:'港股', name:'腾讯控股', quote:{time:'2026-10-12',price:110,currency:'HKD',ma20:101,history:[
        { date:'10-09', close:99, average:100 }, { date:'10-12',close:110,average:101 },
      ]},
    }}})
  })
  await page.route('**/credentials/tickflow', route=>route.fulfill({json:{bound:false}}))
  await page.goto('/store/stock')
  await expect(page.getByRole('link', { name: '免费注册 TickFlow' })).toBeVisible()
  await page.getByRole('button',{name:'港股 · 腾讯控股'}).click()
  await page.getByLabel('涨至').fill('105')
  await page.getByLabel('关注原因').fill('研究备注')
  await expect(page.getByText(/有 1 天符合条件/)).toBeVisible()
  const start = page.getByRole('button',{name:'确认开启跟踪'})
  await expect(start).toBeDisabled()
  await page.getByLabel('我同意按上述设置').check()
  await page.getByLabel('会话通知').selectOption('chat1')
  await expect(start).toBeDisabled()
  await expect(page.getByText(/群成员都能看到/)).toBeVisible()
  expect(saves).toBe(0)
  await page.getByLabel('我同意按上述设置').check()
  await start.click()
  await expect(page.getByText('00700 已开启跟踪')).toBeVisible()
  await expect(page.locator('.watch-item')).toContainText('研究备注')
  expect(saves).toBe(1)
  expect(await page.evaluate(()=>document.querySelector('.skill-store')!.scrollWidth<=document.querySelector('.skill-store')!.clientWidth)).toBeTruthy()
})

test('trial chat keeps the personal credential outside the message and draft', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  await page.route('**/v1/assistants', route => route.fulfill({json:{assistants:[{
    id:'as-seed', kind:'system', name:'系统助手', status:'active',
  }]}}))
  await page.route('**/v1/me/skill-store', route => route.fulfill({json:{
    version:5, products:[{sku:'stock', name:'股票研究', amount:4900, runtime:stockRuntime, owned:false,
      skills:[{title:'周报'}], fields:[{label:'研究周期',hint:'例如近一年'}]}],
  }}))
  await page.route('**/stock/draft/trial', route => route.fulfill({json:{title:'试做',prompt:'任务\n'}}))
  const fake = 'synthetic-credential-sample'
  const leaks:string[] = []
  page.on('request', req => {
    if (req.url().includes(fake) || (!req.url().endsWith('/credentials/tickflow') && req.postData()?.includes(fake))) leaks.push(req.method())
  })
  let bound = false
  await page.route('**/credentials/tickflow', route => {
    const req = route.request()
    if (req.method() !== 'GET') {
      expect(req.headers()['x-skill-credential']).toBe('1')
      bound = req.method() === 'PUT'
      if (bound) expect(req.postDataJSON()).toEqual({key:fake})
    }
    return route.fulfill({json:{bound}})
  })
  await page.goto('/store/stock')
  await page.getByLabel('研究周期').fill('最近三年')
  await page.getByRole('button',{name:'生成解读草稿'}).click()
  const composer = page.locator('.run-composer textarea')
  await expect(composer).toHaveValue(/研究周期：最近三年/)
  const original = await composer.inputValue()
  await page.locator('.chat-skill-tools summary').click()
  await page.getByRole('button',{name:'绑定 API Key'}).click()
  const input = page.getByLabel('TickFlow API Key')
  await expect(input).toHaveAttribute('type','password')
  await input.fill(fake)
  await input.press('Enter')
  await expect(page.getByText('已绑定 · 仅本人')).toBeVisible()
  await expect(input).toHaveCount(0)
  expect(await page.evaluate(()=>JSON.stringify([localStorage,sessionStorage,document.body.innerText]))).not.toContain(fake)
  await expect(composer).toHaveValue(original)
  page.once('dialog', d => d.accept())
  await page.getByRole('button',{name:'解绑'}).click()
  await expect(page.getByText('可选 · 未绑定')).toBeVisible()
  expect(leaks).toEqual([])
})

test('store records visible cards once and only explicit template actions', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  let enabled = true
  const events: unknown[] = []
  await page.route('**/v1/me/skill-store', route => route.fulfill({ json: {
    analyticsAvailable: true, analytics: enabled, version: 9, payments: false,
    products: [{ sku: 'event', name: '活动', category: '测试', amount: 0, owned: true,
      skills: [{ title: '方案' }, { title: '评审' }] }],
  } }))
  await page.route('**/v1/me/skill-metrics', route => {
    const e = route.request().postDataJSON()
    if ('enabled' in e) enabled = e.enabled
    else events.push(e)
    return route.fulfill({ status: 204 })
  })
  await page.goto('/store')
  await expect.poll(() => events).toEqual([{ kind: 'view', sku: 'event', version: 9 }])
  await page.getByLabel('搜索技能').fill('活动')
  await page.getByRole('link', { name: /活动/ }).click()
  await page.getByLabel('任务资料').fill('private-text')
  await page.getByRole('button', { name: '评审', exact: true }).click()
  await expect.poll(() => events.length).toBe(5)
  expect(events).toContainEqual({ kind: 'click', sku: 'event', version: 9, index: 1 })
  expect(JSON.stringify(events)).not.toContain('private-text')
  await page.getByLabel('参与 Roundpen 使用统计').click()
  await expect(page.getByLabel('参与 Roundpen 使用统计')).not.toBeChecked()
  await page.getByRole('button', { name: '方案', exact: true }).click()
  await page.goto('/store')
  await expect(page.getByLabel('参与 Roundpen 使用统计')).not.toBeChecked()
  expect(events).toHaveLength(5)
})

test('product visits send only module names and share the existing opt-out with profile settings', async ({ page }) => {
  skipIfNoLivePassword()
  await loginViaApi(page)
  let enabled = true
  const events: unknown[] = []
  await page.route('**/v1/me/product-metrics', route => {
    if (route.request().method() === 'GET') return route.fulfill({ json: { analyticsAvailable: true, analytics: enabled } })
    expect(route.request().headers()['x-product-metrics']).toBe('1')
    events.push(route.request().postDataJSON())
    return route.fulfill({ status: 204 })
  })
  await page.route('**/v1/me/skill-metrics', route => {
    enabled = route.request().postDataJSON().enabled
    return route.fulfill({ status: 204 })
  })
  await page.goto('/runs?q=private-search')
  await expect.poll(() => events).toEqual([{ module: 'history' }])
  await page.getByRole('button', { name: '待处理', exact: true }).first().click()
  await expect.poll(() => events.length).toBe(2)
  await page.goto('/settings/profile')
  const option = page.getByLabel('参与 Roundpen 使用统计')
  await expect(option).toBeChecked()
  await option.click()
  await expect(option).not.toBeChecked()
  await page.goto('/settings/profile')
  await expect(option).not.toBeChecked()
  expect(events).toEqual([{ module: 'history' }, { module: 'approvals' }, { module: 'settings' }])
})
