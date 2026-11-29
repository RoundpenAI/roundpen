/** Per-user first-run wizard completion (local to this browser). */
const KEY_PREFIX = 'roundpen.onboarding.v1.'

export type OnboardingConfigSnapshot = {
  llmReady: boolean
  fnos: boolean
  foldersEnabled: boolean
  accessibleFolderCount: number
  workspaceBound: boolean
  isAdmin: boolean
  browserConfigured: boolean
}

/** True when the three onboarding steps are satisfied for this user/environment. */
export function isOnboardingConfigComplete(s: OnboardingConfigSnapshot): boolean {
  const foldersOk =
    !s.fnos ||
    !s.foldersEnabled ||
    s.accessibleFolderCount > 0 ||
    s.workspaceBound
  const browserOk = !s.isAdmin || s.browserConfigured
  return s.llmReady && foldersOk && browserOk
}

export function onboardingStorageKey(username: string): string {
  return KEY_PREFIX + encodeURIComponent(username.trim() || 'anon')
}

export function isOnboardingDone(username: string): boolean {
  try {
    return localStorage.getItem(onboardingStorageKey(username)) === '1'
  } catch {
    return false
  }
}

export function markOnboardingDone(username: string): void {
  try {
    localStorage.setItem(onboardingStorageKey(username), '1')
  } catch {
    /* private mode / quota */
  }
}

export function clearOnboardingDone(username: string): void {
  try {
    localStorage.removeItem(onboardingStorageKey(username))
  } catch {
    /* ignore */
  }
}
