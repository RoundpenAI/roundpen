/** Resolve which chips to show — remote first, i18n only after fetch settles. */

export type RemoteLoad =
  | { state: 'skip' }
  | { state: 'loading' }
  | { state: 'ready'; prompts: string[] }

export function pickSuggestionChips(args: {
  emptyChat: boolean
  remote: RemoteLoad
  i18n: { key: string; text: string }[]
}): { visible: boolean; prompts: { key: string; text: string }[]; fromDefault: boolean } {
  const { emptyChat, remote, i18n } = args

  if (!emptyChat) {
    if (remote.state !== 'ready' || remote.prompts.length === 0) {
      return { visible: false, prompts: [], fromDefault: false }
    }
    return {
      visible: true,
      prompts: remote.prompts.map((text, i) => ({ key: `remote-${i}`, text })),
      fromDefault: false,
    }
  }

  if (remote.state === 'skip') {
    return { visible: true, prompts: i18n, fromDefault: true }
  }
  if (remote.state === 'loading') {
    return { visible: false, prompts: [], fromDefault: false }
  }
  if (remote.prompts.length > 0) {
    return {
      visible: true,
      prompts: remote.prompts.map((text, i) => ({ key: `remote-${i}`, text })),
      fromDefault: false,
    }
  }
  return { visible: true, prompts: i18n, fromDefault: true }
}