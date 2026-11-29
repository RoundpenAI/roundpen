import { useEffect, useState } from 'react'
import { Button, Card, Typography } from '@douyinfe/semi-ui-19'
import {
  IconGithubLogo,
  IconLikeHeart,
  IconComment,
  IconExport,
  IconChevronRight,
} from '@douyinfe/semi-icons'
import { developerVoiceApi, type DeveloperVoiceBlock } from '../api'
import { useT } from '../i18n'
import { GITHUB_ISSUES_URL, GITHUB_REPO_URL } from '../lib/githubLinks'

function VoiceBlock({ block }: { block: DeveloperVoiceBlock }) {
  if (block.type === 'markdown') {
    return (
      <Card style={{ width: '100%' }}>
        {block.title ? (
          <Typography.Title heading={5} style={{ marginTop: 0 }}>
            {block.title}
          </Typography.Title>
        ) : null}
        <Typography.Paragraph style={{ marginBottom: 0, whiteSpace: 'pre-wrap' }}>
          {block.body}
        </Typography.Paragraph>
      </Card>
    )
  }
  if (block.type === 'image') {
    return (
      <Card style={{ width: '100%', textAlign: 'center' }}>
        <img
          src={block.url}
          alt={block.alt ?? ''}
          style={{ maxWidth: '100%', height: 'auto', borderRadius: 8 }}
        />
      </Card>
    )
  }
  return (
    <Button theme="light" onClick={() => window.open(block.href, '_blank', 'noopener,noreferrer')}>
      {block.label}
    </Button>
  )
}

/** User feedback hub: GitHub, issues, and optional relay-hosted developer notes. */
export function FeedbackPage() {
  const t = useT()
  const [voice, setVoice] = useState<Awaited<
    ReturnType<typeof developerVoiceApi.get>
  > | null>(null)

  useEffect(() => {
    let alive = true
    void developerVoiceApi
      .get()
      .then((res) => {
        if (alive) setVoice(res)
      })
      .catch(() => {
        if (alive) setVoice({ voice: null })
      })
    return () => {
      alive = false
    }
  }, [])

  const actions = [
    {
      key: 'repo',
      icon: <IconGithubLogo />,
      title: t('feedback.action.repoTitle'),
      hint: t('feedback.action.repoHint'),
      href: GITHUB_REPO_URL,
    },
    {
      key: 'star',
      icon: <IconLikeHeart />,
      title: t('feedback.action.starTitle'),
      hint: t('feedback.action.starHint'),
      href: GITHUB_REPO_URL,
    },
    {
      key: 'issues',
      icon: <IconComment />,
      title: t('feedback.action.issuesTitle'),
      hint: t('feedback.action.issuesHint'),
      href: GITHUB_ISSUES_URL,
    },
    {
      key: 'contribute',
      icon: <IconExport />,
      title: t('feedback.action.contribTitle'),
      hint: t('feedback.action.contribHint'),
      href: `${GITHUB_REPO_URL}#contributing`,
    },
  ]

  const blocks = voice?.voice?.blocks ?? []
  const showVoice =
    voice != null &&
    (Boolean(voice.voice?.title) ||
      Boolean(voice.voice?.intro) ||
      blocks.length > 0)

  return (
    <div
      style={{
        maxWidth: 720,
        margin: '0 auto',
        padding:
          'max(20px, env(safe-area-inset-top, 0px)) 16px max(32px, env(safe-area-inset-bottom, 0px))',
        display: 'flex',
        flexDirection: 'column',
        gap: 20,
      }}
    >
      <div>
        <Typography.Title heading={3} style={{ margin: '0 0 8px' }}>
          {t('feedback.title')}
        </Typography.Title>
        <Typography.Text type="tertiary">{t('feedback.intro')}</Typography.Text>
      </div>

      <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
        {actions.map((a) => (
          <a
            key={a.key}
            className="rp-feedback-action"
            href={a.href}
            target="_blank"
            rel="noopener noreferrer"
          >
            <Card bodyStyle={{ display: 'flex', gap: 12, alignItems: 'center' }}>
              <div className="rp-feedback-action-icon">{a.icon}</div>
              <div style={{ minWidth: 0, flex: 1 }}>
                <Typography.Text strong style={{ display: 'block' }}>
                  {a.title}
                </Typography.Text>
                <Typography.Text type="tertiary" size="small">
                  {a.hint}
                </Typography.Text>
              </div>
              <IconChevronRight className="rp-feedback-action-chevron" aria-hidden />
            </Card>
          </a>
        ))}
      </div>

      {showVoice ? (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <Typography.Title heading={5} style={{ margin: 0 }}>
            {voice?.voice?.title || t('feedback.voiceDefaultTitle')}
          </Typography.Title>
          {voice?.voice?.intro ? (
            <Typography.Paragraph type="tertiary" style={{ margin: 0 }}>
              {voice.voice.intro}
            </Typography.Paragraph>
          ) : null}
          {blocks.map((block, i) => (
            <VoiceBlock key={`${block.type}-${i}`} block={block} />
          ))}
        </div>
      ) : null}
    </div>
  )
}