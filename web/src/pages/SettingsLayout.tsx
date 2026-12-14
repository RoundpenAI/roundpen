import { useEffect, useRef, useState } from 'react'
import { Link, Navigate, Outlet, useLocation } from 'react-router-dom'
import { IconChevronLeft, IconChevronRight } from '@douyinfe/semi-icons'
import { useT } from '../i18n'
import { isFnOSApp } from '../api/client'
import {
  SETTINGS_AREAS,
  resolvePersonalSection,
  visiblePersonalSettingsSections,
  type SettingsArea,
} from '../lib/appNav'
import { isPushSupported } from '../lib/pushSupport'
import './settings/settings.css'

export function SettingsLayout({ area }: { area: SettingsArea }) {
  const t = useT()
  const location = useLocation()
  const { basePath, titleKey, groups, sections: allSections, resolve } = SETTINGS_AREAS[area]
  const visibility = { pushSupported: isPushSupported(), allowPassword: !isFnOSApp() }
  const sections = area === 'personal' ? visiblePersonalSettingsSections(visibility) : allSections
  const raw = location.pathname.slice(basePath.length).replace(/^\//, '')
  const active = area === 'personal' ? resolvePersonalSection(raw, visibility) : resolve(raw)
  const current = sections.find((s) => s.key === active)
  const [media] = useState(() => window.matchMedia('(max-width: 1023px)'))
  const [narrow, setNarrow] = useState(media.matches)
  const directory = useRef<HTMLElement>(null)
  const scroll = useRef(0)
  useEffect(() => {
    const resize = () => setNarrow(media.matches)
    media.addEventListener('change', resize)
    return () => media.removeEventListener('change', resize)
  }, [media])
  useEffect(() => {
    if (directory.current) directory.current.scrollTop = scroll.current
  }, [raw, narrow])

  if (!raw && !narrow) return <Navigate to={basePath + '/' + active + location.search} replace />
  return (
    <div className="settings-frame">
      {(!narrow || !raw) && (
        <nav
          className="settings-directory"
          ref={directory}
          aria-label={t(titleKey)}
          onScroll={(e) => {
            scroll.current = e.currentTarget.scrollTop
          }}
        >
          <h2>{t(titleKey)}</h2>
          {groups.map((g) => {
            const entries = sections.filter((s) => s.group === g.key)
            if (!entries.length) return null
            return (
              <section key={g.key}>
                <h3>{t(g.labelKey)}</h3>
                {entries.map((s) => (
                  <Link
                    key={s.key}
                    to={basePath + '/' + s.key}
                    aria-current={raw && active === s.key ? 'page' : undefined}
                  >
                    {t(s.labelKey)}
                    {narrow && <IconChevronRight />}
                  </Link>
                ))}
              </section>
            )
          })}
        </nav>
      )}
      {raw && (
        <div className="settings-detail">
          <header className="settings-heading">
            {narrow ? (
              <Link to={basePath} replace>
                <IconChevronLeft />
                {t(titleKey)}
              </Link>
            ) : null}
            <h1>{current && t(current.labelKey)}</h1>
            <span>{t(area === 'personal' ? 'settings.personalScope' : 'settings.adminScope')}</span>
          </header>
          <main className="settings-scroll" key={raw}>
            <Outlet />
          </main>
        </div>
      )}
    </div>
  )
}
