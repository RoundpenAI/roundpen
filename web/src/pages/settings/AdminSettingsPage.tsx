import { useCallback, useEffect, useState } from 'react'
import { Navigate, useParams } from 'react-router-dom'
import { Banner, Button, Modal, Toast } from '@douyinfe/semi-ui-19'
import { adminSettings, type AppSettings } from '../../api'
import { useAuth } from '../../auth'
import { useT } from '../../i18n'
import { OAuthProvidersPanel } from '../../components/OAuthProvidersPanel'
import { PluginsPanel } from '../../components/PluginsPanel'
import { SETTINGS_AREAS } from '../../lib/appNav'
import { emptySettings } from './constants'
import { BrowserSection } from './BrowserSection'
import { LlmgwSection } from './LlmgwSection'
import { EnvSection } from './EnvSection'
import { ProxySection } from './ProxySection'
import { WebtoolsSection } from './WebtoolsSection'
import { UnsavedChanges } from './UnsavedChanges'
import { ProductSection } from './ProductSection'
import { cleanPrompts, overPromptLimit } from './helpers'

export function AdminSettingsPage() {
  const auth = useAuth()
  const [form, setForm] = useState<AppSettings>(emptySettings)
  const [error, setError] = useState<string | null>(null)
  const [saveError, setSaveError] = useState<string | null>(null)
  const { section: sectionParam } = useParams()
  const section = SETTINGS_AREAS.admin.resolve(sectionParam)
  const [loading, setLoading] = useState(section === 'prompts')
  const [saving, setSaving] = useState(false)
  const [dirty, setDirty] = useState(false)
  const t = useT()

  const isAdmin = auth.status === 'ok' && auth.user.role === 'admin'
  const invalid = overPromptLimit(form.suggestedPrompts)
  const load = useCallback(async () => {
    setLoading(true)
    setSaveError(null)
    setError(null)
    try {
      const res = await adminSettings.get()
      setForm({ ...emptySettings, ...res.settings })
      setDirty(false)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('settings.loadFailed'))
    } finally {
      setLoading(false)
    }
  }, [t])

  useEffect(() => {
    if (section === 'prompts') void load()
  }, [load, section])

  function patch(partial: Partial<AppSettings>) {
    setForm((prev) => ({ ...prev, ...partial }))
    setDirty(true)
  }

  async function onSave() {
    if (invalid || error) return
    setSaving(true)
    setSaveError(null)
    try {
      const res = await adminSettings.update({
        ...form,
        suggestedPrompts: cleanPrompts(form.suggestedPrompts),
      })
      setForm({ ...emptySettings, ...res.settings })
      setDirty(false)
      Toast.success(t('settings.saveSuccess'))
    } catch (e) {
      setSaveError(e instanceof Error ? e.message : t('settings.saveFailed'))
    } finally {
      setSaving(false)
    }
  }

  function onReload() {
    if (dirty) {
      Modal.confirm({
        title: t('settings.discardTitle'),
        onOk: () => {
          void load()
        },
      })
      return
    }
    void load()
  }

  if (sectionParam && sectionParam !== section) {
    return <Navigate to={`/admin/settings/${section}`} replace />
  }

  return (
    <div className="settings-page">
      {error && (
        <div role="alert" style={{ marginBottom: 16 }}>
          <Banner fullMode={false} type="danger" description={error} closeIcon={null} />
        </div>
      )}

      {section === 'oauth' && <OAuthProvidersPanel />}

      {section === 'plugins' && <PluginsPanel />}

      {section === 'prompts' && <UnsavedChanges dirty={dirty} />}
      {section === 'prompts' && (
        <ProductSection
          isAdmin={isAdmin}
          loading={loading || saving || !!error}
          t={t}
          form={form}
          patch={patch}
        />
      )}

      {section === 'browser' && (
        <BrowserSection isAdmin={isAdmin} loading={loading} t={t} form={form} patch={patch} />
      )}

      {section === 'llmgw' && (
        <LlmgwSection isAdmin={isAdmin} loading={loading} t={t} form={form} patch={patch} />
      )}

      {section === 'webtools' && (
        <WebtoolsSection isAdmin={isAdmin} loading={loading} t={t} form={form} patch={patch} />
      )}

      {section === 'proxy' && (
        <ProxySection isAdmin={isAdmin} loading={loading} t={t} form={form} patch={patch} />
      )}

      {section === 'env' && <EnvSection isAdmin={isAdmin} t={t} />}

      {!loading && section === 'prompts' && (
        <div className="settings-save">
          {dirty && <small>{t('settings.unsaved')}</small>}
          {saveError && (
            <div role="alert" style={{ flex: 1, minWidth: 160 }}>
              <Banner fullMode={false} type="danger" description={saveError} closeIcon={null} />
            </div>
          )}
          <div
            style={{
              display: 'flex',
              gap: 8,
              marginLeft: 'auto',
            }}
          >
            <Button
              theme="solid"
              type="primary"
              loading={saving}
              disabled={!dirty || invalid || !!error}
              onClick={() => void onSave()}
            >
              {t('settings.save')}
            </Button>
            <Button type="tertiary" disabled={loading || saving} onClick={onReload}>
              {t('settings.reload')}
            </Button>
          </div>
        </div>
      )}
    </div>
  )
}
