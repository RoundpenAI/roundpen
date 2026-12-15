import { useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import {
  IconArrowUpRight, IconBranch, IconChevronDown, IconFolder, IconGithubLogo,
  IconGitlabLogo, IconRefresh, IconSearch,
} from '@douyinfe/semi-icons'
import { ApiError, gitCredentials, runsApi, type GitHost, type WorkspaceRepo } from '../api'
import { useT, type MessageKey } from '../i18n'
import { RunDevelopment } from './RunDevelopment'

type PickerProps = {
  sessionId: string
  value: string
  onChange: (path: string) => void
  valid: boolean
  locked: boolean
  onPreparing: (pending: boolean) => void
}

const workspacePath = (path: string) => path === '.' ? '/workspace' : '/workspace/' + path

export function RunRepoPicker({ sessionId, value, onChange, valid, locked, onPreparing }: PickerProps) {
  const t = useT()
  const [manual, setManual] = useState(false)
  const [revision, setRevision] = useState(0)
  const chooseAgain = () => {
    setManual(false)
    onChange('')
  }
  if (!manual && !value) return (
    <RepoList key={revision} sessionId={sessionId} locked={locked} onChange={onChange}
      refresh={() => setRevision(n => n + 1)} manual={() => setManual(true)} />
  )
  const repo = value.trim()
  const editing = manual || !valid
  const fullPath = workspacePath(repo)
  return (
    <div className={editing ? 'run-repo' : 'run-repo repo-summary'}>
      {editing ? (
        <label><IconBranch />/workspace/<input aria-label={t('run.repo')} value={value}
          placeholder={t('run.repoExample')} disabled={locked} autoFocus
          onKeyDown={e => {
            if (e.key === 'Enter' && !e.nativeEvent.isComposing && valid) setManual(false)
          }}
          aria-invalid={!!value && !valid} onChange={e => onChange(e.target.value)} />
          <button type="button" className="rp-link" disabled={locked} onClick={chooseAgain}>{t('run.repoList')}</button>
        </label>
      ) : (
        <button type="button" className="rp-link repo-selected" disabled={locked} onClick={chooseAgain}
          aria-label={fullPath} title={fullPath + ' · ' + t('run.repoList')}>
          <IconBranch /><span className="rp-truncate">{repo === '.' ? '/workspace' : repo.split('/').at(-1)}</span><IconChevronDown size="small" />
        </button>
      )}
      {!valid && <small>{t(value ? 'run.repoInvalid' : 'run.repoManualHint')}</small>}
      {valid && repo && (
        <RunDevelopment key={sessionId + ':' + repo} session={sessionId} repository={repo}
          locked={locked} onPreparing={onPreparing} onOpen={() => setManual(false)} />
      )}
    </div>
  )
}

type Source = GitHost & { names?: string[]; failed?: boolean }
const labels = { github: 'GitHub', gitlab: 'GitLab', gitea: 'Gitea' }

function RepoList({ sessionId, locked, onChange, refresh, manual }: Pick<PickerProps, 'sessionId' | 'locked' | 'onChange'> & {
  refresh: () => void
  manual: () => void
}) {
  const t = useT()
  const [query, setQuery] = useState('')
  const [scope, setScope] = useState('')
  const [local, setLocal] = useState<WorkspaceRepo[] | null>()
  const [sources, setSources] = useState<Source[] | null>()
  const [cloning, setCloning] = useState('')
  const [error, setError] = useState<MessageKey>()
  const cloneRequest = useRef<AbortController | null>(null)
  const configuring = useRef(false)

  useEffect(() => {
    const controller = new AbortController()
    const { signal } = controller
    runsApi.repositories(sessionId, signal).then(({ repos }) => {
      if (!signal.aborted) setLocal(repos)
    }).catch(() => { if (!signal.aborted) setLocal(null) })

    // Each host loads independently so a slow connection never hides local results.
    gitCredentials.listHosts(signal).then(({ hosts }) => {
      if (signal.aborted) return
      setSources(hosts)
      for (const { host } of hosts) {
        const update = (patch: Partial<Source>) => {
          if (!signal.aborted) setSources(prev => prev?.map(s => s.host === host ? { ...s, ...patch } : s))
        }
        gitCredentials.listRepos(host, signal).then(({ connected, repos }) => {
          update(connected ? { names: repos.map(repo => repo.fullName) } : { failed: true })
        }).catch(() => update({ failed: true }))
      }
    }).catch(() => { if (!signal.aborted) setSources(null) })
    return () => {
      controller.abort()
      cloneRequest.current?.abort()
    }
  }, [sessionId])

  useEffect(() => {
    const resume = () => {
      if (configuring.current && !cloning) {
        configuring.current = false
        refresh()
      }
    }
    window.addEventListener('focus', resume)
    return () => window.removeEventListener('focus', resume)
  }, [cloning, refresh])

  async function clone(host: string, name: string) {
    if (cloneRequest.current) return
    const request = new AbortController()
    cloneRequest.current = request
    setError(undefined)
    setCloning(name)
    try {
      const repo = await runsApi.clone(sessionId, host, name, request.signal)
      if (!request.signal.aborted) onChange(repo.path)
    } catch (e) {
      if (!request.signal.aborted) {
        setError(e instanceof ApiError && e.status === 409 ? 'run.repoConflict'
          : e instanceof ApiError && e.status === 403 ? 'run.repoAccess' : 'run.repoCloneError')
        setCloning('')
      }
    } finally {
      cloneRequest.current = null
    }
  }

  const disabled = locked || !!cloning
  const search = query.trim().toLowerCase()
  const matches = (value: string) => value.toLowerCase().includes(search)
  const showLocal = !scope || scope === '/workspace'
  const paths = showLocal ? local?.filter(r => matches(workspacePath(r.path) + ' ' + (r.origin ?? ''))) : []
  const copies = new Map<string, WorkspaceRepo[]>()
  for (const repo of local ?? []) {
    if (repo.origin) copies.set(repo.origin, [...(copies.get(repo.origin) ?? []), repo])
  }
  const groups = sources?.filter(s => !scope || s.host === scope).map(source => ({
    ...source,
    results: source.names?.filter(name => matches(source.host + '/' + name)),
  }))
  const noMatches = search && !paths?.length && !groups?.some(g => g.results?.length)
    && (!showLocal || local) && groups?.every(g => g.names || g.failed)
  return (
    <div className="run-repo repo-picker">
      <div className="repo-search">
        <IconSearch />
        <input type="search" autoFocus aria-label={t('run.repoSearch')} placeholder={t('run.repoSearch')}
          value={query} onChange={e => setQuery(e.target.value)} disabled={disabled} />
        {!!sources?.length && (
          <select aria-label={t('run.repoSource')} value={scope} disabled={disabled} onChange={e => setScope(e.target.value)}>
            <option value="">{t('run.repoAll')}</option>
            <option value="/workspace">{t('run.repoLocal')}</option>
            {sources.map(({ host, provider }) => (
              <option key={host} value={host}>{host === provider + '.com' ? labels[provider] : host}</option>
            ))}
          </select>
        )}
        <button type="button" className="rp-icon" aria-label={t('run.repoRefresh')} title={t('run.repoRefresh')}
          disabled={disabled} onClick={refresh}><IconRefresh /></button>
      </div>
      <div className="repo-options" key={scope + ':' + search}>
        {showLocal && (!search || !local || !!paths?.length) && <h3><IconFolder />{t('run.repoLocal')}</h3>}
        {paths?.map(r => (
          <button type="button" className="rp-link repo-choice" key={r.path} onClick={() => onChange(r.path)}
            disabled={disabled} title={r.origin || workspacePath(r.path)}>
            <span>{r.path === '.' ? t('run.repoRoot') : r.path}</span>
          </button>
        ))}
        {showLocal && (!local || (!search && !local.length)) && <p>{t(local === undefined ? 'run.repoLoading'
          : local === null ? 'run.repoLocalError' : 'run.repoLocalEmpty')}</p>}
        {noMatches && <p>{t('run.repoNoMatch')}</p>}
        {sources === undefined && <p>{t('run.repoLoadingRemote')}</p>}
        {sources === null && <p role="alert">{t('run.repoRemoteError')}</p>}
        {groups?.map(({ host, provider, names, failed, results }) => {
          if (search && results?.length === 0) return null
          return (
            <section key={host}>
              <h3>{provider === 'github' ? <IconGithubLogo /> : provider === 'gitlab' ? <IconGitlabLogo /> : <IconBranch />}
                {labels[provider]}{host !== provider + '.com' && ' · ' + host}</h3>
              {!results?.length && <p>{t(failed ? 'run.repoRemoteError' : !names ? 'run.repoLoading' : 'run.repoRemoteEmpty')}</p>}
              {results?.map(name => {
                const existing = copies.get('https://' + host + '/' + name)
                if (existing) return existing.map(({ path }) => (
                  <button type="button" key={name + ':' + path} className="rp-link repo-choice"
                    disabled={disabled} title={workspacePath(path)} onClick={() => onChange(path)}>
                    <span>{name}{existing.length > 1 && <small>{workspacePath(path)}</small>}</span>
                    <span>{t('run.repoReuse')}</span>
                  </button>
                ))
                return (
                  <button type="button" key={name} className="rp-link repo-choice"
                    disabled={disabled || local === undefined} title={host + '/' + name}
                    onClick={() => void clone(host, name)}>
                    <span>{name}</span><span>{t('run.repoClone')}</span>
                  </button>
                )
              })}
            </section>
          )
        })}
      </div>
      {cloning && <p role="status">{t('run.repoCloning', { name: cloning })}</p>}
      {error && <p role="alert">{t(error)}</p>}
      <div className="repo-footer">
        <Link to="/settings/apps?category=git" target="_blank" rel="noopener" className="rp-link"
          onClick={() => { configuring.current = true }}>
          {t(sources?.length === 0 ? 'run.repoConnect' : 'run.repoManage')}<IconArrowUpRight />
        </Link>
        <button type="button" className="rp-link" disabled={disabled} onClick={manual}>{t('run.repoManual')}</button>
      </div>
    </div>
  )
}
