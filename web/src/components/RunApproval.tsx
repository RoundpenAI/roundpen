import { useEffect, useRef, useState, type ReactNode } from 'react'
import { IconClose, IconShield } from '@douyinfe/semi-icons'
import { Spin } from '@douyinfe/semi-ui-19'
import type { StoredRun } from '../api'
import { useT } from '../i18n'
import { useAssistantLayout } from './AssistantLayout'
import { editSnippets } from '../lib/runs'
import { ProposedEdits } from './RunCoding'
import { approvalLabels } from '../lib/runs'
import { useRunSession } from '../lib/useRunSession'
import { localizePermissionTitle } from '../lib/localizePermission'

type Live = ReturnType<typeof useRunSession>

function ApprovalDialog({ children, onClose }: { children: ReactNode; onClose: () => void }) {
  const t = useT()
  const dialog = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    return () => el.close()
  }, [])
  return <dialog ref={dialog} className="dev-dialog approval-dialog" aria-label={t('run.reviewPrompt')} onCancel={onClose}>
    <button type="button" className="rp-icon" aria-label={t('workspace.close')} onClick={onClose}><IconClose /></button>
    {children}
  </dialog>
}

export function RunApproval({ live, number, onClose }: { live: Live; number?: number; onClose?: () => void }) {
  const t = useT()
  const { messages, perm } = live
  if (!perm) return null
  // The SSE request identifies the pending call. Its input may only be
  // available on the preceding tool event, including after a reconnect.
  const start = messages.findLastIndex(m => m.role === 'user' && m.meta?.type !== 'steer')
  const call = perm.requestId && messages.findLast((m, i) =>
    i > start && m.role === 'tool' && m.meta?.toolId === perm.requestId)
  const input = perm.input ?? (call && call.meta?.input)
  const approvalPreview = approvalInputPreview(input)
  const edits = call && (call.meta?.kind === 'edit' || ['ApplyPatch', 'Write', 'Edit'].includes(call.meta?.title ?? ''))
    && editSnippets(input).filter(e => e.before != null || e.after != null || e.content != null)
  const content = <section className="run-approval" aria-live="polite">
    <div className="run-width run-approval-request" role="region" aria-labelledby="approval-title">
      <h2 id="approval-title"><IconShield />{number && `Run #${number} · `}{t('run.reviewPrompt')}</h2>
      {perm.title && <p>{localizePermissionTitle(perm.title, t)}</p>}
      {edits && edits.length > 0 ? <ProposedEdits edits={edits} /> :
        approvalPreview?.summary && <pre className="run-target">{approvalPreview.summary}</pre>}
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
              disabled={live.deciding === perm.ticketId} onClick={() => void live.answerPerm(o)}
              title={o.kind !== 'allow_once' ? t('run.scope') : undefined}>
              {key ? t(key) : o.name || o.optionId}
            </button>
          )
        })}
      </div>
    </div>
  </section>
  return onClose ? <ApprovalDialog onClose={onClose}>{content}</ApprovalDialog> : content
}

// Inbox tickets know the session, not always the Run id. Connect in review
// mode and show whatever permission is currently pending on that session.
export function SessionApproval({ sessionId, ticketId, close }: {
  sessionId: string
  ticketId: string
  close: () => void
}) {
  const { refreshPending } = useAssistantLayout()
  const live = useRunSession(sessionId, refreshPending, 'review')
  const ticket = live.perm?.ticketId === ticketId ? ticketId : undefined
  const seen = useRef<string | undefined>(undefined)
  useEffect(() => {
    if (seen.current && seen.current !== ticket) close()
    else if (ticket) seen.current = ticket
  }, [ticket, close])
  if (ticket) return <RunApproval live={live} onClose={close} />
  return <ApprovalDialog onClose={close}>
    <ApprovalWait live={live} />
  </ApprovalDialog>
}

// Connect only while the user is reviewing this record. A session can already
// be on a newer Run by the time its history row is clicked.
export function StoredApproval({ run, close }: { run: StoredRun; close: () => void }) {
  const { refreshPending } = useAssistantLayout()
  const live = useRunSession(run.sessionId, refreshPending, 'review')
  const current = live.messages.findLast(m => m.role === 'user' && m.meta?.type !== 'steer')
  const ticket = current?.runId === run.id && (!live.perm?.runId || live.perm.runId === run.id)
    ? live.perm?.ticketId : undefined
  const seen = useRef<string | undefined>(undefined)
  useEffect(() => {
    if (seen.current && seen.current !== ticket) close()
    else if (ticket) seen.current = ticket
  }, [ticket, close])
  if (ticket) return <RunApproval live={live} number={run.number} onClose={close} />
  return <ApprovalDialog onClose={close}>
    <ApprovalWait live={live} />
  </ApprovalDialog>
}

function ApprovalWait({ live }: { live: Live }) {
  const t = useT()
  const [waited, setWaited] = useState(false)
  useEffect(() => {
    const timer = window.setTimeout(() => setWaited(true), 8000)
    return () => window.clearTimeout(timer)
  }, [])
  const waiting = !live.statusReady && !waited
  return <div className="dev-body" role="status">
    {live.error || (!waiting && live.wsDetail) || (waiting ? <Spin /> : t('run.noApproval'))}
  </div>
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
