import { useCallback, useState } from 'react'
import { Banner, Button, Dropdown } from '@douyinfe/semi-ui-19'
import { Loading } from '../../components/Loading'
import { setupApi, type SettingItem } from '../../api'
import { ItemListSection } from './items/ItemListSection'
import { sectionGap } from './constants'
import type { SectionBase } from './helpers'

const CUSTOM = { id: 'custom', name: 'Custom' }

// Providers are setting items (kind "llm"). Picking one as default binds
// agent / sysagent slots automatically. Relay is always on; body logging is
// env-only (ROUNDPEN_LLMGW_LOG_BODY_MAX_BYTES).
export function LlmgwSection({ isAdmin, loading, t }: SectionBase) {
  const [open, setOpen] = useState(false)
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
                    if (window.confirm(t('settings.confirmFree'))) void enableFree()
                  }}
                >
                  FREE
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
                    {v.name}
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
