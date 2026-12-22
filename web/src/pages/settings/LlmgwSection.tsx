import { useCallback, useState } from 'react'
import { Banner, Button, Dropdown, Modal } from '@douyinfe/semi-ui-19'
import { Loading } from '../../components/Loading'
import { openCodeLabel } from '../../lib/openCode'
import { OpenCodeChatSettings } from '../../components/OpenCodeChatSettings'
import { setupApi, type SettingItem } from '../../api'
import { ItemListSection } from './items/ItemListSection'
import { sectionGap } from './constants'
import type { SectionBase } from './helpers'
import './settings.css'

const CUSTOM = { id: 'custom', name: 'Custom' }

// Providers are setting items (kind "llm"). Picking one as default binds
// agent / sysagent slots automatically. Relay is always on; body logging is
// env-only (ROUNDPEN_LLMGW_LOG_BODY_MAX_BYTES).
export function LlmgwSection({ isAdmin, loading, t }: Pick<SectionBase, 'isAdmin' | 'loading' | 't'>) {
  const [open, setOpen] = useState(false)
  const [chatOpen, setChatOpen] = useState(false)
  const [chatSaved, setChatSaved] = useState<string>()
  const [freeError, setFreeError] = useState(false)
  const [freeBusy, setFreeBusy] = useState(false)
  const [listKey, setListKey] = useState(0)

  const enableFree = useCallback(async () => {
    setFreeBusy(true)
    setFreeError(false)
    try {
      await setupApi.enableFreeLlm()
      setListKey((k) => k + 1)
    } catch {
      setFreeError(true)
    } finally {
      setFreeBusy(false)
    }
  }, [])

  if (!isAdmin) return null
  if (loading) return <Loading tip={t('settings.loadingSystem')} />

  return (
    <div style={sectionGap}>
      <div className="settings-actions">
        <strong>{t('run.openCode')}</strong>
        <span className="settings-account">{t('settings.ocNoKey')}</span>
        <Button onClick={() => setChatOpen(true)}>{t('settings.ocChat')}</Button>
        {chatSaved !== undefined && <span role="status" className="settings-status">
          {t('settings.saved')} · {openCodeLabel(t, chatSaved)}
        </span>}
      </div>
      {chatOpen && (
        <Modal className="settings-editor" title={t('settings.ocChat')} visible
          onCancel={() => setChatOpen(false)} width={520} footer={null}>
          <OpenCodeChatSettings suggestFree onSaved={value => { setChatSaved(value); setChatOpen(false) }} />
        </Modal>
      )}
      {freeError && (
        <Banner type="danger" description={t('settings.items.defaultFailed')} closeIcon={null} />
      )}
      <ItemListSection
        key={listKey}
        kind="llm"
        introKey="settings.llmgw.intro"
        noteKey="settings.llmgw.secretsNote"
        t={t}
        defaultSlot="llm.default"
        alsoBindSlots={['llm.agent', 'llm.sysagent']}
        renderAdd={(openCreate, vendors) => (
          <Dropdown
            trigger="click"
            visible={open}
            onVisibleChange={setOpen}
            position="bottomLeft"
            render={
              <Dropdown.Menu>
                <Dropdown.Item
                  disabled={freeBusy}
                  onClick={() => {
                    setOpen(false)
                    if (window.confirm([t('settings.confirmFree'), t('settings.freeTrialDetails')].join('\n\n'))) {
                      void enableFree()
                    }
                  }}
                >
                  <div>
                    <div>{t('settings.freeTrial')}</div>
                    <small className="settings-account">{t('settings.freeTrialLimit')}</small>
                  </div>
                </Dropdown.Item>
                <Dropdown.Item onClick={() => { setOpen(false); setChatOpen(true) }}>
                  <span>{t('run.openCode')}</span> · {t('settings.ocNoKey')}
                </Dropdown.Item>
                {(vendors.length ? vendors : [CUSTOM]).map((v) => (
                  <Dropdown.Item
                    key={v.id}
                    onClick={() => {
                      setOpen(false)
                      openCreate({
                        // Leave id empty so the editor treats this as create;
                        // ItemEditorModal fills id/name from the vendor preset.
                        name: v.id === 'custom' ? '' : v.name,
                        config:
                          v.id === 'custom'
                            ? { vendor: 'custom', protocol: 'openai' }
                            : { vendor: v.id },
                      } satisfies Partial<SettingItem>)
                    }}
                  >
                    <span>{v.name}</span>
                    {v.id === 'opencode' && ' · ' + t('settings.ocMetered')}
                    {v.id === 'opencode-go' && ' · ' + t('settings.ocShared')}
                  </Dropdown.Item>
                ))}
              </Dropdown.Menu>
            }
          >
            <Button theme="solid">{t('settings.add.llm')}</Button>
          </Dropdown>
        )}
      />
    </div>
  )
}
