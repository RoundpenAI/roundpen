import { useEffect, useState } from 'react'
import { Button, Typography } from '@douyinfe/semi-ui-19'
import { assistantsApi } from '../../api'
import { useT, type MessageKey } from '../../i18n'
import {
  suggestContextFor,
  type SuggestAssistant,
} from '../../lib/sessionPromptSuggestions'

type SuggestSlot = {
  empty: MessageKey
  withBio: MessageKey
}

const SUGGESTIONS: SuggestSlot[] = [
  { empty: 'chat.suggest.intro', withBio: 'chat.suggest.introBio' },
  {
    empty: 'chat.suggest.prioritize',
    withBio: 'chat.suggest.prioritizeBio',
  },
  { empty: 'chat.suggest.digest', withBio: 'chat.suggest.digestBio' },
]

type AssistantWithID = SuggestAssistant & { id?: string }

/** Example prompts above the composer — empty chat or server follow-ups. */
export function RoutineSuggestions({
  assistant,
  sessionId,
  emptyChat,
  disabled,
  onSend,
}: {
  assistant?: AssistantWithID | null
  sessionId?: string
  /** True when the dialogue has no user/assistant turns yet. */
  emptyChat: boolean
  disabled?: boolean
  onSend: (text: string) => void
}) {
  const t = useT()
  const ctx = suggestContextFor(assistant, t('chat.suggest.defaultName'))
  const vars = { name: ctx.name, bio: ctx.bio }

  const [remote, setRemote] = useState<string[] | null>(null)

  useEffect(() => {
    const id = assistant?.id?.trim()
    if (!id) {
      setRemote(null)
      return
    }
    let cancelled = false
    void assistantsApi
      .suggestedPrompts(id, sessionId)
      .then((res) => {
        if (cancelled) return
        const prompts = (res.prompts ?? []).map((p) => p.trim()).filter(Boolean)
        setRemote(prompts.length > 0 ? prompts : [])
      })
      .catch(() => {
        if (!cancelled) setRemote([])
      })
    return () => {
      cancelled = true
    }
  }, [assistant?.id, sessionId])

  const i18nPrompts = SUGGESTIONS.map((slot) => {
    const key = ctx.hasBio ? slot.withBio : slot.empty
    return { key, text: t(key, vars) }
  })

  const loaded = remote !== null
  const followUpOnly = !emptyChat

  if (followUpOnly) {
    if (!loaded || remote.length === 0) return null
  }

  const prompts =
    followUpOnly && remote
      ? remote.map((text, i) => ({ key: `remote-${i}`, text }))
      : remote && remote.length > 0
        ? remote.map((text, i) => ({ key: `remote-${i}`, text }))
        : i18nPrompts

  const hintKey: MessageKey = followUpOnly
    ? 'chat.suggest.followUpHint'
    : 'chat.suggest.hint'

  return (
    <div
      style={{
        display: 'flex',
        flexDirection: 'column',
        gap: 8,
        marginBottom: 10,
      }}
    >
      <Typography.Text type="tertiary" size="small">
        {t(hintKey)}
      </Typography.Text>
      <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
        {prompts.map((p) => (
          <Button
            key={p.key}
            theme="light"
            type="tertiary"
            disabled={disabled}
            onClick={() => onSend(p.text)}
            style={{
              height: 'auto',
              justifyContent: 'flex-start',
              textAlign: 'left',
              whiteSpace: 'normal',
              padding: '8px 12px',
            }}
          >
            {p.text}
          </Button>
        ))}
      </div>
    </div>
  )
}