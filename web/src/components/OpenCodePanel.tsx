import { useEffect, useRef, useState } from 'react'
import { agents, type OpenCodeAccount, type OpenCodePreferences, type OpenCodeService } from '../api'
import { configuredModel, serviceOption, systemService } from '../lib/openCode'
import { useT } from '../i18n'

type Props = { executor: string; change: (value: string) => void }

type ServiceProps = Props & { services: OpenCodeService[] }

export function SystemServices({ services, executor, change, disabled }: ServiceProps & { disabled?: boolean }) {
  const t = useT()
  const selected = services.find(s => s.executor === executor)
  if (!services.length && !systemService(executor)) return null
  return <>
    <div className="run-oc-options" role="group" aria-label={t('run.ocServices')}>
      <strong>{t('run.ocServices')}</strong>
      {services.map(service => (
        <button key={service.executor} type="button" className="rp-link" disabled={disabled}
          aria-pressed={executor === service.executor} onClick={() => change(service.executor)}>
          {serviceOption(t, service)}
          {!configuredModel(service.executor) && ' · ' + t(service.vendor === 'opencode-go' ? 'settings.ocShared' : 'settings.ocMetered')}
          {service.effective && ' · ' + t('run.ocDefault')}
        </button>
      ))}
    </div>
    {selected && configuredModel(executor) && <span>{t('run.modelHint')}</span>}
    {selected && !configuredModel(executor) && <span>{t('run.ocSystemHint')} {t(selected.vendor === 'opencode-go' ? 'run.ocSharedHint' : 'run.ocMeteredHint')}</span>}
    {systemService(executor) && !selected && <span role="alert">{t('run.ocUnavailable')}</span>}
  </>
}

export function OpenCodePanel({ executor, change, continueChat, setContinueChat, isolated, services, allowCLI }: ServiceProps & {
  allowCLI: boolean
  isolated: boolean
  continueChat: boolean
  setContinueChat: (value: boolean) => void
}) {
  const t = useT()
  const [expanded, setExpanded] = useState(false)
  const system = systemService(executor)
  const go = executor.startsWith('opencode-go/')
  return (
    <div className="run-external-note">
      <SystemServices services={services} executor={executor} change={change} />
      {allowCLI && <div className="run-oc-options">
        <button className="rp-link" aria-pressed={executor === 'opencode'} onClick={() => change('opencode')}>{t('run.openCode')}</button>
        <button className="rp-link" aria-pressed={go} onClick={() => { if (!go) change('opencode-go/') }}>{services.length ? t('settings.ocPersonalGo') : 'OpenCode Go'}</button>
        <a href="https://opencode.ai/console" target="_blank" rel="noreferrer">{t('run.ocConsole')} ↗</a>
      </div>}
      {go && <GoAccount executor={executor} change={change} />}
      {!system && <p>{isolated && t('run.ocIsolated')} {t('run.openCodeHint')} {t(go ? 'run.ocBilling' : 'run.ocFree')}</p>}
      <label className="run-oc-continue">
        <input type="checkbox" checked={continueChat} onChange={e => setContinueChat(e.target.checked)} />
        {t('run.ocContinue')}
      </label>
      {continueChat && <p>{t('run.ocHistory')}</p>}
      {!system && <details className="run-oc-jobs" onToggle={e => setExpanded(e.currentTarget.open)}>
        <summary>{t('run.ocBackground')}</summary>
        {expanded && <BackgroundSettings executor={executor} />}
      </details>}
    </div>
  )
}

function BackgroundSettings({ executor }: { executor: string }) {
  const t = useT()
  const [prefs, setPrefs] = useState<OpenCodePreferences>()
  const [saved, setSaved] = useState<OpenCodePreferences>()
  const [saving, setSaving] = useState(false)
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    agents.openCodePreferences(undefined, controller.signal)
      .then(p => { setPrefs(p); setSaved(p) })
      .catch(err => { if (!controller.signal.aborted) setError(err.message) })
    return () => controller.abort()
  }, [])
  const save = async () => {
    if (!prefs || saving) return
    setSaving(true)
    setError('')
    setNotice('')
    try {
      setSaved(await agents.openCodePreferences(prefs))
      setNotice(t('run.ocSaved'))
    } catch (err) {
      setError(err instanceof Error ? err.message : t('settings.saveFailed'))
    } finally {
      setSaving(false)
    }
  }
  const changed = prefs?.routine !== saved?.routine || prefs?.worker !== saved?.worker
  return <>
    <p>{t('run.ocScope')}</p>
    {prefs && saved ? <div className="run-oc-options">
      {(['routine', 'worker'] as const).map(kind => {
        const options = new Set(['', 'opencode', saved[kind], prefs[kind], executor])
        options.delete('opencode-go/')
        return <label key={kind}>
          {t(kind === 'routine' ? 'run.ocRoutine' : 'run.ocWorker')}
          <select value={prefs[kind]} disabled={saving} onChange={e => {
            setPrefs({ ...prefs, [kind]: e.target.value })
            setNotice('')
            setError('')
          }}>
            {[...options].map(value => <option key={value} value={value}>
              {!value ? t('run.ocDefault') : value === 'opencode' ? t('run.openCode') : 'Go · ' + value.split('/')[1]}
            </option>)}
          </select>
        </label>
      })}
      <button className="rp-link" disabled={!changed || saving} onClick={save}>{t('run.ocSave')}</button>
    </div> : !error && <span role="status">{t('settings.loading')}</span>}
    {notice && <span role="status">{notice}</span>}
    {error && <span role="alert">{error}</span>}
  </>
}

export function GoAccount({ executor, change }: Props) {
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
