import { Button } from '@douyinfe/semi-ui-19'
import {
  IconComment,
  IconGithubLogo,
  IconMoon,
  IconSun,
} from '@douyinfe/semi-icons'
import { useNavigate } from 'react-router-dom'
import { useUiPreference } from './SemiAppProvider'
import { useT } from '../i18n'
import type { UiLocale } from '../lib/uiPreference'
import { GITHUB_ISSUES_URL, GITHUB_REPO_URL } from '../lib/githubLinks'

const FLAG: Record<UiLocale, string> = {
  zh_CN: '🇨🇳',
  en: '🇺🇸',
}

function openInNewTab(url: string) {
  window.open(url, '_blank', 'noopener,noreferrer')
}

/** Compact locale / theme / GitHub / feedback controls sharing uiPreference. */
export function UiChromeStrip({
  showLinks = true,
  compact = false,
  /** @deprecated Use showLinks */
  showFeedback = true,
  /** Open in-app feedback page instead of GitHub Issues (when signed in). */
  feedbackPage = true,
}: {
  showLinks?: boolean
  /** Icon-only row (sidebar footer / login). */
  compact?: boolean
  showFeedback?: boolean
  feedbackPage?: boolean
}) {
  const t = useT()
  const navigate = useNavigate()
  const { preference, setLocale, setTheme } = useUiPreference()
  const linksOn = showLinks && showFeedback

  const dark = preference.theme === 'dark'
  const nextLocale: UiLocale = preference.locale === 'zh_CN' ? 'en' : 'zh_CN'

  const openFeedback = () => {
    if (feedbackPage) {
      navigate('/feedback')
      return
    }
    openInNewTab(GITHUB_ISSUES_URL)
  }

  return (
    <div
      className={compact ? 'rp-ui-chrome-strip is-compact' : 'rp-ui-chrome-strip'}
      style={{
        display: 'flex',
        alignItems: 'center',
        gap: compact ? 4 : 6,
        flexWrap: 'nowrap',
        flexDirection: compact ? 'column' : 'row',
        justifyContent: compact ? 'center' : 'flex-start',
        width: compact ? 'auto' : '100%',
        minWidth: 0,
      }}
    >
      <Button
        theme="borderless"
        type="tertiary"
        size="small"
        aria-label={t('nav.language')}
        title={t('nav.language')}
        onClick={() => setLocale(nextLocale)}
        style={{ minWidth: 32, padding: '4px 6px', fontSize: 16, lineHeight: 1 }}
      >
        <span aria-hidden>{FLAG[preference.locale] ?? '🌐'}</span>
      </Button>
      <Button
        theme="borderless"
        type="tertiary"
        size="small"
        icon={dark ? <IconMoon /> : <IconSun />}
        aria-label={t('nav.theme')}
        title={t('nav.theme')}
        onClick={() => setTheme(dark ? 'light' : 'dark')}
      />
      {linksOn ? (
        <>
          <Button
            theme="borderless"
            type="tertiary"
            size="small"
            icon={<IconGithubLogo />}
            aria-label={t('nav.github')}
            title={t('nav.github')}
            onClick={() => openInNewTab(GITHUB_REPO_URL)}
          />
          <Button
            theme="borderless"
            type="tertiary"
            size="small"
            icon={<IconComment />}
            aria-label={t('nav.feedback')}
            title={t('nav.feedback')}
            onClick={openFeedback}
          />
        </>
      ) : null}
    </div>
  )
}