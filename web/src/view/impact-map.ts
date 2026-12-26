/**
 * 影响面登记（业务深度方案第二期 N-09）：数据域 → 策略模板 → 页面区块。
 * 静态登记起步：哪个数据域断了，会让哪些选股模板失去输入、哪些页面区块显示缺失。
 * 新增模板或区块时在这里补一行；数据管线航道据此列出「现在断了什么、影响到哪」。
 */

export interface ImpactEntry {
  /** 数据域，与 datahub 的 domain 同一口径 */
  domain: string
  /** 依赖它的选股模板（策略代码） */
  templates: string[]
  /** 依赖它的页面区块（航道 · 区块） */
  blocks: string[]
  /** 智脑四维里依赖它的一维；没有为空串 */
  brain: string
}

const T = {
  w2s: 'first_board_weak2strong',
  dip: 'pullback_dip',
  relay: 'leader_relay',
  auction: 'auction_strong',
  breakout: 'volume_breakout',
}

export const IMPACT_MAP: ImpactEntry[] = [
  { domain: 'snapshot', templates: [T.w2s, T.dip, T.relay, T.auction, T.breakout], blocks: ['作战中枢 · 盘面温度', '作战中枢 · 执行舱报价', '个股全景 · 盘面', '自动交易与风控 · 条件单离触发'], brain: '技术面' },
  { domain: 'minute_bar', templates: [T.w2s, T.breakout], blocks: ['作战中枢 · 异动流', '自动交易与风控 · 模拟盘撮合与卖出条件', '复盘与绩效 · 交易日志与复盘回放'], brain: '技术面' },
  { domain: 'daily_bar', templates: [T.w2s, T.dip, T.auction, T.breakout], blocks: ['个股全景 · 日线与量比', '个股全景 · 监管风险偏离值', '复盘与绩效 · 交易日志'], brain: '技术面' },
  { domain: 'adj_factor', templates: [T.dip, T.breakout], blocks: ['个股全景 · 52 周高低'], brain: '' },
  { domain: 'limit_pool', templates: [T.w2s, T.relay], blocks: ['作战中枢 · 天梯与晋级率', '情报与追踪 · 涨停题材', '个股全景 · 封板'], brain: '' },
  { domain: 'sector', templates: [T.relay], blocks: ['作战中枢 · 主线板块', '情报与追踪 · 涨停题材'], brain: '' },
  { domain: 'sector_quote', templates: [T.relay], blocks: ['作战中枢 · 主线板块'], brain: '' },
  { domain: 'money_flow', templates: [], blocks: ['个股全景 · 资金'], brain: '资金面' },
  { domain: 'lhb', templates: [], blocks: ['情报与追踪 · 席位追踪'], brain: '资金面' },
  { domain: 'hsgt_top10', templates: [], blocks: ['个股全景 · 资金', '情报与追踪 · 席位追踪'], brain: '资金面' },
  { domain: 'daily_basic', templates: [], blocks: ['复盘与绩效 · 影子评分（中性化对照）'], brain: '' },
  { domain: 'block_trade', templates: [], blocks: ['个股全景 · 资金'], brain: '资金面' },
  { domain: 'margin', templates: [], blocks: ['个股全景 · 资金'], brain: '资金面' },
  { domain: 'margin_mkt', templates: [], blocks: ['作战中枢 · 盘面温度（融资余额）'], brain: '资金面' },
  { domain: 'unlock', templates: [], blocks: ['个股全景 · 监管风险'], brain: '消息面' },
  { domain: 'finance', templates: [], blocks: ['个股全景 · 基本面（财务排雷）'], brain: '' },
  { domain: 'report', templates: [], blocks: ['个股全景 · 基本面（研报预期）', '情报与追踪 · 情报流'], brain: '消息面' },
  { domain: 'announcement', templates: [], blocks: ['个股全景 · 公告', '个股全景 · 监管风险', '情报与追踪 · 情报流'], brain: '消息面' },
  { domain: 'news', templates: [], blocks: ['情报与追踪 · 情报流与热词'], brain: '消息面' },
  { domain: 'flash', templates: [], blocks: ['情报与追踪 · 情报流与热词', '情报与追踪 · 和我有关'], brain: '消息面' },
  { domain: 'guba', templates: [], blocks: ['情报与追踪 · 热词'], brain: '消息面' },
  { domain: 'hot_rank', templates: [], blocks: ['情报与追踪 · 热词'], brain: '' },
  { domain: 'overseas', templates: [], blocks: ['作战中枢 · 主线板块（外围冲击）'], brain: '外围联动' },
  { domain: 'macro', templates: [], blocks: ['智脑晨报'], brain: '外围联动' },
  // 字典是日频全量，源断开时已有字典照常可用，只是新股、改名、戴帽摘帽不再更新
  { domain: 'security', templates: [], blocks: ['全部页面的名称与 ST 标记（不再更新）', '个股全景 · 监管风险（风险警示）'], brain: '' },
]

const BY_DOMAIN = new Map(IMPACT_MAP.map((e) => [e.domain, e]))

export function impactOf(domain: string): ImpactEntry | null {
  return BY_DOMAIN.get(domain) ?? null
}

/** 一组断开的数据域合起来影响的模板、区块与智脑维度（去重，保持登记顺序）。 */
export function impactUnion(domains: string[]): { templates: string[]; blocks: string[]; brain: string[] } {
  const templates: string[] = []
  const blocks: string[] = []
  const brain: string[] = []
  const add = (list: string[], v: string) => v && !list.includes(v) && list.push(v)
  for (const d of domains) {
    const e = BY_DOMAIN.get(d)
    if (!e) continue
    e.templates.forEach((t) => add(templates, t))
    e.blocks.forEach((b) => add(blocks, b))
    add(brain, e.brain)
  }
  return { templates, blocks, brain }
}

/**
 * 找出「一个在线源都没有」的数据域：同一域有多个源时，只要有一个在线就不算断。
 * healthy 判断由调用方给（数据管线页按源状态算）。
 */
export function downDomains<T extends { domain?: string; kind: string; enabled: boolean }>(sources: T[], healthy: (s: T) => boolean): string[] {
  const state = new Map<string, boolean>()
  for (const s of sources) {
    if (!s.enabled) continue
    const d = s.domain || s.kind
    if (!d) continue
    state.set(d, (state.get(d) ?? false) || healthy(s))
  }
  return [...state.entries()].filter(([, ok]) => !ok).map(([d]) => d)
}
