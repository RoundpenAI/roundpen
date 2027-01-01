import { useEffect, useRef, useState } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { IconArrowUpRight, IconCopy, IconRefresh } from '@douyinfe/semi-icons'
import { Toast } from '@douyinfe/semi-ui-19'
import { api, apiUrl, type Project } from '../api'
import { useT } from '../i18n'

type ReleaseField = { name: string; required: boolean }
type Hosting = { repoPath?: string; directory?: string; script: boolean; variables?: ReleaseField[]; tools?: string[] }

function editable(name: string) {
  return /_(HOST|PORT|URL|DOMAIN|DIR)$/.test(name) && !/(SECRET|PASSWORD|KEY|TOKEN|CREDENTIAL)/.test(name)
}

// Only remember non-secret connection details when the owner requests it.
function rememberable(name: string, value: string) {
  if (!editable(name)) return false
  if (name.endsWith('_PORT')) return /^\d{1,5}$/.test(value) && Number(value) > 0 && Number(value) < 65536
  if (name.endsWith('_HOST')) return /^(?:[\w.-]+@)?[a-zA-Z0-9][\w.-]*$/.test(value)
  return false
}

function ReleaseCommand({ info, project }: { info: Hosting; project: Project }) {
  const t = useT()
  const fields = info.variables ?? []
  const storageKey = 'roundpen.release.' + project.userId + '.' + project.id
  const [values, setValues] = useState<Record<string, string>>(() => {
    try {
      const saved = JSON.parse(localStorage.getItem(storageKey) ?? '{}')
      return Object.fromEntries(fields.flatMap(({ name }) => typeof saved[name] === 'string' &&
        rememberable(name, saved[name]) ? [[name, saved[name]]] : []))
    } catch { return {} }
  })
  const saved = fields.flatMap(({ name }) => {
    const value = values[name]?.trim()
    return value && rememberable(name, value) ? [[name, value]] : []
  })
  const remember = () => {
    try {
      localStorage.setItem(storageKey, JSON.stringify(Object.fromEntries(saved)))
      Toast.success(t('projects.remembered'))
    } catch { Toast.error(t('projects.storeFailed')) }
  }
  const missing = fields.some(f => f.required && editable(f.name) && !values[f.name]?.trim())
  const args = fields.flatMap(f => {
    const value = values[f.name]?.trim()
    if (!editable(f.name) || !value || !/^[A-Z][A-Z_0-9]+$/.test(f.name)) return []
    return [f.name + "='" + value.replaceAll("'", "'\\''") + "'"]
  })
  const command = [...args, 'bash ./deploy.sh'].join(' ')
  return <div className="release-config">
    <p>{t('projects.releaseHint')}</p>
    {info.tools?.length && <p>{t('projects.releaseTools')} · <code>{info.tools.join(' · ')}</code></p>}
    {fields.map(f => <label key={f.name}>
      <code>{f.name}</code>
      <span>{t(f.required ? 'projects.required' : 'projects.optional')}</span>
      {editable(f.name) ? <input aria-label={f.name} autoComplete="off" spellCheck={false}
        placeholder={t(f.required ? 'projects.releaseValue' : 'projects.scriptDefault')}
        value={values[f.name] ?? ''} onChange={e => setValues({ ...values, [f.name]: e.target.value })} />
        : <span>{t('projects.releaseManual')}</span>}
    </label>)}
    {!missing && <><pre>{command}</pre><CopyText text={command} label={t('projects.copyCommand')} /></>}
    {fields.some(f => /_(HOST|PORT)$/.test(f.name) && editable(f.name)) &&
      <button className="rp-link" type="button" onClick={remember}>
        {t(saved.length ? 'projects.rememberHost' : 'projects.forgetHost')}
      </button>}
  </div>
}

function CopyText({ text, label }: { text: string; label: string }) {
  const t = useT()
  const [manual, setManual] = useState(false)
  return <>
    <button className="rp-link" type="button" onClick={async () => {
      try {
        await navigator.clipboard.writeText(text)
        Toast.success(t('projects.copied'))
      } catch { setManual(true) }
    }}><IconCopy />{label}</button>
    {manual && <input readOnly aria-label={label} value={text} onFocus={e => e.target.select()} />}
  </>
}

function useHosting(key: string) {
  const [version, refresh] = useState(0)
  const [info, setInfo] = useState<Hosting | null>()
  const path = '/v1/projects/' + encodeURIComponent(key)
  const endpoint = path + '/preview'
  const preview = apiUrl(endpoint)
  useEffect(() => {
    const controller = new AbortController()
    api<Hosting>(path + '/hosting', { signal: controller.signal }).then(data => {
      if (!controller.signal.aborted) setInfo(data)
    }).catch(() => { if (!controller.signal.aborted) setInfo(null) })
    return () => controller.abort()
  }, [path, version])
  return { info, endpoint, preview, refresh }
}

function PreviewLink({ preview, current }: { preview: string; current?: boolean }) {
  const t = useT()
  return <>
    <a className="rp-link" href={preview} target="_blank" rel="noreferrer" title={t('projects.previewPrivate')}>
      <IconArrowUpRight />{t(current ? 'projects.currentPreview' : 'projects.preview')}
    </a>
    <CopyText text={new URL(preview, location.href).href} label={t('projects.copyPreview')} />
  </>
}

// Resolve the current owner entry on demand, including when revisiting an
// older Run. A reassigned Run must not link to another checkout's build.
export function RunHosting({ projectKey, repository }: { projectKey: string; repository?: string }) {
  const t = useT()
  const { info, preview } = useHosting(projectKey)
  if (!info || (repository && info.repoPath && repository !== info.repoPath)) return null
  return <>
    {info.directory && <PreviewLink preview={preview} current />}
    {info.script && <Link className="rp-link" to={'/projects/' + projectKey + '#hosting'}>
      {t('projects.releaseSettings')}
    </Link>}
  </>
}

export function ProjectHosting({ project }: { project: Project }) {
  const t = useT()
  const { info, endpoint, preview, refresh } = useHosting(project.key)
  const { hash } = useLocation()
  const details = useRef<HTMLDetailsElement>(null)
  useEffect(() => {
    if (hash === '#hosting' && details.current) {
      details.current.open = true
      details.current.scrollIntoView({ block: 'start' })
    }
  }, [hash])
  const [share, setShare] = useState('')
  const [busy, setBusy] = useState(false)
  async function manage(method: 'POST' | 'DELETE') {
    if (method === 'DELETE' && !window.confirm(t('projects.revokeConfirm'))) return
    setBusy(true)
    try {
      const result = await api<{ path: string } | undefined>(endpoint, { method })
      setShare(result ? new URL(apiUrl(result.path), location.href).href : '')
      if (method === 'DELETE') Toast.success(t('projects.revoked'))
    } catch {
      Toast.error(t('projects.previewFailed'))
    } finally {
      setBusy(false)
    }
  }
  return <section className="project-hosting" aria-label={t('projects.hosting')}>
    <div className="project-actions">
      {info?.directory ? <>
        <PreviewLink preview={preview} />
        <span>{info.directory}/ · {t('projects.previewPrivate')}</span>
      </> : <span>{info === undefined ? t('projects.inspectBuild') : info === null ? t('projects.noWorkspace') : t('projects.noBuild')}</span>}
      <button className="rp-icon" type="button" aria-label={t('projects.recheck')} title={t('projects.recheck')}
        onClick={() => refresh(n => n + 1)}><IconRefresh /></button>
    </div>
    <details id="hosting" ref={details}>
      <summary>{t('projects.hosting')}</summary>
      <p>{t('projects.previewData')}</p>
      {info && <div className="project-actions">
        {info.directory && <button type="button" className="rp-link" disabled={busy}
          onClick={() => void manage('POST')}>{t('projects.sharePreview')}</button>}
        <button type="button" className="rp-link" disabled={busy}
          onClick={() => void manage('DELETE')}>{t('projects.revokePreview')}</button>
        {share && <CopyText key={share} text={share} label={t('projects.copyShare')} />}
      </div>}
      {info?.script ? <ReleaseCommand info={info} project={project} /> : <p>{t('projects.noScript')}</p>}
    </details>
  </section>
}
