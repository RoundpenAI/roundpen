import { useState } from 'react'
import { Link } from 'react-router-dom'
import { MarkdownRender, Spin, Toast } from '@douyinfe/semi-ui-19'
import {
  IconArrowLeft, IconCheckList, IconChevronDown, IconChevronRight, IconCopy,
  IconEdit, IconMore, IconRefresh,
} from '@douyinfe/semi-icons'
import type { StoredRun } from '../api'
import { useT } from '../i18n'
import { publicAsset } from '../lib/publicAsset'
import { activityCounts, runPrompt, type Run } from '../lib/runs'
import { RunActivity } from './RunActivity'
import { RunStatus, RunTime } from './RunHome'
import { RunDelivery } from './RunDelivery'

function Request({ text }: { text: string }) {
  const t = useT()
  const [expanded, setExpanded] = useState(false)
  const preview = Array.from(text.split('\n', 3).join('\n')).slice(0, 100).join('')
  return <div className="run-request">
    <h1>{expanded || preview === text ? text : preview.trimEnd() + '…'}</h1>
    {preview !== text && <button className="rp-link" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      {t(expanded ? 'run.fold' : 'run.prompt')}<IconChevronDown />
    </button>}
  </div>
}

type DetailProps = {
  run: Run
  latest: boolean
  assistantName?: string
  fill?: (text: string) => void
  retry?: () => void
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
      `Run #${run.number} · ${t(`run.${run.state}`)}`,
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

export function RunDetail({ run, latest, assistantName, fill, shell, retry, stored, back }: DetailProps) {
  const t = useT()
  const active = ['queued', 'running', 'approval'].includes(run.state)
  const canCheck = fill && latest && shell !== false && Boolean(run.files.size || run.commands.length || run.request.repository)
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
          {stored.assistantId && <Link className="rp-link" to={`/a/${stored.assistantId}/s/${stored.sessionId}?run=${run.number}&record=${stored.id}`}>
            {t('run.openSession')}<IconChevronRight />
          </Link>}
        </div>
      </div>}
      <Request text={runPrompt(run.request)} />
      <section className="run-answer">
        <div className="run-byline">
          <img src={publicAsset('favicon.svg')} width="20" height="20" alt="" />
          <strong className="rp-truncate">{assistantName || stored?.assistantName || 'Roundpen'}</strong>
          <span role="status">
            {run.state === 'running' ? <span className="run-progress"><Spin size="small" />
              {run.pending ? t(`run.phase.${run.pending}`) : t(run.reply ? 'run.writing' : 'run.working')}
            </span> : <RunStatus state={run.state} />}
          </span>
          <RunTime iso={stored?.startedAt || run.request.createdAt} />
          <MoreActions run={run} fill={fill} retry={retry} active={active} />
        </div>
        {run.reply && <MarkdownRender className="run-markdown" raw={run.reply} format="md" />}
        {run.error && <details className="run-error">
          <summary>{t('run.errorDetail')}</summary>
          <pre>{run.error}</pre>
        </details>}
        {run.state === 'review' && !run.failures && <p className="run-warning">{t('run.incomplete')}</p>}
        {!active && (run.reply || canCheck) && <div className="run-followups">
          {run.reply && <button className="rp-icon" title={t('run.copyReply')} aria-label={t('run.copyReply')}
            onClick={copyReply}><IconCopy /></button>}
          {canCheck && <button className="rp-link" onClick={() => fill(t('run.checkTask'))}><IconCheckList />{t('run.check')}</button>}
        </div>}
      </section>
      {run.request.repository && run.request.runId && !active && (
        <RunDelivery key={run.request.runId} id={run.request.runId} stored={stored} />
      )}
      <RunActivity run={run} active={active} />
    </>
  )
}
