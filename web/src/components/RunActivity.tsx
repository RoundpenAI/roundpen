import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import {
  IconChevronRight, IconDownload, IconFile, IconShield, IconTerminal,
} from '@douyinfe/semi-icons'
import { meWorkspace, type AgentMessage } from '../api'
import { useT } from '../i18n'
import { localizePermissionOptionName, localizePermissionTitle } from '../lib/localizePermission'
import { workspacePreviewHref } from '../lib/changeSet'
import type { Run, RunWork, WorkEntry } from '../lib/runs'
import { SentImages } from './RunImages'
import { splitImagePrompt } from '../lib/runDrafts'
import { downloadWorkspacePaths } from '../lib/workspaceDownload'
import { AppMarkdown } from './AppMarkdown'

// Keep large outputs out of the document until the individual step is opened.
function Step({ label, children, issue }: { label: ReactNode; children: ReactNode; issue?: boolean }) {
  const [open, setOpen] = useState(false)
  return <details data-issue={issue || undefined} onToggle={e => setOpen(e.currentTarget.open)}>
    <summary><IconChevronRight />{label}</summary>
    {open && <div className="run-preview">{children}</div>}
  </details>
}

function ToolDetails({ message, hint }: { message: AgentMessage; hint?: string }) {
  const t = useT()
  const { input, output, title } = message.meta ?? {}
  const format = (value: unknown) => typeof value === 'string' ? value : JSON.stringify(value, null, 2)
  return <>
    {title && <code>{title}</code>}
    {input != null && <pre aria-label={t('run.input')}>{format(input)}</pre>}
    <pre aria-label={t('run.output')}>{((output === 'error: user cancelled the question' || output === 'Permission rejected by user.') && hint)
        || format(output ?? message.content) || t('run.noOutput')}</pre>
  </>
}

function Decision({ message, issue, hint }: { message: AgentMessage; issue: boolean; hint?: string }) {
  const t = useT()
  const { title, optionId, options, outcome } = message.meta ?? {}
  const optionName = options?.find(o => o.optionId === optionId)?.name
  const choice = optionId && localizePermissionOptionName(optionId, optionName ?? '', t)
  const label = outcome === 'auto_deny' ? t('run.reject') : choice ||
    t(outcome === 'cancelled' ? 'run.cancelDecision' : 'run.decided')
  return <p className="run-decision" tabIndex={issue ? -1 : undefined} data-issue={issue || undefined}>
    <IconShield /><span>{title && localizePermissionTitle(title, t)}</span><strong>{label}</strong>
    {issue && hint && <small>{hint}</small>}
  </p>
}

export function WorkTime({ start, end, active }: { start: string; end?: string; active: boolean }) {
  const t = useT()
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    if (!active) return
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [active])
  const at = new Date(active ? now : end || start)
  const seconds = Math.max(0, Math.floor((at.getTime() - Date.parse(start)) / 1000))
  if (!Number.isFinite(seconds)) return <span>{t('run.updates')}</span>
  const duration = [seconds >= 3600 && Math.floor(seconds / 3600) + 'h',
    seconds >= 60 && Math.floor(seconds / 60) % 60 + 'm', seconds % 60 + 's'].filter(Boolean).join(' ')
  const clock = [at.getHours(), at.getMinutes()].map(n => String(n).padStart(2, '0')).join(':')
  return <>
    <span aria-live={active ? 'off' : undefined}>{t(active ? 'run.workingFor' : 'run.workedFor', { duration })}</span>
    {!active && <time dateTime={at.toISOString()} title={at.toLocaleString()}>{clock}</time>}
  </>
}

type EntryProps = { entry: WorkEntry; active: boolean; issue?: Run['issue']; hint?: string }

function WorkItem({ entry, active, issue, hint }: EntryProps) {
  const t = useT()
  switch (entry.type) {
    case 'progress':
      return <div className="work-note">
        {entry.legacy && <small>{t('run.updates')}</small>}
        <AppMarkdown className="run-markdown" raw={entry.text} />
      </div>
    case 'steer': {
      const { text, paths } = splitImagePrompt(entry.text)
      return <><p className="work-note work-steer">{t('coding.steered')} · {text}</p><SentImages paths={paths} /></>
    }
    case 'decision':
      return <Decision message={entry.message} issue={entry.message.id === issue?.target} hint={hint} />
    case 'file': {
      const { path, edit } = entry
      return <div className="run-file">
        <Step label={<><IconFile /><code>{path}</code></>}>
          {edit.replaceAll && <small>{t('run.all')}</small>}
          {edit.before != null && <pre aria-label={t('run.old')} className="before">{edit.before}</pre>}
          {edit.after != null && <pre aria-label={t('run.new')} className="after">{edit.after}</pre>}
          {edit.content != null && <pre aria-label={t('run.write')}>{edit.content}</pre>}
          <Link className="rp-link" to={workspacePreviewHref(path)}>{t('chat.changeset.openTitle')}</Link>
        </Step>
        <a className="rp-icon" href={meWorkspace.downloadUrl(path)} download
          title={t('run.download')} aria-label={t('run.download') + ' ' + path}><IconDownload /></a>
      </div>
    }
    case 'tool': {
      const { message, kind, failed } = entry.tool
      return <Step issue={message.id === issue?.target} label={<>
        <span>{t(`run.tool.${kind}`)}</span>
        {message.meta?.title && <span className="rp-truncate">{message.meta.title.split(' · ')[0]}</span>}
        {failed && <span className="exit-fail">{t('run.failed')}</span>}
        {message.meta?.status === 'cancelled' && <span>{t('run.cancelled')}</span>}
      </>}>
        <ToolDetails message={message} hint={message.id === issue?.step ? hint : undefined} />
      </Step>
    }
    case 'commands': {
      const { commands, first } = entry
      const failed = commands.filter(cmd => cmd.failed && !cmd.recovered).length
      const steps = commands.map((cmd, i) => (
        <Step key={cmd.id} issue={cmd.id === issue?.target} label={<>
          <IconTerminal /><span>{t('run.commandStep', { n: first + i })}</span>
          <span className={cmd.recovered || cmd.stale && !cmd.failed ? '' : cmd.failed ? 'exit-fail' : cmd.exitCode === 0 ? 'exit-ok' : ''}>
            {cmd.exitCode != null ? `exit ${cmd.exitCode}` : cmd.failed ? t('run.failed') :
              cmd.pending && active ? t('run.running') : t('run.unknown')}
          </span>
          {cmd.recovered ? <span>{t('coding.recovered')}</span> :
            cmd.stale && cmd.exitCode === 0 && <span>{t('coding.stale')}</span>}
        </>}>
          {cmd.workdir && <code>{cmd.workdir}</code>}
          <pre aria-label={t('run.input')}>{cmd.command}</pre>
          <pre aria-label={t('run.output')}>{(cmd.id === issue?.step && cmd.output === 'Permission rejected by user.' && hint) || cmd.output || t('run.noOutput')}</pre>
        </Step>
      ))
      if (active || commands.length === 1) return steps
      return <details className="work-batch">
        <summary><IconChevronRight /><IconTerminal />
          <span>{t('run.ranCommands', { n: commands.length })}</span>
          {failed > 0 && <span className="exit-fail">{t('run.toolFailures', { n: failed })}</span>}
        </summary>
        <div>{steps}</div>
      </details>
    }
  }
}

type Props = {
  focusIssue: number
  run: Run
  work: RunWork
  active: boolean
  finishedAt?: string
  reviewApproval?: () => void
}

export function RunActivity({ run, work, active, finishedAt, reviewApproval, focusIssue }: Props) {
  const t = useT()
  const [choice, setChoice] = useState<{ open: boolean; focus: number }>()
  const report = useRef<HTMLDetailsElement>(null)
  const issue = work === run.work ? run.issue : undefined
  const matched = useRef(0)
  const hint = issue?.reason === 'questionCancelled' ? t('run.questionHint')
    : issue?.reason === 'approvalCancelled' || issue?.reason === 'approvalRejected' ? t('run.deniedHint') : undefined
  const open = active || (focusIssue > (choice?.focus ?? 0) && !!issue?.target) || choice?.open
  useEffect(() => {
    if (!focusIssue || focusIssue === matched.current || !issue?.target || !report.current) return
    const entry = report.current.querySelector<HTMLElement>('[data-issue]')
    if (!entry) return
    matched.current = focusIssue
    for (let parent: HTMLElement | null = entry; parent && parent !== report.current; parent = parent.parentElement) {
      if (parent instanceof HTMLDetailsElement) parent.open = true
    }
    const anchor = entry.querySelector('summary') ?? entry
    anchor.focus({ preventScroll: true })
    anchor.scrollIntoView({ block: 'center' })
  }, [focusIssue, issue?.target, open])
  const pending = active && run.state === 'approval' && reviewApproval
  if (!pending && !work.entries.length) return null
  const files = open ? [...new Set(work.entries.flatMap(e => e.type === 'file' ? [e.path] : []))] : []
  const tree = open && <div className="run-evidence work-tree">
      {work.entries.map((entry, i) => <WorkItem key={i} entry={entry} active={active} issue={issue} hint={hint} />)}
      {pending && <button type="button" className="rp-primary" aria-haspopup="dialog" onClick={pending}>
        <IconShield aria-hidden="true" />{t('run.openApproval')}
      </button>}
      {files.length > 0 && <small>{t(run.request.repository ? 'run.trackedEvidence' : 'run.evidence')}
        {files.length > 1 && <button className="rp-link" onClick={() => downloadWorkspacePaths(files)}>
          <IconDownload />{t('chat.changeset.downloadAll')}
        </button>}
      </small>}
    </div>
  if (active) return <div className="run-work run-work-live">{tree}</div>
  return <details ref={report} className="run-work" open={open}>
    <summary className="run-work-bar" onClick={e => { e.preventDefault(); setChoice({ open: !open, focus: focusIssue }) }}>
      <IconChevronRight />
      <WorkTime active={false} start={work.started} end={finishedAt || work.ended} />
      {work.failures > 0 && <span className="exit-fail">{t('run.toolFailures', { n: work.failures })}</span>}
    </summary>
    {tree}
  </details>
}
