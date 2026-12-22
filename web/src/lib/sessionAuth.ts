/** Paths whose 401 means a credential check failed, not a lost login session. */
const CREDENTIAL_CHALLENGE_SUFFIXES = [
  '/v1/auth/login',
  '/v1/auth/register',
  '/v1/auth/password',
]

export function apiPathOf(pathOrUrl: string): string {
  const raw = pathOrUrl.trim()
  if (!raw) return ''
  try {
    if (/^https?:\/\//i.test(raw)) return new URL(raw).pathname
  } catch {
    /* fall through */
  }
  const q = raw.indexOf('?')
  return q >= 0 ? raw.slice(0, q) : raw
}

export function isCredentialChallengePath(pathOrUrl: string): boolean {
  const path = apiPathOf(pathOrUrl)
  return CREDENTIAL_CHALLENGE_SUFFIXES.some((suffix) => path === suffix || path.endsWith(suffix))
}

type AuthResponse = {
  status: number
  ok: boolean
  type?: string
  headers: { get(name: string): string | null }
}

/**
 * True when the response means the browser login is gone.
 * HTML or a redirect on an API/SSE call is treated as a gateway login page.
 */
export function responseLooksUnauthorized(res: AuthResponse): boolean {
  if (res.status === 401) return true
  if (res.type === 'opaqueredirect') return true
  if (res.status >= 300 && res.status < 400) return true
  const ct = (res.headers.get('Content-Type') ?? '').toLowerCase()
  return res.ok && ct.includes('text/html')
}

/** JSON API 401 means the login session is gone, except credential-check endpoints. */
export function shouldExpireSession(pathOrUrl: string, res: AuthResponse): boolean {
  if (isCredentialChallengePath(pathOrUrl)) return false
  return res.status === 401
}
