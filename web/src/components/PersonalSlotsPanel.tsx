import { useCallback, useEffect, useState } from 'react'
import { Banner, Button, Input, Select } from '@douyinfe/semi-ui-19'
import {
  llmgwVendors,
  settingItems,
  type LlmgwVendor,
  type SettingItem,
  type SlotDef,
  type UserBindingEntry,
} from '../api'
import { useT } from '../i18n'
import { isRoundpenTrial, itemLabel, slotDescription, slotLabel } from '../lib/settingItemLabels'
import { Loading } from './Loading'
import { OpenCodeChatSettings } from './OpenCodeChatSettings'

const common = [
  'llm.default',
  'llm.agent',
  'llm.sysagent',
  'search.default',
  'browser.default',
  'proxy.agent',
  'proxy.browser',
]
type Change = { itemId: string; model: string }
type Feedback = { message: string; failed?: boolean; retry?: Change }

export function PersonalSlotsPanel() {
  const t = useT()
  const [slots, setSlots] = useState<Record<string, UserBindingEntry>>({})
  const [defs, setDefs] = useState<SlotDef[]>([])
  const [items, setItems] = useState<Record<string, SettingItem[]>>({})
  const [vendors, setVendors] = useState<LlmgwVendor[]>([])
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [feedback, setFeedback] = useState<Record<string, Feedback>>({})
  const [models, setModels] = useState<Record<string, string>>({})

  const load = useCallback(async () => {
    setError('')
    setLoading(true)
    try {
      const [schema, bindings] = await Promise.all([
        settingItems.schema(),
        settingItems.userBindings(),
      ])
      const mine = schema.slots.filter((s) => s.userOverride)
      const kinds = [...new Set(mine.map((s) => s.kind))]
      const [lists, platforms] = await Promise.all([
        Promise.all(
          kinds.map(
            async (kind) => [kind, (await settingItems.userItems(kind)).items ?? []] as const,
          ),
        ),
        llmgwVendors().catch(() => []),
      ])
      setSlots(bindings.slots ?? {})
      setDefs(mine)
      setItems(Object.fromEntries(lists))
      setVendors(platforms)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('personalSlots.loadFailed'))
    } finally {
      setLoading(false)
    }
  }, [t])

  useEffect(() => {
    void load()
  }, [load])

  async function save(slot: SlotDef, change: Change) {
    const { key } = slot
    const { itemId, model } = change
    const params = model.trim() ? { model: model.trim() } : undefined
    const report = (value: Feedback) => setFeedback((prev) => ({ ...prev, [key]: value }))
    setBusy(key)
    try {
      const res = itemId
        ? await settingItems.setUserBinding(key, itemId, params)
        : await settingItems.clearUserBinding(key)
      setModels((prev) => ({ ...prev, [key]: model }))
      setSlots((prev) => ({
        ...prev,
        [key]: { ...prev[key], itemId, params, effectiveItemId: itemId || prev[key]?.systemItemId },
      }))
      if (res.rebuildError) {
        report({ failed: true, message: t('settings.applyFailed') + ' ' + res.rebuildError })
      } else {
        report({
          message: t(
            res.status === 'absent'
              ? 'personalSlots.saved'
              : res.status
                ? 'personalSlots.rebuilt'
                : 'settings.saved',
          ),
        })
      }
      // A change to a default can also change other inherited selections.
      try {
        setSlots((await settingItems.userBindings()).slots ?? {})
      } catch {
        setError(t('settings.refreshFailed'))
      }
    } catch (e) {
      report({
        failed: true,
        retry: change,
        message: t('personalSlots.saveFailed') + (e instanceof Error ? ' ' + e.message : ''),
      })
    } finally {
      setBusy('')
    }
  }

  if (loading) return <Loading tip={t('personalSlots.loading')} />

  function renderSlot(slot: SlotDef) {
    const { key } = slot
    const entry = slots[key]
    const chosen = entry?.itemId ?? ''
    const options = items[slot.kind] ?? []
    const display = (id?: string) => {
      const item = options.find((i) => i.id === id)
      return item ? itemLabel(item, t) : id
    }
    const current = options.find((i) => i.id === chosen)
    const vendor = vendors.find((v) => v.id === current?.config.vendor)
    const modelOptions = vendor && vendor.id !== 'custom' ? vendor.models : []
    const hasModel = !!chosen && (slot.bindingFields ?? []).some((f) => f.key === 'model')
    const savedModel = String(entry?.params?.model ?? '')
    const model = models[key] ?? savedModel
    const state = feedback[key]
    const inherited = display(entry?.systemItemId)
    const effective = display(entry?.effectiveItemId)
    const active = current ?? options.find(i => i.id === (entry?.effectiveItemId || entry?.systemItemId))
    return (
      <div className="settings-slot" key={key} role="group" aria-label={slotLabel(slot, t)}>
        <strong>{slotLabel(slot, t)}</strong>
        <span className="settings-account">
          {slotDescription(slot, t)} {slot.rebuildsEnv && t('settings.rebuildHint')}
        </span>
        <Select
          aria-label={slotLabel(slot, t)}
          disabled={!!busy}
          value={chosen}
          onChange={(v) => {
            if (v !== chosen) void save(slot, { itemId: String(v), model: '' })
          }}
          optionList={[
            { value: '', label: t('personalSlots.inherit') + (inherited ? ' · ' + inherited : '') },
            ...options.map((i) => ({ value: i.id, label: itemLabel(i, t) })),
          ]}
        />
        {effective && (chosen || effective !== inherited) && (
          <small>{t('settings.effective', { name: effective })}</small>
        )}
        {active && isRoundpenTrial(active) && (
          <small className="settings-account">{t('settings.freeTrialLimit')}</small>
        )}
        {hasModel &&
          (modelOptions.length ? (
            <Select
              disabled={!!busy}
              value={model}
              onChange={(v) => void save(slot, { itemId: chosen, model: String(v) })}
              optionList={[
                { value: '', label: t('personalSlots.modelPlaceholder') },
                ...modelOptions.map((m) => ({ value: m.id, label: m.label })),
              ]}
            />
          ) : (
            <Input
              autoComplete="off"
              disabled={!!busy}
              placeholder={t('personalSlots.modelPlaceholder')}
              value={model}
              onChange={(v) => setModels((prev) => ({ ...prev, [key]: v }))}
              onBlur={() => {
                if (model !== savedModel) void save(slot, { itemId: chosen, model })
              }}
            />
          ))}
        {busy === key ? (
          <span role="status">{t('settings.saving')}</span>
        ) : (
          state && (
            <div
              role={state.failed ? 'alert' : 'status'}
              className={state.failed ? 'settings-failure' : 'settings-status'}
            >
              {state.message}
              {state.retry && (
                <Button
                  disabled={!!busy}
                  theme="borderless"
                  onClick={() => void save(slot, state.retry!)}
                >
                  {t('settings.retry')}
                </Button>
              )}
            </div>
          )
        )}
      </div>
    )
  }

  const extra = defs.filter((slot) => !common.includes(slot.key))
  return (
    <div className="settings-stack">
      <OpenCodeChatSettings />
      <span className="settings-account">{t('personalSlots.intro')}</span>
      {error && (
        <div role="alert">
          <Banner type="danger" closeIcon={null} description={error} />
          <Button onClick={() => void load()}>{t('settings.retry')}</Button>
        </div>
      )}
      {common.flatMap((key) => defs.filter((s) => s.key === key)).map(renderSlot)}
      {!!extra.length && (
        <details>
          <summary>{t('settings.taskOverrides')}</summary>
          <div className="settings-stack">{extra.map(renderSlot)}</div>
        </details>
      )}
    </div>
  )
}
