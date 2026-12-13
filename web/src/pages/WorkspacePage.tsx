import { useEffect, useRef, useState } from 'react'
import { Spin, Toast } from '@douyinfe/semi-ui-19'
import { Link, useNavigate } from 'react-router-dom'
import { useAssistantLayout } from '../components/AssistantLayout'
import { useRunDrafts } from '../lib/runDrafts'
import { IconArrowLeft, IconDownload, IconDelete, IconFolder, IconFile, IconRefresh, IconUpload, IconPlus } from '@douyinfe/semi-icons'
import { meWorkspace, type DirEntry } from '../api'
import { useT } from '../i18n'

function joinPath(base: string, name: string): string {
  if (!base || base === '.') return name
  return `${base.replace(/\/$/, '')}/${name}`
}

function parentPath(path: string): string {
  if (!path || path === '.') return '.'
  const parts = path.split('/').filter(Boolean)
  parts.pop()
  return parts.length ? parts.join('/') : '.'
}

export function WorkspacePage() {
  const t = useT()
  const navigate = useNavigate()
  const drafts = useRunDrafts()
  const { assistants } = useAssistantLayout()
  const target = drafts.target
  const assistant = assistants.find(a => a.id === target?.assistantId)
  const [path, setPath] = useState('.')
  const [revision, setRevision] = useState(0)
  const [listing, setListing] = useState<{
    path: string; revision: number; entries: DirEntry[]; error?: string
  }>()
  const fileRef = useRef<HTMLInputElement>(null)
  const loading = listing?.path !== path || listing.revision !== revision
  const entries = listing?.entries ?? []
  const error = !loading && listing?.error
  const reload = () => setRevision(n => n + 1)

  useEffect(() => {
    let active = true
    void meWorkspace.list(path).then(res => {
      if (!active) return
      const sorted = [...(res.entries ?? [])].sort((a, b) => {
        if (a.is_dir !== b.is_dir) return a.is_dir ? -1 : 1
        return a.name.localeCompare(b.name)
      })
      setListing({ path, revision, entries: sorted })
    }).catch(e => {
      if (active) setListing({ path, revision, entries: [], error: String(e) })
    })
    return () => { active = false }
  }, [path, revision])

  const onUpload = async (file: File) => {
    const dest = joinPath(path, file.name)
    try {
      await meWorkspace.upload(dest, file)
      Toast.success(file.name)
      reload()
    } catch (e) {
      Toast.error(e instanceof Error ? e.message : 'upload failed')
    }
  }

  const onDelete = async (name: string) => {
    const filePath = joinPath(path, name)
    if (!window.confirm(t('workspace.deleteConfirm', { name }))) return
    try {
      await meWorkspace.remove(filePath)
      reload()
    } catch (e) {
      Toast.error(e instanceof Error ? e.message : 'delete failed')
    }
  }

  const crumb = path === '.' ? '/workspace' : '/workspace/' + path
  const addToRun = (file: string) => {
    if (!target) return
    const draft = drafts.get(target.id).trimEnd()
    drafts.save(target.id, [draft, JSON.stringify(crumb + '/' + file)].filter(Boolean).join('\n') + '\n')
    navigate(target.url)
  }

  return (
    <div className="run-scroll">
      <div className="run-width workspace">
        {target && assistant && <Link className="rp-link" to={target.url}><IconArrowLeft />{t('run.back')} · {assistant.name}</Link>}
        <h1>{t('workspace.title')}</h1>
        <p className="rp-muted">{t('workspace.subtitle')}</p>
        <div className="workspace-toolbar">
          <code>{crumb}</code>
          <button className="rp-icon" title={t('workspace.refresh')} aria-label={t('workspace.refresh')}
            onClick={reload}><IconRefresh /></button>
          <button className="rp-primary" onClick={() => fileRef.current?.click()}>
            <IconUpload />{t('workspace.upload')}
          </button>
          <input ref={fileRef} type="file" hidden onChange={e => {
            const file = e.target.files?.[0]
            e.target.value = ''
            if (file) void onUpload(file)
          }} />
        </div>
        {error && <p className="run-warning" role="alert">{error}</p>}
        {path !== '.' && <button className="rp-link" onClick={() => setPath(parentPath(path))}>
          <IconArrowLeft />{t('workspace.parent')}
        </button>}
        {loading ? <div className="rp-loading"><Spin tip={t('workspace.preparing')} /></div> :
          entries.length ? (
            <table>
              <thead><tr>
                <th>{t('workspace.name')}</th><th>{t('workspace.size')}</th><th>{t('workspace.actions')}</th>
              </tr></thead>
              <tbody>
                {entries.map(row => {
                  const full = joinPath(path, row.name)
                  const download = meWorkspace.downloadUrl(full)
                  return <tr key={full}>
                    <td>{row.is_dir ? (
                      <button className="rp-link" onClick={() => setPath(full)}><IconFolder />{row.name}</button>
                    ) : (
                      <a className="rp-link" href={download} download><IconFile />{row.name}</a>
                    )}</td>
                    <td>{row.is_dir ? '—' : row.size.toLocaleString() + ' B'}</td>
                    <td>
                      <div className="workspace-actions">
                        {assistant && <button className="rp-link" title={t('workspace.attach', { name: assistant.name })}
                          aria-label={t('workspace.use') + ' ' + row.name} onClick={() => addToRun(row.name)}>
                          <IconPlus /><span>{t('workspace.use')}</span>
                        </button>}
                        {!row.is_dir && <>
                          <a href={download} download className="rp-icon" title={t('workspace.download')}
                            aria-label={t('workspace.download') + ' ' + row.name}><IconDownload /></a>
                          <button className="rp-icon" title={t('workspace.delete')} aria-label={t('workspace.delete') + ' ' + row.name}
                            onClick={() => void onDelete(row.name)}><IconDelete /></button>
                        </>}
                      </div>
                    </td>
                  </tr>
                })}
              </tbody>
            </table>
          ) : !error && <p className="run-empty">{t('workspace.empty')}</p>}
      </div>
    </div>
  )
}
