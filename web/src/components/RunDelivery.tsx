import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { IconArrowUpRight, IconBranch, IconChevronRight, IconCopy, IconDownload, IconTerminal } from '@douyinfe/semi-icons'
import { Spin, Toast } from '@douyinfe/semi-ui-19'
import { api, environments, runsApi, type StoredRun } from '../api'
import { useT } from '../i18n'
import { compareLink, patchPreview, pushCommand, type Forge } from '../lib/runPatch'

function Patch({ text }: { text: string }) {
  const t = useT()
  const { files, clipped } = useMemo(() => patchPreview(text), [text])
  return <div className="git-diff">
    {files.map(({ title, lines, plus, minus }, i) => (
      <details key={i} open={i === 0}>
        <summary><IconChevronRight /><code>{title}</code>
          <span className="added">+{plus}</span><span className="removed">−{minus}</span>
        </summary>
        <pre>{lines.map((line, j) => (
          <span key={j} className={line.startsWith('+') ? 'added' : line.startsWith('-') ? 'removed' :
            line.startsWith('@@') ? 'hunk' : ''}>{line + '\n'}</span>
        ))}</pre>
      </details>
    ))}
    {(clipped || !files.length) && <p className="run-warning">{t('run.clipped')}</p>}
  </div>
}

function DeliveryActions({ run }: { run: StoredRun }) {
  const t = useT()
  const navigate = useNavigate()
  const [open, setOpen] = useState(false)
  const [message, setMessage] = useState(run.prompt.split('\n')[0].slice(0, 100))
  const [pending, setPending] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState(run)
  const { git } = saved
  const [forge, setForge] = useState<Forge | ''>(
    git.origin?.startsWith('https://github.com/') ? 'github' : git.origin?.startsWith('https://gitlab.com/') ? 'gitlab' : '',
  )
  const compare = compareLink(git, forge)
  const push = pushCommand(saved)
  const commit = async () => {
    setPending(true)
    setError('')
    try { setSaved(await runsApi.commit(run.id, message.trim())) }
    catch (err) { setError(t('run.commitError') + ' ' + String(err)) }
    finally { setPending(false) }
  }
  const terminal = async () => {
    setPending(true)
    try { navigate('/s/' + (await environments.ensureAgent()).sandboxId) }
    catch (err) { setError(String(err)) }
    finally { setPending(false) }
  }
  if (git.commit) return <div className="git-actions">
    <strong><IconBranch /> {git.branch} · {git.commit.slice(0, 8)}</strong>
    <p>{t('run.pushHint')}</p>
    {git.origin && <code>{git.origin}</code>}
    {push && <pre>{push}</pre>}
    <div className="git-buttons">
      {push && <button className="rp-link" onClick={async () => {
        try { await navigator.clipboard.writeText(push); Toast.success(t('run.pushCopied')) }
        catch { Toast.error(t('run.copyError')) }
      }}><IconCopy />{t('run.copyPush')}</button>}
      <button className="rp-link" disabled={pending} onClick={terminal}><IconTerminal />{t('run.terminal')}</button>
    </div>
    {git.origin && git.target && <div className="git-buttons">
      <select aria-label={t('run.forge')} value={forge} onChange={e => setForge(e.target.value as Forge)}>
        <option value="">{t('run.forge')}</option>
        <option value="github">GitHub</option><option value="gitlab">GitLab</option><option value="gitea">Gitea</option>
      </select>
      {compare && <a className="rp-link" href={compare} target="_blank" rel="noopener noreferrer">
        {t('run.openPR')}<IconArrowUpRight />
      </a>}
    </div>}
    {error && <p role="alert">{error}</p>}
  </div>

  if (!['finished', 'review'].includes(run.status)) return null
  return <div className="git-actions">
    {open ? <form onSubmit={e => { e.preventDefault(); if (!pending && message.trim()) void commit() }}>
      <label>{t('run.commitMessage')}
        <input autoFocus required maxLength={180} value={message} disabled={pending} onChange={e => setMessage(e.target.value)} />
      </label>
      <p>{t('run.commitHint', { base: git.base?.slice(0, 8) || '', branch: 'roundpen-' + run.id })}</p>
      {error && <p role="alert">{error}</p>}
      <div className="git-buttons">
        <button className="rp-primary" disabled={pending || !message.trim()}>{t('run.confirmCommit')}</button>
        <button className="rp-link" type="button" disabled={pending} onClick={() => setOpen(false)}>{t('run.dismiss')}</button>
      </div>
    </form> : <button className="rp-link" onClick={() => setOpen(true)}><IconBranch />{t('run.createBranch')}</button>}
  </div>
}

export function RunDelivery({ id, stored }: { id: string; stored?: StoredRun }) {
  const t = useT()
  const [run, setRun] = useState(stored)
  const [text, setText] = useState('')
  const [error, setError] = useState('')
  const [version, refresh] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    const load = async () => {
      try {
        const data = stored ?? (await runsApi.get(id, signal)).run
        if (signal.aborted) return
        setRun(data)
        if (data.patchBytes) {
          const patch = await api<string>(runsApi.patchUrl(id), { signal })
          if (!signal.aborted) setText(patch)
        }
        if (!signal.aborted) setError('')
      } catch (err) {
        if (!signal.aborted) setError(String(err))
      }
    }
    void load()
    return () => controller.abort()
  }, [id, stored, version])
  return <section className="run-report git-report">
    <div className="run-report-bar">
      <h2><IconBranch />Git Diff</h2>
      {!!run?.patchBytes && <a className="rp-link" href={runsApi.patchUrl(id)} download>
        <IconDownload />{t('run.downloadPatch')}
      </a>}
    </div>
    <div className="run-evidence">
      {run && <h3><code>{run.repository}</code>{run.git.base && <span>{run.git.target} · {run.git.base.slice(0, 8)}</span>}</h3>}
      {error ? <p role="alert">{error}<button className="rp-link" onClick={() => refresh(v => v + 1)}>{t('run.retry')}</button></p> :
        !run ? <Spin size="small" /> : run.git.issue ? <p className="run-warning">{t(`run.${run.git.issue}`)}</p> :
          !run.patchBytes ? <p>{t(run.status === 'interrupted' ? 'run.snapshot' : 'run.unchanged')}</p> : !text ? <Spin size="small" /> :
            <><Patch text={text} /><DeliveryActions run={run} /></>}
    </div>
  </section>
}
