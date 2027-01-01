import { Fragment, useEffect, useRef, useState } from 'react'
import { Link, useLocation } from 'react-router-dom'
import { Spin, Toast } from '@douyinfe/semi-ui-19'
import {
  IconArrowLeft, IconCheckList, IconChevronDown, IconChevronRight, IconCopy,
  IconEdit, IconMore, IconRefresh,
} from '@douyinfe/semi-icons'
import { runsApi, type StoredRun } from '../api'
import { useT } from '../i18n'
import { configuredModel, openCodeLabel } from '../lib/openCode'
import { publicAsset } from '../lib/publicAsset'
import { activityCounts, runPrompt, runSessionUrl, type Run } from '../lib/runs'
import { CodingProgress, PatchReview } from './RunCoding'
import { RunProject } from './ProjectRuns'
import { RunActivity, WorkTime } from './RunActivity'
import { SentImages } from './RunImages'
import { splitImagePrompt } from '../lib/runDrafts'
import { RunStatus, RunTime } from './RunHome'
import { RunDelivery, RunOutputs } from './RunDelivery'
import { AppMarkdown } from './AppMarkdown'

function Request({ text: raw }: { text: string }) {
  const { text, paths } = splitImagePrompt(raw)
  const t = useT()
  const [expanded, setExpanded] = useState(false)
  const preview = Array.from(text.split('\n', 3).join('\n')).slice(0, 100).join('')
  return <div className="run-request">
    <SentImages paths={paths} />
    <h1>{expanded || preview === text ? text : preview.trimEnd() + '…'}</h1>
    {preview !== text && <button className="rp-link" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      {t(expanded ? 'run.fold' : 'run.prompt')}<IconChevronDown />
    </button>}
  </div>
}

type DetailProps = {
  launch?: (text: string, reviewOf?: string) => void
  run: Run
  latest: boolean
  assistantName?: string
  fill?: (text: string) => void
  retry?: () => void
  reviewApproval?: () => void
  stored?: StoredRun
  back?: string
  shell?: boolean
}

function MoreActions({ run, fill, retry, active }: Pick<DetailProps, 'run' | 'fill' | 'retry'> & { active: boolean }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  if (!fill && active) return null
  const copySummary = async () => {
    const summary = [
      `Run #${run.number} · ${t(`run.${run.issue?.reason ?? run.state}`)}`,
      runPrompt(run.request), run.reply, activityCounts(run, t),
      run.failures ? t('run.toolFailures', { n: run.failures }) : '',
    ]
    try {
      await navigator.clipboard.writeText(summary.filter(Boolean).join('\n'))
      Toast.success(t('run.copied'))
    } catch {
      Toast.error(t('run.copyError'))
    }
  }
  return <div className="run-more"
    onBlur={e => { if (!e.currentTarget.contains(e.relatedTarget)) setOpen(false) }}
    onKeyDown={e => {
      if (e.key !== 'Escape') return
      setOpen(false)
      e.currentTarget.querySelector('button')?.focus()
    }}>
    <button type="button" className="rp-icon" title={t('run.actions')} aria-label={t('run.actions')}
      aria-expanded={open} onClick={() => setOpen(!open)}><IconMore /></button>
    {open && <div className="run-actions" onClick={() => setOpen(false)}>
      {fill && <button className="rp-link" onClick={() => fill(runPrompt(run.request))}><IconEdit />{t('run.repeat')}</button>}
      {retry && run.request.runId && !active && <button className="rp-link" onClick={retry}><IconRefresh />{t('run.rerun')}</button>}
      {!active && <button className="rp-link" onClick={copySummary}><IconCopy />{t('run.copy')}</button>}
    </div>}
  </div>
}

export function RunDetail({ run, latest, assistantName, fill, shell, retry, stored, back, reviewApproval, launch }: DetailProps) {
  const t = useT()
  const active = ['queued', 'running', 'approval'].includes(run.state)
  const id = run.request.runId
  const [metadata, setMetadata] = useState<StoredRun>()
  const [failedID, setFailedID] = useState('')
  const [version, refresh] = useState(0)
  const record = stored ?? (metadata?.id === id ? metadata : undefined)
  const sessionUrl = stored?.assistantId && runSessionUrl(stored)
  const { hash } = useLocation()
  const [focusIssue, revealIssue] = useState(hash === '#issue' ? 1 : 0)
  const warning = useRef<HTMLParagraphElement>(null)
  const status = <RunStatus state={run.state} reason={run.issue?.reason} />
  const issue = run.issue && <button type="button" className="rp-link run-review" onClick={() => revealIssue(n => n + 1)}>
    {status}<IconChevronRight />
  </button>
  useEffect(() => {
    if (focusIssue && !run.issue?.target) warning.current?.scrollIntoView({ block: 'center' })
  }, [focusIssue, run.issue?.target])
  const latestPromptId = run.followUps.at(-1)?.request.id
  const lastPrompt = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (latestPromptId) lastPrompt.current?.scrollIntoView({ block: 'start' })
  }, [latestPromptId])
  const approval = run.state === 'approval' && reviewApproval && (
    <button type="button" className="rp-link run-review" aria-label={t('run.approval')} aria-haspopup="dialog" onClick={reviewApproval}>
      {status}<IconChevronRight />
    </button>
  )
  // Live results need the final project and delivery state, not the full transcript.
  useEffect(() => {
    if (!id || active || stored) return
    const controller = new AbortController()
    runsApi.metadata(id, controller.signal).then(data => {
      if (!controller.signal.aborted) setMetadata(data.run)
    }).catch(() => {
      if (!controller.signal.aborted) setFailedID(id)
    })
    return () => controller.abort()
  }, [id, active, stored, version])
  const canCheck = !run.request.meta?.reviewOf && fill && latest && shell !== false && Boolean(run.files.size || run.commands.length || run.request.repository)
    && (run.state === 'finished' || run.state === 'review')
  const copyReply = async () => {
    if (!run.reply) return
    try {
      await navigator.clipboard.writeText(run.reply)
      Toast.success(t('run.replyCopied'))
    } catch {
      Toast.error(t('run.copyError'))
    }
  }
  return (
    <>
      {stored && <div className="run-detail-bar">
        <Link to={back || '/runs'} className="rp-link"><IconArrowLeft />{t('run.history')}</Link>
        <div className="run-meta">
          {stored.retryOf && <Link to={'/runs/' + stored.retryOf}>{t('run.original')}</Link>}
          {sessionUrl && <Link className="rp-link" to={sessionUrl}>
            {t('run.openSession')}<IconChevronRight />
          </Link>}
        </div>
      </div>}
      {record && <RunProject key={'project-' + record.id} stored={record} active={active} />}
      <Request text={runPrompt(run.request)} />
      {run.followUps.map(({ request, priorReply, priorError, priorWork }) => (
        <Fragment key={request.id}>
          <RunActivity run={run} work={priorWork} active={false} focusIssue={0} />
          {priorReply && <AppMarkdown className="run-markdown" raw={priorReply} />}
          {priorError && <details className="run-error">
            <summary>{t('run.errorDetail')}</summary><pre>{priorError}</pre>
          </details>}
          <div className="run-follow-up" ref={request.id === latestPromptId ? lastPrompt : undefined}>
            <Request text={runPrompt(request)} />
          </div>
        </Fragment>
      ))}
      <CodingProgress run={run} active={active} stored={record} fill={launch ? fill : undefined} />
      <section className="run-answer">
        <div className="run-byline">
          <img src={publicAsset('favicon.svg')} width="20" height="20" alt="" />
          <strong className="rp-truncate">{run.request.meta?.executor
            ? openCodeLabel(t, run.request.meta.executor, run.model)
            : assistantName || stored?.assistantName || 'Roundpen'}</strong>
          <span role="status">
            {run.state === 'running' ? <span className="run-progress"><Spin size="small" />
              <WorkTime active start={run.work.started} />
              <span>{run.pending ? t(`run.phase.${run.pending}`) : t(run.reply ? 'run.writing' : 'run.working')}</span>
            </span> : run.state === 'approval' ? <span className="run-progress">
              {approval || status}<WorkTime active start={run.work.started} />
            </span> : issue || status}
          </span>
          <RunTime iso={stored?.startedAt || run.request.createdAt} />
          <MoreActions run={run} fill={fill} retry={retry} active={active} />
        </div>
        <RunActivity key={latestPromptId ?? run.request.id} focusIssue={focusIssue} run={run} work={run.work}
          finishedAt={record?.finishedAt} active={active} reviewApproval={reviewApproval} />
        {run.reply && (run.request.meta?.reviewOf
          ? active ? <pre>{run.reply}</pre> : <PatchReview run={run} fix={run.state === 'finished' ? launch : undefined} />
          : <AppMarkdown className="run-markdown" raw={run.reply} />)}
        {!active && <RunOutputs outputs={record?.outputs} />}
        {run.error && <details className="run-error">
          <summary>{t('run.errorDetail')}</summary>
          <pre>{run.error}</pre>
        </details>}
        {run.issue && !run.issue.target && <p ref={warning} className="run-warning">{t('run.incomplete')}</p>}
        {run.issue && sessionUrl && !run.request.repository && (!run.request.meta?.executor || configuredModel(run.request.meta?.executor)) &&
          <Link className="rp-link" to={sessionUrl + '#issue'}>{t('run.resumeInSession')}<IconChevronRight /></Link>}
        {!active && (run.reply || canCheck) && <div className="run-followups">
          {run.reply && <button className="rp-icon" title={t('run.copyReply')} aria-label={t('run.copyReply')}
            onClick={copyReply}><IconCopy /></button>}
          {launch && id && record?.patchBytes && !record.git.issue && ['finished','review'].includes(record.status)
            ? record.patchBytes > 96 * 1024 ? <small>{t('coding.reviewLimit')}</small>
            : <button className="rp-link" onClick={() => launch(t('coding.reviewPrompt'), id)}>{t('coding.review')}</button> : null}
          {canCheck && <button className="rp-link" onClick={() => fill(t('run.checkTask'))}><IconCheckList />{t('run.check')}</button>}
        </div>}
      </section>
      {run.request.repository && !run.request.meta?.reviewOf && id && !active && (
        record ? <RunDelivery key={record.id} run={record} />
          : failedID === id ? <button className="rp-link" onClick={() => { setFailedID(''); refresh(v => v + 1) }}>
            {t('run.retry')} · Git Diff
          </button> : <Spin size="small" />
      )}
    </>
  )
}
