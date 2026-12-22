import { useEffect, useState } from 'react'
import { Button } from '@douyinfe/semi-ui-19'
import { agents, type OpenCodeService } from '../api'
import { useT } from '../i18n'
import { openCodeLabel, systemService } from '../lib/openCode'
import { CodexAccount } from './CodexAccount'
import { GoAccount, SystemServices } from './OpenCodePanel'

type Props = { suggestFree?: boolean; onSaved?: (executor: string) => void }

// The guest client runs in the user's agent. It is never an API gateway
// credential, even when the picker is opened from the administrator's page.
export function OpenCodeChatSettings({ suggestFree, onSaved }: Props) {
  const t = useT()
  const [saved, setSaved] = useState<string>()
  const [services, setServices] = useState<OpenCodeService[]>([])
  const [choice, setChoice] = useState<string>()
  const [saving, setSaving] = useState(false)
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    agents.openCodeChat(undefined, controller.signal)
      .then(({ executor, services }) => { setSaved(executor); setServices(services ?? []) })
      .catch(err => { if (!controller.signal.aborted) setError(err.message) })
    return () => controller.abort()
  }, [])

  const executor = choice ?? (suggestFree ? 'opencode' : saved ?? '')
  const [codexReady, setCodexReady] = useState(false)
  const codex = executor === 'codex'
  const go = executor.startsWith('opencode-go/')
  const change = (value: string) => {
    setChoice(value)
    setError('')
    setNotice('')
  }
  const save = async () => {
    setSaving(true)
    setError('')
    try {
      const result = await agents.openCodeChat(executor)
      setSaved(result.executor)
      setServices(result.services ?? [])
      setNotice(t('settings.saved'))
      onSaved?.(result.executor)
    } catch (err) {
      setError(err instanceof Error ? err.message : t('settings.saveFailed'))
    } finally {
      setSaving(false)
    }
  }

  return (
    <div className="settings-slot" role="group" aria-label={t('settings.ocChat')}>
      {!suggestFree && <strong>{t('settings.ocChat')}</strong>}
      <span className="settings-account">{t('settings.ocScope')}</span>
      {saved === undefined ? !error && <span role="status">{t('settings.loading')}</span> : <>
        <div>
          {t('settings.ocCurrent')} · <strong>{openCodeLabel(t, saved)}</strong>
        </div>
        <div className="settings-actions">
          {['', 'opencode', 'opencode-go/', 'codex'].map(value => {
            const active = value === 'opencode-go/' ? go : value === executor
            return <Button key={value} aria-pressed={active} disabled={saving}
              theme={active ? 'light' : 'borderless'} type={active ? 'primary' : 'tertiary'}
              onClick={() => change(value === 'opencode-go/' && saved.startsWith(value) ? saved : value)}>
              {value === 'codex' ? 'Codex' : !value ? t('run.ocDefault') : value === 'opencode' ? t('run.openCode') : t('settings.ocPersonalGo')}
            </Button>
          })}
        </div>
        <SystemServices services={services} executor={executor} change={change} disabled={saving} />
        {codex && <CodexAccount onReady={setCodexReady} />}
        {go && <GoAccount executor={executor} change={change} />}
        {executor && !codex && !systemService(executor) && <>
          <span>{t(go ? 'run.ocBilling' : 'settings.ocGuest')}</span>
          <span className="settings-account">{t('run.openCodeHint')}</span>
        </>}
        <div className="settings-actions">
          <Button theme="solid" loading={saving} disabled={saving || (codex && !codexReady) || saved === executor || executor === 'opencode-go/'
            || (systemService(executor) && !services.some(s => s.executor === executor))}
            onClick={save}>{t('settings.ocSaveChat')}</Button>
          {notice && <span role="status" className="settings-status">{notice}</span>}
        </div>
      </>}
      {error && <span role="alert" className="settings-failure">{error}</span>}
    </div>
  )
}
