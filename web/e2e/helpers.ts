import { expect, test, type Page } from '@playwright/test'

export const live = Boolean(process.env.PLAYWRIGHT_BASE_URL)

export const ADMIN = {
  user: process.env.E2E_USER || 'admin',
  password: process.env.E2E_PASSWORD || (live ? '' : 'adminadmin'),
}

export function skipIfNoLivePassword() {
  test.skip(live && !ADMIN.password, 'set E2E_PASSWORD to log into the running make dev admin')
}

export async function loginViaUi(page: Page) {
  await page.goto('/login')
  await page.getByLabel(/^(用户名或邮箱|Username or email)$/).fill(ADMIN.user)
  await page.getByLabel(/^(密码|Password)$/).fill(ADMIN.password)
  await page.getByRole('button', { name: /^(登录|Sign in)$/ }).click()
  await expect(page).toHaveURL(/\/a$/)
}

export async function loginViaApi(page: Page) {
  const res = await page.request.post('/v1/auth/login', {
    data: { user: ADMIN.user, password: ADMIN.password },
  })
  if (!res.ok()) {
    throw new Error(`login: ${res.status()} ${await res.text()}`)
  }
}
