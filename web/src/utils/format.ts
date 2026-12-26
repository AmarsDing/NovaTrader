/**
 * 展示层格式化：后端字段容错取值、数字/金额/涨跌展示。
 * 时间相关一律转调 utils/time.ts，本文件不自己造日期。
 */
import { chartTime as toChartTime, formatClock } from './time'

export type RawRecord = Record<string, unknown>

/** 后端起字段名可能 snake/camel 混用，按顺序取第一个非空值。 */
export function pick<T = unknown>(obj: unknown, ...keys: string[]): T | undefined {
  if (!obj || typeof obj !== 'object') return undefined
  const record = obj as RawRecord
  for (const key of keys) {
    const value = record[key]
    if (value !== undefined && value !== null && value !== '') return value as T
  }
  return undefined
}

/** 转数字；转不了返回 null（界面据此显示「—」）。 */
export function num(value: unknown): number | null {
  if (value === null || value === undefined || value === '') return null
  const n = Number(value)
  return Number.isFinite(n) ? n : null
}

/** 从包装对象里取列表；本身就是数组直接用。 */
export function asList<T = RawRecord>(data: unknown, ...keys: string[]): T[] {
  if (Array.isArray(data)) return data as T[]
  if (!data || typeof data !== 'object') return []
  const record = data as RawRecord
  for (const key of keys) {
    if (Array.isArray(record[key])) return record[key] as T[]
  }
  return []
}

export function amount(value: unknown): string {
  const n = num(value)
  if (n === null) return '—'
  return n.toLocaleString('zh-CN', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
}

export function signed(value: unknown): string {
  const n = num(value)
  if (n === null) return '—'
  const text = amount(n)
  return n > 0 ? `+${text}` : text
}

/**
 * A 股价格小数位数：
 * - ETF（51xxxx / 56xxxx / 58xxxx / 15xxxx）、LOF（16xxxx / 501xxx / 502xxx）、
 *   可转债（11xxxx / 12xxxx）、公募 REITs（508xxx / 180xxx）返回 3 位；
 * - 普通 A 股股票（60xxxx / 68xxxx / 00xxxx / 30xxxx / 北交所等）及未提供代码返回 2 位。
 */
const THREE_DECIMAL_RE = /^(?:51|56|58|15|16|11|12)\d{4}$|^(?:501|502|505|506|508|180)\d{3}$/

export function pricePrecision(symbol?: string | null): 2 | 3 {
  if (!symbol) return 2
  const s = String(symbol).trim().toUpperCase()
  if (!s) return 2
  const code = s.replace(/^(SH|SZ|BJ)/, '').replace(/\.(SH|SZ|BJ)$/, '')
  return THREE_DECIMAL_RE.test(code) ? 3 : 2
}

export function price(value: unknown, symbol?: string | null): string {
  const n = num(value)
  if (n === null) return '—'
  const digits = pricePrecision(symbol)
  return n.toLocaleString('zh-CN', { minimumFractionDigits: digits, maximumFractionDigits: digits })
}

export function ratioPct(value: unknown, digits = 2): string {
  const n = num(value)
  if (n === null) return '—'
  return `${(n * 100).toFixed(digits)}%`
}

/** 百分点口径输入（如 avgPct = 1.23 表示 1.23%）。比率/份额输入（0.0123）走 ratioPct，禁在此 ×100 换算（S3 口径收口）。 */
export function ppText(value: unknown, digits = 2): string {
  const n = num(value)
  if (n === null) return '—'
  return `${n.toFixed(digits)}%`
}

/** 整数计数；没有给短横线。 */
export function intText(value: unknown): string {
  const n = num(value)
  if (n === null) return '—'
  return String(Math.round(n))
}

/** 大额压缩：1.23 万 / 4.56 亿。 */
export function compactAmount(value: unknown): string {
  const n = num(value)
  if (n === null) return '—'
  const abs = Math.abs(n)
  if (abs >= 1e8) return `${(n / 1e8).toFixed(2)} 亿`
  if (abs >= 1e4) return `${(n / 1e4).toFixed(2)} 万`
  return amount(n)
}

export function clock(value: unknown): string {
  return formatClock(value)
}

/**
 * 市场情绪五阶段（M02 §6）唯一定义：冰点 → 修复 → 升温 → 高潮 → 退潮。
 * coef = 评分系数默认；scale = 仓位系数默认（props 显式给值时调用方覆盖）。
 * 全仓只认这一套：涨停梯队头部细条、phaseName、监控 HUD/KB 全部从这里取。
 */
export const SENTIMENT_STAGES = [
  { code: 'ICE', label: '冰点', coef: 0.8, scale: 0.3 },
  { code: 'RECOVER', label: '修复', coef: 0.95, scale: 0.6 },
  { code: 'WARM', label: '升温', coef: 1.0, scale: 1.0 },
  { code: 'HOT', label: '高潮', coef: 1.05, scale: 0.8 },
  { code: 'FADE', label: '退潮', coef: 0.85, scale: 0.3 },
] as const

export type SentimentStageCode = (typeof SENTIMENT_STAGES)[number]['code']

const PHASE: Record<string, string> = Object.fromEntries(SENTIMENT_STAGES.map((s) => [s.code, s.label]))

export function phaseName(code: unknown): string {
  if (!code) return '—'
  const key = String(code)
  // regime 快照给小写码（warm），行情情绪给大写码（WARM）；两种都要出中文，否则监控页会露出英文代码
  return PHASE[key] || PHASE[key.toUpperCase()] || key
}

const DIM_KEYS: Record<string, string[]> = {
  技术面: ['技术面', 'tech', 'technical'],
  消息面: ['消息面', 'news', 'message', 'intel'],
  资金面: ['资金面', 'capital', 'money', 'fund'],
  外围: ['外围', 'peripheral', 'overseas', 'external'],
}

/** 四维取值：兼容裸数字与 {score, comment} 对象两种回包（与 decision-desk dimScore 同口径）；
 *  别名键命中但取不出数时继续看后别名，不再提前判 null。 */
export function dimValue(dims: unknown, label: string): number | null {
  const keys = DIM_KEYS[label] || [label]
  for (const key of keys) {
    const value = pick(dims, key)
    if (value === undefined) continue
    const n = num(value)
    if (n !== null) return n
    if (value && typeof value === 'object') {
      const score = num((value as Record<string, unknown>).score)
      if (score !== null) return score
    }
  }
  return null
}

/** 四维评语（批次 A3）：dims 值为 {score, comment} 形态时取出评语；无评语回空串（调用方不显位，数据纪律）。 */
export function dimComment(dims: unknown, label: string): string {
  const keys = DIM_KEYS[label] || [label]
  for (const key of keys) {
    const value = pick(dims, key)
    if (value && typeof value === 'object') {
      const comment = (value as Record<string, unknown>).comment
      if (typeof comment === 'string' && comment.trim()) return comment.trim()
    }
  }
  return ''
}

const ORDER_STATUS: Record<string, string> = {
  new: '待报',
  pending: '待报',
  accepted: '已报',
  submitted: '已报',
  pending_confirm: '待人工确认',
  partial: '部成',
  cancelling: '撤单中',
  active: '执行中',
  completed: '已完成',
  failed: '失败',
  filled: '已成',
  cancelled: '已撤',
  canceled: '已撤',
  rejected: '已拒绝',
  expired: '已过期',
}

/** 委托方向中文。红涨绿跌由调用方加 .up / .down。 */
export function sideLabel(side: unknown): string {
  const key = String(side || '').toLowerCase()
  if (key === 'buy') return '买入'
  if (key === 'sell') return '卖出'
  if (key === 'dividend') return '除权入账'
  if (key === 'delist') return '摘牌结清'
  return key || '—'
}

export function orderStatusLabel(status: unknown): string {
  const key = String(status || '').toLowerCase()
  return ORDER_STATUS[key] || (key ? key : '—')
}

/** 只有未终态委托可以撤。 */
export function canCancelOrder(status: unknown): boolean {
  const key = String(status || '').toLowerCase()
  return key === 'new' || key === 'pending' || key === 'accepted' || key === 'submitted' || key === 'pending_confirm' || key === 'partial'
}

/* 与 backend/pkg/rules 五套内置模板的 Name 常量一一对应；新增模板要同步补这里，否则界面会露出英文代码。 */
const STRATEGY_LABEL: Record<string, string> = {
  first_board_weak2strong: '首板弱转强',
  pullback_dip: '强势回踩',
  leader_relay: '龙头连板接力',
  auction_strong: '竞价抢筹弱转强',
  volume_breakout: '放量突破平台',
}

/** 策略模板代码 → 中文。 */
export function strategyLabel(code: unknown): string {
  const key = String(code || '')
  if (!key) return '—'
  return STRATEGY_LABEL[key] || key
}

const MISS_LABEL: Record<string, string> = {
  held: '已持仓',
  cooldown: '冷却中',
  not_in_ai_top: '没进模型前 30',
  ai_invalid: '模型结果作废',
  below_threshold: '综合分低于 75',
  daily_cap: '当日买入已满 5 只',
  price_invalid: '价格不合法',
  killswitch: '急停中',
  after_cutoff: '已过 14:50',
  no_quote: '没有行情',
  miss_shape: '形态未命中',
  negative_news: '当日重大利空',
  veto_blocked: '硬排雷否决',
  stage_blocked: '情绪阶段不开新仓',
  overlay_blocked: '外盘风险关闭，不开新仓',
}

/** 漏斗漏选原因代码 → 中文。 */
export function missLabel(code: unknown): string {
  const key = String(code || '')
  if (!key) return '—'
  return MISS_LABEL[key] || key
}

const SIGNAL_STATUS: Record<string, string> = {
  pending: '待审核',
  risk_checking: '风控审核',
  approved: '已通过',
  rejected: '已拦截',
  executing: '执行中',
  done: '已有成交',
  closed: '已平仓',
  expired: '已过期',
  cancelled: '已取消',
  canceled: '已取消',
}

/** 信号状态机代码 → 中文。 */
export function signalStatusLabel(status: unknown): string {
  const key = String(status || '').toLowerCase()
  return SIGNAL_STATUS[key] || (key ? key : '—')
}

/** 有效期剩余的文字；已结束返回空串，由调用方改显「已过期」。
 *  now 必填（P2-10）：交易时刻语义一律吃 serverNow，禁本地钟默认值悄悄混入。 */
export function validRemainText(validUntil: unknown, now: number): string {
  if (!validUntil) return ''
  const ts = new Date(String(validUntil)).getTime()
  if (!Number.isFinite(ts)) return ''
  const ms = ts - now
  if (ms <= 0) return ''
  const minutes = Math.ceil(ms / 60000)
  if (minutes >= 60) return `剩 ${Math.floor(minutes / 60)} 时 ${minutes % 60} 分`
  return `剩 ${minutes} 分`
}

/** now 必填（P2-10）：同 validRemainText，判定基准一律 serverNow。 */
export function isValidExpired(validUntil: unknown, now: number): boolean {
  if (!validUntil) return false
  const ts = new Date(String(validUntil)).getTime()
  if (!Number.isFinite(ts)) return false
  return ts <= now
}

export function messageOf(error: unknown): string {
  if (!error) return ''
  const raw = error instanceof Error ? error.message : String(error)
  const status = (error as { status?: number })?.status
  if (status === 404) {
    const cleaned = raw.replace(/^not found:?\s*/i, '').trim()
    return cleaned && !/^not found$/i.test(raw) ? cleaned : '还没有这份记录'
  }
  if (status === 0) return raw || '无法连接 admin（2001）'
  const text = raw
    .replace(/^invalid:\s*/i, '')
    .replace(/^bad request:\s*/i, '')
    .replace(/^not found:?\s*/i, '')
    .trim()
  if (/rejected/i.test(text) && /撤/.test(text)) return '这笔委托已拒绝，不能再撤'
  if (/filled/i.test(text) && /撤/.test(text)) return '这笔委托已成交，不能再撤'
  if (/cancel/i.test(text) && /撤/.test(text)) return '这笔委托已撤销'
  return text || '请求失败'
}

export function chartTime(value: unknown, freq = '1d'): string | number | null {
  return toChartTime(value, freq)
}

/** 涨跌着色用的类名。红涨绿跌（A 股约定）由 CSS 令牌控制，这里只分方向。 */
export function pnlClass(value: unknown): 'up' | 'down' | '' {
  const t = toneOf(value)
  return t === 'flat' ? '' : t
}

/**
 * 方向判定的唯一出口（§五.1）：只给行情/金额/盈亏类数值用——正涨红、负跌绿、0 与空值平。
 * 比率、胜率、相关系数、质量分等非方向量禁止用它染色，直接写 'flat'。
 */
export function toneOf(value: unknown): 'up' | 'down' | 'flat' {
  const n = num(value)
  if (n === null || n === 0) return 'flat'
  return n > 0 ? 'up' : 'down'
}

/** 涨跌符号，配合 pnlClass 用。 */
export function pnlSign(value: unknown): '+' | '-' | '' {
  const n = num(value)
  if (n === null || n === 0) return ''
  return n > 0 ? '+' : '-'
}

const HOTWORD_LABEL: Record<string, string> = {
  earnings: '业绩公告 / 预告',
  buyback: '股份回购',
  holding_increase: '股东增持',
  holding_decrease: '股东减持',
  risk_relief: '风险解除',
  dividend: '分红派息',
  contract: '重大合同 / 中标',
  policy: '政策催化',
  ma: '并购重组',
  restructuring: '资产重组',
  research: '机构调研',
  rating: '评级上调',
  guidance: '业绩指引',
  unlock: '限售解禁',
  pledge: '股权质押',
  litigation: '涉诉 / 风险',
  suspension: '停复牌',
  limit_up: '涨停异动',
  capital: '主力资金',
  overseas: '外围联动',
  macro: '宏观数据',
}

/** 情报热词英文枚举 → 中文业务标签（避免页面裸显 earnings / holding_increase 等后端 raw key）。 */
export function hotWordLabel(target: unknown, type?: string): string {
  const raw = String(target || '').trim()
  if (!raw) return '—'
  if (type === 'stock') return raw
  const key = raw.toLowerCase()
  return HOTWORD_LABEL[key] || raw
}

const INTEL_KIND_LABEL: Record<string, string> = {
  announcement: '权威公告',
  news: '资讯快讯',
  flash: '实时电报',
  report: '机构研报',
  macro: '宏观外围',
  rumor: '市场传闻',
  social: '社区舆情',
  alert: '盘中异动',
  earnings: '业绩催化',
  policy: '政策催化',
  buyback: '回购增持',
}

/** 情报类型代码 → 中文聚类名。 */
export function intelKindLabel(kind: unknown): string {
  const raw = String(kind || '').trim()
  if (!raw) return '综合情报'
  const key = raw.toLowerCase()
  return INTEL_KIND_LABEL[key] || HOTWORD_LABEL[key] || raw
}

const DATAHUB_DOMAIN_LABEL: Record<string, string> = {
  security: '证券基础字典',
  daily_bar: '日线与复权',
  adj_factor: '复权因子',
  minute_bar: '分钟K线',
  snapshot: '实时盘口快照',
  quote: '实时行情盘口',
  limit_pool: '涨停梯队池',
  limit: '涨停池',
  money_flow: '资金流向',
  lhb: '龙虎榜',
  unlock: '限售解禁',
  block_trade: '大宗交易',
  margin: '融资融券',
  margin_mkt: '两融大盘',
  hsgt_top10: '北向十大成交',
  daily_basic: '每日市值与换手',
  sector: '板块与成分',
  sector_quote: '板块行情',
  finance: '财务数据',
  fundamental: '财务研报',
  flash: '7×24 快讯',
  news: '新闻资讯',
  announcement: '公司公告',
  report: '卖方研报',
  guba: '股吧舆情',
  overseas: '外围市场',
  macro: '宏观经济',
  hot_rank: '人气热榜',
  index: '指数快照',
}

/** DataHub 数据域枚举 → 中文业务名（覆盖全 25 域，避免源卡与工单裸显 announcement / block_trade / finance 等英文键）。 */
export function datahubDomainLabel(domain: unknown): string {
  const raw = String(domain || '').trim()
  if (!raw) return '—'
  const key = raw.toLowerCase()
  return DATAHUB_DOMAIN_LABEL[key] || raw
}
