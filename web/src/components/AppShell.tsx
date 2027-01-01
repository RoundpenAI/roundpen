import { useEffect, useState, type ReactNode } from 'react'
import { Outlet, useLocation, useNavigate, useParams } from 'react-router-dom'
import { SideSheet } from '@douyinfe/semi-ui-19'
import {
  IconApps,
  IconBox,
  IconCartStroked,
  IconChevronRight,
  IconComment,
  IconEdit,
  IconExit,
  IconFolder,
  IconHistory,
  IconInbox,
  IconMenu,
  IconMoon,
  IconPlayCircle,
  IconPlus,
  IconServer,
  IconSetting,
  IconSidebar,
  IconSun,
  IconTerminal,
  IconUser,
} from '@douyinfe/semi-icons'
import { doLogout, useAuth } from '../auth'
import { MetricsContext, useProductMetrics } from '../lib/productMetrics'
import { useRunDrafts } from '../lib/runDrafts'
import { publicAsset } from '../lib/publicAsset'
import { useT } from '../i18n'
import { useUiPreference } from './SemiAppProvider'
import { localizePermissionTitle } from '../lib/localizePermission'
import { ticketSessionPath } from '../lib/assistTickets'
import { SessionApproval } from './RunApproval'
import { useAssistantLayout } from './AssistantLayout'
import type { AssistTicket } from '../api'
import {
  matchPrimaryMenu,
  readPrimaryCollapsed,
  visiblePrimaryMenus,
  writePrimaryCollapsed,
  type PrimaryMenuId,
} from '../lib/appNav'

const icons: Partial<Record<PrimaryMenuId, ReactNode>> = {
  assistants: <IconPlayCircle />,
  history: <IconHistory />,
  workspace: <IconFolder />,
  projects: <IconApps />,
  store: <IconCartStroked />,
  feedback: <IconComment />,
  settings: <IconSetting />,
  admin: <IconServer />,
}

const PRIMARY_CORE: PrimaryMenuId[] = ['assistants', 'history', 'workspace']
const PRIMARY_SECONDARY: PrimaryMenuId[] = [
  'store',
  'feedback',
  'settings',
  'admin',
]

function faviconSrc() {
  return publicAsset('favicon.svg')
}

function revealProject(button: HTMLButtonElement | null) {
  if (button) requestAnimationFrame(() => button.scrollIntoView({ block: 'nearest' }))
}

export function AppShell() {
  const auth = useAuth()
  const t = useT()
  const user = auth.status === 'ok' ? auth.user : null
  const navigate = useNavigate()
  const location = useLocation()
  const { assistantId, id, key } = useParams()
  const drafts = useRunDrafts()
  const metrics = useProductMetrics()
  const { assistants, projectList, pending, refreshPending, pendingError, error, refresh } =
    useAssistantLayout()
  const { preference, setTheme } = useUiPreference()
  const dark = preference.theme === 'dark'
  const [collapsed, setCollapsed] = useState(readPrimaryCollapsed)
  const [mobileOpen, setMobileOpen] = useState(false)
  const [inbox, setInbox] = useState(false)
  const [reviewTicket, setReviewTicket] = useState<AssistTicket | null>(null)
  const active = matchPrimaryMenu(location.pathname)
  const menus = visiblePrimaryMenus(user?.role === 'admin')
  const topProjects = projectList.filter(p => !p.parentKey && p.status === 'active')

  useEffect(() => {
    document.body.classList.add('chat-lock')
    return () => document.body.classList.remove('chat-lock')
  }, [])

  const go = (to: string) => {
    setMobileOpen(false)
    setInbox(false)
    navigate(to)
  }

  const openTicket = (ticket: AssistTicket) => {
    setMobileOpen(false)
    setInbox(false)
    if (ticket.kind === 'permission' && ticket.sessionId) {
      setReviewTicket(ticket)
      return
    }
    if (ticket.kind === 'captcha' && ticket.sessionId && ticket.assistantId) {
      go(`/a/${ticket.assistantId}/s/${ticket.sessionId}?browser=1`)
      return
    }
    go(ticketSessionPath(ticket) ?? `/a/${ticket.assistantId}`)
  }

  const openRuns = () => {
    if (id && assistantId && drafts.target?.id === id) return go(location.pathname)
    if (assistantId) return go(`/a/${assistantId}/chat`)
    const last = drafts.target
    go(
      last && assistants.some((a) => a.id === last.assistantId)
        ? last.url.split('?')[0]
        : '/a',
    )
  }

  const rail = (compact: boolean, mobile = false) => (
    <nav className={compact ? 'rp-nav compact' : 'rp-nav'} aria-label={t('nav.menu')}>
      <div className="rp-brand">
        {!compact && (
          <>
            <img alt="" src={faviconSrc()} width="29" height="29" />
            Roundpen
          </>
        )}
        {!mobile && (
          <button
            className="rp-icon"
            aria-label={compact ? t('nav.expandPrimary') : t('nav.collapsePrimary')}
            title={compact ? t('nav.expandPrimary') : t('nav.collapsePrimary')}
            onClick={() => {
              setCollapsed(!collapsed)
              writePrimaryCollapsed(!collapsed)
            }}
          >
            <IconSidebar />
          </button>
        )}
      </div>
      <div className="rp-nav-group">
        {menus
          .filter((m) => PRIMARY_CORE.includes(m.id))
          .map((m) => (
            <button
              key={m.id}
              className="rp-nav-item"
              aria-current={active === m.id ? 'page' : undefined}
              title={t(m.labelKey)}
              aria-label={t(m.labelKey)}
              onClick={() => (m.id === 'assistants' ? openRuns() : go(m.to))}
            >
              {icons[m.id]}
              {!compact && t(m.labelKey)}
            </button>
          ))}
        <button
          className="rp-nav-item"
          aria-label={t('nav.inbox')}
          title={t('nav.inbox')}
          onClick={() => {
            setMobileOpen(false)
            metrics.visit('approvals')
            setInbox(true)
            void refreshPending()
          }}
        >
          <IconInbox />
          {!compact && t('nav.inbox')}
          {pending.length > 0 && (
            <span className="rp-counter">{pending.length}</span>
          )}
        </button>
      </div>
      <div className="rp-nav-group rp-project-nav">
        <button className="rp-nav-item" title={t('nav.projects')} aria-label={t('nav.projects')}
          aria-current={active === 'projects' && !key ? 'page' : undefined}
          onClick={() => go('/projects')}>
          <IconApps />{!compact && t('nav.projects')}
        </button>
        {!compact && topProjects.length > 0 && (
          <div className="rp-project-list">
            {topProjects.map(p => (
              <button key={p.key} className="rp-nav-item rp-recent-project"
                ref={key === p.key ? revealProject : undefined}
                title={p.name + ' · ' + p.repoPath} aria-current={key === p.key ? 'page' : undefined}
                onClick={() => go('/projects/' + p.key)}>
                {p.pinned ? <span className="project-pin">★</span> : <IconFolder />}
                <span className="rp-truncate">{p.name}</span>
              </button>
            ))}
          </div>
        )}
      </div>
      <div className="rp-nav-group rp-assistants">
        {!compact && <div className="rp-nav-label">{t('nav.agents')}</div>}
        <div className="rp-agent-list">
          {assistants.map((a) => (
            <button
              key={a.id}
              className="rp-nav-item"
              title={[a.name, a.bio].filter(Boolean).join(' · ')}
              aria-label={a.name}
              aria-pressed={assistantId === a.id}
              onClick={() =>
                a.id === assistantId ? openRuns() : go(`/a/${a.id}/chat`)
              }
            >
              {a.kind === 'system' ? <IconTerminal /> : <IconUser />}
              {!compact && <span className="rp-truncate">{a.name}</span>}
            </button>
          ))}
          {error && (
            <button
              title={error}
              className="rp-nav-item"
              onClick={() => void refresh()}
            >
              {t('run.retry')}
            </button>
          )}
        </div>
        <div className="rp-agent-actions">
          <button
            className="rp-nav-item"
            onClick={() => go('/store')}
            title={t('nav.store')}
            aria-label={t('nav.createAgent')}
          >
            <IconPlus aria-hidden />
            {!compact && t('nav.createAgent')}
          </button>
          <button
            className="rp-nav-item"
            onClick={() => go('/a/new')}
            title={t('nav.customizeAgent')}
            aria-label={t('nav.customizeAgent')}
          >
            {compact ? <IconEdit aria-hidden /> : t('nav.customizeAgent')}
          </button>
        </div>
      </div>
      <div className="rp-nav-group rp-settings">
        {menus
          .filter((m) => PRIMARY_SECONDARY.includes(m.id))
          .map((m) => (
            <button
              key={m.id}
              className="rp-nav-item"
              aria-current={active === m.id ? 'page' : undefined}
              title={t(m.labelKey)}
              aria-label={t(m.labelKey)}
              onClick={() => go(m.to)}
            >
              {icons[m.id] ?? <IconBox />}
              {!compact && t(m.labelKey)}
            </button>
          ))}
      </div>
      {user && (
        <div className="rp-account">
          {!compact && (
            <>
              <span className="rp-avatar">
                {user.username.slice(0, 1).toUpperCase()}
              </span>
              <span className="rp-truncate" title={user.username}>
                {user.username}
              </span>
            </>
          )}
          <button
            className="rp-icon"
            title={t('nav.theme')}
            aria-label={t('nav.theme')}
            onClick={() => setTheme(dark ? 'light' : 'dark')}
          >
            {dark ? <IconSun /> : <IconMoon />}
          </button>
          <button
            className="rp-icon"
            aria-label={t('nav.signOutUser', { user: user.username })}
            title={t('nav.signOut')}
            onClick={() => void doLogout().then(() => navigate('/login'))}
          >
            <IconExit />
          </button>
        </div>
      )}
    </nav>
  )

  return (
    <div className="rp-shell">
      <aside className="rp-desktop">{rail(collapsed)}</aside>
      <SideSheet
        title={t('nav.menu')}
        visible={mobileOpen}
        onCancel={() => setMobileOpen(false)}
        placement="left"
        width={280}
        bodyStyle={{ padding: 0 }}
      >
        {rail(false, true)}
      </SideSheet>
      <SideSheet
        title={t('nav.inbox')}
        visible={inbox}
        onCancel={() => setInbox(false)}
        width="min(380px, 100vw)"
      >
        {pendingError && <p role="alert">{pendingError}</p>}
        {!pendingError && !pending.length && (
          <p className="rp-muted">{t('nav.noPending')}</p>
        )}
        {pending.map((ticket) => (
          <div className="rp-inbox-item" key={ticket.id}>
            <button
              className="rp-nav-item"
              onClick={() => openTicket(ticket)}
            >
              <span className="rp-inbox-title">{localizePermissionTitle(ticket.title, t)}</span>
            </button>
            {ticket.kind === 'permission' && ticket.sessionId ? (
              <button
                type="button"
                className="rp-primary"
                aria-haspopup="dialog"
                onClick={() => openTicket(ticket)}
              >
                {t('run.openApproval')}
              </button>
            ) : (
              <IconChevronRight />
            )}
          </div>
        ))}
      </SideSheet>
      {reviewTicket?.sessionId && (
        <SessionApproval
          key={reviewTicket.id}
          sessionId={reviewTicket.sessionId}
          ticketId={reviewTicket.id}
          close={() => {
            setReviewTicket(null)
            void refreshPending()
          }}
        />
      )}
      <div className="rp-shell-content">
        <div className="rp-mobile-bar">
          <button
            className="rp-icon"
            aria-label={t('nav.openMenu')}
            onClick={() => setMobileOpen(true)}
          >
            <IconMenu />
          </button>
          <img alt="" src={faviconSrc()} width="23" height="23" />
          Roundpen
        </div>
        <MetricsContext.Provider value={metrics}><Outlet /></MetricsContext.Provider>
      </div>
    </div>
  )
}
