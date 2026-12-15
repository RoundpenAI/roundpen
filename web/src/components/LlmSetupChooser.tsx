import { useEffect, useState, type CSSProperties } from 'react'
import { Link } from 'react-router-dom'
import { useT } from '../i18n'
import { Banner, Button, Typography } from '@douyinfe/semi-ui-19'
import { setupApi, ApiError, type LlmReady } from '../api'

type Props = {
  status: LlmReady | null
  isAdmin: boolean
  onReady: (status: LlmReady) => void
  /** Compact layout for chat banner area */
  compact?: boolean
  /** When true, fetch /llm-ready on mount if status is null */
  autoLoad?: boolean
  /** Already on settings; hide the "go to settings" shortcut */
  inSettings?: boolean
  /** Onboarding: BYOK form lives below; only show the FREE card here */
  hideByokCard?: boolean
}

const cardStyle: CSSProperties = {
  border: '1px solid var(--semi-color-border)',
  borderRadius: 8,
  padding: 16,
  display: 'flex',
  flexDirection: 'column',
  gap: 8,
  flex: 1,
  minWidth: 0,
}

function modeLabel(mode: string | undefined): string {
  switch (mode) {
    case 'free':
      return '当前：Roundpen 免费体验（每台设备终身 100 轮）'
    case 'byok':
      return '当前：自有 API Key（BYOK）'
    default:
      return '当前：尚未配置模型'
  }
}

export function LlmSetupChooser({
  status,
  isAdmin,
  onReady,
  compact,
  autoLoad,
  inSettings,
  hideByokCard,
}: Props) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [local, setLocal] = useState<LlmReady | null>(status)

  useEffect(() => {
    setLocal(status)
  }, [status])

  useEffect(() => {
    if (!autoLoad || status != null) return
    let alive = true
    void setupApi
      .llmReady()
      .then((res) => {
        if (!alive) return
        setLocal(res)
        onReady(res)
      })
      .catch(() => {
        /* keep null; button still tries enableFree */
      })
    return () => {
      alive = false
    }
  }, [autoLoad, status, onReady])

  const apply = (res: LlmReady) => {
    setLocal(res)
    onReady(res)
  }

  const enableFree = async () => {
    if (busy) return
    setBusy(true)
    setError(null)
    try {
      const res = await setupApi.enableFreeLlm()
      apply(res)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const recheck = async () => {
    if (busy) return
    setBusy(true)
    setError(null)
    try {
      const res = await setupApi.llmReady()
      apply(res)
    } catch (e) {
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      setBusy(false)
    }
  }

  const mode = local?.mode ?? 'none'
  const alreadyFree = mode === 'free'
  const reason = local?.reason

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: compact ? 12 : 16 }}>
      {!compact && (
        <>
          <Typography.Title heading={5} style={{ margin: 0 }}>
            接通大脑
          </Typography.Title>
          <Typography.Text type="secondary">
            {hideByokCard
              ? '可先启用 Roundpen 免费体验。'
              : '选择 Roundpen 免费体验，或使用自己的 API Key。'}
          </Typography.Text>
        </>
      )}
      <Typography.Text type="tertiary" size="small">
        {modeLabel(mode)}
      </Typography.Text>
      {reason ? (
        <Banner fullMode={false} type="warning" description={reason} closeIcon={null} />
      ) : null}
      {error ? (
        <Banner fullMode={false} type="danger" description={error} closeIcon={null} />
      ) : null}

      {!isAdmin ? (
        <Typography.Text type="tertiary">请联系管理员配置模型。</Typography.Text>
      ) : (
        <div
          style={{
            display: 'flex',
            flexDirection: compact || hideByokCard ? 'column' : 'row',
            gap: 12,
            flexWrap: 'wrap',
          }}
        >
          <div style={cardStyle}>
            <Typography.Text strong>{t('settings.freeTrial')}</Typography.Text>
            <Typography.Text type="tertiary" size="small">
              {t('settings.freeTrialDetails')}
            </Typography.Text>
            <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap', alignItems: 'center' }}>
              {alreadyFree ? (
                <Button theme="light" type="primary" disabled>
                  已启用免费体验
                </Button>
              ) : (
                <Button
                  theme="solid"
                  type="primary"
                  loading={busy}
                  onClick={() => void enableFree()}
                >
                  启用免费体验
                </Button>
              )}
              {hideByokCard ? (
                <Button theme="borderless" type="tertiary" loading={busy} onClick={() => void recheck()}>
                  重新检查
                </Button>
              ) : null}
            </div>
          </div>
          {!hideByokCard ? (
            <div style={cardStyle}>
              <Typography.Text strong>自己的 API Key（BYOK）</Typography.Text>
              <Typography.Text type="tertiary" size="small">
                在模型服务中添加 OpenCode、DeepSeek、Kimi、GLM、OpenRouter 或自定义接口并设为默认。用量按所选服务计费。
              </Typography.Text>
              <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
                {!inSettings ? (
                  <Link to="/admin/settings/llmgw">
                    <Button theme="light" type="primary">
                      前往系统管理 · 模型服务
                    </Button>
                  </Link>
                ) : (
                  <Typography.Text type="tertiary" size="small">
                    在下方添加提供商，并设为默认。
                  </Typography.Text>
                )}
                <Button theme="borderless" type="tertiary" loading={busy} onClick={() => void recheck()}>
                  重新检查
                </Button>
              </div>
            </div>
          ) : null}
        </div>
      )}
    </div>
  )
}
