import { createContext, useContext } from 'react'

type Target = { id: string; assistantId: string; url: string }

// In-memory only. The authenticated shell owns this store, so logging out
// discards all drafts. Never submit a draft just because the user navigated.
export class RunDrafts {
  private drafts = new Map<string, string>()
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
