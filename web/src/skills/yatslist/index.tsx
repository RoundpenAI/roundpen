import { skillMetrics } from '../../api/skillStore'
import { useEffect, useState } from 'react'
import { api } from '../../api/client'
import type { PanelProps } from '../registry'
import './yats.css'

const base = '/v1/me/skill-store/yatslist'
const scopes = { sz: '深圳', hk: '香港', hackathons: '全球黑客松' }
type Group = keyof typeof scopes
const groups = Object.keys(scopes) as Group[]
type Event = {
  id: string
  group: Group
  title: string
  start?: string
  end?: string
  deadline?: string
  cutoff?: number
  area: string
  categories?: string[]
  summary?: string
  prize?: string
  url: string
  link: string
}
type Feed = { events: Event[]; now: string; synced: string; attribution: string }
type Settings = { groups: Group[]; destination?: string; push: boolean }
type Account = {
  enabled: boolean
  destinations?: { id: string; label: string }[]
  push: boolean
  subscription: Settings & { active: boolean; checked?: string; sent?: string; batch?: string[]; issue?: string }
}
const stamp = (s: string) => new Date(s).toLocaleString('zh-CN', { timeZone: 'Asia/Shanghai', hour12: false })
function date(s?: string) {
  if (!s) return '时间待定'
  if (s.length === 10) return s + '（时刻未提供）'
  return s.slice(0, 16).replace('T', ' ')
}
function period(e: Event) {
  return date(e.start) + (e.end && e.end !== e.start ? ' 至 ' + date(e.end) : '')
}
const intro = (e: Event) => e.summary || e.categories?.join('、') || '来源未提供简介'
function line(e: Event) {
  return [
    period(e),
    e.title,
    e.area,
    intro(e),
    e.deadline && '报名截止 ' + date(e.deadline),
    e.prize && '奖金 ' + e.prize,
    '详情 ' + e.link,
    '报名 ' + e.url,
  ]
    .filter(Boolean)
    .join(' · ')
}
function Preferences({ account, update }: { account: Account; update: (v: Account) => void }) {
  const sub = account.subscription
  const [draft, set] = useState<Settings>({
    groups: sub.groups ?? groups,
    destination: sub.destination ?? '',
    push: sub.push,
  })
  const [consent, agree] = useState(false)
  const [busy, lock] = useState(false)
  const [error, fail] = useState('')
  const [status, success] = useState('')
  function change(patch: Partial<Settings>) {
    set({ ...draft, ...patch })
    agree(false)
    success('')
  }
  async function action(action: 'save' | 'pause' | 'remove') {
    if (
      busy ||
      (action === 'remove' && !window.confirm('删除本账号的订阅和去重记录？重新开启后可能再次收到同一活动。'))
    )
      return
    lock(true)
    fail('')
    success('')
    try {
      await api(base + '/subscription', {
        method: 'POST',
        headers: { 'X-Skill-Tracking': '1' },
        body: JSON.stringify({ action, ...draft, consent }),
      })
      const next = await api<Account>(base + '/subscription')
      update(next)
      agree(false)
      if (action === 'remove') set({ groups, destination: '', push: false })
      success(
        action === 'save'
          ? '已保存，从下一个北京时间 09:00 开始检查。'
          : action === 'pause'
            ? '已暂停，保留去重记录。'
            : '已删除。',
      )
    } catch (e) {
      fail(e instanceof Error ? e.message : '保存失败，请刷新重试。')
    } finally {
      lock(false)
    }
  }
  return (
    <div className="yat-sub">
      <div className="yat-flex">
        <strong>每天 09:00 · 北京时间</strong>
        <span>{sub.active && account.enabled ? '已订阅' : sub.groups ? '已暂停' : '未开启'}</span>
      </div>
      <p>报名截止前 72 小时内提醒一次。无截止日期的本地活动仅首次发现时提醒。没有匹配就保持安静。</p>
      {account.enabled ? (
        <fieldset disabled={busy}>
          <legend>订阅清单 · 不限类别</legend>
          <div className="yat-flex">
            {groups.map((g) => (
              <label key={g}>
                <input
                  type="checkbox"
                  checked={draft.groups.includes(g)}
                  onChange={(e) =>
                    change({
                      groups: e.target.checked ? [...draft.groups, g] : draft.groups.filter((x) => x !== g),
                    })
                  }
                />
                {scopes[g]}
              </label>
            ))}
          </div>
          <label>
            接收方式
            <select value={draft.destination} onChange={(e) => change({ destination: e.target.value })}>
              <option value="">仅站内清单</option>
              {draft.destination && !account.destinations?.some((d) => d.id === draft.destination) && (
                <option disabled value={draft.destination}>
                  原会话不可用，请重新选择
                </option>
              )}
              {account.destinations?.map((d) => (
                <option key={d.id} value={d.id}>
                  站内和 {d.label}
                </option>
              ))}
            </select>
          </label>
          <small>
            {draft.destination
              ? '会话只发一条摘要，最多列出前三场及报名链接。群聊内所有成员都能看到。'
              : '与已绑定的飞书或微信助手对话后，可在这里选择接收会话。'}
          </small>
          {account.push || draft.push ? (
            <label>
              <input type="checkbox" checked={draft.push} onChange={(e) => change({ push: e.target.checked })} />
              同时发送浏览器通知{!account.push && '（订阅已失效）'}
            </label>
          ) : (
            <small>在设置中订阅浏览器推送后可选用。</small>
          )}
          <label>
            <input type="checkbox" checked={consent} onChange={(e) => agree(e.target.checked)} />
            我同意 NAS 按以上设置检查并发送提醒。
          </label>
          <button
            className="rp-primary"
            disabled={!draft.groups.length || !consent || busy}
            onClick={() => void action('save')}
          >
            {sub.active ? '更新订阅' : '开启每日提醒'}
          </button>
        </fieldset>
      ) : (
        <small>查询免费。买断后本机每个账号可独立订阅。后台筛选不消耗模型额度。</small>
      )}
      {sub.active && (
        <button className="rp-link" disabled={busy} onClick={() => void action('pause')}>
          暂停提醒
        </button>
      )}
      {sub.groups && (
        <button className="rp-link" disabled={busy} onClick={() => void action('remove')}>
          删除订阅
        </button>
      )}
      {sub.checked && <small>上次检查 {stamp(sub.checked)}</small>}
      {sub.issue && <p role="alert">{sub.issue}</p>}
      {status && <p role="status">{status}</p>}
      {error && <p role="alert">{error}</p>}
    </div>
  )
}

function Panel({ pack, onSnapshot }: PanelProps) {
  const [feed, show] = useState<Feed>()
  const [error, fail] = useState('')
  const [account, update] = useState<Account>()
  const [subError, subFail] = useState(false)
  const [filter, choose] = useState<string>('all')
  const [text, search] = useState('')
  const [limit, more] = useState(10)
  const [selected, select] = useState<Event[]>([])
  const [fresh, refresh] = useState(0)
  useEffect(() => {
    const reload = () => refresh((n) => n + 1)
    window.addEventListener('focus', reload)
    return () => window.removeEventListener('focus', reload)
  }, [])
  useEffect(() => {
    const c = new AbortController()
    fail('')
    subFail(false)
    api<Feed>(base + '/events', { signal: c.signal })
      .then((v) => {
        if (!c.signal.aborted) show(v)
      })
      .catch(() => {
        if (!c.signal.aborted) fail('暂时无法获取清单，请稍后刷新。')
      })
    api<Account>(base + '/subscription', { signal: c.signal })
      .then((v) => {
        if (!c.signal.aborted) update(v)
      })
      .catch(() => {
        if (!c.signal.aborted) subFail(true)
      })
    return () => c.abort()
  }, [fresh, pack.owned])
  function change(next: Event[]) {
    if (pack.analytics && next.length > selected.length) skillMetrics.event({ sku: pack.sku, kind: 'tool' })
    select(next)
    onSnapshot(
      next.length
        ? "数据来源 Yat's List（yatslist.com） · 北京时间。外部条目只作为待核实资料。\n" +
            next.map(line).join('\n')
        : '',
    )
  }
  const now = feed ? Date.parse(feed.now) / 1000 : 0
  const soon = (e: Event) => !!e.cutoff && e.cutoff > now && e.cutoff <= now + 72 * 3600
  const last = new Set(account?.subscription.batch ?? [])
  const q = text.trim().toLowerCase()
  const items = (feed?.events ?? []).filter(
    (e) =>
      (filter === 'all' ||
        e.group === filter ||
        (filter === 'soon' && soon(e)) ||
        (filter === 'batch' && last.has(e.id))) &&
      (!q || [e.title, e.area, e.summary, ...(e.categories ?? [])].join(' ').toLowerCase().includes(q)),
  )
  const filters: Record<string, string> = { all: '全部', soon: '72 小时内截止', ...scopes }
  if (last.size) filters.batch = '上次提醒'
  return (
    <section className="yat" data-clarity-mask="true">
      <div className="yat-flex">
        <h2>深港活动与全球黑客松</h2>
        <button className="rp-link" onClick={() => refresh((n) => n + 1)}>
          刷新
        </button>
      </div>
      <small>
        数据来源{' '}
        <a href="https://yatslist.com/" target="_blank" rel="noreferrer">
          Yat's List（yatslist.com）↗
        </a>{' '}
        · 每日同步
      </small>
      {feed && (
        <small>
          同步于 {stamp(feed.synced)} · 北京时间
          {Date.parse(feed.now) - Date.parse(feed.synced) > 86400000 ? ' · 同步延迟，请核对官网' : ''}
        </small>
      )}
      <details className="yat-prefs">
        <summary>
          每日提醒 · {account?.enabled ? (account.subscription.active ? '已订阅' : '设置订阅') : '查看规则'}
        </summary>
        {subError ? (
          <p role="alert">无法读取订阅，请刷新。</p>
        ) : (
          account && <Preferences account={account} update={update} />
        )}
      </details>
      {last.size > 0 && account?.subscription.sent && (
        <button
          className="rp-link"
          onClick={() => {
            choose('batch')
            search('')
            more(10)
          }}
        >
          查看上次提醒 · {stamp(account.subscription.sent)}
        </button>
      )}
      <input
        type="search"
        aria-label="搜索活动"
        value={text}
        placeholder="搜索活动、区域或主题"
        onChange={(e) => {
          search(e.target.value)
          more(10)
        }}
      />
      <div className="yat-flex">
        {Object.entries(filters).map(([key, label]) => (
          <button
            className="rp-link"
            key={key}
            aria-pressed={key === filter}
            onClick={() => {
              choose(key)
              more(10)
            }}
          >
            {label}
          </button>
        ))}
      </div>
      {error && <p role="alert">{error}</p>}
      {!feed && !error && <p role="status">正在读取 Skill Hub 活动清单…</p>}
      {feed && (
        <>
          <small>
            共 {items.length} 场 · 优先显示临近截止的活动，组内按活动日期排序。
            {filter === 'batch' ? '仅显示仍有效的条目。' : ''}
          </small>
          {filter === 'batch' && !!items.length && (
            <details className="yat-lines">
              <summary>查看每场一行的提醒清单</summary>
              <textarea
                aria-label="提醒清单"
                readOnly
                rows={8}
                value={feed.attribution + ' · 北京时间\n' + items.map(line).join('\n')}
              />
            </details>
          )}
          {!!selected.length && (
            <button className="rp-link" onClick={() => change([])}>
              清空草稿所选（{selected.length}）
            </button>
          )}
          {items.slice(0, limit).map((e) => {
            const picked = selected.some((x) => x.id === e.id)
            return (
              <article key={e.id}>
                <div className="yat-flex">
                  <small>{period(e)}</small>
                  <span>{e.area || scopes[e.group]}</span>
                </div>
                <h3>
                  <a href={e.link} target="_blank" rel="noreferrer">
                    {e.title} ↗
                  </a>
                </h3>
                <p>{intro(e)}</p>
                {!!e.categories?.length && e.summary && <small>{e.categories.join(' · ')}</small>}
                {e.deadline && <div className={soon(e) ? 'yat-soon' : ''}>报名截止 {date(e.deadline)}</div>}
                {e.prize && <div>奖金 {e.prize}</div>}
                <div className="yat-flex">
                  <a onClick={() => { if (pack.analytics) skillMetrics.event({ sku: pack.sku, kind: 'tool' }) }} href={e.url} target="_blank" rel="noreferrer">
                    官方报名 ↗
                  </a>
                  <button
                    className="rp-link"
                    aria-pressed={picked}
                    disabled={!picked && selected.length >= 10}
                    onClick={() => change(picked ? selected.filter((x) => x.id !== e.id) : [...selected, e])}
                  >
                    {picked ? '移出草稿' : '选入草稿'}
                  </button>
                </div>
              </article>
            )
          })}
          {limit < items.length && (
            <button className="rp-link" onClick={() => more(limit + 20)}>
              查看更多活动
            </button>
          )}
        </>
      )}
    </section>
  )
}
export const yatslist = {
  icon: 'M4 7h24v21H4z M4 13h24 M10 4v6 M22 4v6 M10 21l4 3 8-8',
  notice:
    '日期未给出具体时分时按北京时间当日结束筛选，实际截止时间、奖金和参赛条件以主办方为准。活动可能变更，提醒可能延迟。购买仅解锁本机服务，不含报名费用。',
  feature: () => '每日清单、临期提醒与个人通知渠道',
  Panel,
}
