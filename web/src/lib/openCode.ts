import type { OpenCodeService } from '../api'
import type { useT } from '../i18n'

export const configuredModel = (executor?: string) => !!executor?.startsWith('model-system/')
export const systemService = (executor?: string) => configuredModel(executor) || !!executor?.startsWith('opencode-system/')

export function serviceName(t: ReturnType<typeof useT>, service: OpenCodeService) {
  if (service.vendor === 'roundpen' && service.name === 'Roundpen FREE') return t('settings.freeTrial')
  return service.name
}

export function serviceOption(t: ReturnType<typeof useT>, service: OpenCodeService) {
  const name = serviceName(t, service)
  return name === service.model || service.model === 'default' ? name : name + ' · ' + service.model
}

export function openCodeLabel(t: ReturnType<typeof useT>, executor: string, model?: string) {
  if (!executor) return t('run.ocDefault')
  if (executor === 'codex') return model ? 'Codex · ' + model : 'Codex'
  const parts = executor.split('/')
  if (configuredModel(executor)) return [model || parts.slice(3).join('/'), t('run.ocSystem')].join(' · ')
  if (systemService(executor)) {
    return [parts[1] === 'opencode-go' ? 'OpenCode Go' : 'OpenCode', t('run.ocSystem'), model || parts[3]].join(' · ')
  }
  return [executor === 'opencode' ? t('run.openCode') : 'OpenCode Go', model || parts[1]].filter(Boolean).join(' · ')
}
