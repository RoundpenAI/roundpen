import { createContext, useContext } from 'react'

type Target = { id: string; assistantId: string; url: string }
export type DraftImage = { file?: File; path: string }

// In-memory only. The authenticated shell owns this store, so logging out
// discards all drafts. Never submit a draft just because the user navigated.
export class RunDrafts {
  private drafts = new Map<string, string>()
  readonly images = new Map<string, DraftImage[]>()
  target?: Target

  remember(target: Target) {
    this.target = target
  }

  get(id: string) {
    return this.drafts.get(id) ?? ''
  }

  save(id: string, value: string) {
    if (value) this.drafts.set(id, value)
    else this.drafts.delete(id)
  }
}

export const DraftContext = createContext<RunDrafts | null>(null)

export function useRunDrafts() {
  const drafts = useContext(DraftContext)
  if (!drafts) throw new Error('Missing run draft provider')
  return drafts
}

export function splitImagePrompt(text: string) {
  const at = text.lastIndexOf('\n\n[Image #1] ')
  if (at < 0) return { text, paths: [] }
  const paths = text.slice(at + 2).split('\n').map((line, i) => {
    const match = /^\[Image #([1-4])\] \/workspace\/(attachments\/rp-[0-9a-f]{32}\.(?:png|jpg|gif|webp))$/.exec(line)
    return match && Number(match[1]) === i + 1 ? match[2] : ''
  })
  return paths.every(Boolean) ? { text: text.slice(0, at), paths } : { text, paths: [] }
}
