import { useEffect, useState } from 'react'
import { Link, useParams, useSearchParams } from 'react-router-dom'
import { IconBranch, IconChevronRight, IconHistory, IconRefresh, IconSearch } from '@douyinfe/semi-icons'
import { Spin } from '@douyinfe/semi-ui-19'
import { runsApi, type RunResult, type StoredRun } from '../api'
import { RunDetail } from '../components/RunDetail'
import { useStoredApproval } from '../lib/useStoredApproval'
import { RunRow, RunTime } from '../components/RunHome'
import { useT } from '../i18n'
import { collectRuns } from '../lib/runs'

const states = ['running', 'approval', 'review', 'finished', 'failed', 'cancelled', 'interrupted'] as const

function RecordView({ id, back }: { id: string; back: string }) {
  const t = useT()
  const [result, setResult] = useState<RunResult>()
  const [error, setError] = useState('')
  const [version, refresh] = useState(0)
  const approval = useStoredApproval(() => refresh(v => v + 1))
  useEffect(() => {
    const controller = new AbortController()
    let timer: number
    const load = async () => {
      try {
        const data = await runsApi.get(id, controller.signal)
        if (controller.signal.aborted) return
        setResult(data)
        setError('')
        if (!data.run.finishedAt) timer = window.setTimeout(load, 5000)
      } catch (err) {
        if (!controller.signal.aborted) setError(String(err))
      }
    }
    void load()
    return () => { controller.abort(); clearTimeout(timer) }
  }, [id, version])

  const run = result && collectRuns(result.messages)[0]
  if (run && result && !error) return <>
    <RunDetail run={run} back={back} stored={result.run} latest={false} reviewApproval={() => approval.review(result.run)} />
    {approval.dialog}
  </>
  return <>
    <Link to={back} className="rp-link">{t('run.history')}</Link>
    {error || result ? <p role="alert">{error || t('run.missing')}
      <button className="rp-link" onClick={() => refresh(v => v + 1)}>{t('run.retry')}</button>
    </p> : <div className="rp-loading"><Spin /></div>}
  </>
}

function History() {
  const t = useT()
  const [params, setParams] = useSearchParams()
  const [q, setQuery] = useState(params.get('q') || '')
  const [status, setStatus] = useState(params.get('status') || '')
  const project = params.get('project') || ''
  const before = params.get('before') || ''
  const [data, setData] = useState<{ runs: StoredRun[]; next: string }>()
  const [error, setError] = useState('')
  const [version, refresh] = useState(0)
  const approval = useStoredApproval(() => refresh(v => v + 1))
  useEffect(() => {
    const controller = new AbortController()
    let timer: number
    const load = async () => {
      try {
        const page = await runsApi.list(q, status, before, controller.signal, project)
        if (controller.signal.aborted) return
        setData(page)
        setError('')
        if (page.runs.some(r => r.status === 'running' || r.status === 'approval') || status === 'approval') {
          timer = window.setTimeout(load, 5000)
        }
      } catch (err) {
        if (!controller.signal.aborted) setError(String(err))
      }
    }
    timer = window.setTimeout(load, 180)
    return () => { clearTimeout(timer); controller.abort() }
  }, [q, status, before, version, project])

  const filter = (q: string, status: string, before = '') => {
    setQuery(q)
    setStatus(status)
    setData(undefined)
    setError('')
    setParams({ ...(project && {project}), ...(q && { q }), ...(status && { status }), ...(before && { before }) }, { replace: true })
  }
  return <>
    {approval.dialog}
    <header className="history-heading">
      <div><h1>{t('run.history')}</h1><p>{t('run.archiveHint')}</p></div>
      <button className="rp-link" onClick={() => refresh(v => v + 1)}><IconRefresh />{t('run.retry')}</button>
    </header>
    {project && <div className="project-history-filter">
      <Link className="rp-link" to={'/projects/' + project}>{t('nav.projects')} · {project}</Link>
      <Link className="rp-link" to="/runs">{t('projects.allRuns')} ×</Link>
    </div>}
    <div className="history-filter">
      <label className="run-search"><IconSearch />
        <input type="search" value={q} placeholder={t('run.allSearch')} aria-label={t('run.allSearch')}
          onChange={e => filter(e.target.value, status)} />
      </label>
      <select aria-label={t('run.filter')} value={status} onChange={e => filter(q, e.target.value)}>
        <option value="">{t('run.everyState')}</option>
        {states.map(s => <option key={s} value={s}>{t(`run.${s}`)}</option>)}
      </select>
    </div>
    {error ? <p role="alert">{error}</p> : !data ? <div className="rp-loading"><Spin /></div> :
      !data.runs.length ? <div className="run-empty"><IconHistory size="extra-large" />
        <strong>{t(q || status || before ? 'run.noMatch' : 'run.empty')}</strong>
        <Link className="rp-link" to="/a">{t('run.create')}</Link>
      </div> :
      <div className="run-list history-list">
        {data.runs.map(r => (
          <RunRow key={r.id} to={`/runs/${r.id}?${params}`} state={r.status} reason={r.reviewReason} review={() => approval.review(r)}>
            <span className="rp-truncate">{(r.display || r.prompt).split('\n')[0]}
              <small className="rp-truncate">{r.assistantName || t('nav.agents')} · #{r.number}
                {r.projectName && <> · {r.projectName}</>}
                {r.repository && <>　<IconBranch /> {r.repository}</>}
              </small>
            </span>
            <span className="run-counts">{r.git.commit ? r.git.commit.slice(0, 8) : r.patchBytes ? 'Git Diff' : ''}</span>
            <RunTime iso={r.startedAt} />
          </RunRow>
        ))}
      </div>}
    <div className="history-pages">
      {before && <button className="rp-link" onClick={() => filter(q, status)}>{t('run.newest')}</button>}
      {data?.next && <button className="rp-link" onClick={() => filter(q, status, data.next)}>
        {t('run.older')}<IconChevronRight />
      </button>}
    </div>
  </>
}

export default function RunsPage() {
  const { runId } = useParams()
  const [params] = useSearchParams()
  return <div className="run-scroll" key={runId}>
    <div className={runId ? 'run-width run-detail' : 'run-width'}>
      {runId ? <RecordView id={runId} back={'/runs?' + params} /> : <History />}
    </div>
  </div>
}
