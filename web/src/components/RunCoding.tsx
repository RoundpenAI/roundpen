import { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { useT } from '../i18n'
import { editSnippets, type Run } from '../lib/runs'
import { Patch } from './RunDelivery'
import { api, runsApi, type StoredRun } from '../api'

type Finding = { path: string; line: number; severity: string; note: string }
type Report = { summary: string; findings: Finding[] }

function report(raw: string): Report | undefined {
  try {
    const data = JSON.parse(raw.trim().replace(/^```(?:json)?\s*/i, '').replace(/\s*```$/, ''))
    if (typeof data?.summary === 'string' && Array.isArray(data.findings) && data.findings.every((f: Finding) =>
      typeof f?.path === 'string' && Number.isSafeInteger(f.line) && f.line > 0 && typeof f.note === 'string'
      && typeof f.severity === 'string')) return data
  } catch { /* Keep the original reply for models without structured output. */ }
}

export function PatchReview({ run, fix }: { run: Run; fix?: (text: string) => void }) {
  const t = useT()
  const [selected, setSelected] = useState<number[]>([])
  const data = report(run.reply ?? '')
  return <div className="coding-review">
    <Link className="rp-link" to={'/runs/' + run.request.meta?.reviewOf}>{t('coding.source')}</Link>
    {data ? <>
      <p>{data.summary}</p>
      {data.findings.map((f, i) => <label key={i}>
        {fix && <input type="checkbox" checked={selected.includes(i)}
          onChange={e => setSelected(e.target.checked ? [...selected, i] : selected.filter(n => n !== i))} />}
        <span><code>{f.severity} · {f.path}:{f.line}</code> {f.note}</span>
      </label>)}
      {fix && data.findings.length > 0 && <button className="rp-primary" disabled={!selected.length}
        onClick={() => fix(t('coding.fixPrompt') + '\n' + selected.map(i => {
          const f = data.findings[i]
          return f.path + ':' + f.line + ' — ' + f.note
        }).join('\n'))}>{t('coding.fix')}</button>}
    </> : <pre>{run.reply}</pre>}
  </div>
}

function Delta({ before, after }: { before?: string; after?: string }) {
  return <pre>{before != null && <span className="removed">{'- ' + before.split('\n').join('\n- ') + '\n'}</span>}
    {after != null && <span className="added">{'+ ' + after.split('\n').join('\n+ ')}</span>}</pre>
}

export function ProposedEdits({ edits }: { edits: ReturnType<typeof editSnippets> }) {
  const t = useT()
  return <div className="coding-log"><strong>{t('coding.preview')}</strong>
    {edits.map((e, i) => <details key={i} open={i === 0}><summary>{e.path}</summary>
      <Delta before={e.before} after={e.after ?? e.content} /></details>)}
  </div>
}

// Refresh after completed operations only while the user is reading the diff.
function LivePatch({ id, revision }: { id: string; revision: number }) {
  const t = useT()
  const [open, setOpen] = useState(false)
  const [version, refresh] = useState(0)
  const [diff, setDiff] = useState<string>()
  const [failed, setFailed] = useState(false)
  useEffect(() => {
    if (!open) return
    const controller = new AbortController()
    const { signal } = controller
    const timer = window.setTimeout(() => {
      setFailed(false)
      setDiff(undefined)
      api<string>(runsApi.patchUrl(id) + '?preview=1', { signal })
        .then(text => { if (!signal.aborted) setDiff(text) })
        .catch(() => { if (!signal.aborted) setFailed(true) })
    }, 450)
    return () => { clearTimeout(timer); controller.abort() }
  }, [id, open, revision, version])
  return <details onToggle={e => setOpen(e.currentTarget.open)}>
    <summary>{t('coding.livePatch')}</summary>
    <button type="button" className="rp-link" onClick={() => refresh(n => n + 1)}>{t('run.retry')}</button>
    {failed ? <p>{t('coding.previewFailed')}</p> : diff == null ? '…' :
      diff ? <Patch text={diff} /> : <p>{t('coding.noDiff')}</p>}
  </details>
}

function Elapsed({ start }: {start: string}) {
  const [now, setNow] = useState(Date.now)
  useEffect(() => {
    const timer = window.setInterval(() => setNow(Date.now()), 1000)
    return () => clearInterval(timer)
  }, [])
  return <span>{Math.max(0, Math.floor((now - Date.parse(start)) / 1000))}s</span>
}

const check = /^(?:go test|go build|cargo (?:test|check|build)|(?:npm|pnpm|yarn|bun) (?:run )?(?:test|build|lint|typecheck)|(?:python3? -m )?pytest|make (?:test|check|build)|node --test|npx (?:vitest|playwright test|tsc)|mvn test|\.\/gradlew test)(?:\s|$)/

type Props = {run: Run; active: boolean; stored?: StoredRun; fill?: (text: string) => void}

export function CodingProgress({ run, active, stored, fill }: Props) {
  const t = useT()
  const repo = run.request.repository
  const explore = run.otherTools.filter(item => ['search','explore'].includes(item.kind))
  const searches = explore.filter(item => item.kind === 'search').length
  const commands = run.commands.filter(c => active || c.job || check.test(c.command.trim()))
  const checks = commands.filter(c => check.test(c.command.trim()))
  if (!repo && !run.plan.length && !run.steers.length) return null
  if (run.request.meta?.reviewOf) return null
  return <section className="coding-log" aria-label={t('coding.plan')}>
    {repo && <code>{repo}{run.rules && ' · ' + run.rules}</code>}
    {!!run.plan.length && <ol>{run.plan.map((step, i) =>
      <li key={i} className={step.status}>{step.status === 'completed' ? '✓' : step.status === 'in_progress' ? '●' : '○'} {step.content}</li>)}</ol>}
    {run.steers.map((s, i) => <p key={i}>{t('coding.steered')} · {s}</p>)}
    {active && explore.length > 0 && <details><summary>{t('coding.explore', { n: explore.length - searches, s: searches })}</summary>
      {explore.map(({message: m, failed}) => {
        const input = m.meta?.input as Record<string, unknown> | undefined
        return <div key={m.id}>{failed ? '× ' : ''}{m.meta?.title} <code>{String(input?.pattern ?? input?.file_path ?? m.meta?.changes?.[0]?.path ?? '')}</code></div>
      })}</details>}
    {active && repo && run.request.runId && <LivePatch id={run.request.runId}
      revision={Array.from(run.files.values()).reduce((n, ops) => n + ops.length, 0) + commands.filter(c => !c.pending).length} />}
    {active && !!run.files.size && <><strong>{t('coding.edits')}</strong>
      {Array.from(run.files, ([path, rows]) => <details key={path}><summary>{path}</summary>
        {rows.map(e => <Delta key={e.id} before={e.before} after={e.after ?? e.content} />)}</details>)}</>}
    {!!commands.length && <strong>{t(active ? 'run.commands' : 'coding.checks')}</strong>}
    {commands.map(c => <details key={c.id}><summary>
      <code>{c.command}</code>{' '}
      {c.pending && active ? <Elapsed start={c.started} /> : <span className={c.recovered ? '' : c.failed ? 'exit-fail' : c.exitCode === 0 && !c.stale ? 'exit-ok' : ''}>
        {(c.recovered || c.exitCode === 0) && c.stale ? t('coding.stale') : c.recovered ? t('coding.recovered')
          : c.exitCode != null ? 'exit ' + c.exitCode : t('coding.unconfirmed')}
      </span>}
    </summary><pre>{c.workdir}{'\n'}{c.output}</pre></details>)}
    {!active && !!stored?.patchBytes && !checks.length && <small>{t('coding.noChecks')}</small>}
    {!active && !!checks.length && fill && <button className="rp-link" onClick={() => fill(
      t('coding.rerunPrompt') + '\n' + Array.from(new Set(checks.map(c => JSON.stringify({cwd: c.workdir, command: c.command})))).join('\n')
    )}>{t('coding.rerun')}</button>}
  </section>
}
