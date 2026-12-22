import { lazy, Suspense, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useParams, useSearchParams } from 'react-router-dom'
import { Banner, Spin } from '@douyinfe/semi-ui-19'
import { IconArrowLeft, IconChevronRight, IconDesktop, IconSetting, IconShield } from '@douyinfe/semi-icons'
import { runsApi, projects, type Project } from '../api'
import { AgentBrowserPanel } from '../components/AgentBrowserPanel'
import { useAssistantLayout } from '../components/AssistantLayout'
import { RunComposer, RunStatus } from '../components/RunHome'
import { useT } from '../i18n'
import { systemOpenCode } from '../lib/openCode'
import { useRunDrafts } from '../lib/runDrafts'
import { approvalLabels, collectRuns, runPrompt, type Run } from '../lib/runs'
import { useRunSession } from '../lib/useRunSession'
import { wsStatusLabel } from '../lib/sessionWsUi'

const ChatSkillCards = lazy(() => import('../skills/SkillCards').then(m => ({ default:m.ChatSkillCards })))
const RunDetail = lazy(() => import('../components/RunDetail').then(m => ({ default: m.RunDetail })))

export function ChatSessionPage() {
  const { id = '' } = useParams()
  // Never carry drafts, queued prompts or decisions across assistant sessions.
  return <Session key={id} id={id} />
}

function Session({ id }: { id: string }) {
  const { assistants, refreshPending, refreshProjects } = useAssistantLayout()
  const t = useT()
  const location = useLocation()
  const [trialPack] = useState(() => (location.state as { skillPack?: string } | null)?.skillPack)
  const [params, setParams] = useSearchParams()
  const drafts = useRunDrafts()
  const [draft, setDraft] = useState(() => drafts.get(id))
  const [executorOverride, setOpenCode] = useState<string>()
  const [continueChat, setContinueChat] = useState(false)
  const [choice, setRepository] = useState<string | null | undefined>()
  const [project, setProject] = useState<Project>()
  const [projectError, setProjectError] = useState(false)
  const [showBrowser, setShowBrowser] = useState(false)
  const live = useRunSession(id, refreshPending, (text, options) => {
    if (!options.retryOf) {
      setDraft(prev => [text, prev].filter(Boolean).join('\n'))
      setRepository(options.repository ?? null)
      setOpenCode(options.executor?.startsWith('opencode-go/') ? 'opencode-go/' : options.executor || '')
    }
    setParams({}, { replace: true })
  })
  const { session, messages, perm, queued, busy, wsOpen, error, histReady } = live
  const openCode = executorOverride ?? session?.defaultExecutor ?? ''
  const assistant = assistants.find(a => a.id === session?.assistantId)
  const pendingHandled = useRef(false)
  const scroller = useRef<HTMLDivElement>(null)
  const approvalPanel = useRef<HTMLDivElement>(null)
  const state = perm ? 'approval' : queued ? 'queued' : busy ? 'running' : undefined
  const runs = useMemo(() => collectRuns(messages, state), [messages, state])
  const current = runs.at(-1)
  const selected = params.get('run')
  const recent = selected === null ? undefined : runs.find(r => r.number === Number(selected))
  const record = params.get('record')
  const [archived, setArchived] = useState<{ id: string; run?: Run }>()
  const lookup = histReady && !recent && selected && record
  const run = recent ?? (lookup && archived?.id === record ? archived.run : undefined)
  const defaultRepo = project
    ? project.automatic || project.tracked || project.repoUrl ? project.repoPath : null
    : run?.request.repository || null
  const repository = assistant?.capabilities?.shell === false ? null : choice === undefined ? defaultRepo : choice
  useEffect(() => {
    if (!session?.projectId) return
    let disposed = false
    projects.get(session.projectId).then(data => {
      if (!disposed) setProject(data.project)
    }).catch(() => { if (!disposed) setProjectError(true) })
    return () => { disposed = true }
  }, [session?.projectId])
  useEffect(() => {
    if (current?.request.runId && current.request.repository && current.request.runStatus
       && !['running','approval'].includes(current.request.runStatus)) void refreshProjects()
  }, [current?.request.runId, current?.request.repository, current?.request.runStatus, refreshProjects])

  // The live transcript only contains the latest 2,000 messages. A history
  // link can still reopen and retry an older Run in its original session.
  useEffect(() => {
    if (!lookup) return
    const controller = new AbortController()
    runsApi.get(lookup, controller.signal).then(data => {
      if (controller.signal.aborted) return
      const match = data.run.sessionId === id && data.run.number === Number(selected)
      setArchived({ id: lookup, run: match ? collectRuns(data.messages)[0] : undefined })
    }).catch(() => {
      if (!controller.signal.aborted) setArchived({ id: lookup })
    })
    return () => controller.abort()
  }, [lookup, id, selected])

  useEffect(() => {
    drafts.save(id, draft)
  }, [drafts, id, draft])

  useEffect(() => {
    if (session?.assistantId && !session.projectId) {
      drafts.remember({ id, assistantId: session.assistantId, url: location.pathname + location.search })
    }
  }, [drafts, id, session, location.pathname, location.search])

  const submit = (text: string, replace = false) => {
    const ongoing = !!openCode && continueChat && !replace
    live.submit(text, { repository: repository?.trim(), executor: replace ? undefined : openCode || undefined, continueChat: ongoing || undefined })
    if (!ongoing) setOpenCode(undefined)
    setDraft('')
    setRepository(undefined)
    setParams({ run: String((current?.number ?? 0) + 1) }, { replace })
  }

  const submitPending = useEffectEvent((text: string) => {
    // Let the user review the handoff before sending it to an external service.
    if (openCode) setDraft(prev => [prev, text].filter(Boolean).join('\n'))
    else submit(text, true)
  })

  // Browser tasks hand off an explicit prompt when entering this route.
  useEffect(() => {
    if (!histReady || pendingHandled.current || busy || queued) return
    const key = 'roundpen.pendingPrompt.' + id
    let pending = (location.state as { pendingPrompt?: string } | null)?.pendingPrompt
    try {
      pending ||= sessionStorage.getItem(key) ?? ''
      sessionStorage.removeItem(key)
    } catch { /* storage may be disabled */ }
    if (!pending?.trim()) return
    pendingHandled.current = true
    submitPending(pending.trim())
  }, [histReady, busy, queued, id, location.state])

  useEffect(() => {
    scroller.current?.scrollTo(0, 0)
  }, [selected])

  if (!histReady) {
    return <div className="rp-loading">{error ? (
      <div role="alert">{error} <button className="rp-link" onClick={live.reload}>{t('run.retry')}</button></div>
    ) : <Spin />}</div>
  }

  if (session?.projectId && !project) return <div className="rp-loading">
    {projectError ? <Link className="rp-link" to="/projects">{t('projects.loadFailed')} · {t('projects.back')}</Link> : <Spin />}
  </div>

  const fill = (text: string) => {
    setDraft(prev => [prev.trimEnd(), text].filter(Boolean).join('\n'))
    scroller.current?.parentElement?.querySelector('textarea')?.focus()
  }
  const retry = () => {
    if (!run?.request.runId || busy || queued) return
    const executor = run.request.meta?.executor
    const confirmKey = systemOpenCode(executor) ? 'run.ocSystemRetry' : executor?.startsWith('opencode-go/') ? 'run.ocRetry' : executor ? 'run.openCodeRetry' : 'run.retryConfirm'
    if (!window.confirm(t(confirmKey))) return
    live.submit(runPrompt(run.request), { repository: run.request.repository, retryOf: run.request.runId, executor })
    setParams({ run: String((current?.number ?? 0) + 1) })
  }
  const pack = assistant?.skillPack || trialPack
  const tools = pack && !project && (
    <Suspense fallback={null}><ChatSkillCards key={pack} sku={pack} fill={fill} /></Suspense>
  )
  const composer = (
    <RunComposer project={project} assistantId={assistant?.id} sessionId={id} draft={draft} change={setDraft} submit={submit} repository={repository} setRepository={setRepository}
      services={session?.openCodeServices}
      showOpenCode={session?.providerId === 'sysadmin' && !!assistant && assistant.networkTier !== 'none'}
      openCode={busy || queued ? current?.request.meta?.executor || '' : openCode} setOpenCode={value => { setOpenCode(value); if (!value) setContinueChat(false) }}
      continueChat={continueChat} setContinueChat={setContinueChat}
      connected={wsOpen} auto={live.autoMode} toggleAuto={live.toggleAuto}
      busy={busy} queued={queued} shell={assistant?.capabilities?.shell}
      runs={run ? undefined : runs}
      cancel={() => {
        const unsent = live.cancel()
        if (unsent) {
          const executor = current?.request.meta?.executor
          setOpenCode(executor?.startsWith('opencode-go/') ? 'opencode-go/' : executor || '')
          setRepository(current?.request.repository ?? null)
          fill(unsent)
          setParams({}, { replace: true })
        }
      }} />
  )
  const connection = wsStatusLabel(live.wsStatus, live.wsDetail)
  const connectionKey = live.wsDetail || live.wsStatus === 'error' ? 'run.wsClosed'
    : wsOpen ? 'run.wsConnected' : 'run.wsConnecting'
  // The SSE request identifies the pending call. Its input may only be
  // available on the preceding tool event, including after a reconnect.
  const start = perm ? messages.findLastIndex(m => m.role === 'user') : -1
  const call = perm?.requestId && messages.findLast((m, i) =>
    i > start && m.role === 'tool' && m.meta?.toolId === perm.requestId)
  const approvalPreview = approvalInputPreview(perm?.input ?? (call && call.meta?.input))
  const reviewApproval = () => {
    const panel = approvalPanel.current
    if (!panel) return
    panel.scrollTop = 0
    panel.focus()
  }
  return (
    <div className="chat-thread">
      <header className="run-header">
        {project && <Link className="rp-truncate project-header-link" to={'/projects/' + project.key}>
          <IconArrowLeft /> {project.name}
        </Link>}
        {run ? <>
          <Link to="." className="run-back" aria-label={t('run.back')}><IconArrowLeft />Runs</Link>
          <IconChevronRight />
          {run.request.runId ? <Link className="run-record" to={'/runs/' + run.request.runId}>Run #{run.number}</Link>
            : <span className="rp-truncate">Run #{run.number}</span>}
        </> : <>
          <Link to=".">Runs</Link><IconChevronRight />
          <span className="rp-truncate">{assistant?.name || session?.title || t('nav.agents')}</span>
        </>}
        {assistant?.skillPack && <Link className="rp-link" to={'/store/' + assistant.skillPack}>选择技能</Link>}
        <span className={'run-connection ' + live.wsStatus} title={connection} aria-label={t(connectionKey)}>
          {wsOpen ? <span className="rp-sr-only">{t(connectionKey)}</span> : t(connectionKey)}
        </span>
        <button type="button" className="rp-icon" onClick={() => setShowBrowser(!showBrowser)}
          aria-label={t('run.browser')} aria-pressed={showBrowser} title={t('run.browser')}>
          <IconDesktop />
        </button>
        {session?.assistantId && (
          <Link className="rp-icon" to={`/a/${session.assistantId}`} title={t('run.agent')} aria-label={t('run.agent')}>
            <IconSetting />
          </Link>
        )}
      </header>
      {error && current?.error !== error && <div role="alert"><Banner type="danger" description={error} /></div>}
      {messages.length >= 2000 && <p className="run-quiet-note">{t('run.historyLimit')}</p>}
      <div className={showBrowser ? 'chat-browser-split is-open' : 'chat-browser-split'}>
        <div className="chat-pane">
          {state && current?.state === state && current !== run && (
            <Link className="run-live-link" to={`?run=${current.number}`}>
              <RunStatus state={state} />{t('run.latest')}<IconChevronRight />
            </Link>
          )}
          <div ref={scroller} className="run-scroll chat-pane-scroll">
            <div className={run ? 'run-width run-detail' : 'run-width'}>
              {!run && tools}
              {selected && !run && (lookup && archived?.id !== record ? <Spin /> :
                <p role="alert" className="run-warning">{t('run.missing')}</p>)}
              {run ? (
                <Suspense fallback={<div className="rp-loading"><Spin /></div>}>
                  <RunDetail retry={!busy && !queued ? retry : undefined} key={run.number} run={run} assistantName={assistant?.name} latest={current === run}
                    reviewApproval={current === run && perm ? reviewApproval : undefined} fill={fill} shell={assistant?.capabilities?.shell} />
                </Suspense>
              ) : composer}
            </div>
          </div>
          {perm ? (
            <section key={perm.ticketId} className="run-approval" aria-live="polite">
              <div ref={approvalPanel} tabIndex={-1} className="run-width run-approval-request" role="region" aria-labelledby="approval-title">
                <h2 id="approval-title"><IconShield />{current && `Run #${current.number} · `}{t('run.reviewPrompt')}</h2>
                {perm.title && <p>{perm.title}</p>}
                {approvalPreview?.summary && <pre className="run-target">{approvalPreview.summary}</pre>}
                {approvalPreview && (
                  <details className="run-approval-detail">
                    <summary>{t('run.params')}</summary>
                    <pre>{approvalPreview.body}</pre>
                  </details>
                )}
              </div>
              <div className="run-width run-approval-actions">
                {live.approvalError && <p role="alert">{live.approvalError}</p>}
                <div className="run-options">
                  {perm.options.map(o => {
                    const key = Object.hasOwn(approvalLabels, o.optionId)
                      ? approvalLabels[o.optionId as keyof typeof approvalLabels] : null
                    return (
                      <button key={o.optionId} className={o.kind === 'allow_once' ? 'rp-primary' : 'rp-link'}
                        disabled={!wsOpen || live.deciding === perm.ticketId} onClick={() => void live.answerPerm(o)}
                        title={o.kind !== 'allow_once' ? t('run.scope') : undefined}>
                        {key ? t(key) : o.name || o.optionId}
                      </button>
                    )
                  })}
                </div>
              </div>
            </section>
          ) : run && (
            <div className="run-dock">
              <div className="run-width">{tools}{composer}</div>
            </div>
          )}
        </div>
        {showBrowser && (
          <div className="chat-browser-side">
            <AgentBrowserPanel sessionId={id} active busy={busy || live.browserSeen} onClose={() => setShowBrowser(false)} />
          </div>
        )}
      </div>
    </div>
  )
}

function approvalInputPreview(input: unknown): { summary: string; body: string } | null {
  if (input == null) return null
  const body = typeof input === 'string'
    ? input
    : (() => { try { return JSON.stringify(input, null, 2) } catch { return String(input) } })()
  if (!body.trim()) return null
  if (input && typeof input === 'object' && !Array.isArray(input)) {
    const o = input as Record<string, unknown>
    for (const key of ['command', 'cmd', 'path', 'file_path', 'filePath', 'url', 'query'] as const) {
      const value = o[key]
      if (typeof value === 'string' && value.trim()) {
        return { summary: value.trim(), body }
      }
    }
  }
  return { summary: '', body }
}
