import {
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  type ComponentProps,
  type RefObject,
} from 'react'
import { createPortal } from 'react-dom'
import { AIChatDialogue } from '@douyinfe/semi-ui-19'
import type { SemiChatMessage } from '../lib/semiChatAdapter'
import { groupChatTurns } from '../pages/chat/groupChatTurns'

type DialogueProps = ComponentProps<typeof AIChatDialogue>

type Props = {
  chats: SemiChatMessage[]
  scrollRootRef: RefObject<HTMLElement | null>
  roleConfig: DialogueProps['roleConfig']
  dialogueRenderConfig: DialogueProps['dialogueRenderConfig']
}

const STUCK_TOP_SLACK_PX = 2

const USER_QUESTION_ROW_SELECTOR =
  '.semi-ai-chat-dialogue-wrapper:has(> .semi-ai-chat-dialogue-container-right)'

function userMessagePlainText(turn: SemiChatMessage[]): string {
  const user = turn.find((m) => m.role === 'user')
  if (!user) return ''
  const c = user.content
  if (typeof c === 'string') return c
  if (!Array.isArray(c)) return ''
  return c
    .map((item) => {
      if (item?.type !== 'message' || !item.content) return ''
      return item.content.map((p) => p.text ?? '').join('')
    })
    .join('\n')
}

function oneLinePreview(text: string): string {
  return text.replace(/\s+/g, ' ').trim()
}

/**
 * One AIChatDialogue per Q&A turn. A floating bar on the pane (not in the scroll
 * list) echoes the active user question when it scrolls above the viewport.
 */
export function ChatTurnList({
  chats,
  scrollRootRef,
  roleConfig,
  dialogueRenderConfig,
}: Props) {
  const turns = useMemo(() => groupChatTurns(chats), [chats])
  const listRef = useRef<HTMLDivElement>(null)
  const indicatorRef = useRef<HTMLDivElement>(null)
  const [overlayHost, setOverlayHost] = useState<HTMLElement | null>(null)

  useLayoutEffect(() => {
    setOverlayHost(scrollRootRef.current?.parentElement ?? null)
  }, [scrollRootRef])

  useLayoutEffect(() => {
    const root = scrollRootRef.current
    const list = listRef.current
    const indicator = indicatorRef.current
    if (!root || !list || !indicator) return

    const syncIndicator = () => {
      const rootTop = root.getBoundingClientRect().top
      let preview: string | null = null
      const turnEls = list.querySelectorAll<HTMLElement>('.chat-turn')
      turnEls.forEach((turnEl, i) => {
        const userRow = turnEl.querySelector<HTMLElement>(USER_QUESTION_ROW_SELECTOR)
        if (!userRow) return
        const rect = userRow.getBoundingClientRect()
        if (rect.top >= rootTop + STUCK_TOP_SLACK_PX) return
        const plain = oneLinePreview(userMessagePlainText(turns[i] ?? []))
        if (plain) preview = plain
      })
      const show = Boolean(preview)
      indicator.hidden = !show
      indicator.setAttribute('aria-hidden', show ? 'false' : 'true')
      indicator.textContent = preview ?? ''
    }

    syncIndicator()
    root.addEventListener('scroll', syncIndicator, { passive: true })
    window.addEventListener('resize', syncIndicator)
    return () => {
      root.removeEventListener('scroll', syncIndicator)
      window.removeEventListener('resize', syncIndicator)
    }
  }, [turns, scrollRootRef, overlayHost])

  return (
    <>
      {overlayHost
        ? createPortal(
            <div ref={indicatorRef} className="chat-stuck-question-bar" hidden />,
            overlayHost,
          )
        : null}
      <div ref={listRef} className="chat-turns">
        {turns.map((turn, i) => (
          <div key={turn[0]?.id ?? `turn-${i}`} className="chat-turn">
            <AIChatDialogue
              align="leftRight"
              mode="userBubble"
              chats={turn}
              roleConfig={roleConfig}
              dialogueRenderConfig={dialogueRenderConfig}
            />
          </div>
        ))}
      </div>
    </>
  )
}