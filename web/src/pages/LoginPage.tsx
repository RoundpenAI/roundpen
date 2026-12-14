import { useEffect, useState, type FormEvent } from 'react'
import { Navigate, useLocation, useNavigate } from 'react-router-dom'
import { Banner, Input } from '@douyinfe/semi-ui-19'
import { auth as authApi } from '../api'
import { isFnOSApp } from '../api/client'
import { doLogin, useAuth } from '../auth'
import { useT, type MessageKey } from '../i18n'
import { publicAsset } from '../lib/publicAsset'
import { UiChromeStrip } from '../components/UiChromeStrip'

// The OAuth callback bounces back here with ?oauth_error=<code>.
const OAUTH_ERROR_KEYS: Record<string, MessageKey> = {
  denied: 'login.oauth.denied',
  state: 'login.oauth.state',
  session: 'login.oauth.session',
  registration_disabled: 'login.oauth.registrationDisabled',
  already_linked: 'login.oauth.alreadyLinked',
  provider: 'login.oauth.provider',
  failed: 'login.oauth.failed',
}

export function LoginPage() {
  const t = useT()
  const auth = useAuth()
  const navigate = useNavigate()
  const location = useLocation()
  const from =
    (location.state as { from?: string } | null)?.from &&
    (location.state as { from: string }).from !== '/login'
      ? (location.state as { from: string }).from
      : '/'

  const [user, setUser] = useState('admin')
  const [password, setPassword] = useState('')
  const [errorKey, setErrorKey] = useState<MessageKey | null>(() => {
    const code = new URLSearchParams(location.search).get('oauth_error')
    if (!code) return null
    return OAUTH_ERROR_KEYS[code] ?? OAUTH_ERROR_KEYS.failed
  })
  const [errorRaw, setErrorRaw] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [fnosGateway, setFnosGateway] = useState(isFnOSApp())
  const [appVersion, setAppVersion] = useState('')

  useEffect(() => {
    let alive = true
    authApi
      .bootstrapHint()
      .then((hint) => {
        if (!alive) return
        if (hint.version) setAppVersion(hint.version)
        if (hint.authMode === 'fnos-gateway') setFnosGateway(true)
      })
      .catch(() => {
        /* hint is optional metadata */
      })
    return () => {
      alive = false
    }
  }, [])

  if (auth.status === 'ok') {
    return <Navigate to={from} replace />
  }

  async function onSubmit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setErrorKey(null)
    setErrorRaw(null)
    try {
      await doLogin(user, password)
      navigate(from, { replace: true })
    } catch (err) {
      setErrorRaw(err instanceof Error ? err.message : t('login.failed'))
    } finally {
      setBusy(false)
    }
  }

  const errorText = errorKey ? t(errorKey) : errorRaw

  return (
    <div className="rp-login" style={{ position: 'relative' }}>
      <div
        style={{
          position: 'absolute',
          top: 'max(16px, env(safe-area-inset-top, 0px))',
          right: 'max(16px, env(safe-area-inset-right, 0px))',
          display: 'flex',
          alignItems: 'center',
          gap: 8,
        }}
      >
        <UiChromeStrip compact feedbackPage={false} />
      </div>
      <div className="rp-login-form">
        <img className="login-stack" src={publicAsset('run-stack.svg')} alt="" />
        <h1>
          <img src={publicAsset('favicon.svg')} width="32" height="32" alt="" />
          Roundpen
        </h1>
        <p>
          {t('login.tagline')}
          {appVersion ? (
            <>
              <br />
              <span
                style={{
                  fontFamily: 'var(--mono)',
                  fontSize: 12,
                  opacity: 0.85,
                }}
              >
                {t('nav.version', { version: appVersion })}
              </span>
            </>
          ) : null}
        </p>
        {fnosGateway && (
          <Banner
            fullMode={false}
            type="info"
            closeIcon={null}
            style={{ marginBottom: 8 }}
            description={t('login.fnosDirectHint')}
          />
        )}
        <form onSubmit={(e) => void onSubmit(e)}>
          <label htmlFor="login-user">{t('login.userLabel')}</label>
          <Input
            id="login-user"
            size="large"
            value={user}
            onChange={setUser}
            required
            autoComplete="username"
            autoCapitalize="none"
            autoCorrect="off"
          />
          <label htmlFor="login-password">{t('login.passwordLabel')}</label>
          <Input
            id="login-password"
            size="large"
            mode="password"
            value={password}
            onChange={setPassword}
            autoComplete="current-password"
            required
          />
          {errorText && (
            <div role="alert">
              <Banner
                fullMode={false}
                type="danger"
                description={errorText}
                closeIcon={null}
              />
            </div>
          )}
          <button className="rp-primary" type="submit" disabled={busy}>
            {t('login.submit')}
            {busy ? '…' : ''}
          </button>
        </form>
      </div>
    </div>
  )
}
