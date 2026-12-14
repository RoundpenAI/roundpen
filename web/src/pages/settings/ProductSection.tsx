import { useState } from 'react'
import { TextArea, Typography } from '@douyinfe/semi-ui-19'
import type { AppSettings, SuggestedPrompts } from '../../api'
import { cleanPrompts, type Translate } from './helpers'
import { sectionGap } from './constants'

function listToLines(list: string[] | undefined): string {
  return (list ?? []).join('\n')
}

type KindKey = 'user' | 'system' | 'coordinator'

export function ProductSection({
  isAdmin,
  loading,
  t,
  form,
  patch,
}: {
  isAdmin: boolean
  loading: boolean
  t: Translate
  form: AppSettings
  patch: (partial: Partial<AppSettings>) => void
}) {
  const prompts: SuggestedPrompts = form.suggestedPrompts ?? {
    global: [],
    byKind: {},
  }

  const preview = cleanPrompts(prompts)
  const [kind, setPreviewKind] = useState<KindKey>('user')
  const examples = preview.byKind?.[kind]?.length ? preview.byKind[kind] : preview.global

  function patchPrompts(next: SuggestedPrompts) {
    patch({ suggestedPrompts: next })
  }

  function setKind(kind: KindKey, raw: string) {
    patchPrompts({
      ...prompts,
      byKind: { ...(prompts.byKind ?? {}), [kind]: raw.split('\n') },
    })
  }

  return (
    <div style={sectionGap}>
      <div>
        <Typography.Text type="tertiary">{t('settings.product.promptsHint')}</Typography.Text>
      </div>

      {(
        [
          ['global', t('settings.product.promptsGlobal')],
          ['user', t('settings.product.promptsKindUser')],
          ['system', t('settings.product.promptsKindSystem')],
          ['coordinator', t('settings.product.promptsKindCoordinator')],
        ] as const
      ).map(([key, label]) => {
        const lines = key === 'global' ? prompts.global : prompts.byKind?.[key]
        const count = (lines ?? []).filter((line) => line.trim()).length
        return (
          <div key={key}>
            <Typography.Text strong>{label}</Typography.Text>
            <span
              className={count > 5 ? 'settings-failure' : 'settings-account'}
              style={{ float: 'right' }}
            >
              {count}/5
            </span>
            <TextArea
              aria-label={label}
              disabled={!isAdmin || loading}
              value={listToLines(lines)}
              placeholder={t('settings.product.promptsPlaceholder')}
              rows={3}
              onChange={(v) => {
                if (key === 'global') {
                  patchPrompts({ ...prompts, global: v.split('\n') })
                } else {
                  setKind(key, v)
                }
              }}
              style={{ marginTop: 6 }}
            />
            {count > 5 && (
              <div className="settings-failure" role="alert">
                {t('settings.promptsLimit')}
              </div>
            )}
          </div>
        )
      })}
      <details>
        <summary>{t('settings.promptPreview')}</summary>
        <label className="settings-field">
          <select
            aria-label={t('settings.promptPreview')}
            value={kind}
            onChange={(e) => setPreviewKind(e.target.value as KindKey)}
          >
            <option value="user">{t('settings.product.promptsKindUser')}</option>
            <option value="system">{t('settings.product.promptsKindSystem')}</option>
            <option value="coordinator">{t('settings.product.promptsKindCoordinator')}</option>
          </select>
        </label>
        {examples?.length ? (
          <div className="run-starters configured">
            {[...new Set(examples)].map((text) => (
              <span key={text}>{text}</span>
            ))}
          </div>
        ) : (
          <p>{t('settings.promptFallback')}</p>
        )}
      </details>
    </div>
  )
}
