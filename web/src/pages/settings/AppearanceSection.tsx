import { useUiPreference } from '../../components/SemiAppProvider'
import { useT } from '../../i18n'

export function AppearanceSection() {
  const t = useT()
  const { preference, setLocale, setTheme } = useUiPreference()
  return (
    <div className="settings-stack">
      <label className="settings-field">
        {t('nav.language')}
        <select
          value={preference.locale}
          onChange={(e) => setLocale(e.target.value === 'en' ? 'en' : 'zh_CN')}
        >
          <option value="zh_CN">简体中文</option>
          <option value="en">English</option>
        </select>
      </label>
      <label className="settings-field">
        {t('settings.theme')}
        <select
          value={preference.theme}
          onChange={(e) => setTheme(e.target.value === 'dark' ? 'dark' : 'light')}
        >
          <option value="light">{t('settings.light')}</option>
          <option value="dark">{t('settings.dark')}</option>
        </select>
      </label>
    </div>
  )
}
