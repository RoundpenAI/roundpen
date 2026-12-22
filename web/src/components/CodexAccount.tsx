import { useEffect, useRef, useState } from 'react'
import { agents } from '../api'
import { useT } from '../i18n'

export function CodexAccount({ onReady }: { onReady: (ready: boolean) => void }) {
  const t = useT()
  const input = useRef<HTMLInputElement>(null)
  const [connected, setConnected] = useState(false)
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')
  const [selected, setSelected] = useState('')
  useEffect(() => {
    const controller = new AbortController()
    agents.codex('GET', undefined, controller.signal)
      .then(result => { if (!controller.signal.aborted) setConnected(result.connected) })
      .catch(err => { if (!controller.signal.aborted) setError(err.message) })
      .finally(() => { if (!controller.signal.aborted) setBusy(false) })
    return () => controller.abort()
  }, [])
  useEffect(() => {
    onReady(connected && !busy)
    return () => onReady(false)
  }, [connected, busy, onReady])

  async function choose(file: File) {
    if (!input.current || busy) return
    input.current.value = ''
    setSelected('')
    setError('')
    setBusy(true)
    try {
      if (file.size > 65536) throw new Error()
      const text = await file.text()
      if (input.current) input.current.value = text.trim()
      setSelected(file.name)
    } catch {
      setError(t('run.codexInvalid'))
    } finally {
      setBusy(false)
    }
  }
  async function update(method: 'PUT' | 'DELETE') {
    if (busy || (method === 'DELETE' && !window.confirm(t('run.codexDisconnect')))) return
    const auth = input.current?.value.trim()
    if (input.current) input.current.value = ''
    setSelected('')
    setBusy(true)
    setError('')
    try {
      setConnected((await agents.codex(method, auth)).connected)
    } catch (err) {
      setError(err instanceof Error ? err.message : t('settings.saveFailed'))
    } finally {
      setBusy(false)
    }
  }

  return <div className="codex-account">
    <p>{connected ? t('run.codexSaved') : t('run.codexImport')}</p>
    <div className="run-oc-options">
      {connected ? <button type="button" className="rp-link" disabled={busy} onClick={() => update('DELETE')}>
        {t('apps.disconnect')}
      </button> : <>
        <input type="password" ref={input} autoComplete="off" spellCheck={false} disabled={busy}
          aria-label={t('run.codexPaste')} placeholder={t('run.codexPaste')} onInput={() => setSelected('')} />
        <label className="rp-link">{selected || t('run.codexFile')}
          <input type="file" accept=".json,application/json" disabled={busy} onChange={event => {
            const file = event.target.files?.[0]
            event.target.value = ''
            if (file) void choose(file)
          }} />
        </label>
        <button type="button" className="rp-link" disabled={busy} onClick={() => update('PUT')}>{t('run.codexBind')}</button>
      </>}
    </div>
    {busy && <span role="status">{t('settings.loading')}</span>}
    {error && <span role="alert">{error}</span>}
    <p>{t('run.codexHint')}</p>
  </div>
}
