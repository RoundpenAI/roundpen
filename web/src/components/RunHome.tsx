import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import {
  IconAlertCircle, IconArrowUp, IconBranch, IconCheckList,
  IconChevronDown, IconChevronRight, IconClock, IconCode, IconFolder, IconHistory, IconPlay,
  IconSearch, IconShieldStroked, IconStop, IconTerminal, IconTickCircle,
} from '@douyinfe/semi-icons'
import { agents, assistantsApi, type OpenCodeService, type ReviewReason } from '../api'
import { systemOpenCode } from '../lib/openCode'
import { OpenCodePanel } from './OpenCodePanel'
import { RunRepoPicker } from './RunRepoPicker'
import { useT } from '../i18n'
import { AssistantActions } from './AssistantActions'
import { publicAsset } from '../lib/publicAsset'
import { runPrompt, type Run, type RunState } from '../lib/runs'

function RunIntro({ welcome = false, shell = true }) {
  const t = useT()
  return (
    <div className="run-intro">
      <div>
        <h1>{t(welcome ? 'run.launch' : 'run.create')}</h1>
        <p>{t(welcome ? 'run.first' : shell ? 'run.intro' : 'run.noShell')}</p>
      </div>
      <img src={publicAsset('run-stack.svg')} alt="" />
    </div>
  )
}

export function RunWelcome({ error, retry }: { error: string | null; retry: () => void }) {
  const t = useT()
  return (
    <div className="run-scroll">
      <div className="run-width">
        <RunIntro welcome />
        {error ? <div role="alert">{error} <button className="rp-link" onClick={retry}>{t('run.retry')}</button></div>
          : <AssistantActions />}
      </div>
    </div>
  )
}

export function RunStatus({ state, reason }: { state: RunState; reason?: ReviewReason }) {
  const t = useT()
  const icon = state === 'finished' ? <IconTickCircle /> :
    state === 'approval' ? <IconShieldStroked /> :
    state === 'running' ? <IconPlay /> :
    state === 'cancelled' ? <IconStop /> :
    state === 'failed' || state === 'review' ? <IconAlertCircle /> : <IconClock />
  const label = state === 'review' && reason ? reason : state
  return <span className={`run-status is-${state}`}>{icon}{t(`run.${label}`)}</span>
}

export function RunTime({ iso }: { iso: string }) {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return null
  const now = new Date()
  const pad = (n: number) => String(n).padStart(2, '0')
  return (
    <time dateTime={iso} title={date.toLocaleString()}>
      {date.getFullYear() !== now.getFullYear() && `${date.getFullYear()}/`}
      {date.toDateString() !== now.toDateString() && `${pad(date.getMonth() + 1)}/${pad(date.getDate())} `}
      {pad(date.getHours())}:{pad(date.getMinutes())}
    </time>
  )
}

export function RunRow({ state, reason, to, review, children, className = 'run-row' }: {
  state: RunState; reason?: ReviewReason; to: string; review?: () => void; children: ReactNode; className?: string
}) {
  const t = useT()
  if (state === 'review' && reason) {
    return <div className={className + ' has-issue'}>
      <Link className="rp-link run-review" to={to + '#issue'}><RunStatus state={state} reason={reason} /><IconChevronRight /></Link>
      <Link className="run-row-target" to={to}>{children}<IconChevronRight /></Link>
    </div>
  }
  if (state === 'approval' && review) {
    return <div className={className + ' has-approval'}>
      <button type="button" className="rp-link run-review" aria-label={t('run.approval')} aria-haspopup="dialog" onClick={review}>
        <RunStatus state={state} />
      </button>
      <Link className="run-row-target" to={to}>{children}</Link>
      <button type="button" className="rp-primary" aria-haspopup="dialog" onClick={review}>{t('run.openApproval')}</button>
    </div>
  }
  return <Link className={className} to={to}><RunStatus state={state} />{children}<IconChevronRight /></Link>
}

function RunHistory({ runs, reviewApproval }: { runs: Run[]; reviewApproval?: () => void }) {
  const t = useT()
  const [query, setQuery] = useState('')
  const [limit, setLimit] = useState(10)
  const results = runs.filter(r => runPrompt(r.request).toLowerCase().includes(query.trim().toLowerCase())).reverse()
  return (
    <section className="run-history">
      <div className="run-history-bar">
        <h2>{t('run.recent')}<span>{runs.length}</span></h2>
        {runs.length > 0 && <label className="run-search"><IconSearch />
          <input type="search" value={query} placeholder={t('run.search')} aria-label={t('run.search')}
            onChange={e => { setQuery(e.target.value); setLimit(10) }} />
        </label>}
      </div>
      {!runs.length ? (
        <div className="run-empty">
          <IconHistory size="extra-large" />
          <strong>{t('run.empty')}</strong><span>{t('run.emptyHint')}</span>
        </div>
      ) : results.length === 0 ? <p className="rp-muted">{t('run.noMatch')}</p> : (
        <div className="run-list">
          {results.slice(0, limit).map(run => (
            <RunRow key={run.request.id} to={`?run=${run.number}`} state={run.state} reason={run.issue?.reason}
              review={run === runs.at(-1) ? reviewApproval : undefined}>
              <span className="rp-truncate">{runPrompt(run.request).split('\n')[0]}</span>
              <span className="run-counts">
                {run.files.size > 0 && <span>{t('run.fileCount', { n: run.files.size })}</span>}
                {run.commands.length > 0 && t('run.commandCount', { n: run.commands.length })}
              </span>
              <RunTime iso={run.request.createdAt} />
            </RunRow>
          ))}
          {results.length > limit && <button className="rp-link" onClick={() => setLimit(limit + 10)}>{t('run.more')}</button>}
        </div>
      )}
    </section>
  )
}

const starters = [
  ['feature', IconCode], ['fix', IconTerminal], ['reviewCode', IconSearch], ['verify', IconCheckList],
] as const

type ComposerProps = {
  project?: import('../api').Project
  assistantId?: string
  sessionId: string
  draft: string
  change: (value: string) => void
  submit: (text: string) => void
  showOpenCode: boolean
  services?: OpenCodeService[]
  continueChat: boolean
  setContinueChat: (value: boolean) => void
  openCode: string
  setOpenCode: (value: string) => void
  connected: boolean
  auto: boolean
  toggleAuto: () => void
  busy: boolean
  queued: boolean
  cancel: () => void
  repository: string | null
  setRepository: (repo: string | null) => void
  runs?: Run[]
  followUpNumber?: number
  resume?: boolean
  startsNewRun?: boolean
  reviewApproval?: () => void
  shell?: boolean
}

export function RunComposer(props: ComposerProps) {
  const { draft, change, submit, connected, auto, toggleAuto, busy, queued, cancel, runs, shell } = props
  const t = useT()
  const location = useLocation()
  const input = useRef<HTMLTextAreaElement>(null)
  const [startersFor, setStartersFor] = useState<{ id: string; prompts: string[] }>()
  const homeAssistant = runs ? props.assistantId : undefined
  const prompts = startersFor && startersFor.id === homeAssistant ? startersFor.prompts : []
  useEffect(() => {
    if (!homeAssistant) return
    const controller = new AbortController()
    void assistantsApi.configuredPrompts(homeAssistant, controller.signal).then(result => {
      if (!controller.signal.aborted) setStartersFor({ id: homeAssistant, prompts: result.prompts ?? [] })
    }).catch(() => { /* The built-in shortcuts remain available. */ })
    return () => controller.abort()
  }, [homeAssistant])
  const [preparing, setPreparing] = useState(false)
  const locked = busy || queued
  const [updatedServices, setUpdatedServices] = useState<OpenCodeService[]>()
  const services = updatedServices ?? props.services ?? []
  const effective = services.find(service => service.effective)
  const system = systemOpenCode(props.openCode)
  const panelOpen = !!props.openCode && !locked
  // Refresh on opening the picker or returning from another settings tab.
  // Never silently replace an explicit choice if its service has changed.
  useEffect(() => {
    if (!panelOpen) return
    const controller = new AbortController()
    const refresh = () => agents.openCodeChat(undefined, controller.signal)
      .then(result => { if (!controller.signal.aborted) setUpdatedServices(result.services ?? []) })
      .catch(() => { /* The server revalidates the selection before sending. */ })
    void refresh()
    window.addEventListener('focus', refresh)
    return () => { controller.abort(); window.removeEventListener('focus', refresh) }
  }, [panelOpen])
  const { repository, setRepository } = props
  const valid = repository === null || (
    /^[\p{L}\p{N}_./ -]{1,240}$/u.test(repository.trim()) &&
    (repository.trim() === '.' || !repository.trim().split('/').some(part => ['', '.', '..', '.git', '.roundpen'].includes(part.toLowerCase())))
  )
  const resume = props.resume && props.followUpNumber && !draft.trim()
  const submitLabel = resume ? t('run.resume') : props.followUpNumber ? t('run.continueRun', { n: props.followUpNumber })
    : t(runs ? 'run.start' : props.startsNewRun ? 'run.create' : 'run.send')
  const ready = (!props.followUpNumber || connected) && !preparing && valid && !!draft.trim() && props.openCode !== 'opencode-go/'
    && (!system || services.some(service => service.executor === props.openCode))
  const send = () => { if (!locked && ready) submit(draft.trim()) }
  const hint = t(auto ? 'run.autoHint' : 'run.manualHint')
  return (
    <>
      {runs && <RunIntro shell={shell} />}
      <div className="run-composer">
        <textarea aria-label={t('run.task')} placeholder={t(runs ? 'run.placeholder' : props.startsNewRun ? 'run.newPrompt' : 'run.next')}
          ref={input} value={draft} rows={runs ? 3 : 2} onChange={e => change(e.target.value)}
          onKeyDown={e => {
            if (e.key === 'Enter' && (e.ctrlKey || e.metaKey) && !e.nativeEvent.isComposing) {
              e.preventDefault()
              send()
            }
          }} />
        {props.project && <div className="project-context">
          <Link to={'/projects/' + props.project.key}><IconFolder /> {props.project.name}</Link>
          <span>{props.project.repoPath} · {t('projects.contextHint')}</span>
        </div>}
        {!props.project && repository !== null && (
          <RunRepoPicker sessionId={props.sessionId} value={repository} onChange={setRepository}
            valid={valid} locked={locked || preparing} onPreparing={setPreparing} />
        )}
        {panelOpen && <OpenCodePanel services={services} allowCLI={props.showOpenCode} isolated={shell === false} executor={props.openCode} change={props.setOpenCode}
          continueChat={props.continueChat} setContinueChat={props.setContinueChat} />}
        <div className="run-composer-actions">
          <Link to={props.project ? '/workspace?path=' + encodeURIComponent(props.project.repoPath) : '/workspace'} state={{ fromComposer: location.pathname + location.search }} title={t('run.workspace')} aria-label={t('run.workspace')} className="rp-link run-path">
            <IconFolder />{runs && <span>/workspace</span>}
          </Link>
          {shell !== false && (
            <button className="rp-link run-track" title={t('run.track')} aria-label={t('run.track')}
              aria-pressed={repository !== null} disabled={locked || preparing}
              onClick={() => setRepository(repository === null ? props.project?.repoPath ?? '' : null)}>
              <IconBranch />Git{repository === null && <IconChevronDown size="small" />}
            </button>
          )}
          {(props.showOpenCode || props.openCode || services.length > 0) && (
            <button className="rp-link run-opencode" aria-label="OpenCode" aria-pressed={!!props.openCode} disabled={locked}
              title={t(system || (!props.openCode && effective) ? 'run.ocSystemHint' : 'run.openCodeHint')}
              onClick={() => props.setOpenCode(props.openCode ? '' : effective?.executor ?? (props.showOpenCode ? 'opencode' : services[0].executor))}>
              <IconCode />OpenCode{!props.openCode && effective && (effective.vendor === 'opencode-go' ? ' Go' : '') + ' · ' + t('run.ocSystem')}<IconChevronDown size="small" />
            </button>
          )}
          {(!props.openCode || system) && <button className="rp-link run-policy" title={hint} aria-pressed={auto} disabled={!connected || locked}
            onClick={() => { if (auto || window.confirm(t('run.autoConfirm'))) toggleAuto() }}>
            <IconShieldStroked />{t(auto ? 'run.auto' : 'run.autoOff')}
          </button>}
          {locked ? (
            <button className="rp-primary run-stop" onClick={cancel} disabled={!queued && !connected}>
              <IconStop />{t(queued ? 'run.dequeued' : 'run.pause')}
            </button>
          ) : resume ? (
            <button type="button" className="rp-primary" disabled={!connected || preparing}
              onClick={() => submit(t('run.resumePrompt'))}><IconPlay />{submitLabel}</button>
          ) : (
            <button className="rp-primary" aria-label={submitLabel} title={t('run.shortcut')} disabled={!ready}
              aria-keyshortcuts="Control+Enter Meta+Enter" onClick={send}>
              {runs || props.startsNewRun ? <IconPlay /> : <IconArrowUp />}{submitLabel}
            </button>
          )}
        </div>
      </div>
      {props.openCode ? null : runs ? (
        <p className="run-help">{t(auto ? 'run.autoScope' : 'run.help')}</p>
      ) : auto ? (
        <p className="run-help is-dock">{t('run.autoScope')}</p>
      ) : null}
      {runs && <>
        {prompts.length > 0 ? (
          <div className="run-starters configured">
            {prompts.map(prompt => (
              <button key={prompt} title={prompt} onClick={() => {
                change([draft.trimEnd(), prompt].filter(Boolean).join('\n'))
                input.current?.focus()
              }}>{prompt}</button>
            ))}
          </div>
        ) : shell !== false && <div className="run-starters">
          {starters.map(([key, Icon]) => (
            <button key={key} title={t(`run.${key}Task`)} onClick={() => {
              const instruction = t(`run.${key}Task`)
              const text = draft.trimEnd()
              change(text ? text + '\n' + instruction : instruction + '\n')
              input.current?.focus()
            }}>
              <Icon />{t(`run.${key}`)}
            </button>
          ))}
        </div>}
        <RunHistory runs={runs} reviewApproval={props.reviewApproval} />
      </>}
    </>
  )
}
