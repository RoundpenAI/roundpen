import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../../api/client'
import type { Report } from './StockResearch'
import './stock-watches.css'

const endpoint = '/v1/me/skill-store/stock/watches'
type Rule = {
  above: number; below: number; move: number; ma: '' | 'up' | 'down' | 'both'
  daily: boolean; filings: boolean; reason: string; push: boolean; destination: string
}
type Watch = Rule & {
  name: string; code: string; market: string; paused: boolean; checked: string; issue?: string; deliveryIssue?: string
  last?: Report['quote']; notices?: { time: string; text: string }[]
}
type List = { items: Watch[]; push: boolean; destinations?: { id: string; label: string }[] | null }
const clock = (value: string) => new Date(value).toLocaleString('zh-CN', { month: 'numeric', day: 'numeric', hour: '2-digit', minute: '2-digit' })
const directions = { up: '上穿', down: '下穿', both: '双向穿越', '': '关闭' }
const summary = (r: Rule) => [
  r.above > 0 && '涨至 ' + r.above, r.below > 0 && '跌至 ' + r.below,
  r.move > 0 && '日涨跌 ±' + r.move + '%', r.ma && directions[r.ma] + ' MA20',
  r.filings && '新财报', r.daily && '收盘复盘',
].filter(Boolean).join(' · ')

// Daily samples approximate the rule. They cannot recover intraday crossings.
function replay(report: Report, r: Rule) {
  const days = report.quote?.history ?? []
  if (!r.above && !r.below && !r.move && !r.ma) return ''
  if (days.length < 2) return '日线样本不足，暂时无法回放。'
  const hits: string[] = []
  for (let i = 1; i < days.length; i++) {
    const a = days[i - 1], b = days[i]
    const rise = a.average != null && b.average != null && a.close <= a.average && b.close > b.average
    const fall = a.average != null && b.average != null && a.close >= a.average && b.close < b.average
    if ((r.above && a.close < r.above && b.close >= r.above) ||
      (r.below && a.close > r.below && b.close <= r.below) ||
      (r.move && Math.abs((b.close / a.close - 1) * 100) + 1e-9 >= r.move) ||
      (r.ma && ((r.ma !== 'down' && rise) || (r.ma !== 'up' && fall)))) hits.push(b.date)
  }
  return '最近 ' + days.length + ' 根日线中有 ' + hits.length + ' 天符合条件' +
    (hits.length ? '，最近一次在 ' + hits.at(-1) : '') + '。'
}

type Change = (action: string, code: string, rule?: Rule) => Promise<void>
function Editor({ report, existing, push, owned, busy, change, destinations }: {
  report: Report; existing?: Watch; push: boolean; owned: boolean; busy: boolean; change: Change; destinations: NonNullable<List['destinations']>
}) {
  const [consent, setConsent] = useState(false)
  const [rule, set] = useState<Rule>(() => ({
    above: existing?.above ?? 0, below: existing?.below ?? 0, move: existing?.move ?? 0,
    ma: existing?.ma ?? (report.quote?.ma20 ? 'both' : ''), daily: existing?.daily ?? false, filings: existing?.filings ?? false,
    destination: existing?.destination ?? '',
    reason: existing?.reason ?? '', push: existing?.push ?? false,
  }))
  const q = report.quote!
  const invalid = rule.above < 0 || rule.below < 0 || rule.move < 0 || rule.move > 10000 ||
    (rule.above > 0 && rule.below >= rule.above) || !summary(rule)
  const missing = !!rule.destination && !destinations.some(d=>d.id===rule.destination)
  const preview = invalid ? '' : replay(report, rule)
  return <details className="watch-editor" open>
    <summary>持续关注 {report.name}<span>{owned ? '本机试验' : '免费回放'}</span></summary>
    <small>最新价 {q.price} {q.currency} · 到价和涨跌幅可留空</small>
    <div className="watch-fields">
      {([['above','涨至'],['below','跌至'],['move','日涨跌幅 ±%']] as const).map(([key,title]) =>
        <label key={key}>{title}<input type="number" inputMode="decimal" min="0" step="any" placeholder="未设置"
          value={rule[key] || ''} onChange={e => set({ ...rule, [key]: Number(e.target.value) })} /></label>)}
      <label>20 日均线<select value={rule.ma} onChange={e => set({ ...rule, ma:e.target.value as Rule['ma'] })}>
        {(['','up','down','both'] as const).map(v => <option key={v} value={v}>{directions[v]}</option>)}
      </select></label>
    </div>
    <div className="watch-options">
      <label><input type="checkbox" checked={rule.filings} onChange={e => set({ ...rule, filings:e.target.checked })} />新财报提醒</label>
      <label><input type="checkbox" checked={rule.daily} onChange={e => set({ ...rule, daily:e.target.checked })} />收盘复盘</label>
    </div>
    <input className="watch-note" aria-label="关注原因" value={rule.reason} maxLength={120} onChange={e => set({ ...rule, reason:e.target.value })} placeholder="为什么关注它？仅自己可见" />
    {preview && <div className="watch-preview"><b>条件回放</b>　{preview}
      <small>按{q.adjusted ? '前复权' : '原始'}日线估算，可能含盘中值，无法还原盘中穿越。</small></div>}
    {invalid && <p role="alert">请启用至少一种提醒，涨至价需高于跌至价，阈值须为正数。</p>}
    {owned && <div className="watch-fields">
      <label>会话通知
        <select value={rule.destination} onChange={e=>{set({...rule,destination:e.target.value});setConsent(false)}}>
          <option value="">不发送到会话</option>
          {missing && <option value={rule.destination} disabled>原会话不可用，请重新选择</option>}
          {destinations.map(d=><option key={d.id} value={d.id}>{d.label}</option>)}
        </select>
      </label>
    </div>}
    {owned && (rule.destination ? <small>请核对会话尾号与最近对话时间。飞书等会话可能是群聊，群成员都能看到更新提示。不会外发股票、价格或备注。</small> :
      <small>绑定飞书或微信等渠道并与助手对话后，可在这里选择接收会话。</small>)}
    {owned && push && <label><input type="checkbox" checked={rule.push} onChange={e => {set({ ...rule, push:e.target.checked });setConsent(false)}} />同时发送浏览器通知</label>}
    {owned && !push && <small>提醒保存在「我的关注」。在设置中订阅浏览器推送后可选外部通知。</small>}
    <small>仅供个人试验。开启后 NAS 按市场当地时段约每 5 分钟查{q.source ?? '腾讯'}行情，勾选新财报则在收盘后查东方财富。同一条件每天最多提醒一次。无需模型额度。</small>
    {owned && <label className="watch-consent"><input type="checkbox" checked={consent} onChange={e=>setConsent(e.target.checked)}/>我同意按上述设置查询并通知。已知行情、财报及提醒可能延迟、遗漏或出错，仅用于研究，不构成投资建议。</label>}
    {owned ? <button className="rp-primary" disabled={invalid || busy || !consent || missing} onClick={() => void change('save',report.code,{...rule,push:push && rule.push})}>
      {existing ? '更新并启用提醒' : '确认开启跟踪'}</button> :
      <small>当前仅预览，不会后台查询。已购股票研究的账号可在本机试验持续跟踪。</small>}
  </details>
}

export function StockWatches({ report, owned, select }: { report?: Report; owned: boolean; select: (code:string) => void }) {
  const [data,setData] = useState<List>()
  const [error,fail] = useState('')
  const [status,info] = useState('')
  const [busy,lock] = useState(false)
  const seq=useRef(0)
  const reload=useCallback(async () => {
    const n=++seq.current
    try {
      const next=await api<List>(endpoint)
      if(n===seq.current) {setData(next);fail('')}
    } catch(e){if(n===seq.current) fail(String(e))}
  },[])
  useEffect(()=>{
    void reload()
    const timer=setInterval(()=>{ if (!document.hidden) void reload() },60000)
    window.addEventListener('focus',reload)
    return ()=>{ clearInterval(timer); window.removeEventListener('focus',reload); seq.current++ }
  },[reload,owned])
  const change: Change=async(action,code,rule)=>{
    if (busy || (action==='remove' && !window.confirm('取消关注并删除这只股票的提醒记录？'))) return
    lock(true);fail('');info('')
    try {
      await api(endpoint,{method:'POST',body:JSON.stringify({action,code,consent:action==='save',...rule})})
      await reload()
      info(code + (action==='remove' ? ' 已取消关注' : action==='pause' ? ' 已暂停' : ' 已开启跟踪'))
    } catch(e){fail(String(e))} finally{lock(false)}
  }
  const current=data?.items.find(w=>w.code===report?.code)
  return <div className="watches">
    {data && (owned || !!data.items.length) && <>
      <div className="stock-line"><h3>我的关注 · {data.items.length}/10</h3><button className="rp-link" disabled={busy} onClick={()=>void reload()}>刷新记录</button></div>
      {!owned && <small>本机未解锁，后台跟踪已停止。你仍可查看和删除记录。</small>}
      {!data.items.length && <small>分析一只股票后，选择提醒条件并确认开启。未添加前不会自动查询。</small>}
      {data.items.map(w=><div key={w.code} className="watch-item">
        <div className="stock-line"><button className="rp-link" onClick={()=>select(w.code)}>{w.name} · {w.code}</button>
          <small>{w.paused || !owned ? '已暂停' : '最近检查 '+clock(w.checked)}</small></div>
        {w.reason && <p>{w.reason}</p>}
        <small>{summary(w)}</small>
        {w.deliveryIssue && <small role="alert">{w.deliveryIssue}</small>}
        {w.destination && <small>会话通知 · {data.destinations?.find(d=>d.id===w.destination)?.label || '会话不可用'}</small>}
        {w.issue && <small role="status">{w.issue}</small>}
        {!!w.notices?.length && <details><summary>{clock(w.notices[0].time)}　{w.notices[0].text}</summary>
          {w.notices.slice(1).map(n=><p key={n.time}>{clock(n.time)}　{n.text}</p>)}
          <small>保留最近 20 条记录</small></details>}
        <div className="watch-options">
          <button className="rp-link" disabled={busy} onClick={()=>select(w.code)}>查看与修改</button>
          {owned && <button className="rp-link" disabled={busy} onClick={()=>void change(w.paused?'resume':'pause',w.code)}>{w.paused?'恢复':'暂停'}</button>}
          <button className="rp-link" disabled={busy} onClick={()=>void change('remove',w.code)}>取消关注</button>
        </div>
      </div>)}
    </>}
    {data && report?.quote && <Editor key={report.code+!!current} report={report} existing={current} destinations={data.destinations ?? []} owned={owned} push={data.push} change={change} busy={busy} />}
    {status && <p role="status">{status}</p>}
    {error && <p role="alert">{error}</p>}
  </div>
}
