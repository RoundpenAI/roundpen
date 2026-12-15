import { useEffect, useState } from 'react'
import { Banner, Button, Input, Modal, Switch } from '@douyinfe/semi-ui-19'
import type { ItemKind, KindDef, LlmgwVendor, SettingItem } from '../../../api'
import { fieldLabel, isRoundpenTrial, itemLabel, itemNote } from '../../../lib/settingItemLabels'
import { Field } from '../parts'
import type { Translate } from '../helpers'
import { ItemFields } from './ItemEditor'

import { slugify, uniqueId } from '../../../lib/settingItemId'
import { UnsavedChanges } from '../UnsavedChanges'

// validate reports the first problem the server would reject, in the user's
// language, so a missing field is answered without a round-trip.
function validate(
  kind: ItemKind,
  def: KindDef,
  draft: SettingItem,
  vendors: LlmgwVendor[] | undefined,
  t: Translate,
): string | null {
  if (!slugify(draft.id)) return t('settings.items.idRequired')
  if (kind === 'llm') {
    const vendorId = String(draft.config.vendor ?? 'custom')
    const preset = vendors?.find((v) => v.id === vendorId)
    const builtin = Boolean(preset && preset.id !== 'custom' && preset.models.length > 0)
    if (!builtin) {
      if (!String(draft.config.protocol ?? '').trim()) {
        return t('settings.items.fieldRequired', { field: t('settings.itemField.protocol') })
      }
      if (!String(draft.config.baseUrl ?? '').trim()) {
        return t('settings.items.fieldRequired', { field: t('settings.itemField.baseUrl') })
      }
    } else if (!String(draft.config.defaultModel ?? '').trim()) {
      return t('settings.items.fieldRequired', { field: t('settings.llmgw.model') })
    }
  }
  for (const f of def.fields) {
    const value = draft.config[f.key]
    const label = fieldLabel(kind, f, t)
    if (
      f.required &&
      (value === undefined || value === null || (typeof value === 'string' && !value.trim()))
    ) {
      return t('settings.items.fieldRequired', { field: label })
    }
    if (f.type === 'json' && typeof value === 'string' && value.trim() !== '') {
      try {
        JSON.parse(value)
      } catch {
        return t('settings.items.jsonInvalid', { field: label })
      }
    }
  }
  return null
}

type Props = {
  kind: ItemKind
  def: KindDef
  refs: Record<string, SettingItem[]>
  vendors?: LlmgwVendor[]
  t: Translate
  /** The item to edit, a blank one to create, or null when closed. */
  item: SettingItem | null
  existingIds: string[]
  onSave: (item: SettingItem, create: boolean) => Promise<void>
  onClose: () => void
}

/**
 * Item form in an overlay: the list stays a scannable summary and the fields
 * (including a kind's advanced ones) only appear while editing. A save failure
 * — validation from the backend — is shown here rather than behind the modal.
 */
export function ItemEditorModal({
  kind,
  def,
  refs,
  vendors,
  t,
  item,
  existingIds,
  onSave,
  onClose,
}: Props) {
  const [draft, setDraft] = useState<SettingItem | null>(item)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const [dirty, setDirty] = useState(false)
  function cancel() {
    if (!busy && (!dirty || window.confirm(t('settings.discardTitle')))) onClose()
  }

  useEffect(() => {
    setDirty(false)
    if (!item) {
      setDraft(null)
      setError(null)
      return
    }
    // Preset seeds from the add menu may only set vendor; fill protocol /
    // baseUrl / defaultModel the same way a vendor change would.
    let next = item
    if (kind === 'llm' && vendors?.length) {
      const vendorId =
        typeof item.config.vendor === 'string' && item.config.vendor !== ''
          ? item.config.vendor
          : ''
      const preset = vendors.find((v) => v.id === vendorId)
      if (preset && preset.id !== 'custom') {
        const ids = preset.models.map((m) => m.id)
        const model = String(item.config.defaultModel ?? '')
        next = {
          ...item,
          id: item.id,
          name: item.name || preset.name,
          config: {
            ...item.config,
            vendor: preset.id,
            protocol: item.config.protocol || preset.protocol,
            baseUrl: item.config.baseUrl || preset.baseUrl,
            defaultModel: ids.includes(model) ? model : (ids[0] ?? ''),
          },
        }
      }
    }
    setDraft(next)
    setError(null)
  }, [item, kind, vendors])

  const isNew = Boolean(item) && !item?.id
  const open = draft !== null
  const automaticId = uniqueId(String(draft?.config.vendor || kind), existingIds)
  const autoId = isNew && kind === 'llm'
  const id = draft?.id || (autoId ? automaticId : '')

  function patch(part: Partial<SettingItem>) {
    setDirty(true)
    setDraft((prev) => (prev ? { ...prev, ...part } : prev))
  }

  function patchConfig(key: string, value: unknown) {
    setDirty(true)
    setDraft((prev) => {
      if (!prev) return prev
      const config = { ...prev.config, [key]: value }
      let name = prev.name
      if (kind === 'llm' && key === 'vendor' && typeof value === 'string') {
        const preset = vendors?.find((v) => v.id === value)
        if (preset && preset.id !== 'custom') {
          config.protocol = preset.protocol
          config.baseUrl = preset.baseUrl
          const ids = preset.models.map((m) => m.id)
          if (!ids.includes(String(config.defaultModel ?? ''))) {
            config.defaultModel = ids[0] ?? ''
          }
          if (isNew && (!name || name === vendors?.find((v) => v.id === prev.config.vendor)?.name))
            name = preset.name
        }
      }
      return { ...prev, name, config }
    })
  }

  async function submit() {
    if (!draft) return
    const next = { ...draft, id: isNew ? slugify(id) : id }
    const problem =
      isNew && existingIds.includes(next.id)
        ? t('settings.duplicateId')
        : validate(kind, def, next, vendors, t)
    if (problem) {
      setError(problem)
      return
    }
    setBusy(true)
    setError(null)
    try {
      await onSave(next, isNew)
      onClose()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('settings.items.saveFailed'))
    } finally {
      setBusy(false)
    }
  }

  const metadata = draft && (
    <>
      <Field
        label={t('settings.items.id')}
        hint={isNew ? t('settings.items.idHint') : t('settings.items.idLocked')}
      >
        <Input
          autoComplete="off"
          placeholder={autoId ? automaticId : kind === 'proxy' ? 'us-egress' : undefined}
          disabled={!isNew}
          value={id}
          onChange={(v) => patch({ id: v })}
        />
      </Field>
      <Field label={t('settings.items.description')}>
        <Input
          autoComplete="off"
          value={itemNote(draft)}
          onChange={(v) => patch({ description: v })}
        />
      </Field>
      <Field label={t('settings.items.enabled')}>
        <Switch checked={draft.enabled} onChange={(v) => patch({ enabled: v })} />
      </Field>
    </>
  )

  return (
    <Modal
      className="settings-editor"
      title={isNew ? t(`settings.add.${kind}`) : t('settings.items.editTitle')}
      visible={open}
      onCancel={cancel}
      maskClosable={!busy}
      closeOnEsc={!busy}
      width={520}
      footer={
        <>
          {error && <Banner type="danger" closeIcon={null} description={error} />}
          <Button onClick={cancel} disabled={busy}>
            {t('settings.items.cancel')}
          </Button>
          <Button theme="solid" loading={busy} onClick={() => void submit()}>
            {t('settings.items.save')}
          </Button>
        </>
      }
    >
      <UnsavedChanges dirty={dirty && !!item} />
      {draft && (
        <div className="settings-stack" inert={busy}>
          {isRoundpenTrial(draft) && (
            <Banner type="info" closeIcon={null} description={t('settings.freeTrialDetails')} />
          )}
          <Field label={t('settings.items.name')} hint={t('settings.items.nameHint')}>
            <Input autoComplete="off" value={draft.name && itemLabel(draft, t)} onChange={(v) => patch({ name: v })} />
          </Field>
          <ItemFields
            kind={kind}
            fields={def.fields}
            config={draft.config}
            refs={refs}
            vendors={vendors}
            t={t}
            onChange={patchConfig}
            extra={kind === 'llm' ? metadata : undefined}
          />
          {kind !== 'llm' && metadata}
        </div>
      )}
    </Modal>
  )
}
