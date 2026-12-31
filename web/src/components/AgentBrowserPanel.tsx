import {
  useEffect,
  useRef,
  useState,
  type CSSProperties,
  type KeyboardEvent,
  type MouseEvent as ReactMouseEvent,
} from 'react'
import { createPortal } from 'react-dom'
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
  const [expanded, setExpanded] = useState(false)
  const [inputError, setInputError] = useState<string | null>(null)
  const keyboard = useRef<HTMLTextAreaElement | null>(null)
  const taking = useRef(false)
  const [dragMode, setDragMode] = useState(false)
  const dragging = useRef<{ x: number; y: number } | null>(null)
  const upload = useRef<HTMLInputElement>(null)
  const touch = useRef<{ x: number; y: number } | null>(null)
  const imgRef = useRef<HTMLImageElement | null>(null)
  const frameUrlRef = useRef<string | null>(null)
  const pageId = useRef('')
  const frameRevision = useRef(0)
  const epoch = useRef(0)
  const queue = useRef<BrowserInput[]>([])
  const sending = useRef(false)
  const refreshTimer = useRef(0)
  const moveTimer = useRef(0)
  const takeover = status?.takeover === true
  const attached = status?.attached === true
  const reopenUrl = status?.reopenUrl
  const width = status?.width || 1280
  const height = status?.height || 800

  const clearFrame = () => {
    frameRevision.current++
    if (frameUrlRef.current) URL.revokeObjectURL(frameUrlRef.current)
    frameUrlRef.current = null
    setFrameUrl(null)
  }

  const refreshFrame = async () => {
    const revision = ++frameRevision.current
    try {
      const blob = await agents.browserScreenshotBlob(sessionId, pageId.current)
      if (revision !== frameRevision.current) return
      const url = URL.createObjectURL(blob)
      if (frameUrlRef.current) URL.revokeObjectURL(frameUrlRef.current)
      frameUrlRef.current = url
      setFrameUrl(url)
      setError(null)
    } catch (e) {
      if (revision === frameRevision.current) {
        setError(e instanceof ApiError ? e.message : String(e))
      }
    }
  }

  const stopInput = () => {
    epoch.current++
    frameRevision.current++
    taking.current = false
    touch.current = null
    dragging.current = null
    setDragMode(false)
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
        if (pageId.current !== st.pageId || (takeover && !st.takeover) || !st.attached) {
          stopInput()
          clearFrame()
          pageId.current = st.pageId
        }
        setStatus(st)
        if (st.attached) await refreshFrame()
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

  const focusKeyboard = () => keyboard.current?.focus({ preventScroll: true })

  // Moving the preview into or out of the full-screen portal remounts its keyboard.
  useEffect(() => {
    if (takeover && attached) focusKeyboard()
  }, [expanded, takeover, attached])

  const setTakeover = async (enabled: boolean, reopen = false, click?: BrowserInput) => {
    if (takeoverBusy || taking.current || !status?.pageId) return
    if (!enabled && (dragging.current || sending.current || queue.current.length)) {
      setInputError('请等输入完成后再交还助手')
      return
    }
    stopInput()
    const current = epoch.current
    setTakeoverBusy(true)
    setInputError(null)
    setError(null)
    if (enabled && !reopen) {
      // Acquire keyboard focus during the user gesture so mobile keyboards
      // work too. Buffer typing behind the first click until control is granted.
      taking.current = true
      if (click) queue.current.push(click)
      focusKeyboard()
    }
    try {
      const res = await agents.setBrowserTakeover(sessionId, status.pageId, enabled, reopen)
      if (current !== epoch.current) return
      if (!res.attached || res.pageId !== pageId.current) clearFrame()
      pageId.current = res.pageId
      setStatus(res)
      if (res.takeover && res.attached) {
        if (res.pageId !== status.pageId) queue.current = []
        focusKeyboard()
        if (queue.current.length) void drainQueue()
      }
    } catch (e) {
      if (current === epoch.current) {
        queue.current = []
        setError(e instanceof ApiError ? e.message : String(e))
      }
    } finally {
      if (current === epoch.current) {
        taking.current = false
        setTakeoverBusy(false)
      }
    }
  }

  // A click must establish focus before the first character, and Enter must
  // follow the last one. Never replay input after an uncertain response.
  const send = (input: BrowserInput) => {
    if ((!taking.current && (!takeover || takeoverBusy)) || !attached || !frameUrlRef.current) return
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
    if (!taking.current) void drainQueue()
  }

  const drainQueue = async () => {
    if (sending.current) return
    const pending = queue.current
    window.clearTimeout(refreshTimer.current)
    sending.current = true
    const current = epoch.current
    try {
      while (pending.length && current === epoch.current) {
        await agents.browserInput(sessionId, pending.shift()!, pageId.current)
      }
      if (current !== epoch.current) return
      setInputError(null)
      refreshTimer.current = window.setTimeout(() => void refreshFrame(), 90)
    } catch (e) {
      if (current !== epoch.current) return
      pending.length = 0
      setInputError(e instanceof ApiError ? e.message : String(e))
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
  }, [takeover, takeoverBusy, sessionId, width, height, frameUrl, attached, expanded])

  const sendClick = (ev: ReactMouseEvent<HTMLImageElement>) => {
    if (dragMode) return
    const pt = mapPointerToViewport(ev, width, height)
    if (!pt) return
    if (!takeover) {
      void setTakeover(true, false, { type: 'click', ...pt })
      return
    }
    focusKeyboard()
    send({ type: 'click', ...pt })
  }

  const sendMove = (ev: ReactMouseEvent<HTMLImageElement>) => {
    if (!takeover || takeoverBusy || dragMode) return
    const pt = mapPointerToViewport(ev, width, height)
    if (!pt) return
    // Send the final pointer position, even after a fast sweep across a menu.
    window.clearTimeout(moveTimer.current)
    moveTimer.current = window.setTimeout(() => void send({ type: 'move', ...pt }), 60)
  }

  useEffect(() => {
    if (!expanded) return
    const exit = (ev: globalThis.KeyboardEvent) => {
      if (ev.key !== 'Escape' || ev.isComposing) return
      ev.preventDefault()
      ev.stopPropagation()
      setExpanded(false)
    }
    window.addEventListener('keydown', exit, true)
    return () => window.removeEventListener('keydown', exit, true)
  }, [expanded])

  const onKeyDown = (ev: KeyboardEvent<HTMLDivElement>) => {
    if (ev.nativeEvent.isComposing || ev.keyCode === 229) return
    if (ev.target !== keyboard.current || (!takeover && !taking.current)) return
    if (ev.metaKey || ev.ctrlKey || ev.altKey) {
      if ((ev.metaKey || ev.ctrlKey) && ['a', 'z', 'y'].includes(ev.key.toLowerCase())) {
        ev.preventDefault()
        send({ type: 'key', key: 'ControlOrMeta+' + ev.key.toLowerCase() })
      }
      return
    }
    if (['Enter', 'Backspace', 'Delete', 'Escape', 'Tab', 'ArrowUp', 'ArrowDown',
      'ArrowLeft', 'ArrowRight', 'PageUp', 'PageDown', 'Home', 'End'].includes(ev.key)) {
      ev.preventDefault()
      send({ type: 'key', key: ev.shiftKey ? 'Shift+' + ev.key : ev.key })
    }
  }

  const flushText = (el: HTMLTextAreaElement) => {
    const text = el.value
    el.value = ''
    if (text) send(text === '\n' ? { type: 'key', key: 'Enter' } : { type: 'type', text })
  }

  const panel = (
    <div
      className={expanded ? 'agent-browser-panel expanded' : 'agent-browser-panel'}
      style={panelStyle}
      onKeyDown={onKeyDown}
      onPaste={(ev) => {
        if (!takeover && !taking.current) return
        const text = ev.clipboardData?.getData('text/plain')
        if (text) {
          ev.preventDefault()
          void send({ type: 'type', text })
        }
      }}
    >
      <textarea
        ref={keyboard}
        className="browser-keyboard"
        aria-label="网页键盘输入"
        tabIndex={-1}
        autoComplete="off"
        autoCapitalize="off"
        autoCorrect="off"
        spellCheck={false}
        onInput={ev => {
          const input = ev.nativeEvent as InputEvent
          if (!input.isComposing) flushText(ev.currentTarget)
        }}
        onCompositionEnd={ev => {
          const el = ev.currentTarget
          // Browsers differ on whether the final input event precedes or
          // follows compositionend. Consume the committed text only once.
          requestAnimationFrame(() => { if (keyboard.current === el) flushText(el) })
        }}
      />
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
          浏览器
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
          {status?.url || reopenUrl || '等待助手打开页面'}
        </Typography.Text>
        <Button theme="borderless" size="small" aria-pressed={expanded}
          onClick={() => setExpanded(!expanded)}>
          {expanded ? '退出全屏' : '全屏'}
        </Button>
        <Button size="small" type="tertiary" theme="borderless" disabled={takeoverBusy}
          onClick={async () => {
            if (!window.confirm(status?.temporary ? '关闭临时会话并中断等待中的任务？' : '关闭当前页面并清除该助手在当前浏览器来源保存的所有登录态？正在等待的任务会中断。网站端的其他会话不受影响。')) return
            stopInput()
            setTakeoverBusy(true)
            try {
              await agents.clearBrowserProfile(sessionId)
              setStatus(null)
              clearFrame()
              setError(null)
              setInputError(null)
            } catch (e) {
              setError(e instanceof Error ? e.message : '登录态清除失败')
            } finally {
              setTakeoverBusy(false)
            }
          }}>{status?.temporary ? '关闭临时会话' : '清除登录态'}</Button>
        {onClose && (
          <Button theme="borderless" type="tertiary" size="small" onClick={onClose}>
            收起
          </Button>
        )}
      </div>

      {status?.saveFailed && <Banner type="warning" closeIcon={null} description="登录态保存失败，下次可能需要重新登录。" />}
      {takeover && <Banner type="warning" closeIcon={null} description={
        (status?.reason ? { login: '需要登录或填写敏感信息', otp: '需要验证码', device: '请在设备上确认', challenge: '请完成人机验证', denied: '网站拒绝访问，请检查权限' }[status.reason] : '私密接管中') +
        '。助手已暂停读写。请先核对域名，只在网页里输入凭证。完成后交还助手。自动验证等待上限为 10 分钟。'
      } />}
      {(attached || takeover) && (
        <div style={{ ...barStyle, flexWrap: 'wrap', background: 'var(--semi-color-fill-0)' }}>
          <Button
            theme="solid"
            type={takeover ? 'warning' : 'primary'}
            size="small"
            loading={takeoverBusy}
            onClick={() => void setTakeover(!takeover)}
          >
            {takeover ? '交还助手' : '接管当前页'}
          </Button>
          {takeover && (status?.tabCount ?? 0) > 1 && (
            <Button size="small" onClick={() => send({ type: 'next_tab' })}>切换标签 {status?.tab}/{status?.tabCount}</Button>
          )}
          {takeover && attached && (
            <>
              <Button size="small" onClick={focusKeyboard}>键盘</Button>
              <Button size="small" aria-pressed={dragMode} onClick={() => setDragMode(v => !v)}>
                {dragMode ? '结束拖动' : '拖动'}
              </Button>
              {status?.url.startsWith('https://') && (
                <>
                  <Button size="small" disabled={takeoverBusy} onClick={() => upload.current?.click()}>选择文件</Button>
                  <input type="file" hidden ref={upload} onChange={async ev => {
                    const file = ev.target.files?.[0]
                    ev.target.value = ''
                    if (!file) return
                    if (file.size > 16 * 1024 * 1024) return setInputError('请选择不超过 16 MiB 的文件')
                    if (!window.confirm(`允许 ${new URL(status.url).origin} 读取 ${file.name}？网页可能会立即上传。`)) return
                    setTakeoverBusy(true)
                    try {
                      await agents.browserUpload(sessionId, status.pageId, status.url, file)
                      setInputError(null)
                    } catch (e) {
                      setInputError(e instanceof Error ? e.message : '请检查上传结果')
                    } finally {
                      setTakeoverBusy(false)
                    }
                  }} />
                </>
              )}
            </>
          )}
          <Typography.Text type={takeover ? 'warning' : 'tertiary'} size="small">
            {takeover
              ? attached ? '可在预览中点击、滚动、输入或粘贴。' : '助手仍暂停操作。'
              : '点击预览即可接管并操作该位置。'}
          </Typography.Text>
        </div>
      )}

      {(inputError || error) && (
        <Banner
          fullMode={false}
          type="danger"
          description={inputError || error}
          closeIcon={null}
          style={{ margin: 0, borderRadius: 0 }}
        />
      )}

      <div
        style={{
          position: 'relative',
          display: 'flex',
          flex: 1,
          minHeight: 0,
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
                position: 'absolute',
                width: '100%',
                height: '100%',
                touchAction: takeover ? 'none' : 'auto',
                userSelect: 'none',
                objectFit: 'contain',
                cursor: takeover ? 'crosshair' : 'pointer',
              }}
              draggable={false}
              onClick={sendClick}
              onMouseMove={sendMove}
              onPointerDown={ev => {
                if (!dragMode || !takeover || !ev.isPrimary) return
                const pt = mapPointerToViewport(ev, width, height)
                if (!pt) return
                ev.currentTarget.setPointerCapture(ev.pointerId)
                dragging.current = pt
                send({ type: 'down', ...pt })
              }}
              onPointerMove={ev => {
                if (!ev.isPrimary || !dragging.current) return
                const pt = mapPointerToViewport(ev, width, height)
                if (!pt) return
                dragging.current = pt
                send({ type: 'move', ...pt })
              }}
              onLostPointerCapture={ev => {
                if (!dragging.current || !ev.isPrimary) return
                send({ type: 'up', ...dragging.current })
                dragging.current = null
              }}
              onTouchStart={ev => {
                if (dragMode) return
                const first = ev.touches[0]
                touch.current = { x: first.clientX, y: first.clientY }
              }}
              onTouchMove={ev => {
                const prev = touch.current
                if (dragMode || !takeover || !prev || ev.touches.length !== 1) return
                const first = ev.touches[0]
                const pt = mapPointerToViewport({
                  clientX: first.clientX, clientY: first.clientY, currentTarget: ev.currentTarget,
                }, width, height)
                if (!pt) return
                send({ type: 'wheel', ...pt, deltaX: prev.x - first.clientX, deltaY: prev.y - first.clientY })
                touch.current = { x: first.clientX, y: first.clientY }
              }}
            />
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
            {takeoverBusy || !status || attached ? (
              <Loading tip={takeoverBusy && reopenUrl ? '正在重新打开页面…' : '正在获取预览…'} />
            ) : reopenUrl ? (
              <>
                <span style={{ color: '#fff' }}>原页面已断开</span>
                <span style={{ color: '#ccc', fontSize: 13 }}>
                  将重新访问上方网址，未提交的内容可能丢失。
                </span>
                <Button theme="solid" type="primary" onClick={() => void setTakeover(true, true)}>
                  重新打开并接管
                </Button>
              </>
            ) : (
              <span style={{ color: '#ccc', fontSize: 13 }}>
                当前对话暂无可接管的页面，请让助手打开目标网址。
              </span>
            )}
          </div>
        )}
      </div>
    </div>
  )
  // The chat column is a CSS container, so render outside its clipping area.
  return expanded ? createPortal(panel, document.body) : panel
}
