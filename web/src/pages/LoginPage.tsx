import { useState, type FormEvent } from 'react'
import { Navigate, useLocation, useNavigate } from 'react-router-dom'
import { useT } from '../i18n'
import { Banner, Input } from '@douyinfe/semi-ui-19'
import { doLogin, useAuth } from '../auth'

export function LoginPage() {
  const auth = useAuth()
  const t = useT()
  const navigate = useNavigate()
  const location = useLocation()
  const from =
    (location.state as { from?: string } | null)?.from &&
    (location.state as { from: string }).from !== '/login'
      ? (location.state as { from: string }).from
      : '/'

  const [user, setUser] = useState('admin')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  if (auth.status === 'ok') {
    return <Navigate to={from} replace />
  }

  async function onSubmit(e: FormEvent) {
    e.preventDefault()
    setBusy(true)
    setError(null)
    try {
      await doLogin(user, password)
      navigate(from, { replace: true })
    } catch (err) {
      setError(err instanceof Error ? err.message : 'login failed')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="rp-login">
      <div className="rp-login-form">
        <img className="login-stack" src="/run-stack.svg" alt="" />
        <h1><img src="/favicon.svg" width="32" height="32" alt="" />Roundpen</h1>
        <p>{t('login.tagline')}</p>
        <form onSubmit={e => void onSubmit(e)}>
          <label htmlFor="login-user">{t('login.user')}</label>
          <Input id="login-user" size="large" value={user} onChange={setUser} required
            autoComplete="username" autoCapitalize="none" autoCorrect="off" />
          <label htmlFor="login-password">{t('login.password')}</label>
          <Input id="login-password" size="large" mode="password" value={password}
            onChange={setPassword} autoComplete="current-password" required />
          {error && <div role="alert">
            <Banner fullMode={false} type="danger" description={error} closeIcon={null} />
          </div>}
          <button className="rp-primary" type="submit" disabled={busy}>
            {t('login.submit')}{busy ? '…' : ''}
          </button>
        </form>
      </div>
    </div>
  )
}
