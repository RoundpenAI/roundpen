import {
  useCallback,
  useEffect,
  useMemo,
  useState,
  type CSSProperties,
  useRef,
  type ReactNode,
} from 'react'
import { Banner, Button, Input, Modal, Select, Typography } from '@douyinfe/semi-ui-19'
import {
  IconApps,
  IconBranch,
  IconCalendar,
  IconCloud,
  IconGithubLogo,
  IconGitlabLogo,
  IconKey,
} from '@douyinfe/semi-icons'
import {
  appPath,
  connectors,
  gitCredentials,
  identities,
  mcp,
  oauthProviders,
  type GitCredential,
  type Identity,
  type McpCatalogItem,
  type McpConnection,
  type OAuthProviderOption,
} from '../api'
import { useT } from '../i18n'
import { UnsavedChanges } from '../pages/settings/UnsavedChanges'
import type { MessageKey } from '../i18n/translate'

const APPS_PATH = appPath('/settings/apps')
const GIT_NEW_KEY = 'git:new'

/** First-class PAT apps — host is user-supplied (not a fixed admin OAuth host). */
const GIT_PAT_PRESETS = [
  {
    provider: 'github',
    nameKey: 'git.provider.github' as MessageKey,
    helpKey: 'apps.githubHelp' as MessageKey,
  },
  {
    provider: 'gitea',
    nameKey: 'git.provider.gitea' as MessageKey,
    helpKey: 'apps.giteaHelp' as MessageKey,
    guideKey: 'apps.giteaPatGuide' as MessageKey,
  },
  {
    provider: 'gitlab',
    nameKey: 'git.provider.gitlab' as MessageKey,
    helpKey: 'apps.gitlabHelp' as MessageKey,
    guideKey: 'apps.gitlabPatGuide' as MessageKey,
  },
] as const

const GIT_PROVIDER_KEYS = [
  { value: 'gitea', labelKey: 'git.provider.gitea' as MessageKey },
  { value: 'github', labelKey: 'git.provider.github' as MessageKey },
  { value: 'gitlab', labelKey: 'git.provider.gitlab' as MessageKey },
  { value: 'generic', labelKey: 'git.provider.generic' as MessageKey },
] as const

function patSettingsPath(provider: string, host: string): string | null {
  const h = host
    .trim()
    .replace(/^https?:\/\//i, '')
    .replace(/\/+$/, '')
  if (!h) return null
  if (provider === 'gitea') return `https://${h}/user/settings/applications`
  if (provider === 'gitlab') return `https://${h}/-/user_settings/personal_access_tokens`
  return null
}

const sectionGap: CSSProperties = {
  display: 'flex',
  flexDirection: 'column',
  gap: 16,
}

const listStyle: CSSProperties = {
  listStyle: 'none',
  margin: 0,
  padding: 0,
  display: 'flex',
  flexDirection: 'column',
}

const rowStyle: CSSProperties = {
  display: 'flex',
  alignItems: 'center',
  gap: 12,
  padding: '12px 4px',
  borderBottom: '1px solid var(--semi-color-border)',
  cursor: 'pointer',
}

const iconWrap: CSSProperties = {
  width: 40,
  height: 40,
  borderRadius: 10,
  display: 'flex',
  alignItems: 'center',
  justifyContent: 'center',
  flexShrink: 0,
  background: 'var(--semi-color-fill-0)',
  color: 'var(--semi-color-text-0)',
  fontSize: 22,
}

const rowBody: CSSProperties = {
  flex: 1,
  minWidth: 0,
  display: 'flex',
  flexDirection: 'column',
  gap: 2,
}

const detailGap: CSSProperties = {
  display: 'flex',
  flexDirection: 'column',
  gap: 12,
}

const detailActions: CSSProperties = {
  display: 'flex',
  flexWrap: 'wrap',
  gap: 8,
  marginTop: 8,
}

const CALLBACK_ERR_KEYS: Record<string, MessageKey> = {
  state: 'mcp.errState',
  denied: 'mcp.errDenied',
  token: 'mcp.errToken',
  dcr: 'mcp.errDcr',
  unsupported: 'mcp.errUnsupported',
}

type AppEntry = {
  key: string
  kind: 'oauth' | 'google' | 'mcp' | 'git'
  id: string
  name: string
  description: string
  installed: boolean
  accountLabel?: string
  scopes?: string
  identity?: Identity
  provider?: OAuthProviderOption
  mcpItem?: McpCatalogItem
  mcpConn?: McpConnection
  gitCred?: GitCredential
  /** Fixed provider when adding via Gitea / GitLab PAT tile. */
  gitPreset?: 'gitea' | 'gitlab' | 'github'
  icon: ReactNode
  testId: string
}

function oauthIcon(kind: string, host: string): ReactNode {
  const k = kind.toLowerCase()
  if (k === 'github' || host.includes('github')) return <IconGithubLogo />
  if (k === 'gitlab' || host.includes('gitlab')) return <IconGitlabLogo />
  if (k === 'gitea' || host.includes('gitea')) return <IconBranch />
  return <IconCloud />
}

function mcpIcon(item: McpCatalogItem): ReactNode {
  const id = item.id.toLowerCase()
  if (id === 'github' || item.name.toLowerCase().includes('github')) {
    return <IconGithubLogo />
  }
  if (id === 'gitlab' || item.name.toLowerCase().includes('gitlab')) {
    return <IconGitlabLogo />
  }
  return item.auth === 'api_key' ? <IconKey /> : <IconApps />
}

function oauthHostKey(kind: string, host: string): string {
  return `${kind.toLowerCase()}|${host.toLowerCase()}`
}

function normHost(host: string): string {
  return host.trim().toLowerCase().replace(/\/+$/, '')
}

// Keep successful sources available while other requests are pending or fail.
function useSource<T>(request: () => Promise<T>, label: MessageKey) {
  const [data, setData] = useState<T>()
  const [status, setStatus] = useState<'loading' | 'failed' | 'ready'>('loading')
  const version = useRef(0)
  const retry = useCallback(async () => {
    const id = ++version.current
    setStatus('loading')
    try {
      const result = await request()
      if (version.current !== id) return
      setData(result)
      setStatus('ready')
    } catch {
      if (version.current === id) setStatus('failed')
    }
  }, [request])
  useEffect(() => {
    void retry()
  }, [retry])
  return { data, status, label, retry }
}

function platform(app: AppEntry) {
  return app.gitCred?.provider || app.identity?.providerKind || app.provider?.kind || app.gitPreset
}

export function ConnectedAppsPanel() {
  const t = useT()
  const accounts = useSource(identities.list, 'apps.accountsSource')
  const oauth = useSource(oauthProviders.listLinkable, 'apps.oauthSource')
  const external = useSource(connectors.list, 'apps.otherSource')
  const servers = useSource(mcp.catalog, 'apps.toolsSource')
  const tools = useSource(mcp.listConnections, 'apps.connectionsSource')
  const git = useSource(gitCredentials.list, 'apps.gitSource')
  const sources = [accounts, oauth, external, servers, tools, git]
  const identitiesList = accounts.data?.identities
  const providers = oauth.data?.providers
  const google = external.data?.connectors?.find((c) => c.kind === 'google')
  const mcpCatalog = servers.data?.servers
  const mcpConnections = tools.data?.connections
  const gitCreds = git.data?.credentials
  const fromRun = new URLSearchParams(window.location.search).get('category') === 'git'
  const [gitOnly, setGitOnly] = useState(fromRun)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [busy, setBusy] = useState<string | null>(null)
  const [selectedKey, setSelectedKey] = useState<string | null>(null)
  const [keyValue, setKeyValue] = useState('')
  const [preferKey, setPreferKey] = useState(false)
  const [gitProvider, setGitProvider] = useState('gitea')
  const [gitHost, setGitHost] = useState('')
  const [gitUsername, setGitUsername] = useState('')
  const [gitToken, setGitToken] = useState('')

  const gitProviderOptions = useMemo(
    () =>
      GIT_PROVIDER_KEYS.map((p) => ({
        value: p.value,
        label: t(p.labelKey),
      })),
    [t],
  )

  async function load() {
    await Promise.all(sources.map((source) => source.retry()))
  }

  useEffect(() => {
    const params = new URLSearchParams(window.location.search)
    let changed = false

    const linked = params.get('oauth_linked')
    const oauthFailed = params.get('oauth_error')
    if (linked) {
      setNotice(t('apps.linked'))
      params.delete('oauth_linked')
      changed = true
    }
    if (oauthFailed) {
      setError(
        oauthFailed === 'already_linked'
          ? t('accounts.errLinked')
          : oauthFailed === 'session'
            ? t('accounts.errSession')
            : t('accounts.errFailed'),
      )
      params.delete('oauth_error')
      changed = true
    }

    const googleResult = params.get('google')
    if (googleResult) {
      if (googleResult === 'linked') setNotice(t('apps.linked'))
      else setError(t('connectors.linkFailed'))
      params.delete('google')
      changed = true
    }

    const mcpResult = params.get('mcpResult')
    if (mcpResult) {
      if (mcpResult === 'linked') {
        setNotice(t('apps.linked'))
      } else {
        const code = params.get('mcpError') ?? ''
        const key = CALLBACK_ERR_KEYS[code]
        setError(key ? t(key) : t('mcp.linkFailed'))
      }
      params.delete('mcpResult')
      params.delete('mcpError')
      params.delete('mcp')
      changed = true
    }

    if (changed) {
      const next = `${APPS_PATH}${params.toString() ? `?${params}` : ''}`
      window.history.replaceState(window.history.state, '', next)
    }
  }, [t])

  const mcpByServer = useMemo(() => {
    const map = new Map<string, McpConnection>()
    for (const c of mcpConnections ?? []) map.set(c.serverId, c)
    return map
  }, [mcpConnections])

  const catalog = useMemo((): AppEntry[] => {
    const out: AppEntry[] = []
    const seenOauth = new Set<string>()
    // Same host (e.g. github.com via relay vs admin App) must not list twice.
    const seenOauthHost = new Set<string>()

    for (const identity of identitiesList ?? []) {
      seenOauth.add(identity.providerId)
      seenOauthHost.add(oauthHostKey(identity.providerKind, identity.providerHost))
      const provider = providers?.find((p) => p.id === identity.providerId)
      out.push({
        key: `oauth:${identity.providerId}`,
        kind: 'oauth',
        id: identity.providerId,
        name: identity.providerLabel || identity.providerKind || identity.providerId,
        description: t('apps.oauthHelp'),
        installed: true,
        accountLabel: [identity.providerHost, identity.login, identity.email]
          .filter(Boolean)
          .join(' · '),
        scopes: identity.scopes,
        identity,
        provider,
        icon: oauthIcon(identity.providerKind, identity.providerHost),
        testId: `app-installed-oauth-${identity.providerId}`,
      })
    }
    for (const p of providers ?? []) {
      // Gitea / GitLab agent access uses host + PAT tiles below — do not push
      // users onto an admin-pinned OAuth host (e.g. a single corporate Gitea).
      if (p.kind === 'gitea' || p.kind === 'gitlab') continue
      if (seenOauth.has(p.id)) continue
      const hostKey = oauthHostKey(p.kind, p.host)
      if (seenOauthHost.has(hostKey)) continue
      seenOauthHost.add(hostKey)
      out.push({
        key: `oauth:${p.id}`,
        kind: 'oauth',
        id: p.id,
        name: p.label,
        description: t('apps.oauthHelp'),
        installed: false,
        provider: p,
        icon: oauthIcon(p.kind, p.host),
        testId: `app-available-oauth-${p.id}`,
      })
    }

    if (google?.official || google?.connected) {
      out.push({
        key: 'google',
        kind: 'google',
        id: 'google',
        name: t('connectors.google'),
        description: t('connectors.officialHelp'),
        installed: Boolean(google?.connected),
        accountLabel: google?.email || google?.subject || undefined,
        scopes: google?.scopes,
        icon: <IconCalendar />,
        testId: google?.connected ? 'app-installed-google' : 'app-google',
      })
    }

    for (const item of mcpCatalog ?? []) {
      const conn = mcpByServer.get(item.id)
      out.push({
        key: `mcp:${item.id}`,
        kind: 'mcp',
        id: item.id,
        name: item.name,
        description: item.description,
        installed: Boolean(conn),
        accountLabel: conn
          ? conn.lastError
            ? conn.lastError
            : conn.accountLabel || t('mcp.toolsCount', { count: String(conn.toolCount) })
          : undefined,
        scopes: conn?.scopes,
        mcpItem: item,
        mcpConn: conn,
        icon: mcpIcon(item),
        testId: conn ? `mcp-conn-${item.id}` : `mcp-server-${item.id}`,
      })
    }

    for (const c of gitCreds ?? []) {
      out.push({
        key: `git:${c.id}`,
        kind: 'git',
        id: c.id,
        name: c.host,
        description: t('apps.gitHelp'),
        installed: true,
        accountLabel: [c.provider, c.username].filter(Boolean).join(' · '),
        gitCred: c,
        icon: oauthIcon(c.provider, c.host),
        testId: `app-installed-git-${c.id}`,
      })
    }
    for (const preset of GIT_PAT_PRESETS) {
      out.push({
        key: `git:new:${preset.provider}`,
        kind: 'git',
        id: `new-${preset.provider}`,
        name: t(preset.nameKey),
        description: t(preset.helpKey),
        installed: false,
        gitPreset: preset.provider,
        icon: oauthIcon(preset.provider, ''),
        testId: `app-available-git-${preset.provider}`,
      })
    }
    out.push({
      key: GIT_NEW_KEY,
      kind: 'git',
      id: 'new',
      name: t('apps.gitHost'),
      description: t('apps.gitHelp'),
      installed: false,
      icon: <IconKey />,
      testId: 'app-available-git-host',
    })

    out.sort((a, b) => {
      if (a.installed !== b.installed) return a.installed ? -1 : 1
      // Keep the generic host form after all named platforms.
      if (a.key === GIT_NEW_KEY || b.key === GIT_NEW_KEY) {
        return Number(a.key === GIT_NEW_KEY) - Number(b.key === GIT_NEW_KEY)
      }
      const aGitNew = a.key.startsWith('git:new')
      const bGitNew = b.key.startsWith('git:new')
      if (aGitNew !== bGitNew) return aGitNew ? 1 : -1
      return a.name.localeCompare(b.name)
    })
    return out
  }, [identitiesList, providers, google, mcpCatalog, mcpByServer, gitCreds, t])

  const rows = catalog.filter((app) => {
    // Offer additional instances and alternate methods inside the platform detail.
    if (app.gitPreset && catalog.some((a) => !a.gitPreset && platform(a) === app.gitPreset))
      return false
    if (
      app.kind === 'git' &&
      app.gitCred &&
      (identitiesList ?? []).some((i) => normHost(i.providerHost) === normHost(app.gitCred!.host))
    )
      return false
    if (app.kind === 'oauth' && !app.installed && accounts.status !== 'ready') return false
    if (app.kind === 'mcp' && !app.installed && tools.status !== 'ready') return false
    return true
  })
  const gitRows = rows.filter((a) => a.kind === 'git' || a.kind === 'oauth')
  const otherRows = rows.filter((a) => a.kind !== 'git' && a.kind !== 'oauth')
  const installedCount = rows.filter((a) => a.installed).length
  const selected = catalog.find((a) => a.key === selectedKey) ?? null
  const alternate =
    selected?.identity &&
    catalog.find(
      (app) =>
        app.gitCred && normHost(app.gitCred.host) === normHost(selected.identity!.providerHost),
    )
  const tokenOption =
    selected && catalog.find((app) => app.gitPreset && app.gitPreset === platform(selected))

  // Initialize a draft only when a user selects an app. Other sources may
  // still finish loading while a token is being entered.
  function selectApp(key: string | null) {
    const app = catalog.find((a) => a.key === key)
    setSelectedKey(key)
    setPreferKey(app?.mcpItem?.auth === 'api_key')
    setKeyValue('')
    setGitToken('')
    if (app?.kind !== 'git') return
    setGitProvider(app.gitCred?.provider || app.gitPreset || 'generic')
    setGitHost(app.gitCred?.host ?? (app.gitPreset === 'github' ? 'github.com' : ''))
    setGitUsername(app.gitCred?.username ?? '')
  }

  async function connectOauth(providerId: string) {
    setBusy(`oauth:${providerId}`)
    setError(null)
    setNotice(null)
    try {
      const res = await identities.linkUrl(
        providerId,
        undefined,
        APPS_PATH + (fromRun ? '?category=git' : ''),
      )
      window.location.assign(res.authorizeUrl)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('accounts.connectFailed'))
      setBusy(null)
    }
  }

  function uninstallOauth(id: string) {
    selectApp(null)
    Modal.confirm({
      title: t('apps.uninstall'),
      content: t('accounts.confirmUnlink'),
      onOk: async () => {
        setError(null)
        try {
          await identities.remove(id)
          setNotice(t('apps.disconnected'))
          await load()
        } catch (e) {
          setError(e instanceof Error ? e.message : t('accounts.unlinkFailed'))
        }
      },
    })
  }

  async function connectGoogle() {
    setBusy('google:connect')
    setError(null)
    setNotice(null)
    try {
      const res = await connectors.connectGoogle()
      window.location.assign(res.authorizeUrl)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('connectors.connectFailed'))
      setBusy(null)
    }
  }

  function uninstallGoogle() {
    selectApp(null)
    Modal.confirm({
      title: t('apps.uninstall'),
      content: t('apps.confirmUninstall'),
      onOk: async () => {
        setBusy('google:off')
        setError(null)
        try {
          await connectors.disconnectGoogle()
          setNotice(t('apps.disconnected'))
          await load()
        } catch (e) {
          setError(e instanceof Error ? e.message : t('connectors.disconnectFailed'))
        } finally {
          setBusy(null)
        }
      },
    })
  }

  async function connectMcpOAuth(serverId: string) {
    setBusy(`mcp-oauth:${serverId}`)
    setError(null)
    setNotice(null)
    try {
      const res = await mcp.startOAuth(serverId, APPS_PATH)
      window.location.assign(res.authorizeUrl)
    } catch (e) {
      setError(e instanceof Error ? e.message : t('mcp.startFailed'))
      setBusy(null)
    }
  }

  async function saveMcpKey(serverId: string) {
    setBusy(`mcp-key:${serverId}`)
    setError(null)
    setNotice(null)
    try {
      await mcp.connectApiKey(serverId, keyValue.trim())
      setKeyValue('')
      selectApp(null)
      setNotice(t('apps.linked'))
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('mcp.connectFailed'))
    } finally {
      setBusy(null)
    }
  }

  function uninstallMcp(serverId: string) {
    selectApp(null)
    Modal.confirm({
      title: t('apps.uninstall'),
      content: t('apps.confirmUninstall'),
      onOk: async () => {
        setBusy(`mcp-off:${serverId}`)
        setError(null)
        try {
          await mcp.disconnect(serverId)
          setNotice(t('apps.disconnected'))
          await load()
        } catch (e) {
          setError(e instanceof Error ? e.message : t('mcp.disconnectFailed'))
        } finally {
          setBusy(null)
        }
      },
    })
  }

  async function saveGit(existingId?: string) {
    setBusy(existingId ? `git-save:${existingId}` : 'git-save:new')
    setError(null)
    setNotice(null)
    try {
      await gitCredentials.upsert({
        id: existingId,
        provider: gitProvider,
        host: gitHost.trim(),
        username: gitUsername.trim(),
        token: gitToken.trim(),
      })
      setGitToken('')
      setNotice(t('apps.gitSaved'))
      selectApp(null)
      await load()
    } catch (e) {
      setError(e instanceof Error ? e.message : t('git.saveFailed'))
    } finally {
      setBusy(null)
    }
  }

  function uninstallGit(id: string) {
    Modal.confirm({
      title: t('apps.uninstall'),
      content: t('apps.confirmUninstall'),
      okType: 'danger',
      onOk: async () => {
        setBusy(`git-off:${id}`)
        setError(null)
        try {
          await gitCredentials.remove(id)
          setNotice(t('apps.disconnected'))
          selectApp(null)
          await load()
        } catch (e) {
          setError(e instanceof Error ? e.message : t('git.deleteFailed'))
        } finally {
          setBusy(null)
        }
      },
    })
  }

  function canReauth(app: AppEntry): boolean {
    if (!app.installed) return false
    // Secondary recovery when the grant expires, scopes change, or MCP asks
    // for reauth — not needed for day-to-day use.
    if (app.kind === 'oauth') return Boolean(app.provider)
    if (app.kind === 'google') return true
    if (app.kind === 'mcp') {
      const st = app.mcpConn?.status
      return st === 'needs_reauth' || st === 'error'
    }
    if (app.kind === 'git') return true
    return false
  }

  function reauth(app: AppEntry) {
    if (app.kind === 'oauth') void connectOauth(app.id)
    else if (app.kind === 'google') void connectGoogle()
    else if (app.kind === 'git') selectApp(app.key)
    else if (app.kind === 'mcp') {
      if (app.mcpConn?.authKind === 'api_key') {
        setPreferKey(true)
        setKeyValue('')
      } else {
        void connectMcpOAuth(app.id)
      }
    }
  }

  function uninstall(app: AppEntry) {
    if (app.kind === 'oauth' && app.identity) uninstallOauth(app.identity.id)
    else if (app.kind === 'google') uninstallGoogle()
    else if (app.kind === 'mcp') uninstallMcp(app.id)
    else if (app.kind === 'git' && app.gitCred) uninstallGit(app.gitCred.id)
  }

  const mcpUsesKey =
    selected?.kind === 'mcp' &&
    (selected.mcpItem?.auth === 'api_key' || preferKey || selected.mcpConn?.authKind === 'api_key')

  return (
    <div style={sectionGap}>
      <UnsavedChanges dirty={!!selected && !!(gitToken || keyValue)} />
      <span className="settings-account">{t(fromRun ? 'apps.returnHint' : 'apps.desc')}</span>
      {!selected && error && <Banner type="danger" description={error} closeIcon={null} />}
      {notice && <Banner type="success" description={notice} closeIcon={null} />}
      {sources
        .filter((s) => s.status === 'failed')
        .map((source) => (
          <div key={source.label} className="settings-actions settings-failure" role="alert">
            {t('apps.unavailable', { name: t(source.label) })}
            <Button theme="borderless" onClick={() => void source.retry()}>
              {t('settings.retry')}
            </Button>
          </div>
        ))}
      <div className="settings-actions">
        {sources.every((s) => s.status === 'ready') && (
          <strong>{t('apps.installedCount', { count: installedCount })}</strong>
        )}
        {sources.some((s) => s.status === 'loading') && (
          <span role="status">{t('apps.loading')}</span>
        )}
        {fromRun && (
          <Button theme="borderless" onClick={() => window.close()}>
            {t('apps.returnRun')}
          </Button>
        )}
      </div>
      {(
        [
          ['apps.gitGroup', gitRows],
          ['apps.otherGroup', otherRows],
        ] as const
      ).map(
        ([label, group]) =>
          group.length > 0 &&
          (label === 'apps.gitGroup' || !gitOnly) && (
            <section key={label}>
              <h2 className="settings-app-group">{t(label)}</h2>
              <ul style={listStyle}>
                {group.map((app) => (
                  <li
                    key={app.key}
                    data-testid={app.testId}
                    style={rowStyle}
                    onClick={() => {
                      if (!busy) {
                        setError(null)
                        selectApp(app.key)
                      }
                    }}
                  >
                    <div style={iconWrap} aria-hidden>
                      {app.icon}
                    </div>
                    <div style={rowBody}>
                      <strong>{app.name}</strong>
                      <span className="settings-account">
                        {app.installed
                          ? [t('apps.added'), app.accountLabel].filter(Boolean).join(' · ')
                          : app.description}
                      </span>
                    </div>
                    <Button
                      theme={app.installed ? 'light' : 'solid'}
                      disabled={!!busy}
                      onClick={(e) => {
                        e.stopPropagation()
                        setError(null)
                        if (!app.installed && app.mcpItem?.auth === 'oauth')
                          void connectMcpOAuth(app.id)
                        else if (!app.installed && app.kind === 'google') void connectGoogle()
                        else selectApp(app.key)
                      }}
                    >
                      {t(app.installed ? 'apps.manage' : 'apps.add')}
                    </Button>
                  </li>
                ))}
              </ul>
            </section>
          ),
      )}
      {gitOnly && (
        <Button type="tertiary" onClick={() => setGitOnly(false)}>
          {t('apps.showAll')}
        </Button>
      )}

      <Modal
        className="settings-editor settings-connection"
        title={selected?.name}
        visible={Boolean(selected)}
        onCancel={() => {
          if (!busy && (!(gitToken || keyValue) || window.confirm(t('settings.discardTitle')))) {
            selectApp(null)
            setError(null)
          }
        }}
        footer={null}
        width={440}
        keepDOM={false}
      >
        {selected ? (
          <div style={detailGap}>
            <div style={{ display: 'flex', gap: 12, alignItems: 'center' }}>
              <div style={iconWrap}>{selected.icon}</div>
              <div style={{ minWidth: 0 }}>
                <Typography.Text strong>{selected.name}</Typography.Text>
                <Typography.Paragraph type="tertiary" size="small" style={{ margin: '4px 0 0' }}>
                  {selected.description}
                </Typography.Paragraph>
              </div>
            </div>

            {error && <Banner type="danger" closeIcon={null} description={error} />}
            {alternate && (
              <Button onClick={() => selectApp(alternate.key)}>{t('apps.manageToken')}</Button>
            )}
            {tokenOption && selected.key !== tokenOption.key && (
              <Button onClick={() => selectApp(tokenOption.key)}>
                {t(selected.installed ? 'apps.anotherHost' : 'apps.useToken')}
              </Button>
            )}
            {selected.installed ? (
              <>
                {selected.accountLabel ? (
                  <div>
                    <Typography.Text type="tertiary" size="small">
                      {t('apps.detailAccount')}
                    </Typography.Text>
                    <Typography.Text style={{ display: 'block' }}>
                      {selected.accountLabel}
                    </Typography.Text>
                  </div>
                ) : null}
                {selected.scopes ? (
                  <div>
                    <Typography.Text type="tertiary" size="small">
                      {t('connectors.scopes')}
                    </Typography.Text>
                    <Typography.Text
                      size="small"
                      style={{ display: 'block', wordBreak: 'break-all' }}
                    >
                      {selected.scopes}
                    </Typography.Text>
                  </div>
                ) : null}
                {selected.kind === 'mcp' && selected.mcpConn?.lastError ? (
                  <Banner
                    type="warning"
                    description={selected.mcpConn.lastError}
                    closeIcon={null}
                  />
                ) : null}
                {selected.kind === 'mcp' && selected.mcpConn && !selected.mcpConn.lastError ? (
                  <Typography.Text type="tertiary" size="small">
                    {t('mcp.toolsCount', {
                      count: String(selected.mcpConn.toolCount),
                    })}
                  </Typography.Text>
                ) : null}
                {selected.kind === 'mcp' &&
                  selected.mcpConn?.status === 'needs_reauth' &&
                  mcpUsesKey && (
                    <div style={detailGap}>
                      <Input
                        mode="password"
                        value={keyValue}
                        onChange={setKeyValue}
                        placeholder={t('mcp.apiKeyPlaceholder')}
                      />
                      <Button
                        theme="solid"
                        loading={busy === `mcp-key:${selected.id}`}
                        disabled={!!busy || !keyValue.trim()}
                        onClick={() => void saveMcpKey(selected.id)}
                      >
                        {t('mcp.saveKey')}
                      </Button>
                    </div>
                  )}
                {selected.mcpItem?.docsUrl ? (
                  <a href={selected.mcpItem.docsUrl} target="_blank" rel="noreferrer">
                    {t('mcp.docs')}
                  </a>
                ) : null}
                {selected.kind === 'git' && selected.gitCred ? (
                  <div style={detailGap}>
                    {(gitProvider === 'gitea' || gitProvider === 'gitlab') && (
                      <Banner
                        type="info"
                        closeIcon={null}
                        description={
                          gitProvider === 'gitea'
                            ? t('apps.giteaPatGuide')
                            : t('apps.gitlabPatGuide')
                        }
                      />
                    )}
                    <div>
                      <Typography.Text type="tertiary" size="small">
                        {t('git.provider')}
                      </Typography.Text>
                      <Select
                        value={gitProvider}
                        onChange={(v) => setGitProvider(String(v))}
                        optionList={gitProviderOptions}
                        style={{ width: '100%' }}
                      />
                    </div>
                    <div>
                      <Typography.Text type="tertiary" size="small">
                        {t('git.host')}
                      </Typography.Text>
                      <Input
                        value={gitHost}
                        onChange={setGitHost}
                        placeholder={t('apps.gitHostPlaceholder')}
                      />
                    </div>
                    <div>
                      <Typography.Text type="tertiary" size="small">
                        {t('git.username')}
                      </Typography.Text>
                      <Input
                        value={gitUsername}
                        onChange={setGitUsername}
                        placeholder={
                          gitProvider === 'gitlab'
                            ? 'oauth2'
                            : gitProvider === 'github'
                              ? 'x-access-token'
                              : 'git'
                        }
                      />
                    </div>
                    <div>
                      <Typography.Text type="tertiary" size="small">
                        {t('git.token')}
                      </Typography.Text>
                      <Input
                        mode="password"
                        autoComplete="new-password"
                        value={gitToken}
                        onChange={setGitToken}
                        placeholder={t('git.tokenPlaceholder')}
                      />
                    </div>
                    {(() => {
                      const href = patSettingsPath(gitProvider, gitHost)
                      return href ? (
                        <a href={href} target="_blank" rel="noreferrer">
                          {t('apps.openPatSettings')}
                        </a>
                      ) : null
                    })()}
                    <Button
                      theme="solid"
                      type="primary"
                      loading={busy === `git-save:${selected.gitCred.id}`}
                      disabled={!!busy || !gitHost.trim() || !gitToken.trim()}
                      onClick={() => void saveGit(selected.gitCred?.id)}
                    >
                      {t('git.save')}
                    </Button>
                  </div>
                ) : null}
                <div style={detailActions}>
                  {canReauth(selected) && selected.kind !== 'git' ? (
                    <Button
                      loading={
                        busy === `oauth:${selected.id}` ||
                        busy === 'google:connect' ||
                        busy === `mcp-oauth:${selected.id}`
                      }
                      disabled={!!busy}
                      onClick={() => reauth(selected)}
                    >
                      {t('apps.reauth')}
                    </Button>
                  ) : null}
                  <Button
                    type="danger"
                    theme="solid"
                    disabled={!!busy}
                    loading={
                      busy === 'google:off' ||
                      busy === `mcp-off:${selected.id}` ||
                      busy === `git-off:${selected.id}`
                    }
                    onClick={() => uninstall(selected)}
                  >
                    {t('apps.uninstall')}
                  </Button>
                </div>
              </>
            ) : (
              <>
                {selected.mcpItem?.docsUrl ? (
                  <a href={selected.mcpItem.docsUrl} target="_blank" rel="noreferrer">
                    {t('mcp.docs')}
                  </a>
                ) : null}

                {selected.kind === 'oauth' && (
                  <div style={detailActions}>
                    <Button
                      theme="solid"
                      type="primary"
                      loading={busy === `oauth:${selected.id}`}
                      disabled={!!busy}
                      onClick={() => void connectOauth(selected.id)}
                    >
                      {t('apps.oauthConnect')}
                    </Button>
                  </div>
                )}

                {selected.kind === 'google' && (
                  <div style={detailActions}>
                    <Button
                      theme="solid"
                      type="primary"
                      loading={busy === 'google:connect'}
                      disabled={!!busy}
                      onClick={() => void connectGoogle()}
                    >
                      {t('apps.add')}
                    </Button>
                  </div>
                )}

                {selected.kind === 'git' && (
                  <div style={detailGap}>
                    {(selected.gitPreset === 'gitea' ||
                      selected.gitPreset === 'gitlab' ||
                      gitProvider === 'gitea' ||
                      gitProvider === 'gitlab') && (
                      <Banner
                        type="info"
                        closeIcon={null}
                        description={
                          (selected.gitPreset || gitProvider) === 'gitlab'
                            ? t('apps.gitlabPatGuide')
                            : t('apps.giteaPatGuide')
                        }
                      />
                    )}
                    {!selected.gitPreset ? (
                      <div>
                        <Typography.Text type="tertiary" size="small">
                          {t('git.provider')}
                        </Typography.Text>
                        <Select
                          value={gitProvider}
                          onChange={(v) => setGitProvider(String(v))}
                          optionList={gitProviderOptions}
                          style={{ width: '100%' }}
                        />
                      </div>
                    ) : null}
                    <div>
                      <Typography.Text type="tertiary" size="small">
                        {t('git.host')}
                      </Typography.Text>
                      <Input
                        value={gitHost}
                        onChange={setGitHost}
                        placeholder={t('apps.gitHostPlaceholder')}
                      />
                    </div>
                    {!selected.gitPreset ? (
                      <div>
                        <Typography.Text type="tertiary" size="small">
                          {t('git.username')}
                        </Typography.Text>
                        <Input value={gitUsername} onChange={setGitUsername} placeholder="git" />
                      </div>
                    ) : null}
                    <div>
                      <Typography.Text type="tertiary" size="small">
                        {t('git.token')}
                      </Typography.Text>
                      <Input
                        mode="password"
                        autoComplete="new-password"
                        value={gitToken}
                        onChange={setGitToken}
                        placeholder={t('git.tokenPlaceholder')}
                      />
                    </div>
                    {(() => {
                      const href = patSettingsPath(selected.gitPreset || gitProvider, gitHost)
                      return href ? (
                        <a href={href} target="_blank" rel="noreferrer">
                          {t('apps.openPatSettings')}
                        </a>
                      ) : null
                    })()}
                    <Button
                      theme="solid"
                      type="primary"
                      loading={busy === 'git-save:new'}
                      disabled={!!busy || !gitHost.trim() || !gitToken.trim()}
                      onClick={() => void saveGit()}
                    >
                      {t('apps.add')}
                    </Button>
                  </div>
                )}

                {selected.kind === 'mcp' && selected.mcpItem && (
                  <div style={detailGap}>
                    {!mcpUsesKey && (
                      <Button
                        theme="solid"
                        type="primary"
                        loading={busy === `mcp-oauth:${selected.id}`}
                        disabled={!!busy}
                        onClick={() => void connectMcpOAuth(selected.id)}
                      >
                        {t('mcp.connectOauth')}
                      </Button>
                    )}
                    {selected.mcpItem.auth === 'both' && (
                      <Button disabled={!!busy} onClick={() => setPreferKey((v) => !v)}>
                        {mcpUsesKey ? t('mcp.useOauth') : t('mcp.useApiKey')}
                      </Button>
                    )}
                    {mcpUsesKey && (
                      <>
                        <Input
                          mode="password"
                          value={keyValue}
                          onChange={setKeyValue}
                          placeholder={t('mcp.apiKeyPlaceholder')}
                        />
                        <Button
                          theme="solid"
                          type="primary"
                          loading={busy === `mcp-key:${selected.id}`}
                          disabled={!!busy || !keyValue.trim()}
                          onClick={() => void saveMcpKey(selected.id)}
                        >
                          {t('mcp.saveKey')}
                        </Button>
                      </>
                    )}
                  </div>
                )}
              </>
            )}
          </div>
        ) : null}
      </Modal>
    </div>
  )
}
