import { skillMetrics } from '../../api/skillStore'
import { useEffect, useRef, useState, type ReactNode } from 'react'
import { IconSearch } from '@douyinfe/semi-icons'
import { api } from '../../api/client'
import './stock-research.css'
import { StockWatches } from './StockWatches'

type Security = { name: string; code: string; market: string }
type Day = { date: string; close: number; average?: number }
type Quote = {
  time: string; source?:string; historical?:boolean; price: number; day?: number; currency: string
  ma5?: number; ma20?: number; ma60?: number; rsi?: number; return20?: number
  adjusted: boolean; history?: Day[]
}
type Finance = {
  period: string; end: string; currency?: string
  revenue?: number; profit?: number; revenueYOY?: number; profitYOY?: number; margin?: number
}
type News = { title: string; date: string; media: string; url: string }
export type Report = Security & { fetched: string; quote?: Quote; finance?: Finance; news?: News[] }
type Result = { choices?: Security[]; report?: Report }

const num = (n?: number) => n == null ? '—' : n.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 4 })
const pct = (n?: number) => n == null ? '—' : (n > 0 ? '+' : '') + n.toFixed(2) + '%'
const money = (n?: number) => n == null ? '—' : Math.abs(n) >= 1e8 ? (n / 1e8).toFixed(2) + ' 亿' : num(n)
const position = (n?: number) => n == null || !n ? '' : n > 0 ? 'positive' : 'negative'

function indicators(q: Quote) {
  const last = q.history?.at(-1)
  const notes = []
  if (last && q.ma20 && q.ma5) {
    const gap = (last.close / q.ma20 - 1) * 100
    notes.push('日线末值相对 20 日均线偏离 ' + pct(gap) + '，5 日均线' +
      (q.ma5 > q.ma20 ? '高于' : q.ma5 < q.ma20 ? '低于' : '持平于') + ' 20 日均线。')
  }
  if (q.rsi != null) {
    notes.push('RSI 处于' + (q.rsi >= 70 ? '较高区间' : q.rsi <= 30 ? '较低区间' : '中间区间') + '，仅反映近期涨跌动能。')
  }
  return notes.join('') || '日线样本不足，暂不判断趋势。'
}

function Chart({ days }: { days: Day[] }) {
  const [index, setIndex] = useState<number>()
  if (days.length < 2) return null
  const values = days.flatMap(d => [d.close, d.average ?? d.close])
  const min = Math.min(...values), max = Math.max(...values)
  const x = (i: number) => i * 540 / (days.length - 1)
  const y = (value: number) => max === min ? 65 : 122 - 114 * ((value - min) / (max - min))
  const line = (key: 'close' | 'average') => days.flatMap((d, i) => d[key] == null ? [] : [x(i) + ',' + y(d[key])]).join(' ')
  const i = index ?? days.length - 1
  const point = days[i]
  return <div className="stock-chart">
    <div className="stock-line"><small>{point.date}</small><span>日线 {num(point.close)}</span><span>MA20 {num(point.average)}</span></div>
    <svg viewBox="0 0 540 130" preserveAspectRatio="none" aria-label={'最近 ' + days.length + ' 根日线与 20 日均线'} role="img"
      onPointerLeave={() => setIndex(undefined)}
      onPointerMove={e => {
        const box = e.currentTarget.getBoundingClientRect()
        setIndex(Math.max(0, Math.min(days.length - 1, Math.round((e.clientX - box.left) / box.width * (days.length - 1)))))
      }}>
      {[8,65,122].map(v => <path key={v} d={'M0 ' + v + 'h540'} stroke="var(--line)" />)}
      <polyline points={line('close')} stroke="var(--stock-blue)" />
      <polyline points={line('average')} stroke="var(--accent)" />
      <path d={'M' + x(i) + ' 0v130'} stroke="var(--subtle)" strokeDasharray="4 4" />
      <circle cx={x(i)} cy={y(point.close)} r="4" fill="var(--stock-blue)" />
    </svg>
    <div className="stock-line"><small>{days[0].date}</small><small>区间 {num(min)} – {num(max)}</small><small>{days.at(-1)?.date}</small></div>
  </div>
}

function snapshot(r: Report) {
  const q = r.quote, f = r.finance
  const lines = [r.name + ' · ' + r.market + ' ' + r.code, '查询时间 ' + r.fetched + '。以下仅为参考数据，可能延迟。']
  if (q) {
    lines.push((q.source || '腾讯行情') + (q.historical ? ' · 历史收盘 ' : ' · 市场当地时间 ') + q.time + '，价格 ' + num(q.price) + ' ' + q.currency + '，较昨收 ' + pct(q.day),
      '日线截至 ' + (q.history?.at(-1)?.date ?? '未知') + (q.adjusted ? '（前复权）' : '（原始日线）') + '，可能包含未收盘数据。',
      'MA5 / MA20 / MA60 为 ' + [q.ma5, q.ma20, q.ma60].map(num).join(' / ') + '，RSI14 ' + num(q.rsi) + '，20 日涨跌 ' + pct(q.return20), indicators(q))
  }
  if (f) {
    lines.push('东方财富 · ' + f.period + ' 截至 ' + f.end + ' ' + (f.currency || '仅比率'),
      '营收 ' + money(f.revenue) + '，同比 ' + pct(f.revenueYOY) + '。归母净利 ' + money(f.profit) + '，同比 ' + pct(f.profitYOY) + '。净利率 ' + pct(f.margin))
  }
  for (const n of r.news ?? []) lines.push(n.date + ' ' + n.media + '（相关新闻标题）' + n.title + ' ' + n.url)
  return lines.join('\n')
}

function StockReport({ report, children, personal }: { report: Report; personal:boolean; children?: ReactNode }) {
  const { quote: q, finance: f, news } = report
  return <div className="stock-results">
    <div className="stock-line"><h2>{report.name}</h2><small>{report.market} · {report.code}</small></div>
    {q ? <>
      <div className="stock-price"><b>{num(q.price)}</b> {q.currency} <span className={position(q.day)}>{pct(q.day)}</span></div>
      <small>{q.source || '腾讯行情'} · {q.time} {q.historical ? '历史收盘' : '当地时间'} · 可能延迟</small>
      {q.history && <Chart days={q.history} />}
      <div className="stock-grid">
        {([['MA5', num(q.ma5)], ['MA20', num(q.ma20)], ['MA60', num(q.ma60)], ['RSI 14', num(q.rsi)], ['20 日涨跌', pct(q.return20)]]).map(([k,v]) =>
          <div key={k}><small>{k}</small><b>{v}</b></div>)}
      </div>
      <p>{indicators(q)}</p>
      <small>{q.adjusted ? '前复权' : '原始'}日线，可能含盘中数据。均线按交易日计算，RSI 使用 Wilder 平滑。</small>
    </> : <p>行情暂缺，无法计算趋势指标。</p>}
    {children}
    {personal && <>
    <div className="stock-line"><h3>最近财报</h3><small>{f && f.period + ' · ' + f.end}</small></div>
    {f ? <>
      <div className="stock-grid">
        {f.currency && <><div><small>营业收入</small><b>{money(f.revenue)}</b></div><div><small>归母净利</small><b>{money(f.profit)}</b></div></>}
        <div><small>营收同比</small><b>{pct(f.revenueYOY)}</b></div>
        <div><small>归母净利同比</small><b>{pct(f.profitYOY)}</b></div>
        <div><small>净利率</small><b>{pct(f.margin)}</b></div>
      </div>
      {f.profitYOY != null && f.revenueYOY != null && f.profitYOY !== f.revenueYOY && <p>归母净利增速{f.profitYOY > f.revenueYOY ? '高于' : '低于'}营收增速 {Math.abs(f.profitYOY - f.revenueYOY).toFixed(2)} 个百分点，可结合成本与一次性损益核对。</p>}
      <small>东方财富 · {f.currency ? '报表币种 ' + f.currency : '报告币种待核对，仅列比率'} · 以公司披露为准</small>
    </> : <p>财务数据暂缺，请核对公司公告。</p>}
    <div className="stock-line"><h3>相关资讯</h3><small>东方财富检索 · 北京时间</small></div>
    {news?.length ? news.map(n => <a className="stock-news" key={n.url} href={n.url} target="_blank" rel="noreferrer">
      {n.title} ↗<small>{n.media}　{n.date}</small></a>) : <p>暂无近 90 日匹配的报道，或资讯源暂不可用。</p>}
    </>}
    <small>资料仅供个人研究，不构成投资建议。新闻与价格变动不一定有因果关系。</small>
  </div>
}

export function StockResearch({ onSnapshot, watch, owned, personal, analytics }: { analytics?:boolean; personal:boolean; watch?: boolean; owned: boolean; onSnapshot: (text: string) => void }) {
  const [input, setInput] = useState('')
  const [result, setResult] = useState<Result>()
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const active = useRef<AbortController | null>(null)
  useEffect(() => () => active.current?.abort(), [])
  function edit(value: string) {
    setInput(value)
    setResult(undefined)
    onSnapshot('')
    setError('')
  }
  async function search(value: string) {
    if (!value.trim() || busy) return
    edit(value)
    setBusy(true)
    const controller = new AbortController()
    active.current = controller
    try {
      const data = await api<Result>('/v1/me/skill-store/stock/research', { method: 'POST', signal:controller.signal, body: JSON.stringify({query:value.trim()}) })
      if (controller.signal.aborted) return
      setResult(data)
      if (data.report) {
        if (analytics) skillMetrics.event({ kind: 'tool', sku: 'stock' })
        onSnapshot(snapshot(data.report))
      }
    } catch (e) {
      setError(e instanceof Error ? e.message : '查询失败，请稍后重试')
    } finally { setBusy(false) }
  }
  const watches = watch && <StockWatches report={result?.report} owned={owned} select={code => void search(code)} />
  return <div className="stock-research" data-clarity-mask="true">
    <div className="stock-line"><h2>单股研究</h2><small>免费试做 · 不消耗模型额度</small></div>
    <form onSubmit={e => { e.preventDefault(); void search(input) }}>
      <input aria-label="股票代码或公司简称" placeholder={personal ? "股票代码或公司简称" : "股票代码，如 600519、00700、AAPL"} maxLength={26} autoComplete="off" value={input} disabled={busy} onChange={e => edit(e.target.value)} />
      <button className="rp-primary" disabled={busy || !input.trim()}><IconSearch aria-hidden />{busy ? '分析中' : '分析'}</button>
    </form>
    <div className="stock-examples">{[['A 股 · 贵州茅台','600519'],['港股 · 腾讯控股','00700'],['美股 · 苹果','AAPL']].map(([name,code]) =>
      <button key={code} className="rp-link" disabled={busy} onClick={() => void search(code)}>{name}</button>)}</div>
    <small>{personal ? 'NAS 向东方财富查询证券、财报与资讯。行情默认取自腾讯，绑定后使用 TickFlow。' : '请输入股票代码。NAS 直接向 TickFlow 查询，未绑定时仅提供历史日线。'}不会发送任务资料。</small>
    {busy && <p role="status">{personal ? '正在核对股票、行情、财报和资讯…' : '正在查询行情…'}</p>}
    {error && <p role="alert">{error}</p>}
    {result?.choices && <div><p>请选择要分析的证券</p>{result.choices.map(v =>
      <button key={v.market+v.code} className="rp-link" onClick={() => void search(v.code)}>{v.name} · {v.market} {v.code}</button>)}</div>}
    {result?.report ? <StockReport report={result.report} personal={personal}>{watches}</StockReport> : watches}
  </div>
}
