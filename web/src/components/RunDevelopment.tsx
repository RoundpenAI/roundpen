import { useEffect, useId, useRef, useState } from 'react'
import { IconChevronRight, IconClose, IconCode, IconTickCircle } from '@douyinfe/semi-icons'
import { runsApi, type DevProject, type DevReport } from '../api'
import { useT, type MessageKey } from '../i18n'

const names: Record<string, string> = {
  linker: 'Zig cc', node: 'Node.js', go: 'Go', python: 'Python', rust: 'Rust', npm: 'npm', pnpm: 'pnpm', yarn: 'Yarn',
}

const errors: Record<string, MessageKey> = {
  path: 'dev.path', changed: 'dev.changed', busy: 'dev.busy', version: 'dev.version',
  storage: 'dev.storage', space: 'dev.space', platform: 'dev.platform', timeout: 'dev.timeout',
  checksum: 'dev.checksum', unavailable: 'dev.version', conflict: 'dev.conflict',
  constraint: 'dev.constraint', offline: 'dev.offline', node: 'dev.node', download: 'dev.download',
}

function selectable(project: DevProject, offline: boolean) {
  return project.tools.some(tool => tool.status !== 'ready')
    && project.tools.every(tool => tool.status !== 'conflict' && !(offline && tool.status === 'missing'))
}

export function RunDevelopment({ session, repository, locked, onPreparing, onOpen }: {
  session: string
  repository: string
  locked: boolean
  onPreparing: (pending: boolean) => void
  onOpen: () => void
}) {
  const t = useT()
  const title = useId()
  const dialog = useRef<HTMLDialogElement>(null)
  const [report, setReport] = useState<DevReport>()
  const [failure, setFailure] = useState('')
  const [selection, setSelection] = useState<string[]>([])
  const [template, setTemplate] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [preparing, setPreparing] = useState(false)
  const action = useRef<AbortController | null>(null)

  function recheck(nextTemplate = template) {
    setTemplate(nextTemplate)
    setRefresh(n => n + 1)
    setReport(undefined)
    setFailure('')
    setSelection([])
  }

  useEffect(() => {
    const get = new AbortController()
    const timer = window.setTimeout(async () => {
      try {
        const next = await runsApi.inspect(session, repository, template, get.signal)
        if (get.signal.aborted) return
        if (next.error) return setFailure(next.error)
        setReport(next)
        const available = next.projects.filter(p => selectable(p, next.offline))
        if (available.length === 1) setSelection([available[0].path])
      } catch {
        if (!get.signal.aborted) setFailure('inspect')
      }
    }, 300)
    return () => {
      clearTimeout(timer)
      get.abort()
      if (action.current) {
        action.current.abort()
        onPreparing(false)
      }
    }
  }, [session, repository, template, refresh, onPreparing])

  async function prepare() {
    if (!report || action.current || locked) return
    const controller = new AbortController()
    action.current = controller
    setPreparing(true)
    onPreparing(true)
    setFailure('')
    try {
      const next = await runsApi.prepare(session, {
        repository, template, revision: report.revision, projects: selection, bootstrap: report.bootstrap,
      }, controller.signal)
      if (controller.signal.aborted) return
      if (next.error) return setFailure(next.error)
      setReport(next)
      const available = next.projects.filter(p => selectable(p, next.offline))
      setSelection(report.bootstrap && available.length === 1 ? [available[0].path]
        : selection.filter(path => available.some(p => p.path === path)))
    } catch {
      if (!controller.signal.aborted) setFailure('prepare')
    } finally {
      action.current = null
      if (!controller.signal.aborted) {
        setPreparing(false)
        onPreparing(false)
      }
    }
  }

  const tools = report?.projects.flatMap(p => p.tools) ?? []
  const pending = tools.filter(tool => tool.status !== 'ready')
  const ready = tools.length > 0 && !pending.length
  const retry = !!failure || pending.some(tool => tool.error && tool.status !== 'conflict')
  const status = preparing ? t('dev.preparing') : failure ? t('dev.failed')
    : !report ? t('dev.checking') : report.bootstrap ? t('dev.bootstrap')
    : !tools.length ? t('dev.choose') : ready ? t('dev.ready')
    : pending.some(tool => tool.status === 'conflict') ? t('dev.conflict')
    : t('dev.pending', { n: pending.length })
  const label = t('dev.title') + ' · ' + status
  return (
    <>
      <button className="rp-link dev-open" type="button" aria-label={label} title={label}
        data-ready={ready} onClick={() => { onOpen(); dialog.current?.showModal() }}>
        {ready ? <IconTickCircle /> : <IconCode />}
        <span className="rp-truncate">{ready ? t('dev.readyLabel') : <><span className="dev-prefix">{t('dev.title')} · </span>{status}</>}</span>
        {!ready && <IconChevronRight size="small" />}
      </button>
      <dialog className="dev-dialog" ref={dialog} aria-labelledby={title}>
        <header>
          <strong id={title}>{t('dev.title')}</strong>
          <button className="rp-icon" type="button" aria-label={t('dev.close')}
            onClick={() => dialog.current?.close()}><IconClose /></button>
        </header>
        <div className="dev-body">
          <p className="dev-repository">{repository === '.' ? '/workspace' : '/workspace/' + repository}</p>
          <p>{t('run.repoHint')}</p>
          {failure && <p role="alert">{t(errors[failure] ?? 'dev.failedHint')}</p>}
          {!report && !failure && <p>{t('dev.checking')}</p>}
          {report && <>
            <p>{t(report.offline ? 'dev.offline' : report.mirror === 'cn' ? 'dev.cn' : 'dev.official')}
              {' · '}{t('dev.free', { n: report.freeMB })}</p>
            {!report.persistent && <p>{t('dev.temporary')}</p>}
            {report.bootstrap ? <p>{t('dev.bootstrapHint')}</p> : <>
              {(!tools.length || template) && <select aria-label={t('dev.choose')} value={template}
                disabled={preparing} onChange={e => recheck(e.target.value)}>
                <option value="">{t('dev.choose')}</option>
                {['python', 'node', 'go', 'rust'].map(id => <option value={id} key={id}>{names[id]}</option>)}
              </select>}
              {report.projects.map(project => (
                <section key={project.path}>
                  <label>
                    <input type="checkbox" checked={selection.includes(project.path)}
                      disabled={preparing || locked || !selectable(project, report.offline)}
                      onChange={event => setSelection(event.target.checked
                        ? [...selection, project.path] : selection.filter(path => path !== project.path))} />
                    {project.path === '.' ? t('dev.root') : project.path}
                  </label>
                  {project.tools.map(tool => (
                    <div key={tool.id} className="dev-tool">
                      <div><strong>{names[tool.id]} {tool.required === '*' ? '' : tool.required}</strong>
                        {tool.source && <small>{tool.source}</small>}</div>
                      <span data-status={tool.status}>{tool.version} {t(('dev.' + tool.status) as MessageKey)}</span>
                      {tool.error && <p role="alert">{t(errors[tool.error] ?? 'dev.failedHint')}</p>}
                    </div>
                  ))}
                  {!!project.dependencies?.length && <p>{t('dev.dependencies')} <code>{project.dependencies.join(' · ')}</code></p>}
                </section>
              ))}
              {report.partial && <p>{t('dev.partial')}</p>}
              <p>{t('dev.hint')}</p>
            </>}
          </>}
        </div>
        <footer>
          <button type="button" className="rp-link" disabled={preparing} onClick={() => recheck()}>
            {t('dev.refresh')}
          </button>
          <span role="status">{preparing ? t('dev.preparing') : ready ? t('dev.ready') : ''}</span>
          {ready ? (
            <button type="button" className="rp-primary" onClick={() => dialog.current?.close()}>{t('dev.done')}</button>
          ) : report && (
            <button type="button" className="rp-primary" onClick={() => void prepare()}
              disabled={locked || preparing || failure === 'changed' || (report.bootstrap ? report.offline : !selection.length)}>
              {t(report.bootstrap ? 'dev.enable' : retry ? 'dev.retry' : 'dev.prepare')}
            </button>
          )}
        </footer>
      </dialog>
    </>
  )
}
