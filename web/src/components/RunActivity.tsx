import { useEffect, useRef, useState, type ReactNode } from 'react'
import { Link } from 'react-router-dom'
import {
  IconChevronRight, IconDownload, IconFile, IconList, IconShield, IconTerminal,
} from '@douyinfe/semi-icons'
import { meWorkspace, type AgentMessage } from '../api'
import { useT } from '../i18n'
import { localizePermissionTitle } from '../lib/localizePermission'
import { workspacePreviewHref } from '../lib/changeSet'
import { activityCounts, approvalLabels, type Run } from '../lib/runs'
import { downloadWorkspacePaths } from '../lib/workspaceDownload'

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
  const choice = optionId && Object.hasOwn(approvalLabels, optionId)
    ? t(approvalLabels[optionId as keyof typeof approvalLabels])
    : options?.find(o => o.optionId === optionId)?.name
  const label = outcome === 'auto_deny' ? t('run.reject') : choice ||
    t(outcome === 'cancelled' ? 'run.cancelDecision' : 'run.decided')
  return <p className="run-decision" tabIndex={issue ? -1 : undefined} data-issue={issue || undefined}>
    <IconShield /><span>{title && localizePermissionTitle(title, t)}</span><strong>{label}</strong>
    {issue && hint && <small>{hint}</small>}
  </p>
}

export function RunActivity({ run, active, reviewApproval, focusIssue }: { focusIssue: number; run: Run; active: boolean; reviewApproval?: () => void }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  const report = useRef<HTMLDetailsElement>(null)
  const target = run.issue?.target
  const matched = useRef(0)
  const hint = run.issue?.reason === 'questionCancelled' ? t('run.questionHint')
    : run.issue?.reason === 'approvalCancelled' || run.issue?.reason === 'approvalRejected' ? t('run.deniedHint') : undefined
  useEffect(() => {
    if (!focusIssue || focusIssue === matched.current || !target || !report.current) return
    // Both levels mount their contents lazily. The outer toggle first
    // renders the log, then the matched step can be opened and focused.
    report.current.open = true
    const entry = report.current.querySelector<HTMLElement>('[data-issue]')
    if (!entry) return
    matched.current = focusIssue
    if (entry instanceof HTMLDetailsElement) entry.open = true
    const anchor = entry.querySelector('summary') ?? entry
    anchor.focus({ preventScroll: true })
    anchor.scrollIntoView({ block: 'center' })
  }, [focusIssue, target, open])
  const counts = activityCounts(run, t)
  const pending = run.state === 'approval' && reviewApproval
  if (!pending && !counts && !run.decisions.length && !run.updates.length) return null
  return <details ref={report} className="run-report" onToggle={e => setOpen(e.currentTarget.open)}>
    <summary className="run-report-bar">
      <IconList /><span>{t('run.log')}</span>
      {counts && <span className="run-tally">{counts}</span>}
      {run.failures > 0 && <span className="exit-fail">{t('run.toolFailures', { n: run.failures })}</span>}
      <IconChevronRight />
    </summary>
    {open && <div className="run-evidence">
      {run.files.size > 0 && <>
        <h3>{t('run.edits')}<span>{run.files.size}</span>
          {run.files.size > 1 && <button className="rp-link" onClick={() => downloadWorkspacePaths([...run.files.keys()])}>
            <IconDownload />{t('chat.changeset.downloadAll')}
          </button>}
        </h3>
        {Array.from(run.files, ([path, edits]) => (
          <div className="run-file" key={path}>
            <Step label={<><IconFile /><code>{path}</code></>}>
              {edits.map(edit => (
                <div key={edit.id}>
                  {edit.replaceAll && <small>{t('run.all')}</small>}
                  {edit.before != null && <pre aria-label={t('run.old')} className="before">{edit.before}</pre>}
                  {edit.after != null && <pre aria-label={t('run.new')} className="after">{edit.after}</pre>}
                  {edit.content != null && <pre aria-label={t('run.write')}>{edit.content}</pre>}
                </div>
              ))}
              <Link className="rp-link" to={workspacePreviewHref(path)}>{t('chat.changeset.openTitle')}</Link>
            </Step>
            <a className="rp-icon" href={meWorkspace.downloadUrl(path)} download
              title={t('run.download')} aria-label={t('run.download') + ' ' + path}><IconDownload /></a>
          </div>
        ))}
        <small>{t(run.request.repository ? 'run.trackedEvidence' : 'run.evidence')}</small>
      </>}
      {run.commands.length > 0 && <>
        <h3>{t('run.commands')}<span>{run.commands.length}</span></h3>
        {run.commands.map((cmd, i) => (
          <Step key={cmd.id} issue={cmd.id === target} label={<>
            <IconTerminal /><span>{t('run.commandStep', { n: i + 1 })}</span>
            <span className={cmd.failed ? 'exit-fail' : cmd.exitCode === 0 ? 'exit-ok' : undefined}>
              {cmd.exitCode != null ? `exit ${cmd.exitCode}` : cmd.failed ? t('run.failed') :
                cmd.pending && active ? t('run.running') : t('run.unknown')}
            </span>
          </>}>
            {cmd.workdir && <code>{cmd.workdir}</code>}
            <pre aria-label={t('run.input')}>{cmd.command}</pre>
            <pre aria-label={t('run.output')}>{(cmd.id === run.issue?.step && cmd.output === 'Permission rejected by user.' && hint) || cmd.output || t('run.noOutput')}</pre>
          </Step>
        ))}
      </>}
      {run.otherTools.length > 0 && <>
        <h3>{t('run.tools')}<span>{run.otherTools.length}</span></h3>
        {run.otherTools.map(({ message, kind, failed }) => (
          <Step key={message.id} issue={message.id === target} label={<>
            <span>{t(`run.tool.${kind}`)}</span>
            {failed && <span className="exit-fail">{t('run.failed')}</span>}
            {message.meta?.status === 'cancelled' && <span>{t('run.cancelled')}</span>}
          </>}>
            <ToolDetails message={message} hint={message.id === run.issue?.step ? hint : undefined} />
          </Step>
        ))}
      </>}
      {(pending || run.decisions.length > 0) && <>
        <h3>{t('run.decisions')}</h3>
        {pending && <button type="button" className="rp-primary" aria-haspopup="dialog" onClick={pending}>
          <IconShield aria-hidden="true" />{t('run.openApproval')}
        </button>}
        {run.decisions.map(m => <Decision key={m.id} message={m} issue={m.id === target} hint={hint} />)}
      </>}
      {run.updates.length > 0 && <Step label={t('run.updates')}>
        {run.updates.map((text, i) => <p key={i}>{text}</p>)}
      </Step>}
    </div>}
  </details>
}
