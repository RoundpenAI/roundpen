import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import { IconArrowLeft, IconChevronRight, IconSearch, IconTickCircle } from '@douyinfe/semi-icons'
import { agents } from '../api'
import { skillStore, type Pack, type Store, type Order } from '../api/skillStore'
import { useAuth } from '../auth'
import { CustomizeAssistantLink } from '../components/AssistantActions'
import { useAssistantLayout } from '../components/AssistantLayout'
import { useRunDrafts } from '../lib/runDrafts'
import { StockResearch } from './StockResearch'
import './skill-store.css'

const art: Record<string, string> = {
  stock: 'M4 4v24h24 M8 22l6-8 5 4 9-12 M21 6h7v7',
  bid: 'M20 3H6v26h20V9l-6-6v7h6 M11 15h10 M11 21l3 3 6-6',
  event: 'M4 7h24v21H4z M4 13h24 M10 4v6 M22 4v6 M11 20l4 4 7-7',
  video: 'M3 7h19v18H3z M22 14l7-5v14l-7-5 M10 12l6 4-6 4z',
  office: 'M4 5h24v22H4z M4 12h24 M4 19h24 M13 12v15',
  insurance: 'M16 3l11 4v8q0 9-11 14Q5 24 5 15V7z M11 15l4 4 6-7',
  sales: 'M5 27v-3q0-6 8-6t8 6v3 M13 14a5 5 0 1 0 0-10 5 5 0 1 0 0 10 M22 6q7 4 0 8 M24 18q5 1 5 8',
}

function Mark({ sku }: { sku: string }) {
  return <span className="pack-mark" data-sku={sku}><svg viewBox="0 0 32 32" width="28" height="28" fill="none" stroke="currentColor" strokeWidth="2" strokeLinejoin="round" strokeLinecap="round" aria-hidden><path d={art[sku]} /></svg></span>
}

function price(p: Pack) {
  if (!p.amount) return '免费'
  return p.owned ? '本机已购' : '¥' + p.amount / 100
}

function Catalogue({ store }: { store?: Store }) {
  const [category, setCategory] = useState('全部')
  const [query, setQuery] = useState('')
  const header = (
    <header className="pack-heading">
      <div>
        <div className="pack-heading-title">
          <h1>专业技能商店</h1>
          <CustomizeAssistantLink />
        </div>
        <p>首次使用技能时会自动添加助手。买断后本机所有账号均可使用。</p>
      </div>
      {store && (
        <label className="pack-search">
          <IconSearch />
          <input type="search" aria-label="搜索技能" placeholder="搜索技能或任务" value={query} onChange={e => setQuery(e.target.value)} />
        </label>
      )}
    </header>
  )
  if (!store) return header
  const filters = ['全部', ...new Set(store.products.map(p => p.category)), '本机可用']
  const items = store.products.filter(p =>
    (category === '全部' || (category === '本机可用' ? p.owned : category === p.category)) &&
    [p.name, p.summary, p.report, ...(p.skills ?? []).map(s => s.title)].join(' ').toLowerCase().includes(query.trim().toLowerCase()),
  )
  return <>
    {header}
    <div className="pack-filters">{filters.map(f => <button className="rp-link" key={f} aria-pressed={category === f} onClick={() => setCategory(f)}>{f}</button>)}</div>
    <div className="pack-grid">
      {items.map(p => <Link key={p.sku} to={'/store/' + p.sku} className="pack-card">
        <div className="pack-row"><Mark sku={p.sku} /><span className="pack-kind">{p.assistantId && p.owned ? '已添加' : p.preview ? '预览' : p.category}</span></div>
        <h2>{p.name}</h2><p>{p.summary}</p>
        <div className="pack-offer"><strong>{price(p)}</strong>
          {!!p.amount && !p.owned && <small>{p.preview || !store.payments ? '预计买断价' : '/ 台买断'}</small>}
          <span>{p.owned ? '使用技能' : '查看样例'} <IconChevronRight /></span>
        </div>
      </Link>)}
    </div>
    {!items.length && <p role="status">没有匹配的技能。<button className="rp-link" onClick={() => { setCategory('全部'); setQuery('') }}>查看全部</button></p>}
    <p className="pack-note">样例使用虚构资料，不消耗额度。实际运行按当前模型服务计费。{!store.payments && '当前仅开放试做和免费技能，暂不收款。'}</p>
  </>
}

function Purchase({ pack, store, reload }: { pack: Pack; store: Store; reload: () => void }) {
  const [order, setOrder] = useState<Order>()
  const [qr, setQR] = useState<{ code: string; url: string }>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [now, setNow] = useState(Date.now)
  const lock = useRef(false)
  const query = useCallback(async (action: 'checkout' | 'status') => {
    if (lock.current) return
    lock.current = true
    setBusy(true)
    try {
      const data = await skillStore.order(pack.sku, action, pack.amount, store.version)
      setOrder(data)
      setNow(Date.now())
      setError('')
      if (data.state === 'paid' || data.state === 'refunded') reload()
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally {
      lock.current = false
      setBusy(false)
    }
  }, [pack.sku, pack.amount, store.version, reload])
  const changed = order?.state === 'pending' && order.amount !== pack.amount
  const code = changed ? undefined : order?.codeUrl
  useEffect(() => {
    if (!code) return
    let active = true
    void import('qrcode').then(m => m.default.toDataURL(code, { width: 196, margin: 3 }))
      .then(url => { if (active) setQR({ code, url }) }).catch(() => { if (active) setError('生成二维码失败，请重新查询') })
    return () => { active = false }
  }, [code])
  useEffect(() => {
    if (order?.state !== 'pending') return
    const timer = setInterval(() => { if (!document.hidden) void query('status') }, 5000)
    const clock = setInterval(() => setNow(Date.now()), 1000)
    return () => { clearInterval(timer); clearInterval(clock) }
  }, [order?.state, query])
  const remaining = order ? Math.ceil(order.expires - now / 1000) : 0
  const mobile = /Android|iPhone|iPad|Mobile/i.test(navigator.userAgent)
  const pending = order?.state === 'pending'
  return <div className="pack-checkout" data-clarity-mask="true">
    <small>本机 {store.device} · 单个专业包一次买断 · 不含模型额度</small>
    {order?.number && <small>订单 {order.number} · ¥{order.amount / 100} · {order.seller}</small>}
    {changed && <p role="status">原订单金额与现价不同，请等待原订单关闭后再购买。</p>}
    {pending && !changed && !code && !error && <p>尚未取得二维码，请重新获取原订单。</p>}
    {pending && (remaining <= 0 ? <p>二维码已过期，正在核对订单。</p> : !mobile && qr && code === qr.code && !error ?
      <div className="pack-qr"><img width="196" height="196" src={qr.url} alt="微信支付二维码" /><div>请用微信扫一扫<br />剩余 {remaining} 秒</div></div> : null)}
    {order && !pending && <p role="status">{{ paid: '已支付，本机已解锁', none: '未找到本机订单', closed: '原订单已关闭', refunded: '订单已退款', pending: '' }[order.state]}</p>}
    {error && <p role="alert">{error}</p>}
    {mobile && !pack.owned && <p>请在电脑上登录本机商店，使用微信扫码支付。</p>}
    <div className="pack-buttons">
      {!mobile && !pack.owned && (!pending || !code) && !changed && !error && order?.state !== 'paid' && <button disabled={busy} className="rp-primary" onClick={() => void query('checkout')}>微信支付 {price(pack)}</button>}
      <button className="rp-link" disabled={busy} onClick={() => void query('status')}>{pending || error ? '查询支付结果' : '查询订单与恢复购买'}</button>
    </div>
  </div>
}

function Details({ pack, store, reload }: { pack: Pack; store: Store; reload: () => void }) {
  const auth = useAuth()
  const admin = auth.status === 'ok' && auth.user.role === 'admin'
  const navigate = useNavigate()
  const { assistants, refresh } = useAssistantLayout()
  const drafts = useRunDrafts()
  const [selection, select] = useState('')
  const selected = Math.max(0, pack.skills?.findIndex(s => s.title === selection) ?? 0)
  const research = pack.sku === 'stock' && store.stockTrial
  const [snapshot, setSnapshot] = useState('')
  const [input, setInput] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const alive = useRef(true)
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  async function start() {
    setBusy(true)
    setError('')
    try {
      const data = await skillStore.draft(pack.sku, pack.owned ? selected : 'trial', store.version)
      const assistantId = data.assistantId || assistants.find(a => a.kind === 'system')?.id
      if (!assistantId) throw new Error('系统助手尚未就绪，请稍后重试')
      if (data.assistantId) { await refresh(); reload() }
      if (!alive.current) return
      const session = await agents.createSession({ title: data.title, assistantId })
      if (!alive.current) return
      drafts.save(session.id, data.prompt + [snapshot, input.trim()].filter(Boolean).join('\n\n'))
      navigate('/a/' + assistantId + '/s/' + session.id)
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e))
    } finally { setBusy(false) }
  }
  return <>
    <Link className="rp-link" to="/store"><IconArrowLeft />专业技能商店</Link>
    <div className="pack-title"><Mark sku={pack.sku} /><div><h1>{pack.name}</h1><p>{pack.summary}</p></div></div>
    {pack.sku === 'stock' && <div className="pack-invite">
      <div>
        <b>TickFlow 行情服务</b>
        <small>通过邀请链接注册后，可在 TickFlow 官网免费申请 API Key。当前试做无需注册。</small>
      </div>
      <a className="rp-link" href="https://tickflow.org/auth/register?ref=P87YTB7R96"
        target="_blank" rel="noopener noreferrer sponsored">免费注册 TickFlow <span aria-hidden>↗</span></a>
    </div>}
    <div className={pack.owned ? "pack-detail available" : "pack-detail"}>
      <section>
        {research ? <StockResearch onSnapshot={setSnapshot} watch={store.stockWatch} owned={pack.owned} /> : <div className="pack-paper">
          <div className="pack-row"><h2>{pack.report}</h2><small>虚构样例</small></div>
          {pack.samples.map(s => <div key={s.title} className="pack-row"><div><b>{s.title}</b><p>{s.detail}</p></div><span className="pack-kind">{s.label}</span></div>)}
        </div>}
        <h2>{pack.owned ? '准备任务' : research ? '让助手继续解读' : '免费试做'}</h2>
        {snapshot && <small>当前研究结果会一并带入草稿，发送前可以编辑。</small>}
        <p>{pack.input}</p>
        <textarea data-clarity-mask="true" aria-label="任务资料" maxLength={12000} rows={research ? 3 : 6} value={input} onChange={e => setInput(e.target.value)} placeholder="粘贴文字资料，也可稍后在新会话补充" />
        <small>只生成草稿。点击「开始 Run」后才会将资料发给当前模型服务并消耗额度。</small>
        {error && <p role="alert">{error}</p>}
        <div className="pack-buttons">
          <button className="rp-primary" disabled={busy} onClick={() => void start()}>{busy ? '准备中…' : pack.owned ? '使用「' + pack.skills?.[selected].title + '」' : snapshot ? '生成解读草稿' : '在系统助手试做'}</button>
          {pack.owned && pack.assistantId && <Link className="rp-link" to={'/a/' + pack.assistantId + '/chat'}>打开已有会话</Link>}
        </div>
      </section>
      <aside className="pack-panel">
        <div className="pack-row"><h2>{pack.preview ? '专业包预览' : pack.owned ? '选择技能' : '专业包包含'}</h2><strong>{price(pack)}</strong></div>
        {pack.skills?.map((s, i) => pack.owned ?
          <button key={s.title} className="rp-link" aria-pressed={selected === i} onClick={() => select(s.title)}><IconTickCircle aria-hidden />{s.title}</button> :
          <div className="pack-feature" key={s.title}><IconTickCircle aria-hidden />{s.title}</div>)}
        {research && store.stockWatch && <div className="pack-feature"><IconTickCircle aria-hidden />本机试验 · 到价、日涨跌、均线、财报与收盘复盘</div>}
        {pack.owned && <p>首次使用会添加到你的助手。仅共享使用权，账号之间不共享任务资料。</p>}
        {pack.sku === 'stock' && <p className="stock-notice"><b>研究用途与风险提示</b><br />仅供资料整理与研究，不提供买卖建议或收益承诺。数据和分析可能延迟、缺失或有误，请独立核实。购买不含行情授权。本机试验功能可能中断，提醒不能保证送达。</p>}
        {pack.preview ? <p>开发中，标价为预计买断价。目前可试做单次任务。</p> :
          !!pack.amount && (!store.payments ? <p>预计买断价，暂未开放收款。可先用系统助手试做。</p> :
            admin ? <Purchase pack={pack} store={store} reload={reload} /> :
              !pack.owned && <p>请管理员在本机商店开通。一次购买，全机账号共享，不含模型额度。</p>)}
      </aside>
    </div>
  </>
}

export default function SkillStore() {
  const { sku } = useParams()
  const [store, setStore] = useState<Store>()
  const [error, setError] = useState('')
  const request = useRef(0)
  const reload = useCallback(() => {
    const id = ++request.current
    void skillStore.list().then(data => {
      if (id === request.current) { setStore(data); setError('') }
    }).catch(e => { if (id === request.current) setError(String(e)) })
  }, [])
  useEffect(() => {
    reload()
    window.addEventListener('focus', reload)
    return () => window.removeEventListener('focus', reload)
  }, [reload, sku])
  const pack = store?.products.find(p => p.sku === sku)
  return <main className="skill-store"><div className="pack-width">
    {error && <p role="alert">{error} <button className="rp-link" onClick={reload}>重试</button></p>}
    {!sku && <Catalogue store={store} />}
    {!store && !error && <p>加载专业包…</p>}
    {sku && store && (pack ? <Details key={sku} pack={pack} store={store} reload={reload} /> :
      <Link to="/store" className="rp-link">未找到此商品，返回专业技能商店</Link>)}
  </div></main>
}
