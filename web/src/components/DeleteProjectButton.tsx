import { useState } from 'react'
import { Banner, Button, Modal, Toast } from '@douyinfe/semi-ui-19'
import { ApiError, projects, type Project } from '../api'
import { useT } from '../i18n'
import { useAssistantLayout } from './AssistantLayout'

export function DeleteProjectButton({ project, disabled, onDeleted }: {
  project: Project
  disabled?: boolean
  onDeleted: () => void
}) {
  const t = useT()
  const { refreshProjects } = useAssistantLayout()
  const [open, setOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  async function remove() {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await projects.delete(project.key)
    } catch (e) {
      setError(t(e instanceof ApiError && e.status === 409 ? 'projects.deleteBusy' : 'projects.deleteFailed'))
      return
    } finally {
      setBusy(false)
    }
    setOpen(false)
    Toast.success(t('projects.deleted'))
    void refreshProjects()
    onDeleted()
  }

  return (
    <span onClick={(e) => e.stopPropagation()}>
      <Button type="danger" theme="borderless" disabled={disabled || busy}
        aria-label={t('projects.deleteNamed', { name: project.name })}
        onClick={() => { setError(''); setOpen(true) }}>
        {t('projects.delete')}
      </Button>
      {open && (
        <Modal visible title={t('projects.deleteNamed', { name: project.name })}
          width="min(440px, 92vw)" okText={t('projects.delete')} cancelText={t('projects.cancel')}
          okButtonProps={{ type: 'danger' }} confirmLoading={busy}
          cancelButtonProps={{ disabled: busy }} onCancel={() => { if (!busy) setOpen(false) }}
          onOk={() => void remove()}>
          <p style={{ overflowWrap: 'anywhere' }}>{project.key} · {project.repoPath}</p>
          <p>{t('projects.deleteConfirm')}</p>
          {error && <Banner type="danger" description={error} closeIcon={null} />}
        </Modal>
      )}
    </span>
  )
}
