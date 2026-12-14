import { useMemo, useState } from 'react'
import { Link } from 'react-router-dom'
import { AIChatDialogue, Spin, Toast } from '@douyinfe/semi-ui-19'
import {
  IconArrowLeft, IconCheckList, IconChevronRight, IconCopy, IconDownload, IconFile,
  IconFolder, IconRefresh, IconTerminal,
} from '@douyinfe/semi-icons'
import { meWorkspace, type StoredRun } from '../api'
import { useT } from '../i18n'
import { approvalLabels, type Run } from '../lib/runs'
import { agentMessagesToSemi } from '../lib/semiChatAdapter'
import { chatDialogueRenderConfig } from './chatDialogueRender'
import { RunStatus, RunTime } from './RunHome'
import { RunDelivery } from './RunDelivery'

const roleConfig = { user: { name: '' }, assistant: { name: '' }, system: { name: '' } }
const renderConfig = chatDialogueRenderConfig()

function Report({ run }: { run: Run }) {
  const t = useT()
  const copy = async () => {
    const summary = [
      `Run #${run.number} · ${t(`run.${run.state}`)}`,
      run.request.content, run.error || run.reply,
      run.request.repository && run.request.runId ? 'Git · ' + run.request.repository + ' · ' + location.origin + '/runs/' + run.request.runId : '',
      run.failures ? t('run.failureCount', { n: run.failures }) : '',
      run.files.size ? t('run.edits') : t('run.noWrites'), ...Array.from(run.files.keys()),
      run.commands.length ? t('run.commands') : t('run.noCommands'), ...run.commands.map(cmd => {
        const status = cmd.failed ? t('run.failed') : cmd.exitCode === 0 ? 'OK' : t('run.unknown')
        return `[${status}] ${cmd.command}${cmd.exitCode != null ? ' (exit ' + cmd.exitCode + ')' : ''}`
      }),
    ]
    try {
      await navigator.clipboard.writeText(summary.filter(Boolean).join('\n'))
      Toast.success(t('run.copied'))
    } catch {
      Toast.error(t('run.copyError'))
    }
  }
  const active = run.state === 'running' || run.state === 'approval' || run.state === 'queued'
  const hasFiles = run.files.size > 0
  const hasCommands = run.commands.length > 0
  const empty = !hasFiles && !hasCommands
  const [open, setOpen] = useState(hasFiles || hasCommands || run.failures > 0)
  return (
    <details className="run-report" open={open} onToggle={e => setOpen(e.currentTarget.open)}>
      <summary className="run-report-bar">
        <h2>{t('run.summary')}
          {(hasFiles || hasCommands) && (
            <span>{[
              hasFiles ? t('run.fileCount', { n: run.files.size }) : '',
              hasCommands ? t('run.commandCount', { n: run.commands.length }) : '',
            ].filter(Boolean).join(' · ')}</span>
          )}
        </h2>
        <Link className="rp-link" to="/workspace" onClick={e => e.stopPropagation()}>
          <IconFolder />{t('nav.workspace')}
        </Link>
        {!active && (
          <button type="button" className="rp-link" onClick={e => { e.preventDefault(); e.stopPropagation(); void copy() }}>
            <IconCopy />{t('run.copy')}
          </button>
        )}
      </summary>
      {run.failures > 0 && <p className="run-warning">{t('run.failureCount', { n: run.failures })}</p>}
      <div className="run-evidence">
        {empty ? (
          <p className="run-empty-line">{t('run.noWrites')}</p>
        ) : (
          <>
            {hasFiles && (
              <>
                <h3>{t('run.edits')}<span>{run.files.size}</span></h3>
                {Array.from(run.files, ([path, edits]) => (
                  <div className="run-file" key={path}>
                    <details>
                      <summary><IconChevronRight /><IconFile /><code>{path}</code></summary>
                      {edits.map(edit => (
                        <div key={edit.id} className="run-preview">
                          {edit.replaceAll && <small>{t('run.all')}</small>}
                          {edit.before != null && <pre aria-label={t('run.old')} className="before">{edit.before}</pre>}
                          {edit.after != null && <pre aria-label={t('run.new')} className="after">{edit.after}</pre>}
                          {edit.content != null && <pre aria-label={t('run.write')}>{edit.content}</pre>}
                        </div>
                      ))}
                    </details>
                    <a className="rp-icon" href={meWorkspace.downloadUrl(path)} download
                      title={t('run.download')} aria-label={t('run.download') + ' ' + path}><IconDownload /></a>
                  </div>
                ))}
              </>
            )}
            {hasCommands && (
              <>
                <h3>{t('run.commands')}<span>{run.commands.length}</span></h3>
                {run.commands.map(cmd => (
                  <details key={cmd.id} className="run-command">
                    <summary>
                      <IconChevronRight /><IconTerminal /><code>{cmd.command}</code>
                      <span className={cmd.failed ? 'exit-fail' : cmd.exitCode === 0 ? 'exit-ok' : undefined}>
                        {cmd.exitCode != null ? `exit ${cmd.exitCode}` : cmd.failed ? t('run.failed') :
                          cmd.pending && active ? t('run.running') : t('run.unknown')}
                      </span>
                    </summary>
                    <div className="run-preview">
                      {cmd.workdir && <code>{cmd.workdir}</code>}
                      <pre>{cmd.output || t('run.noOutput')}</pre>
                    </div>
                  </details>
                ))}
              </>
            )}
            <small>{t(run.request.repository ? 'run.trackedEvidence' : 'run.evidence')}</small>
          </>
        )}
      </div>
    </details>
  )
}

type DetailProps = {
  run: Run
  latest: boolean
  fill?: (text: string) => void
  retry?: () => void
  stored?: StoredRun
  back?: string
  shell?: boolean
}

export function RunDetail({ run, latest, fill, shell, retry, stored, back }: DetailProps) {
  const t = useT()
  const chats = useMemo(() => agentMessagesToSemi(run.events.flatMap(m => {
    if (m.meta?.type === 'error' || m.meta?.type === 'end') return []
    if (m.role !== 'permission' && m.meta?.type !== 'permission') return [m]
    if (m.meta?.outcome === 'requested' || m.meta?.outcome === 'auto') return []
    const id = m.meta?.optionId
    const label = id && Object.hasOwn(approvalLabels, id)
      ? t(approvalLabels[id as keyof typeof approvalLabels]) : id
    return [{ ...m, content: label || t('run.cancelDecision') }]
  })), [run.events, t])
  const active = ['queued', 'running', 'approval'].includes(run.state)
  const [title, ...body] = run.request.content.split('\n')
  return (
    <>
      <div className="run-detail-bar">
        <Link to={back || "."} className="rp-link"><IconArrowLeft />{t(stored ? 'run.history' : 'run.back')}</Link>
        <div className="run-followups">
          {stored?.assistantId && (
            <Link className="rp-link" to={`/a/${stored.assistantId}/s/${stored.sessionId}?run=${run.number}&record=${stored.id}`}>
              {t('run.openSession')}<IconChevronRight />
            </Link>
          )}
          {fill && <button className="rp-link" onClick={() => fill(run.request.content)}><IconRefresh />{t('run.repeat')}</button>}
          {retry && run.request.runId && !active && <button className="rp-link" onClick={retry}>{t('run.rerun')}</button>}
          {fill && latest && shell !== false && (run.state === 'finished' || run.state === 'review') &&
            <button className="rp-link" onClick={() => fill(t('run.checkTask'))}><IconCheckList />{t('run.check')}</button>}
        </div>
      </div>
      <div className="run-meta">
        <RunStatus state={run.state} />
        {stored ? <span>{stored.assistantName} · #{run.number}</span> : run.request.runId
          ? <Link to={'/runs/' + run.request.runId}>#{run.number}</Link> : <span>#{run.number}</span>}
        {stored?.retryOf && <Link to={'/runs/' + stored.retryOf}>{t('run.original')}</Link>}
        <RunTime iso={stored?.startedAt || run.request.createdAt} />
      </div>
      <h1 className="run-goal">{title}</h1>
      {body.length > 0 && <details className="run-prompt" open={body.length <= 3 && run.request.content.length <= 400}>
        <summary>{t('run.prompt')}</summary><p>{body.join('\n')}</p>
      </details>}
      {run.request.repository && run.request.runId && !active && (
        <RunDelivery key={run.request.runId} id={run.request.runId} stored={stored} />
      )}
      {chats.length > 0 && <div className="run-activity">
        <AIChatDialogue align="leftRight" mode="bubble" chats={chats}
          roleConfig={roleConfig} dialogueRenderConfig={renderConfig} />
      </div>}
      {(run.state === 'running' || run.state === 'queued') && (
        <div className="run-progress" role="status"><Spin size="small" />{t(`run.${run.state}`)}…</div>
      )}
      {run.error && <p className="run-warning" role="alert">{run.error}</p>}
      {run.state === 'review' && !run.failures && <p className="run-warning">{t('run.incomplete')}</p>}
      {run.state !== 'queued' && <Report run={run} />}
    </>
  )
}
