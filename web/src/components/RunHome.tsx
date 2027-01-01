import { lazy, Suspense, useEffect, useRef, useState, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router-dom'
import {
  IconAlertCircle, IconArrowUp, IconBranch, IconCheckList,
  IconChevronDown, IconChevronRight, IconClock, IconCode, IconFolder, IconHistory, IconPlay,
  IconSearch, IconSetting, IconShieldStroked, IconStop, IconTerminal, IconTickCircle,
} from '@douyinfe/semi-icons'
import { Button, Modal } from '@douyinfe/semi-ui-19'
import { useAuth } from '../auth'
import { agents, assistantsApi, runsApi, type OpenCodeService, type ReviewReason } from '../api'
import { configuredModel, openCodeLabel, serviceName, serviceOption, systemService } from '../lib/openCode'
import { CodexAccount } from './CodexAccount'
import { OpenCodePanel } from './OpenCodePanel'
import type { RunAction } from '../lib/useRunSession'
import type { useRunImages } from '../lib/useRunImages'
import { RunRepoPicker } from './RunRepoPicker'
import { useT } from '../i18n'
import { AssistantActions } from './AssistantActions'
import { publicAsset } from '../lib/publicAsset'
import { runPrompt, type Run, type RunState } from '../lib/runs'

const ModelSettings = lazy(async () => {
  const { LlmgwSection } = await import('../pages/settings/LlmgwSection')
  return { default: LlmgwSection }
})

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
  images: ReturnType<typeof useRunImages>
  useRules?: boolean
  onTrust?: (enabled: boolean) => void
  restore: (text: string) => void
  canSteer: boolean
  direct?: (action: RunAction) => Promise<boolean>
  pendingRuns?: {id: string; text: string}[]
  directing?: boolean
  project?: import('../api').Project
  assistantId?: string
  sessionId: string
  draft: string
  change: (value: string) => void
  submit: (text: string) => Promise<boolean>
  modelOwner?: string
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
  const [more, setMore] = useState(false)
  const { images } = props
  const hasDraft = !!draft.trim() || images.attached
  const locked = busy || queued
  const auth = useAuth()
  const ownChat = auth.status === 'ok' && auth.user.username === props.modelOwner
  const canConfigure = ownChat && auth.user.role === 'admin'
  const [settingsOpen, setSettingsOpen] = useState(false)
  const [updatedServices, setUpdatedServices] = useState<OpenCodeService[]>()
  const services = updatedServices ?? props.services ?? []
  const effective = services.find(service => service.effective)
  const system = systemService(props.openCode)
  const direct = configuredModel(props.openCode)
  const selected = services.find(service => service.executor === props.openCode)
  const modelPicker = !!props.openCode || services.length > 0 || props.showOpenCode
  const panelOpen = !!props.openCode && !direct && !locked
  const codex = props.openCode === 'codex'
  const [codexReady, setCodexReady] = useState(false)
  const activeService = props.openCode ? selected : effective
  const showName = activeService && (activeService.vendor === 'roundpen' || activeService.model === 'default'
    || services.some(s => s.executor !== activeService.executor && s.model === activeService.model))
  const current = activeService
    ? showName ? serviceName(t, activeService) : activeService.label || activeService.model
    : openCodeLabel(t, props.openCode)
  // The settings editor saves individual items. Re-read on close or tab focus.
  // Never silently replace an explicit choice if its service has changed.
  useEffect(() => {
    if (settingsOpen || !ownChat) return
    const controller = new AbortController()
    const refresh = () => agents.openCodeChat(undefined, controller.signal)
      .then(result => { if (!controller.signal.aborted) setUpdatedServices(result.services ?? []) })
      .catch(() => { /* The server revalidates the selection before sending. */ })
    void refresh()
    window.addEventListener('focus', refresh)
    return () => { controller.abort(); window.removeEventListener('focus', refresh) }
  }, [ownChat, settingsOpen])
  const { repository, setRepository } = props
  const valid = repository === null || (
    /^[\p{L}\p{N}_./ -]{1,240}$/u.test(repository.trim()) &&
    (repository.trim() === '.' || !repository.trim().split('/').some(part => ['', '.', '..', '.git', '.roundpen'].includes(part.toLowerCase())))
  )
  const resume = props.resume && props.followUpNumber && !hasDraft
  const submitLabel = resume ? t('run.resume') : props.followUpNumber ? t('run.continueRun', { n: props.followUpNumber })
    : t(runs ? 'run.start' : props.startsNewRun ? 'run.create' : 'run.send')
  const ready = (!codex || (ownChat && props.showOpenCode && codexReady)) && (!props.followUpNumber || connected) && !preparing && valid && hasDraft && !images.sending && props.openCode !== 'opencode-go/'
    && (!system || !!selected)
  const [repoError, setRepoError] = useState('')
  const [suggestions, suggest] = useState<{ repository: string; query: string; files: string[]; error?: string }>()
  const mention = !locked && repository && valid ? draft.match(/(?:^|\s)@([^\s@]{0,128})$/)?.[1] : undefined
  const matches = suggestions && suggestions.repository === repository && suggestions.query === mention ? suggestions : undefined
  const files = matches?.files ?? []
  useEffect(() => {
    if (mention == null || !repository) return
    const controller = new AbortController()
    const timer = window.setTimeout(() => {
      runsApi.files(props.sessionId, repository, mention, controller.signal).then(data => {
        if (!controller.signal.aborted) {
          suggest({ repository, query: mention, files: data.files, error: data.files.length ? undefined : t('coding.noFiles') })
        }
      }).catch(() => { if (!controller.signal.aborted) suggest({ repository, query: mention, files: [], error: t('coding.filesError') }) })
    }, 180)
    return () => {clearTimeout(timer); controller.abort()}
  }, [mention, repository, props.sessionId, t])
  const checkout = async () => {
    if (!repository || !window.confirm(t('coding.treeHint'))) return
    setRepoError('')
    setPreparing(true)
    try { setRepository((await runsApi.checkout(props.sessionId, repository)).path) }
    catch { setRepoError(t('coding.treeError')) }
    finally { setPreparing(false) }
  }
  const controlDisabled = !connected || props.directing || images.sending
  const queueFull = (props.pendingRuns?.length ?? 0) >= 8
  const queueList = useRef<HTMLOListElement>(null)
  const [expandedItem, expandItem] = useState('')
  const tailId = props.pendingRuns?.at(-1)?.id
  useEffect(() => {
    const list = queueList.current
    if (list && tailId) list.scrollTop = list.scrollHeight
  }, [tailId])
  const send = () => {
    if (!locked) {
      if (ready) void images.send(draft, submit)
      return
    }
    if (!props.direct || !hasDraft || controlDisabled || queueFull) return
    void images.send(draft, async text => {
      const sent = await props.direct?.({ type: 'enqueue', text })
      if (sent && input.current?.value === draft) change('')
      return !!sent
    })
  }
  const allowRules = !!(valid && repository && ownChat && (!props.openCode || direct))
  const allowTree = valid && repository && !props.project && repository !== '.' && !repository.startsWith('worktrees/')
  const showMore = props.project || canConfigure || allowRules || allowTree || direct
  const hint = t(auto ? 'run.autoHint' : 'run.manualHint')
  return (
    <>
      {canConfigure && settingsOpen && <Modal visible className="settings-editor" width={680} title={t('run.modelSettings')}
        onCancel={() => setSettingsOpen(false)}
        footer={<Button theme="solid" onClick={() => setSettingsOpen(false)}>{t('dev.done')}</Button>}>
        <Suspense fallback={t('settings.loadingSystem')}><ModelSettings isAdmin loading={false} t={t} /></Suspense>
      </Modal>}
      {runs && <RunIntro shell={shell} />}
      <div className="run-composer" onKeyDown={e => { if (e.key === 'Escape') setMore(false) }}>
        {props.direct && !!props.pendingRuns?.length && (
          <ol ref={queueList} className="run-queue" aria-label={t('coding.queued')} aria-live="polite">
            {props.pendingRuns.map(({ id, text }, i) => <li key={id}>
              <span aria-hidden="true">{i + 1}</span>
              <button type="button" className="rp-truncate" title={text} aria-expanded={expandedItem === id}
                onClick={() => expandItem(expandedItem === id ? '' : id)}>{text}</button>
              {props.canSteer && <button className="rp-link" disabled={controlDisabled}
                onClick={() => void props.direct?.({ type: 'steer_queued', id })}>{t('coding.steer')}</button>}
              <button className="rp-link interrupt" disabled={controlDisabled}
                onClick={() => void props.direct?.({ type: 'interrupt_queued', id })}>{t('coding.interrupt')}</button>
              <button className="rp-link" disabled={controlDisabled} onClick={async () => {
                if (await props.direct?.({ type: 'unqueue', id })) props.restore(text)
              }}>{t('coding.unqueue')}</button>
            </li>)}
          </ol>
        )}
        {props.direct && queueFull && hasDraft && <small role="status">{t('coding.queueFull')}</small>}
        {images.preview}
        <textarea aria-label={t('run.task')} placeholder={t(props.direct ? 'coding.queuePrompt'
          : runs ? 'run.placeholder' : props.startsNewRun ? 'run.newPrompt' : 'run.next')}
          ref={input} value={draft} onPaste={images.paste} readOnly={images.sending} rows={runs ? 2 : 1} onChange={e => change(e.target.value)}
          onKeyDown={e => {
            if (e.key !== 'Enter' || e.shiftKey || e.altKey) return
            // Safari can end composition before the keydown that confirms a candidate.
            if (e.nativeEvent.isComposing || e.nativeEvent.keyCode === 229) return
            e.preventDefault()
            if (!e.repeat) send()
          }} />
        {mention != null && files.length > 0 && <div className="coding-actions">
          {files.map(file => <button type="button" className="rp-link" key={file} onClick={() => {
            change(draft.slice(0, draft.lastIndexOf('@')) + '@' + JSON.stringify(file) + ' ')
            input.current?.focus()
          }}>{file}</button>)}
        </div>}
        {(matches?.error || repoError) && <small role="status">{matches?.error || repoError}</small>}
        {more && props.project && <div className="project-context">
          <Link to={'/projects/' + props.project.key}><IconFolder /> {props.project.name}</Link>
          <span>{props.project.repoPath} · {t('projects.contextHint')}</span>
        </div>}
        {!props.project && repository !== null && (
          <RunRepoPicker sessionId={props.sessionId} value={repository} onChange={setRepository}
            valid={valid} locked={locked || preparing} onPreparing={setPreparing} />
        )}
        {more && !locked && <div className="coding-actions run-extra">
          {allowRules && <label>
            <input type="checkbox" checked={props.useRules} onChange={e => props.onTrust?.(e.target.checked)} />{t('coding.rules')}
          </label>}
          {allowTree && <button className="rp-link" disabled={preparing} type="button" onClick={checkout}>{t('coding.tree')}</button>}
          {canConfigure && <button type="button" className="rp-link run-model-settings" aria-label={t('run.modelSettings')}
            title={t('run.modelSettings')} aria-haspopup="dialog" disabled={locked || images.sending} onClick={() => setSettingsOpen(true)}>
            <IconSetting />{t('run.modelSettings')}
          </button>}
        </div>}
        {direct && !locked && (more || !selected) && <div className="run-external-note">
          {selected ? t('run.modelHint') : <span role="alert">{t('run.ocUnavailable')}</span>}
        </div>}
        {panelOpen && codex && ownChat && <div className="run-external-note">
          <CodexAccount onReady={setCodexReady} />
          {!props.showOpenCode && <span role="alert">{t('run.codexNetwork')}</span>}
          <label className="run-oc-continue">
            <input type="checkbox" checked={props.continueChat} onChange={e => props.setContinueChat(e.target.checked)} />
            {t('run.ocContinue')}
          </label>
          {props.continueChat && <p>{t('run.ocHistory')}</p>}
        </div>}
        {panelOpen && !codex && <OpenCodePanel selected={selected} isolated={shell === false} executor={props.openCode} change={props.setOpenCode}
          continueChat={props.continueChat} setContinueChat={props.setContinueChat} />}
        <div className="run-composer-actions">
          {images.button}
          <Link to={props.project ? '/workspace?path=' + encodeURIComponent(props.project.repoPath) : '/workspace'} state={{ fromComposer: location.pathname + location.search }} title={props.project ? props.project.repoPath : t('run.workspace')} aria-label={props.project ? props.project.name + ' · ' + t('run.workspace') : t('run.workspace')} className="rp-link run-path">
            <IconFolder />{props.project && <span className="rp-truncate">{props.project.name}</span>}
          </Link>
          {shell !== false && (
            <button className="rp-link run-track" title={t('run.track')} aria-label={t('run.track')}
              aria-pressed={repository !== null} disabled={locked || preparing || images.sending}
              onClick={() => setRepository(repository === null ? props.project?.repoPath ?? '' : null)}>
              <IconBranch /><span>Git</span>{repository === null && <IconChevronDown size="small" />}
            </button>
          )}
          {modelPicker && (
            <label className="rp-link run-model" title={direct ? current + ' · ' + t('run.modelHint') : current}>
              <span>{current}</span><IconChevronDown size="small" />
              <select aria-label={t('run.chooseModel')} disabled={locked || images.sending}
                value={props.showOpenCode && props.openCode.startsWith('opencode-go/') ? 'opencode-go/' : props.openCode || effective?.executor || ''}
                onChange={e => props.setOpenCode(e.target.value)}>
                {!effective && <option value="">{t('run.ocDefault')}</option>}
                {(!!services.length || system) && <optgroup label={t('run.ocServices')}>
                  {system && !selected && <option value={props.openCode} disabled>{t('run.ocUnavailable')}</option>}
                  {services.map(s => <option key={s.executor} value={s.executor}>
                    {serviceOption(t, s)}
                    {!configuredModel(s.executor) && ' · ' + t(s.vendor === 'opencode-go' ? 'settings.ocShared' : 'settings.ocMetered')}
                    {s.effective && ' · ' + t('run.ocDefault')}
                  </option>)}
                </optgroup>}
                {props.showOpenCode ? <optgroup label={t('run.personalModels')}>
                  {ownChat && <option value="codex">Codex</option>}
                  <option value="opencode">{t('run.openCode')}</option>
                  <option value="opencode-go/">{t('settings.ocPersonalGo')}</option>
                </optgroup> : props.openCode && !system && <option value={props.openCode} disabled>{current}</option>}
              </select>
            </label>
          )}
          {(!props.openCode || system) && <button className="rp-link run-policy" title={hint} aria-label={t(auto ? 'run.auto' : 'run.autoOff')} aria-pressed={auto} disabled={!connected || locked}
            onClick={() => { if (auto || window.confirm(t('run.autoConfirm'))) toggleAuto() }}>
            <IconShieldStroked /><span>{t(auto ? 'run.auto' : 'run.autoOff')}</span>
          </button>}
          {showMore && !locked && <button type="button" className="rp-icon run-more-settings" aria-expanded={more}
            disabled={images.sending} title={t('run.moreOptions')} aria-label={t('run.moreOptions')} onClick={() => setMore(!more)}>
            <IconSetting />{allowRules && props.useRules && <i title={t('coding.rules')} />}
          </button>}
          {locked ? <>
            <button className="rp-primary run-stop" aria-label={t(queued ? 'run.dequeued' : 'run.pause')}
              title={t(queued ? 'run.dequeued' : 'run.pause')} disabled={!queued && controlDisabled}
              onClick={() => props.direct ? void props.direct({ type: 'interrupt' }) : cancel()}>
              <IconStop />{!props.direct && <span>{t(queued ? 'run.dequeued' : 'run.pause')}</span>}
            </button>
            {props.direct && hasDraft && <button className="rp-primary run-enqueue" title={t('coding.enqueue')}
              aria-label={t('coding.enqueue')} disabled={controlDisabled || queueFull} onClick={send}>
              <IconArrowUp />
            </button>}
          </> : resume ? (
            <button type="button" className="rp-primary" aria-label={submitLabel} disabled={!connected || preparing || (system && !selected)}
              onClick={() => submit(t('run.resumePrompt'))}><IconPlay /><span>{submitLabel}</span></button>
          ) : (
            <button className="rp-primary" aria-label={submitLabel} title={t('run.shortcut')} disabled={!ready}
              aria-keyshortcuts="Enter Control+Enter Meta+Enter" onClick={send}>
              {runs || props.startsNewRun ? <IconPlay /> : <IconArrowUp />}<span>{submitLabel}</span>
            </button>
          )}
        </div>
      </div>
      {props.openCode ? null : runs ? (
        <p className="run-help">{t(auto ? 'run.autoScope' : 'run.shortcut')}</p>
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
