import { useEffect, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { IconChevronRight, IconFolder, IconPlay, IconRefresh } from '@douyinfe/semi-icons'
import { Toast } from '@douyinfe/semi-ui-19'
import { projects, runsApi, type Project, type StoredRun } from '../api'
import { useT } from '../i18n'
import { ProjectHosting, RunHosting } from './ProjectHosting'
import { IssueBoardPanel } from './IssueBoardPanel'
import { AssistantActions } from './AssistantActions'
import { DeleteProjectButton } from './DeleteProjectButton'
import { pickHomeAssistant } from '../lib/assistants'
import { runSessionUrl } from '../lib/runs'
import { useAssistantLayout } from './AssistantLayout'
import { useUiPreference } from './SemiAppProvider'
import { useStoredApproval } from '../lib/useStoredApproval'
import { RunRow, RunTime } from './RunHome'

export function RunProject({ stored, active }: { stored: StoredRun; active: boolean }) {
  const { id } = stored
  const t = useT()
  const { projectList, refreshProjects } = useAssistantLayout()
  const [updated, setRecord] = useState<StoredRun>()
  const record = updated?.id === id ? updated : stored
  const [editing, edit] = useState(false)
  const [saving, setSaving] = useState(false)
  const assign = async (project: string) => {
    setSaving(true)
    try {
      setRecord(await runsApi.assign(id, project))
      edit(false)
      void refreshProjects()
    } catch {
      Toast.error(t('projects.updateFailed'))
    } finally {
      setSaving(false)
    }
  }
  const create = (
    <Link className="rp-link" to="/projects" state={{ linkRun: id }}>
      {t('projects.createAndLink')}
    </Link>
  )
  if (!record.projectKey && !projectList.length) {
    return active ? null : <div className="run-project-link">{create}</div>
  }
  return (
    <div className="run-project-link">
      {record.projectKey && (
        <Link className="rp-link" to={'/projects/' + record.projectKey}>
          <IconFolder />
          <span className="rp-truncate">{record.projectName}</span>
        </Link>
      )}
      {!active && !editing && record.projectKey && !record.projectDetached &&
        <RunHosting key={record.projectKey} projectKey={record.projectKey} repository={record.repository} />}
      {!active &&
        (editing ? (
          <>
            <select
              aria-label={t('projects.assign')}
              disabled={saving}
              value={record.projectKey ?? ''}
              onChange={(e) => void assign(e.target.value)}
            >
              <option disabled={!record.projectKey} value="">
                {t(record.projectKey ? 'projects.detach' : 'projects.assign')}
              </option>
              {record.projectKey && !projectList.some((p) => p.key === record.projectKey) && (
                <option disabled value={record.projectKey}>
                  {record.projectName}
                </option>
              )}
              {projectList.map((p) => (
                <option key={p.id} value={p.key}>
                  {p.name} · {p.repoPath}
                </option>
              ))}
            </select>
            {create}
            <button className="rp-link" disabled={saving} onClick={() => edit(false)}>
              {t('projects.cancel')}
            </button>
          </>
        ) : (
          <button className="rp-link" onClick={() => edit(true)}>
            {t(record.projectKey ? 'projects.change' : 'projects.assign')}
          </button>
        ))}
    </div>
  )
}

type Props = {
  project: Project
  onChange: (project: Project) => void
}

export function ProjectRuns({ project: p, onChange }: Props) {
  const t = useT()
  const navigate = useNavigate()
  const { preference } = useUiPreference()
  const { assistants: available, projectList, refreshProjects } = useAssistantLayout()
  const assistants = available.filter((a) => a.kind !== 'coordinator')
  const [runs, setRuns] = useState<StoredRun[]>()
  const [recapResult, setRecap] = useState<{
    revision: string
    data: Awaited<ReturnType<typeof projects.recap>>
  }>()
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const [version, refresh] = useState(0)
  const [name, setName] = useState(p.name)
  const [destination, setDestination] = useState('')
  const [actor, setActor] = useState('')
  const active = p.status === 'active'
  const members = projectList.filter((other) => other.parentKey === p.key)
  const targets = projectList.filter((other) => !other.parentKey && other.id !== p.id)
  const approval = useStoredApproval(() => refresh(n => n + 1))
  const latest = runs?.[0]
  const capable = assistants.filter((a) => a.capabilities?.shell)
  const current =
    assistants.find((a) => a.id === actor) ??
    capable.find((a) => a.id === latest?.assistantId) ??
    pickHomeAssistant(capable) ??
    pickHomeAssistant(assistants)
  const review = runs?.find((r) => r.status === 'approval') ?? runs?.find((r) => r.status === 'running')
  const href = (r: StoredRun) =>
    !r.finishedAt && r.assistantId
      ? runSessionUrl(r)
      : '/runs/' + r.id + '?project=' + p.key
  useEffect(() => {
    const controller = new AbortController()
    let timer: number
    const load = async () => {
      try {
        const data = await runsApi.list('', '', '', controller.signal, p.key)
        if (controller.signal.aborted) return
        setRuns(data.runs ?? [])
        setFailed(false)
        if (data.runs?.some((r) => !r.finishedAt)) timer = window.setTimeout(load, 5000)
      } catch {
        if (!controller.signal.aborted) setFailed(true)
      }
    }
    void load()
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [p.key, version])
  const revision = runs?.length
    ? [p.key, preference.locale, version, ...runs.map((r) => r.id + r.status)].join(',')
    : ''
  const recap = recapResult?.revision === revision ? recapResult.data : undefined
  useEffect(() => {
    if (!revision) return
    const controller = new AbortController()
    projects
      .recap(p.key, preference.locale, controller.signal)
      .then((data) => {
        if (!controller.signal.aborted) setRecap({ revision, data })
      })
      .catch(() => {
        if (!controller.signal.aborted) setRecap({ revision, data: { summary: '', notes: [] } })
      })
    return () => controller.abort()
  }, [p.key, preference.locale, revision, version])

  const save = async (changes: { pinned?: boolean; name?: string }) => {
    setBusy(true)
    try {
      const result = await projects.update(p.key, changes)
      onChange(result.project)
      setName(result.project.name)
      void refreshProjects()
    } catch {
      Toast.error(t('projects.updateFailed'))
    } finally {
      setBusy(false)
    }
  }
  const merge = async (source: Project, target: string) => {
    const dest = targets.find((other) => other.key === target)
    if (
      !window.confirm(
        t(target ? 'projects.mergeConfirm' : 'projects.splitConfirm', {
          name: source.name,
          target: dest?.name ?? '',
        }),
      )
    )
      return
    setBusy(true)
    try {
      await projects.merge(source.key, target)
      await refreshProjects()
      if (target) {
        navigate('/projects/' + target, { replace: true })
        return
      }
      onChange((await projects.get(p.key)).project)
      refresh((n) => n + 1)
    } catch {
      Toast.error(t('projects.updateFailed'))
    } finally {
      setBusy(false)
    }
  }
  const start = async () => {
    if (!current) return
    setBusy(true)
    try {
      if (!p.automatic && p.repoUrl?.trim()) await projects.ensureRepo(p.key)
      const { sessionId } = await projects.runSession(p.key, current.id)
      navigate('/a/' + current.id + '/s/' + sessionId)
    } catch (error) {
      Toast.error(error instanceof Error ? error.message : t('projects.runFailed'))
    } finally {
      setBusy(false)
    }
  }
  const summary = recap?.summary || recap?.notes.find((n) => n.result)?.result
  return (
    <div className="project-runs">
      <div className="project-actions">
        <span className="project-path">
          <IconFolder /> {p.repoPath}
        </span>
        <button className="rp-link" disabled={busy} onClick={() => void save({ pinned: !p.pinned })}>
          {p.pinned ? '★ ' : '☆ '}
          {t(p.pinned ? 'projects.unpin' : 'projects.pin')}
        </button>
        <details>
          <summary>{t('projects.manage')}</summary>
          <div>
            <label>
              {t('projects.field.name')}
              <input maxLength={120} value={name} onChange={(e) => setName(e.target.value)} />
            </label>
            <button
              className="rp-link"
              disabled={busy || !name.trim() || name.trim() === p.name}
              onClick={() => void save({ name: name.trim() })}
            >
              {t('projects.rename')}
            </button>
          </div>
          {active && !p.parentKey && !!targets.length && (
            <div>
              <select
                aria-label={t('projects.mergeInto')}
                value={destination}
                onChange={(e) => setDestination(e.target.value)}
              >
                <option value="">{t('projects.mergeInto')}</option>
                {targets.map((other) => (
                  <option key={other.id} value={other.key}>
                    {other.name} · {other.repoPath}
                  </option>
                ))}
              </select>
              <button
                disabled={!destination || busy}
                className="rp-link"
                onClick={() => void merge(p, destination)}
              >
                {t('projects.merge')}
              </button>
            </div>
          )}
          <DeleteProjectButton project={p} disabled={busy}
            onDeleted={() => navigate('/projects', { replace: true })} />
        </details>
      </div>
      {p.parentKey && (
        <div className="project-actions">
          <Link className="rp-link" to={'/projects/' + p.parentKey}>
            {t('projects.parent')} · {p.parentKey}
          </Link>
          {active && (
            <button className="rp-link" disabled={busy} onClick={() => void merge(p, '')}>
              {t('projects.split')}
            </button>
          )}
        </div>
      )}
      {!!members.length && (
        <div className="project-members">
          {members.map((m) => (
            <div key={m.id} className="project-actions">
              <Link className="rp-link" to={'/projects/' + m.key}>
                {m.name} · {m.repoPath}
              </Link>
              <button className="rp-link" onClick={() => void merge(m, '')} disabled={busy}>
                {t('projects.split')}
              </button>
            </div>
          ))}
        </div>
      )}
      {approval.dialog}
      <section className="project-recap">
        <h3>{t(recap?.summary ? 'projects.recap' : 'projects.lastResult')}</h3>
        {review && (
          <RunRow to={href(review)} className="project-attention" state={review.status} review={() => approval.review(review)}>
            <span className="rp-truncate">{review.display || review.prompt}</span>
          </RunRow>
        )}
        {failed ? (
          <p role="alert">{t('projects.loadFailed')}</p>
        ) : summary ? (
          <p>{summary}</p>
        ) : !runs || (latest && !recap) ? (
          <p>{t('projects.summarizing')}</p>
        ) : (
          <p>{latest ? latest.display || latest.prompt : t('projects.firstRun')}</p>
        )}
        {active && (
          <div className="project-launch">
            {current && assistants.length > 1 && (
              <select
                aria-label={t('nav.agents')}
                value={current.id}
                onChange={(e) => setActor(e.target.value)}
              >
                {assistants.map((a) => (
                  <option key={a.id} value={a.id}>
                    {a.name}
                  </option>
                ))}
              </select>
            )}
            {current ? (
              <button className="rp-primary" disabled={busy} onClick={() => void start()}>
                <IconPlay />
                {t(latest ? 'projects.continueRun' : 'run.create')}
              </button>
            ) : (
              <AssistantActions />
            )}
          </div>
        )}
      </section>
      {active && <ProjectHosting project={p} />}
      {p.automatic && <IssueBoardPanel embedded compact projectId={p.id} />}
      <div className="project-actions">
        <h3>{t('run.recent')}</h3>
        <button className="rp-icon" aria-label={t('projects.refresh')} onClick={() => refresh((n) => n + 1)}>
          <IconRefresh />
        </button>
        <Link className="rp-link" to={'/runs?project=' + p.key}>
          {t('projects.allRuns')}
          <IconChevronRight />
        </Link>
      </div>
      <div className="run-list history-list">
        {runs?.slice(0, 6).map((r) => (
          <RunRow key={r.id} to={href(r)} state={r.status} reason={r.reviewReason} review={() => approval.review(r)}>
            <span className="rp-truncate">
              {(r.display || r.prompt).split('\n')[0]}
              <small className="rp-truncate">
                {r.assistantName} · #{r.number} {r.repository && ' · ' + r.repository}
              </small>
            </span>
            <span className="run-counts">{r.git.commit?.slice(0, 8) || (r.patchBytes ? 'Git Diff' : '')}</span>
            <RunTime iso={r.startedAt} />
          </RunRow>
        ))}
      </div>
    </div>
  )
}
