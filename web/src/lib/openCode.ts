import type { useT } from '../i18n'

export const systemOpenCode = (executor?: string) => !!executor?.startsWith('opencode-system/')

export function openCodeLabel(t: ReturnType<typeof useT>, executor: string, model?: string) {
  if (!executor) return t('run.ocDefault')
  const parts = executor.split('/')
  if (systemOpenCode(executor)) {
    return [parts[1] === 'opencode-go' ? 'OpenCode Go' : 'OpenCode', t('run.ocSystem'), model || parts[3]].join(' · ')
  }
  return [executor === 'opencode' ? t('run.openCode') : 'OpenCode Go', model || parts[1]].filter(Boolean).join(' · ')
}
