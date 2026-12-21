// Parse only in the tab. The caller chooses individual results to share.
export type Finding = { title: string; detail: string; status: string; due?: string; action?: string }
export type Profile = {
  source: string
  lookup: string
  keyword: string
  task: string
  lead: number
  analysis: string
  guide: string
  sample: string
  feature: string
}
const day = (offset: number) => new Date(Date.now() + offset * 86400000 + 8 * 3600000).toISOString().slice(0, 10)
export const profiles: Record<string, Profile> = {
  bid: {
    source: '南京大学招标办公室 · 仅本站采购信息',
    lookup: '获取采购公告',
    keyword: '设备、项目编号或更正',
    task: '投标截止',
    lead: 1440,
    analysis: '招标文件关键项',
    guide: '粘贴公告或要求，每项一行。识别预算、强制项和带年月日的时间节点。',
    sample:
      '项目预算 120 万元，最高限价 118 万元\n供应商须提供资质证明及授权委托书\n投标截止时间 ' +
      day(6) +
      ' 14:30\n保证金到账截止 ' +
      day(4) +
      ' 17:00',
    feature: '采购与更正公告跟踪、投标节点提醒',
  },
  video: {
    source: 'IT之家 · 科技资讯',
    lookup: '获取选题线索',
    keyword: '手机、AI 或品牌',
    task: '发布作品',
    lead: 60,
    analysis: '字幕切片',
    guide: '导入自有 SRT 或 VTT 字幕。按时间间隔组合片段，标出问题和对比句。',
    sample:
      '1\n00:00:03,000 --> 00:00:08,000\n为什么同一段视频导出后会偏色？\n\n2\n00:00:08,000 --> 00:00:16,000\n先看两种色彩空间的区别。\n\n3\n00:00:41,000 --> 00:00:55,000\n再用一张色卡验证结果。',
    feature: '科技选题关键词跟踪、内容发布提醒',
  },
  office: {
    source: '国家统计局 · 最新发布',
    lookup: '获取统计发布',
    keyword: '零售、工业或价格',
    task: '数据复核',
    lead: 1440,
    analysis: '经营指标核对',
    guide: '每行依次填写指标、实际、目标、复核日期。数值需同口径，按目标越高越好计算。',
    sample:
      '指标,实际,目标,复核日期\n东区销售额（万元）,42,50,' +
      day(3) +
      '\n西区销售额（万元）,58,55,' +
      day(5) +
      '\n北区销售额（万元）,,40,' +
      day(2),
    feature: '统计发布跟踪、指标缺口与补报提醒',
  },
  insurance: {
    source: '中国保险行业协会 · 协会要闻',
    lookup: '获取协会要闻',
    keyword: '人身险、车险或自律',
    task: '核实续期',
    lead: 43200,
    analysis: '续期日历',
    guide: '每行依次填写保单代号、续期日、险种、应缴金额。请勿输入姓名、证件、健康或完整保单号。',
    sample: '保单代号,续期日,险种,应缴金额\nP01,' + day(7) + ',财产险,860\nP02,' + day(46) + ',意外险,320',
    feature: '协会要闻跟踪、保单续期提前提醒',
  },
  sales: {
    source: '国家会展中心（上海）· 展览排期',
    lookup: '获取展会排期',
    keyword: '行业或展会名称',
    task: '展后回访',
    lead: 60,
    analysis: '线索与回访队列',
    guide: '每行依次填写客户代号、回访日期、需求、下一步。识别重复代号，保留各次承诺，不要提供联系方式。',
    sample:
      '客户代号,回访日期,需求,下一步\nA12,' +
      day(2) +
      ',样品,确认规格\nB03,' +
      day(-1) +
      ',交付,核实排期\nA12,' +
      day(3) +
      ',报价,确认含税价',
    feature: '展会排期变更、客户回访提醒',
  },
}

// A missing hour is an editable suggestion, never the authoritative deadline.
function dateIn(text: string) {
  const p = text.match(
    /(?:^|[^\d])(20\d\d)[年/.\-](\d{1,2})[月/.\-](\d{1,2})日?(?:[ T]*(\d{1,2})[:：时](\d{1,2})分?)?(?!\d)/,
  )
  if (!p) return
  const value =
    p[1] +
    '-' +
    p[2].padStart(2, '0') +
    '-' +
    p[3].padStart(2, '0') +
    'T' +
    (p[4] ?? '09').padStart(2, '0') +
    ':' +
    (p[5] ?? '00').padStart(2, '0')
  const d = new Date(value + 'Z')
  if (Number.isFinite(+d) && d.toISOString().slice(0, 16) === value) return value
}
function remaining(due?: string) {
  if (!due) return '日期待核'
  const n = Math.round((Date.parse(due.slice(0, 10)) - Date.parse(day(0))) / 86400000)
  return n < 0 ? '已过 ' + -n + ' 天' : n === 0 ? '今天' : '还有 ' + n + ' 天'
}
function clips(text: string): Finding[] {
  const items: Finding[] = []
  const seconds = (t: string) => t.split(':').reduce((n, v) => n * 60 + Number(v), 0)
  let start = 0,
    end = -10
  for (const block of text.split(/\n[ \t]*\n+/)) {
    const cue = block.match(
      /(?:^|\n)((?:\d{2}:)?\d{2}:\d{2}[.,]\d{3})\s+-->\s+((?:\d{2}:)?\d{2}:\d{2}[.,]\d{3})[^\n]*\n([\s\S]+)/,
    )
    if (!cue) continue
    const a = seconds(cue[1].replace(',', '.')),
      b = seconds(cue[2].replace(',', '.'))
    if (b <= a) continue
    let row = items.at(-1)
    if (!row || a - end > 3 || a < start || b - start > 45) {
      start = a
      row = { title: cue[1], detail: '', status: '' }
      items.push(row)
    }
    end = b
    row.title = row.title.split(' → ')[0] + ' → ' + cue[2]
    row.detail = (row.detail + ' ' + cue[3].replace(/<[^<>]+>/g, '').replace(/\s+/g, ' ')).trim()
    row.status =
      Math.ceil(end - start) +
      ' 秒 · ' +
      (/[?？]/.test(row.detail) ? '提问' : /相比|对比|区别/.test(row.detail) ? '对比' : '叙述')
  }
  return items
}

// One record per line. Reject malformed quotes rather than shifting columns.
function columns(line: string) {
  const sep = line.includes('\t') ? '\t' : line.includes(',') ? ',' : '，'
  const out: string[] = []
  let quoted = false,
    value = ''
  for (let i = 0; i < line.length; i++) {
    const c = line[i]
    if (c === '"') {
      if (quoted && line[i + 1] === '"') {
        value += '"'
        i++
      } else quoted = !quoted
    } else if (c === sep && !quoted) {
      out.push(value.trim())
      value = ''
    } else value += c
  }
  return quoted ? [] : [...out, value.trim()]
}

export function analyze(sku: string, input: string): Finding[] {
  const text = input
    .replace(/^\uFEFF/, '')
    .replace(/\r\n?/g, '\n')
    .trim()
  if (!text) return []
  if (sku === 'video') return clips(text)
  const lines = text
    .split('\n')
    .map((s) => s.trim())
    .filter(Boolean)
  if (sku === 'bid') {
    return lines.flatMap((line, i) => {
      const due = dateIn(line)
      const status = /截止|开标|递交|保证金|报名|答疑/.test(line)
        ? '时间与手续'
        : /预算|限价|报价/.test(line)
          ? '金额核对'
          : /必须|不得|须|资格|资质|授权|废标|无效/.test(line)
            ? '响应要求'
            : due
              ? '日期待核'
              : ''
      return status
        ? [{ title: '第 ' + (i + 1) + ' 行', detail: line, status, due, action: line.slice(0, 65) }]
        : []
    })
  }
  const rows = lines.map(columns)
  if (/^(指标|保单代号|客户代号)$/.test(rows[0]?.[0])) rows.shift()
  const counts = new Map<string, number>()
  for (const [id] of rows) counts.set(id, (counts.get(id) ?? 0) + 1)
  const result: Finding[] = rows.map(([id, a, b, c, ...rest], i) => {
    if (!id || c === undefined || rest.length)
      return { title: '数据行 ' + (i + 1), detail: '请核对四列格式和分隔符', status: '无法识别' }
    const due = dateIn(sku === 'office' ? c : a)
    const action = id + ' · ' + profiles[sku].task
    if (sku === 'office') {
      const valid = (n: string) => /^-?\d+(?:\.\d+)?$/.test(n) && Number.isFinite(+n)
      const ok = valid(a) && valid(b)
      const status = !a ? '待补报' : !ok ? '数值待核' : +a < +b ? '低于目标' : '达到目标'
      const delta = ok
        ? '，差额 ' +
          Number((+a - +b).toFixed(4)) +
          (+b > 0 ? '，达成率 ' + ((+a / +b) * 100).toFixed(1) + '%' : '')
        : ''
      return {
        title: id,
        status,
        detail: '实际 ' + (a || '缺报') + ' / 目标 ' + (b || '缺报') + delta + ' · ' + remaining(due),
        due,
        action,
      }
    }
    if (sku === 'insurance')
      return {
        title: id,
        status: remaining(due),
        detail: b + ' · 续期 ' + a + ' · 应缴 ' + (c || '待核'),
        due,
        action,
      }
    return {
      title: id,
      status: remaining(due),
      detail: ((counts.get(id) ?? 0) > 1 ? '重复代号，核实后合并 · ' : '') + b + ' → ' + (c || '待确认'),
      due,
      action,
    }
  })
  return result.sort((a, b) => (a.due ?? '~').localeCompare(b.due ?? '~'))
}
