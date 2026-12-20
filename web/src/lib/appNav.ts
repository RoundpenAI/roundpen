import type { MessageKey } from '../i18n/translate'

export type PrimaryMenuId =
  | 'assistants'
  | 'history'
  | 'projects'
  | 'workspace'
  | 'store'
  | 'feedback'
  | 'settings'
  | 'admin'

export type PrimaryMenu = {
  id: PrimaryMenuId
  to: string
  labelKey: MessageKey
  admin?: boolean
}

export const PRIMARY_MENUS: PrimaryMenu[] = [
  { id: 'assistants', to: '/a', labelKey: 'nav.assistants' },
  { id: 'history', to: '/runs', labelKey: 'run.history' },
  { id: 'workspace', to: '/workspace', labelKey: 'nav.workspace' },
  { id: 'projects', to: '/projects', labelKey: 'nav.projects' },
  { id: 'store', to: '/store', labelKey: 'nav.store' },
  { id: 'feedback', to: '/feedback', labelKey: 'nav.feedback' },
  { id: 'settings', to: '/settings', labelKey: 'nav.settings' },
  { id: 'admin', to: '/admin/settings', labelKey: 'nav.admin', admin: true },
]

export type SettingsSectionKey =
  | 'profile'
  | 'appearance'
  | 'apps'
  | 'password'
  | 'slots'
  | 'nas'
  | 'notifications'
  | 'oauth'
  | 'plugins'
  | 'llmgw'
  | 'webtools'
  | 'browser'
  | 'proxy'
  | 'env'
  | 'automode'
  | 'prompts'

export type SettingsGroupKey =
  | 'account'
  | 'workspace'
  | 'integrations'
  | 'sandbox'
  | 'experience'
  | 'home'

export type SettingsSection = {
  key: SettingsSectionKey
  labelKey: MessageKey
  group: SettingsGroupKey
}

export type SettingsGroup = {
  key: SettingsGroupKey
  labelKey: MessageKey
}

export const PERSONAL_SETTINGS_TITLE_KEY: MessageKey = 'settings.title'
export const ADMIN_SETTINGS_TITLE_KEY: MessageKey = 'settings.adminTitle'

export const PERSONAL_SETTINGS_GROUPS: SettingsGroup[] = [
  { key: 'workspace', labelKey: 'settings.group.workspace' },
  { key: 'account', labelKey: 'settings.group.account' },
  { key: 'home', labelKey: 'settings.group.home' },
]

export const PERSONAL_SETTINGS_SECTIONS: SettingsSection[] = [
  { key: 'apps', labelKey: 'settings.section.apps', group: 'workspace' },
  { key: 'slots', labelKey: 'settings.section.slots', group: 'workspace' },
  { key: 'profile', labelKey: 'settings.section.profile', group: 'account' },
  { key: 'appearance', labelKey: 'settings.section.appearance', group: 'account' },
  { key: 'notifications', labelKey: 'settings.section.notifications', group: 'account' },
  { key: 'password', labelKey: 'settings.section.password', group: 'account' },
  { key: 'nas', labelKey: 'settings.section.nas', group: 'home' },
]

/** Old settings URLs that moved or merged into another section. */
const LEGACY_PERSONAL_SECTIONS: Record<string, SettingsSectionKey> = {
  accounts: 'apps',
  connectors: 'apps',
  mcp: 'apps',
  git: 'apps',
  // Agent env (status / upgrade / model source) was removed; proxy & co. live here.
  agent: 'slots',
}

export const ADMIN_SETTINGS_GROUPS: SettingsGroup[] = [
  { key: 'integrations', labelKey: 'settings.group.integrations' },
  { key: 'experience', labelKey: 'settings.group.experience' },
  { key: 'sandbox', labelKey: 'settings.group.sandbox' },
]

// Federated login and plugins remain hidden while these admin pages are inactive.
export const ADMIN_SETTINGS_SECTIONS: SettingsSection[] = [
  { key: 'llmgw', labelKey: 'settings.section.llmgw', group: 'integrations' },
  { key: 'webtools', labelKey: 'settings.section.webtools', group: 'integrations' },
  { key: 'browser', labelKey: 'settings.section.browser', group: 'integrations' },
  { key: 'proxy', labelKey: 'settings.section.proxy', group: 'integrations' },
  { key: 'prompts', labelKey: 'settings.section.prompts', group: 'experience' },
  { key: 'env', labelKey: 'settings.section.env', group: 'sandbox' },
]

export const PERSONAL_SETTINGS_FALLBACK: SettingsSectionKey = 'apps'
export const ADMIN_SETTINGS_FALLBACK: SettingsSectionKey = 'llmgw'

export const PRIMARY_COLLAPSED_KEY = 'roundpen.app.primaryCollapsed'

export function visiblePrimaryMenus(isAdmin: boolean): PrimaryMenu[] {
  return PRIMARY_MENUS.filter((m) => !m.admin || isAdmin)
}

function resolveSection(
  raw: string | undefined,
  sections: SettingsSection[],
  fallback: SettingsSectionKey,
): SettingsSectionKey {
  const key = (raw ?? '').trim()
  return sections.some((s) => s.key === key)
    ? (key as SettingsSectionKey)
    : fallback
}

export type PersonalSettingsVisibility = {
  pushSupported?: boolean
  /** When false, hide the change-password section (fnOS SSO app). */
  allowPassword?: boolean
}

/** Personal settings visible for this deployment / browser. */
export function visiblePersonalSettingsSections(
  pushSupportedOrOpts: boolean | PersonalSettingsVisibility = true,
): SettingsSection[] {
  const opts: PersonalSettingsVisibility =
    typeof pushSupportedOrOpts === 'boolean'
      ? { pushSupported: pushSupportedOrOpts }
      : pushSupportedOrOpts
  const pushSupported = opts.pushSupported !== false
  const allowPassword = opts.allowPassword !== false
  return PERSONAL_SETTINGS_SECTIONS.filter((s) => {
    if (s.key === 'notifications' && !pushSupported) return false
    if (s.key === 'password' && !allowPassword) return false
    return true
  })
}

export function resolvePersonalSection(
  raw: string | undefined,
  pushSupportedOrOpts: boolean | PersonalSettingsVisibility = true,
): SettingsSectionKey {
  const legacy = LEGACY_PERSONAL_SECTIONS[(raw ?? '').trim()]
  if (legacy) return legacy
  const opts: PersonalSettingsVisibility =
    typeof pushSupportedOrOpts === 'boolean'
      ? { pushSupported: pushSupportedOrOpts }
      : pushSupportedOrOpts
  return resolveSection(
    raw,
    visiblePersonalSettingsSections(opts),
    PERSONAL_SETTINGS_FALLBACK,
  )
}

const LEGACY_ADMIN_SECTIONS: Record<string, SettingsSectionKey> = {
  product: 'prompts',
}

export function resolveAdminSection(raw: string | undefined): SettingsSectionKey {
  const key = (raw ?? '').trim()
  if (LEGACY_ADMIN_SECTIONS[key]) return LEGACY_ADMIN_SECTIONS[key]
  return resolveSection(raw, ADMIN_SETTINGS_SECTIONS, ADMIN_SETTINGS_FALLBACK)
}

/** True when the raw path segment names a platform-admin section. */
export function isAdminSectionKey(raw: string | undefined): boolean {
  const key = (raw ?? '').trim()
  return ADMIN_SETTINGS_SECTIONS.some((s) => s.key === key)
}

export type SettingsArea = 'personal' | 'admin'

export type SettingsAreaConfig = {
  basePath: string
  titleKey: MessageKey
  groups: SettingsGroup[]
  sections: SettingsSection[]
  resolve: (raw: string | undefined) => SettingsSectionKey
}

export const SETTINGS_AREAS: Record<SettingsArea, SettingsAreaConfig> = {
  personal: {
    basePath: '/settings',
    titleKey: PERSONAL_SETTINGS_TITLE_KEY,
    groups: PERSONAL_SETTINGS_GROUPS,
    sections: PERSONAL_SETTINGS_SECTIONS,
    resolve: resolvePersonalSection,
  },
  admin: {
    basePath: '/admin/settings',
    titleKey: ADMIN_SETTINGS_TITLE_KEY,
    groups: ADMIN_SETTINGS_GROUPS,
    sections: ADMIN_SETTINGS_SECTIONS,
    resolve: resolveAdminSection,
  },
}

export function readPrimaryCollapsed(): boolean {
  try {
    return localStorage.getItem(PRIMARY_COLLAPSED_KEY) === '1'
  } catch {
    return false
  }
}

export function writePrimaryCollapsed(collapsed: boolean): void {
  try {
    localStorage.setItem(PRIMARY_COLLAPSED_KEY, collapsed ? '1' : '0')
  } catch {
    /* ignore */
  }
}

/** Which primary menu matches the current pathname. */
export function matchPrimaryMenu(pathname: string): PrimaryMenuId {
  if (pathname.startsWith('/runs')) return 'history'
  if (pathname.startsWith('/projects')) return 'projects'
  // Issue detail still lives under /issues/:key; highlight Projects (project → issue).
  if (pathname.startsWith('/issues')) return 'projects'
  if (pathname.startsWith('/workspace')) return 'workspace'
  if (pathname.startsWith('/store')) return 'store'
  if (pathname.startsWith('/feedback')) return 'feedback'
  if (pathname.startsWith('/admin')) return 'admin'
  if (pathname.startsWith('/settings')) return 'settings'
  return 'assistants'
}
