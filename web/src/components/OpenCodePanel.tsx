import { useEffect, useRef, useState } from 'react'
import { agents, type OpenCodeAccount } from '../api'
import { useT } from '../i18n'

type Props = { executor: string; change: (value: string) => void }

export function OpenCodePanel({ executor, change }: Props) {
  const t = useT()
  const go = executor.startsWith('opencode-go/')
  return (
    <div className="run-external-note">
      <div className="run-oc-options">
        <button className="rp-link" aria-pressed={!go} onClick={() => change('opencode')}>{t('run.openCode')}</button>
        <button className="rp-link" aria-pressed={go} onClick={() => { if (!go) change('opencode-go/') }}>OpenCode Go</button>
        <a href="https://opencode.ai/console" target="_blank" rel="noreferrer">{t('run.ocConsole')} ↗</a>
      </div>
      {go && <GoAccount executor={executor} change={change} />}
      <p>{t('run.openCodeHint')} {t(go ? 'run.ocBilling' : 'run.ocFree')}</p>
    </div>
  )
}

function GoAccount({ executor, change }: Props) {
  const t = useT()
  const [account, setAccount] = useState<OpenCodeAccount>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(true)
  const key = useRef<HTMLInputElement>(null)
  const model = executor.split('/')[1]
  useEffect(() => {
    const controller = new AbortController()
    agents.openCodeGo('GET', undefined, controller.signal)
      .then(setAccount)
      .catch(err => { if (!controller.signal.aborted) setError(err.message) })
      .finally(() => { if (!controller.signal.aborted) setBusy(false) })
    return () => controller.abort()
  }, [])

  const update = async (method: 'PUT' | 'DELETE') => {
    if (busy || (method === 'DELETE' && !window.confirm(t('run.ocDisconnect')))) return
    setBusy(true)
    setError('')
    const value = key.current?.value.trim()
    if (key.current) key.current.value = ''
    change('opencode-go/')
    try {
      setAccount(await agents.openCodeGo(method, value))
    } catch (err) {
      setError(err instanceof Error ? err.message : t('settings.saveFailed'))
    } finally {
      setBusy(false)
    }
  }
  const usage = account?.usage
  const limited = !!usage && Object.values(usage).some(meter => meter.status === 'rate-limited' || meter.percent >= 100)
  return (
    <>
      {busy && <span role="status">{t('settings.loading')}</span>}
      {error && <span role="alert">{error}</span>}
      <div className="run-oc-options">
        {account?.connected && usage ? <>
          <select value={model} disabled={busy || limited} aria-label={t('run.ocModel')}
            onChange={e => change('opencode-go/' + e.target.value)}>
            <option value="">{t('run.ocModel')}</option>
            {account.models.map(id => <option key={id} value={id}>{id}</option>)}
          </select>
          <span>{t('run.ocUsage')} {usage.rolling.percent}% · {usage.weekly.percent}% · {usage.monthly.percent}%</span>
          {limited && <span role="alert">{t('run.ocLimited')}</span>}
        </> : <>
          <input type="password" ref={key} placeholder={t('run.ocKey')} aria-label={t('run.ocKey')}
            disabled={busy} autoComplete="off" maxLength={512} />
          <button className="rp-link" disabled={busy} onClick={() => update('PUT')}>{t('run.ocBind')}</button>
        </>}
        {(account?.connected || error) && <button className="rp-link" disabled={busy} onClick={() => update('DELETE')}>
          {t('apps.disconnect')}
        </button>}
      </div>
    </>
  )
}
