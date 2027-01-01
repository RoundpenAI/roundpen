import { useEffect, useMemo, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { IconArrowUpRight, IconBranch, IconChevronRight, IconCopy, IconDownload, IconTerminal } from '@douyinfe/semi-icons'
import { Spin, Toast } from '@douyinfe/semi-ui-19'
import { api, environments, runsApi, type StoredRun } from '../api'
import { useT } from '../i18n'
import { formatBytes } from '../lib/workspaceFiles'
import { compareLink, patchPreview, pushCommand, type Forge } from '../lib/runPatch'

export function RunOutputs({ outputs }: Pick<StoredRun, 'outputs'>) {
  const t = useT()
  if (!outputs?.length) return null
  return <section className="run-outputs" aria-label={t('run.outputs')}>
    {outputs.map(({ name, downloadPath, inlinePath, previewPath, media, bytes }) => (
      <figure key={downloadPath}>
        {previewPath && <a className="rp-link" href={previewPath} target="_blank" rel="noreferrer">
          <IconArrowUpRight />{t('projects.preview')}
        </a>}
        {media === 'image' && inlinePath && <a href={inlinePath} target="_blank" rel="noreferrer">
          <img src={inlinePath} alt={name} loading="lazy" />
        </a>}
        {media === 'video' && inlinePath &&
          <video aria-label={name} src={inlinePath} playsInline controls preload="metadata" />}
        {media === 'audio' && inlinePath &&
          <audio aria-label={name} src={inlinePath} controls preload="metadata" />}
        <figcaption>
          <a href={downloadPath} download={name} className="rp-link" aria-label={t('run.downloadOutput', { name })}>
            <IconDownload /><span>{name}</span>
          </a>
          <small>{formatBytes(bytes)}</small>
        </figcaption>
      </figure>
    ))}
  </section>
}

export function Patch({ text }: { text: string }) {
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
  const [message, setMessage] = useState((run.display || run.prompt).split('\n')[0].slice(0, 100))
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

export function RunDelivery({ run }: { run: StoredRun }) {
  const t = useT()
  const { id } = run
  const [requested, setRequested] = useState(false)
  const [text, setText] = useState('')
  const [error, setError] = useState('')
  const [version, refresh] = useState(0)
  useEffect(() => {
    if (!requested || !run.patchBytes || run.git.issue) return
    const controller = new AbortController()
    const { signal } = controller
    api<string>(runsApi.patchUrl(id), { signal }).then(patch => {
      if (signal.aborted) return
      setText(patch)
      setError('')
    }).catch(err => { if (!signal.aborted) setError(String(err)) })
    return () => controller.abort()
  }, [id, run, requested, version])
  const issue = run.git.issue || (run.status === 'interrupted' && !run.patchBytes ? 'snapshot' : undefined)
  return <details className="run-report git-report" onToggle={e => { if (e.currentTarget.open) setRequested(true) }}>
    <summary className="run-report-bar">
      <IconBranch /><span>Git Diff</span>
      {error || issue ? <span className="exit-fail">{t('run.diffUnavailable')}</span> :
        <span className="run-tally">{t(run.patchBytes ? 'run.gitChanged' : 'run.gitClean')}</span>}
      <IconChevronRight />
    </summary>
    {requested && <div className="run-evidence">
      <h3><code>{run.repository}</code>{run.git.base && <span>{run.git.target} · {run.git.base.slice(0, 8)}</span>}
        {!!run.patchBytes && <a className="rp-link" href={runsApi.patchUrl(id)} download>
          <IconDownload />{t('run.downloadPatch')}
        </a>}
      </h3>
      {error ? <p role="alert">{error}<button className="rp-link" onClick={() => refresh(v => v + 1)}>{t('run.retry')}</button></p> :
        issue ? <p className="run-warning">{t(`run.${issue}`)}</p> :
          !run.patchBytes ? <p>{t('run.unchanged')}</p> : !text ? <Spin size="small" /> :
            <><Patch text={text} /><DeliveryActions run={run} /></>}
    </div>}
  </details>
}
