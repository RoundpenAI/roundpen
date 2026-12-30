import {
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent,
  type MouseEvent as ReactMouseEvent,
} from 'react'
import { Banner, Button, Typography } from '@douyinfe/semi-ui-19'
import { agents, type AgentBrowserStatus, ApiError } from '../api'
import { Loading } from './Loading'

type BrowserInput = Parameters<typeof agents.browserInput>[1]

type Props = {
  sessionId: string
  active: boolean
  busy?: boolean
  onClose?: () => void
}

/** Map a pointer event on an object-fit:contain <img> into CSS viewport coords. */
function mapPointerToViewport(
  ev: { clientX: number; clientY: number; currentTarget: HTMLImageElement },
  layoutW: number,
  layoutH: number,
): { x: number; y: number } | null {
  const img = ev.currentTarget
  const rect = img.getBoundingClientRect()
  if (rect.width <= 0 || rect.height <= 0 || layoutW <= 0 || layoutH <= 0) {
    return null
  }
  // Prefer natural aspect (screenshot pixels); fall back to declared viewport.
  const natW = img.naturalWidth || layoutW
  const natH = img.naturalHeight || layoutH
  const scale = Math.min(rect.width / natW, rect.height / natH)
  const dispW = natW * scale
  const dispH = natH * scale
  const offsetX = (rect.width - dispW) / 2
  const offsetY = (rect.height - dispH) / 2
  const px = ev.clientX - rect.left - offsetX
  const py = ev.clientY - rect.top - offsetY
  if (px < 0 || py < 0 || px >= dispW || py >= dispH) return null
  // CDP Input uses CSS pixels (= layout viewport), not device pixels.
  return { x: (px / dispW) * layoutW, y: (py / dispH) * layoutH }
}

const panelStyle: CSSProperties = {
  display: 'flex',
  flexDirection: 'column',
  height: '100%',
  minHeight: 320,
  overflow: 'hidden',
  borderRadius: 'var(--semi-border-radius-medium)',
  border: '1px solid var(--semi-color-border)',
  background: 'var(--semi-color-bg-1)',
  outline: 'none',
}

const barStyle: CSSProperties = {
  display: 'flex',
  alignItems: 'center',
  gap: 8,
  borderBottom: '1px solid var(--semi-color-border)',
  padding: '8px 12px',
}

/** Live System Agent browser preview with optional human takeover. */
export function AgentBrowserPanel({
  sessionId,
  active,
  busy = false,
  onClose,
}: Props) {
  const [status, setStatus] = useState<AgentBrowserStatus | null>(null)
  const [frameUrl, setFrameUrl] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [takeoverBusy, setTakeoverBusy] = useState(false)
  const panelRef = useRef<HTMLDivElement | null>(null)
  const imgRef = useRef<HTMLImageElement | null>(null)
  const frameUrlRef = useRef<string | null>(null)
  const frameRevision = useRef(0)
  const epoch = useRef(0)
  const queue = useRef<BrowserInput[]>([])
  const sending = useRef(false)
  const refreshTimer = useRef(0)
  const moveTimer = useRef(0)
  const takeover = status?.takeover === true
  const attached = status?.attached === true
  const width = status?.width || 1280
  const height = status?.height || 800

  const clearFrame = () => {
    frameRevision.current++
    if (frameUrlRef.current) URL.revokeObjectURL(frameUrlRef.current)
    frameUrlRef.current = null
    setFrameUrl(null)
  }

  const refreshFrame = async () => {
    if (sending.current) return
    const revision = ++frameRevision.current
    try {
      const blob = await agents.browserScreenshotBlob(sessionId)
      if (revision !== frameRevision.current) return
      const url = URL.createObjectURL(blob)
      if (frameUrlRef.current) URL.revokeObjectURL(frameUrlRef.current)
      frameUrlRef.current = url
      setFrameUrl(url)
    } catch (e) {
      if (revision === frameRevision.current) {
        setError(e instanceof ApiError ? e.message : String(e))
      }
    }
  }

  const stopInput = () => {
    epoch.current++
    frameRevision.current++
    queue.current = []
    sending.current = false
    window.clearTimeout(refreshTimer.current)
    window.clearTimeout(moveTimer.current)
  }

  useEffect(() => () => {
    stopInput()
    if (frameUrlRef.current) URL.revokeObjectURL(frameUrlRef.current)
  }, [])

  useEffect(() => {
    if (!active || !sessionId || takeoverBusy) return
    let cancelled = false
    let polling = false
    const tick = async () => {
      if (polling) return
      polling = true
      const current = epoch.current
      try {
        const st = await agents.browserStatus(sessionId)
        if (cancelled || current !== epoch.current) return
        if ((takeover && !st.takeover) || !st.attached) stopInput()
        setStatus(st)
        if (st.attached) await refreshFrame()
        else clearFrame()
      } catch (e) {
        if (!cancelled && current === epoch.current) {
          setError(e instanceof ApiError ? e.message : String(e))
        }
      } finally {
        polling = false
      }
    }
    void tick()
    const id = window.setInterval(() => void tick(), takeover ? 1200 : busy ? 450 : 700)
    return () => {
      cancelled = true
      window.clearInterval(id)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [active, sessionId, busy, takeover, takeoverBusy])

  const setTakeover = async (enabled: boolean) => {
    stopInput()
    const current = epoch.current
    setTakeoverBusy(true)
    setError(null)
    try {
      const res = await agents.setBrowserTakeover(sessionId, enabled)
      if (current !== epoch.current) return
      setStatus({
        sessionId,
        hubId: status?.hubId ?? '',
        attached: res.attached !== false,
        takeover: res.takeover,
        url: res.url,
        width: res.width || width,
        height: res.height || height,
      })
      if (res.takeover) panelRef.current?.focus()
    } catch (e) {
      if (current === epoch.current) setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      if (current === epoch.current) setTakeoverBusy(false)
    }
  }

  // A click must establish focus before the first character, and Enter must
  // follow the last one. Never replay input after an uncertain response.
  const send = async (input: BrowserInput) => {
    if (!takeover || takeoverBusy || !attached || !frameUrlRef.current) return
    window.clearTimeout(moveTimer.current)
    const pending = queue.current
    const last = pending.at(-1)
    if (input.type === 'move' && last?.type === 'move') pending.pop()
    if (input.type === 'wheel' && last?.type === 'wheel' && input.x === last.x && input.y === last.y) {
      input.deltaX += last.deltaX
      input.deltaY += last.deltaY
      pending.pop()
    }
    if (input.type === 'type' && last?.type === 'type') {
      last.text += input.text
    } else {
      pending.push(input)
    }
    if (sending.current) return
    window.clearTimeout(refreshTimer.current)
    frameRevision.current++
    sending.current = true
    const current = epoch.current
    try {
      while (pending.length && current === epoch.current) {
        await agents.browserInput(sessionId, pending.shift()!)
      }
      if (current !== epoch.current) return
      setError(null)
      refreshTimer.current = window.setTimeout(() => void refreshFrame(), 90)
    } catch (e) {
      if (current !== epoch.current) return
      pending.length = 0
      setError(e instanceof ApiError ? e.message : String(e))
    } finally {
      if (current === epoch.current) sending.current = false
    }
  }

  useEffect(() => {
    const el = imgRef.current
    if (!el || !takeover || takeoverBusy) return
    const onWheel = (ev: WheelEvent) => {
      const pt = mapPointerToViewport(
        { clientX: ev.clientX, clientY: ev.clientY, currentTarget: el }, width, height,
      )
      if (!pt) return
      ev.preventDefault()
      ev.stopPropagation()
      const unit = ev.deltaMode === 1 ? 16 : ev.deltaMode === 2 ? height : 1
      void send({ type: 'wheel', ...pt, deltaX: ev.deltaX * unit, deltaY: ev.deltaY * unit })
    }
    el.addEventListener('wheel', onWheel, { passive: false })
    return () => el.removeEventListener('wheel', onWheel)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [takeover, takeoverBusy, sessionId, width, height, frameUrl, attached])

  const sendClick = (ev: ReactMouseEvent<HTMLImageElement>) => {
    const pt = mapPointerToViewport(ev, width, height)
    if (!pt) return
    panelRef.current?.focus({ preventScroll: true })
    void send({ type: 'click', ...pt })
  }

  const sendMove = (ev: ReactMouseEvent<HTMLImageElement>) => {
    if (!takeover || takeoverBusy) return
    const pt = mapPointerToViewport(ev, width, height)
    if (!pt) return
    // Send the final pointer position, even after a fast sweep across a menu.
    window.clearTimeout(moveTimer.current)
    moveTimer.current = window.setTimeout(() => void send({ type: 'move', ...pt }), 60)
  }

  const onKeyDown = (ev: KeyboardEvent<HTMLDivElement>) => {
    if (!takeover || !attached || takeoverBusy || ev.target !== ev.currentTarget || ev.nativeEvent.isComposing) return
    if (ev.metaKey || ev.ctrlKey || ev.altKey) return
    if (ev.key.length === 1) {
      ev.preventDefault()
      void send({ type: 'type', text: ev.key })
    } else if (['Enter', 'Backspace', 'Delete', 'Escape', 'Tab', 'ArrowUp', 'ArrowDown',
      'ArrowLeft', 'ArrowRight', 'PageUp', 'PageDown', 'Home', 'End'].includes(ev.key)) {
      ev.preventDefault()
      void send({ type: 'key', key: ev.shiftKey ? 'Shift+' + ev.key : ev.key })
    }
  }

  return (
    <div
      ref={panelRef}
      className="agent-browser-panel"
      style={panelStyle}
      tabIndex={takeover ? 0 : -1}
      onKeyDown={onKeyDown}
      onPaste={(ev) => {
        if (!takeover || !attached || takeoverBusy || ev.target !== ev.currentTarget) return
        const text = ev.clipboardData?.getData('text/plain')
        if (text) {
          ev.preventDefault()
          void send({ type: 'type', text })
        }
      }}
    >
      <div style={barStyle}>
        <Typography.Text
          size="small"
          type="tertiary"
          style={{
            fontSize: 11,
            fontWeight: 500,
            letterSpacing: '0.06em',
            textTransform: 'uppercase',
            flexShrink: 0,
          }}
        >
          Browser
        </Typography.Text>
        <Typography.Text
          ellipsis={{ showTooltip: true }}
          type="tertiary"
          size="small"
          style={{
            flex: 1,
            minWidth: 0,
            fontFamily: 'var(--semi-font-family-code)',
            fontSize: 11,
          }}
        >
          {status?.url || (attached ? '(blank)' : 'not attached')}
        </Typography.Text>
        {onClose && (
          <Button theme="borderless" type="tertiary" size="small" onClick={onClose}>
            Hide
          </Button>
        )}
      </div>

      <div
        style={{
          ...barStyle,
          flexWrap: 'wrap',
          background: 'var(--semi-color-fill-0)',
        }}
      >
        {takeover ? (
          <>
            <Button
              theme="solid"
              type="warning"
              size="small"
              loading={takeoverBusy}
              onClick={() => void setTakeover(false)}
            >
              Resume agent
            </Button>
            <Typography.Text type="warning" size="small">
              {attached ? 'Click, hover, scroll, type or paste on the preview.' : 'Browser disconnected. Reopen it or resume the agent.'}
            </Typography.Text>
          </>
        ) : (
          <>
            <Button
              theme="solid"
              type="primary"
              size="small"
              loading={takeoverBusy}
              onClick={() => void setTakeover(true)}
            >
              {attached ? 'Takeover' : 'Open & Takeover'}
            </Button>
            <Typography.Text type="tertiary" size="small">
              {attached
                ? 'Pause the agent and solve captchas yourself.'
                : 'Start the System Agent browser, then interact.'}
            </Typography.Text>
          </>
        )}
      </div>

      {error && (
        <Banner
          fullMode={false}
          type="danger"
          description={error}
          closeIcon={null}
          style={{ margin: 0, borderRadius: 0 }}
        />
      )}

      <div
        style={{
          position: 'relative',
          display: 'flex',
          flex: 1,
          minHeight: 220,
          alignItems: 'center',
          justifyContent: 'center',
          overflow: 'hidden',
          background: 'oklch(12% 0.01 55)',
        }}
      >
        {frameUrl ? (
          <>
            <img
              ref={imgRef}
              src={frameUrl}
              alt="Agent browser"
              style={{
                maxHeight: '100%',
                maxWidth: '100%',
                userSelect: 'none',
                objectFit: 'contain',
                cursor: takeover ? 'crosshair' : undefined,
              }}
              draggable={false}
              onClick={(e) => {
                if (!takeover) {
                  void setTakeover(true)
                  return
                }
                void sendClick(e)
              }}
              onMouseMove={sendMove}
            />
            {!takeover && (
              <Button
                theme="solid"
                type="tertiary"
                size="small"
                style={{
                  position: 'absolute',
                  left: '50%',
                  bottom: 12,
                  transform: 'translateX(-50%)',
                }}
                onClick={() => void setTakeover(true)}
              >
                Click preview or Takeover to interact
              </Button>
            )}
          </>
        ) : (
          <div
            style={{
              display: 'flex',
              flexDirection: 'column',
              alignItems: 'center',
              gap: 12,
              padding: 16,
              textAlign: 'center',
            }}
          >
            {takeoverBusy ? (
              <Loading tip="Starting browser…" />
            ) : (
              <Typography.Text type="tertiary" size="small">
                No live frame yet. Open the browser to start.
              </Typography.Text>
            )}
            <Button
              theme="solid"
              type="primary"
              size="small"
              loading={takeoverBusy}
              onClick={() => void setTakeover(true)}
            >
              Open &amp; Takeover
            </Button>
          </div>
        )}
      </div>
    </div>
  )
}
