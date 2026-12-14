import { Modal } from '@douyinfe/semi-ui-19'
import { useEffect } from 'react'
import { useBlocker } from 'react-router-dom'
import { useT } from '../../i18n'

/** Keep drafts in memory only, including when the user cancels browser Back. */
export function UnsavedChanges({ dirty }: { dirty: boolean }) {
  const t = useT()
  const blocker = useBlocker(dirty)
  useEffect(() => {
    if (!dirty) return
    function warn(e: BeforeUnloadEvent) {
      e.preventDefault()
      e.returnValue = true
    }
    window.addEventListener('beforeunload', warn)
    return () => window.removeEventListener('beforeunload', warn)
  }, [dirty])
  if (blocker.state !== 'blocked') return null
  return (
    <Modal
      visible
      title={t('settings.discardTitle')}
      okText={t('settings.discard')}
      cancelText={t('settings.continueEditing')}
      okButtonProps={{ 'aria-label': t('settings.discard') }}
      cancelButtonProps={{ 'aria-label': t('settings.continueEditing') }}
      onOk={blocker.proceed}
      onCancel={blocker.reset}
      centered
    />
  )
}
