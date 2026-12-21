import { IconEdit, IconPlus } from '@douyinfe/semi-icons'
import { Link } from 'react-router-dom'
import { useT } from '../i18n'

export function CustomizeAssistantLink() {
  const t = useT()
  return (
    <Link className="rp-link rp-customize" to="/a/new">
      <IconEdit aria-hidden />{t('nav.customizeAgent')}
    </Link>
  )
}

export function AssistantActions() {
  const t = useT()
  return (
    <div className="rp-assistant-actions">
      <Link className="rp-primary" to="/store">
        <IconPlus aria-hidden />{t('nav.createAgent')}
      </Link>
      <CustomizeAssistantLink />
    </div>
  )
}
