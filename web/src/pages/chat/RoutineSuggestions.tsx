import { useEffect, useState } from 'react'
import { Button, Typography } from '@douyinfe/semi-ui-19'
import { assistantsApi } from '../../api'
import { useT, type MessageKey } from '../../i18n'
import {
  suggestContextFor,
  type SuggestAssistant,
} from '../../lib/sessionPromptSuggestions'
import { pickSuggestionChips, type RemoteLoad } from './suggestionPick'

/** Built-in empty-session templates when server has no config/LLM. Keys: chat.suggest.* */
const SUGGESTION_SLOTS: { empty: MessageKey; withBio: MessageKey }[] = [
  { empty: 'chat.suggest.intro', withBio: 'chat.suggest.introBio' },
  { empty: 'chat.suggest.prioritize', withBio: 'chat.suggest.prioritizeBio' },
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
  emptyChat: boolean
  disabled?: boolean
  onSend: (text: string) => void
}) {
  const t = useT()
  const ctx = suggestContextFor(assistant, t('chat.suggest.defaultName'))
  const vars = { name: ctx.name, bio: ctx.bio }

  const assistantId = assistant?.id?.trim() ?? ''
  const [remote, setRemote] = useState<RemoteLoad>(() =>
    assistantId ? { state: 'loading' } : { state: 'skip' },
  )

  useEffect(() => {
    if (!assistantId) {
      setRemote({ state: 'skip' })
      return
    }
    let cancelled = false
    setRemote({ state: 'loading' })
    void assistantsApi
      .suggestedPrompts(assistantId, sessionId)
      .then((res) => {
        if (cancelled) return
        const prompts = (res.prompts ?? []).map((p) => p.trim()).filter(Boolean)
        setRemote({ state: 'ready', prompts })
      })
      .catch(() => {
        if (!cancelled) setRemote({ state: 'ready', prompts: [] })
      })
    return () => {
      cancelled = true
    }
  }, [assistantId, sessionId])

  const i18nPrompts = SUGGESTION_SLOTS.map((slot) => {
    const key = ctx.hasBio ? slot.withBio : slot.empty
    return { key, text: t(key, vars) }
  })

  const { visible, prompts } = pickSuggestionChips({
    emptyChat,
    remote,
    i18n: i18nPrompts,
  })

  if (!visible) return null

  const hintKey: MessageKey = emptyChat
    ? 'chat.suggest.hint'
    : 'chat.suggest.followUpHint'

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