import { useEffect, useRef, useState } from 'react'
import { skillMetrics, type Store } from '../api/skillStore'

// A filtered list, focus refresh, or React Strict Mode must not count the same
// card twice. Only selectable templates are tagged on the details page.
export function useSkillViews(store?: Store) {
  const container = useRef<HTMLDivElement>(null)
  const seen = useRef(new Map<string, Promise<void>>())
  function observe(sku: string, index?: number, click = false) {
    if (!store?.analytics) return
    const key = [store.version, sku, index].join('/')
    const version = store.version
    let view = seen.current.get(key)
    if (!view) {
      view = skillMetrics.event({ sku, index, version, kind: 'view' })
      seen.current.set(key, view)
    }
    // Preserve exposure-before-click even on a fast tap. Navigation never waits.
    if (click) void view.then(() => skillMetrics.event({ sku, index, version, kind: 'click' }))
  }
  useEffect(() => {
    if (!store?.analytics || !container.current || !window.IntersectionObserver) return
    const elements = container.current.querySelectorAll<HTMLElement>('[data-metric-sku]')
    const observer = new IntersectionObserver(entries => {
      if (document.hidden) return
      for (const entry of entries) {
        if (entry.intersectionRatio < 0.5) continue
        const { metricSku, metricIndex } = (entry.target as HTMLElement).dataset
        if (metricSku) observe(metricSku, metricIndex === undefined ? undefined : Number(metricIndex))
        observer.unobserve(entry.target)
      }
    }, { threshold: 0.5 })
    function watch() {
      observer.disconnect()
      if (!document.hidden) elements.forEach(el => observer.observe(el))
    }
    watch()
    document.addEventListener('visibilitychange', watch)
    return () => { observer.disconnect(); document.removeEventListener('visibilitychange', watch) }
  })
  return { container, click: (sku: string, index?: number) => observe(sku, index, true) }
}

export function SkillPrivacy({ store, reload }: { store: Store; reload: () => void }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(false)
  if (!store.analyticsAvailable) return null
  async function change(enabled: boolean) {
    setBusy(true)
    setError(false)
    try { await skillMetrics.preference(enabled); reload() }
    catch { setError(true) }
    finally { setBusy(false) }
  }
  return <div className="pack-note">
    <label><input type="checkbox" checked={!!store.analytics} disabled={busy} onChange={e => void change(e.target.checked)} /> 参与技能使用统计</label>
    <span>　仅向 Skill Hub 发送去标识化的浏览、使用、订单和任务状态，用于分析转化与留存。不含对话、文件和密钥。可按账号关闭。</span>
    {error && <span role="alert">保存失败，请重试。</span>}
  </div>
}
