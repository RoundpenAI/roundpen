import { lazy, Suspense, useContext, useEffect, useEffectEvent, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useParams, useSearchParams } from 'react-router-dom'
import { Banner, Spin } from '@douyinfe/semi-ui-19'
import { IconArrowLeft, IconChevronRight, IconDesktop, IconSetting } from '@douyinfe/semi-icons'
import { runsApi, projects, type AgentMessage, type Project } from '../api'
import { AgentBrowserPanel } from '../components/AgentBrowserPanel'
import { RunApproval } from '../components/RunApproval'
import { useAssistantLayout } from '../components/AssistantLayout'
import { RunComposer, RunStatus } from '../components/RunHome'
import { useT } from '../i18n'
import { configuredModel, systemService } from '../lib/openCode'
import { MetricsContext } from '../lib/productMetrics'
import { useRunImages } from '../lib/useRunImages'
import { useRunDrafts } from '../lib/runDrafts'
import { collectRuns, runPrompt } from '../lib/runs'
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
  const images = useRunImages(id)
  const metrics = useContext(MetricsContext)
  const [draft, setDraft] = useState(() => drafts.get(id))
  const [executorOverride, setOpenCode] = useState<string>()
  const [continueChat, setContinueChat] = useState(false)
  const [rulesRepo, trust] = useState('')
  const [choice, setRepository] = useState<string | null | undefined>()
  const [project, setProject] = useState<Project>()
  const [projectError, setProjectError] = useState(false)
  const [showBrowser, setShowBrowser] = useState(false)
  const [browserWidth, setBrowserWidth] = useState(40)
  const resizeBrowser = (percent: number) => setBrowserWidth(Math.min(72, Math.max(30, Math.round(percent))))
  const scroller = useRef<HTMLDivElement>(null)
  const fill = (text: string) => {
    const body = images.restore(text)
    setDraft(prev => [prev.trimEnd(), body].filter(Boolean).join('\n'))
    scroller.current?.parentElement?.querySelector('textarea')?.focus()
  }
  const live = useRunSession(id, refreshPending, { onQueueFailure: fill, onRejected(text, options) {
    if (!options.retryOf) {
      const body = images.restore(text)
      setDraft(prev => [body, prev].filter(Boolean).join('\n'))
      setRepository(options.repository ?? null)
      setOpenCode(options.executor?.startsWith('opencode-go/') ? 'opencode-go/' : options.executor || '')
    }
    setParams({}, { replace: true })
  } })
  const { session, messages, perm, queued, busy, wsOpen, error, histReady } = live
  const assistant = assistants.find(a => a.id === session?.assistantId)
  const pendingHandled = useRef(false)
  const [dismissedTicket, setDismissedTicket] = useState<string | null>(null)
  const reviewingApproval = !!perm && dismissedTicket !== perm.ticketId
  const reviewApproval = perm ? () => setDismissedTicket(null) : undefined
  const state = perm ? 'approval' : queued ? 'queued' : busy ? 'running' : undefined
  const selected = params.get('run')
  const record = params.get('record')
  const [archived, setArchived] = useState<{ id: string; messages?: AgentMessage[] }>()
  const first = selected && messages.find(m => m.role === 'user' && m.runNumber === Number(selected))
  const lookup = histReady && selected && (first ? first.meta?.type === 'follow_up' && first.runId : record)
  const history = lookup && archived?.id === lookup ? archived.messages : undefined
  const runs = useMemo(() => {
    // A reply can bring an old Run back into the recent window without its
    // original question. Restore just the missing prefix before the live turn.
    if (first && history) {
      const at = messages.indexOf(first)
      const overlap = history.findIndex(m => m.id === first.id)
      const prefix = overlap < 0 ? history : history.slice(0, overlap)
      return collectRuns([...messages.slice(0, at), ...prefix, ...messages.slice(at)], state)
    }
    return collectRuns(messages, state)
  }, [messages, state, history, first])
  // Routine summaries have their own channel on the source chat home.
  const notices = useMemo(() => {
    const latest = new Map<string, AgentMessage>()
    for (const m of messages) {
      if (m.role === 'event' && m.meta?.type === 'routine_result' && m.meta.routineKey) {
        latest.set(m.meta.routineKey, m)
      }
    }
    return [...latest]
  }, [messages])
  const current = runs.at(-1)
  const nextNumber = runs.reduce((max, item) => Math.max(max, item.number), 0) + 1
  const recent = selected === null ? undefined : runs.find(r => r.number === Number(selected))
  const run = recent ?? (history && collectRuns(history)[0])
  const original = run?.request.meta?.executor || ''
  const openCode = executorOverride ?? (configuredModel(original) ? original : session?.defaultExecutor ?? '')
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

  // A history link can reopen a Run outside the recent session window.
  useEffect(() => {
    if (!lookup) return
    const controller = new AbortController()
    runsApi.get(lookup, controller.signal).then(data => {
      if (controller.signal.aborted) return
      const match = data.run.sessionId === id && data.run.number === Number(selected)
      setArchived({ id: lookup, messages: match ? data.messages : undefined })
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

  const followUpId = session?.providerId === 'sysadmin' && (!session.kind || session.kind === 'chat')
    && !run?.request.repository && !repository && original === openCode && (!openCode || configuredModel(openCode))
    ? run?.request.runId : undefined
  const submit = async (text: string, replace = false) => {
    if (followUpId && !replace) {
      const sent = await live.followUp(followUpId, text)
      if (sent) setDraft(value => value === draft ? '' : value)
      return sent
    }
    const ongoing = !!openCode && !configuredModel(openCode) && continueChat && !replace
    live.submit(text, { repository: repository?.trim(), useRules: (!!repository && rulesRepo === repository && (!openCode || configuredModel(openCode))) || undefined, executor: replace ? undefined : openCode || undefined, continueChat: ongoing || undefined })
    if (!ongoing) setOpenCode(undefined)
    setDraft('')
    trust('')
    setRepository(undefined)
    setParams({ run: String(nextNumber) }, { replace })
    return true
  }

  const submitPending = useEffectEvent((text: string) => {
    // Let the user review the handoff before sending it to an external service.
    if (openCode) {
      const body = images.restore(text)
      setDraft(prev => [prev, body].filter(Boolean).join('\n'))
    } else submit(text, true)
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

  const retry = () => {
    if (!run?.request.runId || busy || queued) return
    const executor = run.request.meta?.executor
    const confirmKey = executor === 'codex' ? 'run.codexRetry' : configuredModel(executor) ? 'run.modelRetry' : systemService(executor) ? 'run.ocSystemRetry' : executor?.startsWith('opencode-go/') ? 'run.ocRetry' : executor ? 'run.openCodeRetry' : 'run.retryConfirm'
    if (!window.confirm(t(confirmKey))) return
    live.submit(runPrompt(run.request), { repository: run.request.repository, retryOf: run.request.runId, executor })
    setParams({ run: String(nextNumber) })
  }
  const pack = assistant?.skillPack || trialPack
  const tools = pack && !project && (
    <Suspense fallback={null}><ChatSkillCards key={pack} sku={pack} fill={fill} /></Suspense>
  )
  // The running turn can change while the user is viewing a previous Run,
  // e.g. when the next queued prompt starts. Address the live Run explicitly.
  const activeId = live.activeRunId || perm?.runId ||
    (current && ['running', 'approval'].includes(current.state) ? current.request.runId : undefined)
  const controls = busy && activeId && (!session?.kind || session.kind === 'chat')
  const composer = (
    <RunComposer images={images} project={project} assistantId={assistant?.id} sessionId={id} draft={draft} change={setDraft} submit={submit} repository={repository} setRepository={setRepository}
      useRules={!!repository && rulesRepo === repository} onTrust={enable => trust(enable ? repository || '' : '')}
      direct={controls && activeId ? action => live.direct(activeId, action) : undefined}
      restore={fill} canSteer={live.canSteer && !perm}
      pendingRuns={live.pendingRuns} directing={live.directing}
      services={session?.openCodeServices}
      modelOwner={session?.providerId === 'sysadmin' && (!session.kind || session.kind === 'chat') ? session.userId : undefined}
      showOpenCode={session?.providerId === 'sysadmin' && !!assistant && assistant.networkTier !== 'none'}
      openCode={busy || queued ? current?.request.meta?.executor || '' : openCode} setOpenCode={value => { setOpenCode(value); if (value !== openCode) setContinueChat(false) }}
      continueChat={continueChat} setContinueChat={setContinueChat}
      connected={wsOpen} auto={live.autoMode} toggleAuto={live.toggleAuto}
      busy={busy} queued={queued} shell={assistant?.capabilities?.shell}
      runs={run ? undefined : runs} reviewApproval={reviewApproval}
      resume={run?.state === 'review'} followUpNumber={followUpId ? run?.number : undefined} startsNewRun={!!run?.request.runId && !followUpId}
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
        <button type="button" className="rp-icon" onClick={() => {
            if (!showBrowser) metrics.visit?.('browser')
            setShowBrowser(!showBrowser)
          }}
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
      <div className={showBrowser ? 'chat-browser-split is-open' : 'chat-browser-split'}
        style={showBrowser ? { gridTemplateColumns: `minmax(0, 1fr) minmax(280px, ${browserWidth}%)` } : undefined}>
        <div className="chat-pane">
          {state && current?.state === state && current !== run && (
            reviewApproval ? (
              <button type="button" className="run-live-link run-live-review" onClick={reviewApproval} aria-haspopup="dialog">
                <RunStatus state={state} />Run #{current.number}<span className="rp-primary">{t('run.openApproval')}</span>
              </button>
            ) : (
              <Link className="run-live-link" to={`?run=${current.number}`}>
                <RunStatus state={state} />{t('run.latest')}<IconChevronRight />
              </Link>
            )
          )}
          <div ref={scroller} className="run-scroll chat-pane-scroll">
            <div className={run ? 'run-width run-detail' : 'run-width'}>
              {!run && tools}
              {!selected && session?.assistantId && notices.length > 0 && (
                <section className="routine-notices" aria-label={t('routines.section')}>
                  {notices.map(([key, notice]) => {
                    const { title, status, summary, routineRunKey } = notice.meta!
                    const label = status === 'succeeded' ? t('routines.runStatus.succeeded')
                      : status === 'failed' ? t('routines.runStatus.failed') : t('routines.runStatus.cancelled')
                    return <Link key={key} to={`/a/${session.assistantId}/routines/${encodeURIComponent(key)}?run=${encodeURIComponent(routineRunKey ?? '')}`}>
                      <span>{t('routines.section')} · <strong>{title}</strong></span>
                      <span data-status={status}>{label}</span>
                      <time dateTime={notice.createdAt}>{new Date(notice.createdAt).toLocaleString()}</time>
                      <IconChevronRight />
                      {summary && <small>{summary}</small>}
                    </Link>
                  })}
                </section>
              )}
              {selected && !run && (lookup && archived?.id !== lookup ? <Spin /> :
                <p role="alert" className="run-warning">{t('run.missing')}</p>)}
              {run ? (
                <Suspense fallback={<div className="rp-loading"><Spin /></div>}>
                  <RunDetail retry={!busy && !queued ? retry : undefined} key={run.number} run={run} assistantName={assistant?.name} latest={current === run}
                    launch={!busy && !queued && wsOpen && session?.providerId === 'sysadmin' && run.request.repository &&
                      (!original || configuredModel(original)) && original === openCode && repository === run.request.repository
                      ? (text, reviewOf) => {
                        live.submit(text, { repository: run.request.repository, executor: openCode || undefined, reviewOf })
                        setParams({ run: String(nextNumber) })
                      } : undefined}
                    reviewApproval={current === run ? reviewApproval : undefined} fill={fill} shell={assistant?.capabilities?.shell} />
                </Suspense>
              ) : composer}
            </div>
          </div>
          {reviewingApproval && perm && (
            <RunApproval key={perm.ticketId} live={live} number={current?.number}
              onClose={() => setDismissedTicket(perm.ticketId)} />
          )}
          {run && (
            <div className="run-dock">
              <div className="run-width">{tools}{composer}</div>
            </div>
          )}
        </div>
        {showBrowser && (
          <div className="chat-browser-side">
            <div
              className="chat-browser-divider"
              role="separator"
              aria-label="调整浏览器宽度"
              aria-orientation="vertical"
              aria-valuemin={30}
              aria-valuemax={72}
              aria-valuenow={browserWidth}
              tabIndex={0}
              title="拖动调整宽度，双击复原"
              onDoubleClick={() => setBrowserWidth(40)}
              onPointerDown={e => e.currentTarget.setPointerCapture(e.pointerId)}
              onPointerMove={e => {
                if (!e.currentTarget.hasPointerCapture(e.pointerId)) return
                const split = e.currentTarget.closest('.chat-browser-split')?.getBoundingClientRect()
                if (split?.width) resizeBrowser((split.right - e.clientX) * 100 / split.width)
              }}
              onKeyDown={e => {
                if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return
                e.preventDefault()
                resizeBrowser(browserWidth + (e.key === 'ArrowLeft' ? 5 : -5))
              }}
            />
            <AgentBrowserPanel key={id} sessionId={id} active busy={busy || live.browserSeen} onClose={() => setShowBrowser(false)} />
          </div>
        )}
      </div>
    </div>
  )
}
