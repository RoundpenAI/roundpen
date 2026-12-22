import assert from 'node:assert/strict'
import { describe, it } from 'node:test'
import {
  isCredentialChallengePath,
  responseLooksUnauthorized,
  shouldExpireSession,
} from './sessionAuth.ts'

function res(
  status: number,
  contentType = 'application/json',
  type = 'basic',
): { status: number; ok: boolean; type: string; headers: { get(name: string): string | null } } {
  return {
    status,
    ok: status >= 200 && status < 300,
    type,
    headers: {
      get(name: string) {
        return name.toLowerCase() === 'content-type' ? contentType : null
      },
    },
  }
}

describe('session auth loss', () => {
  it('treats login and password 401 as credential checks', () => {
    assert.equal(isCredentialChallengePath('/v1/auth/login'), true)
    assert.equal(isCredentialChallengePath('/app/roundpen/v1/auth/password'), true)
    assert.equal(isCredentialChallengePath('/v1/auth/user'), false)
    assert.equal(shouldExpireSession('/v1/auth/login', res(401)), false)
    assert.equal(shouldExpireSession('/v1/auth/password', res(401)), false)
  })

  it('expires the session on API 401', () => {
    assert.equal(shouldExpireSession('/v1/auth/user', res(401)), true)
    assert.equal(shouldExpireSession('/v1/agent-sessions/s1/events', res(401)), true)
    assert.equal(shouldExpireSession('/v1/auth/user', res(200, 'text/html')), false)
  })

  it('keeps reconnecting on ordinary stream failures', () => {
    assert.equal(responseLooksUnauthorized(res(500)), false)
    assert.equal(responseLooksUnauthorized(res(200, 'text/event-stream')), false)
    assert.equal(shouldExpireSession('/v1/agent-sessions/s1/events', res(503)), false)
  })

  it('treats a gateway login page as a lost session', () => {
    assert.equal(responseLooksUnauthorized(res(200, 'text/html; charset=utf-8')), true)
    assert.equal(responseLooksUnauthorized(res(302, 'text/html')), true)
    assert.equal(
      responseLooksUnauthorized({ ...res(0, 'text/plain'), type: 'opaqueredirect', ok: false }),
      true,
    )
  })
})
