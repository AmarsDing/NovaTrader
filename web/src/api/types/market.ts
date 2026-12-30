/** M02 行情与因子。经 admin 代理 /api/market/*。 */

export interface Bar {
  /** 原始时刻串；展示用 chartTime/format* 归一化。 */
  time: string
  open: number | null
  high: number | null
  low: number | null
  close: number | null
  volume: number | null
  amount?: number | null
  adjFactor?: number | null
}

export interface IndicatorPoint {
  time: string
  values: Record<string, number | null>
}

export type Adjust = 'NONE' | 'QFQ' | 'HFQ'

export interface Sentiment {
  tradeDate: string
  asOf: string
  upCount: number | null
  downCount: number | null
  brokenCount: number | null
  brokenRate: number | null
  maxHeight: number | null
  profitEffect: number | null
  advance: number | null
  decline: number | null
  flat: number | null
  amount: number | null
  /** ICE / RECOVER / WARM / HOT / FADE */
  phase: string
  /** 风险等级 0–3（M02 §6）。 */
  riskLevel: number | null
  scoreCoef: number | null
  positionScale: number | null
  stale: boolean
}

export interface LimitBoard {
  symbol: string
  tradeDate: string
  /** UP / DOWN */
  direction: string
  /** SEALED / BROKEN */
  status: string
  limitPrice: number | null
  firstSealAt: string
  lastSealAt: string
  /** 当日最后一次真实开板时刻；未采集时缺省（不拿 asOf 冒充）。 */
  lastBreakAt?: string
  openCount: number | null
  sealAmount: number | null
  consecutive: number | null
  asOf: string
}

export interface SectorHeat {
  sectorCode: string
  name: string
  rank: number | null
  heat: number | null
  avgPct: number | null
  upLimitCount: number | null
  advanceRatio: number | null
  amount: number | null
  memberCount: number | null
  leaderSymbol: string
  leaderReason: string
  overseasImpulse: number | null
  asOf: string
}

/* ---------- 以下为归一化后的展示态 DTO（组件只见这些） ---------- */

/** getIndicators 返回的扁平指标点。 */
export interface MarketIndicator {
  time: string
  vwap?: number | null
  boll_upper?: number | null
  boll_mid?: number | null
  boll_lower?: number | null
  ma5: number | null
  ma10: number | null
  ma20: number | null
  dif: number | null
  dea: number | null
  macd: number | null
  rsi6: number | null
}

/** getSentiment 归一化结果。 */
export interface SentimentView {
  phase: string
  positionScale: number | null
  up: number | null
  down: number | null
  brokenRate: number | null
  stale: boolean
  asOf: string
}

/** listSectors 归一化结果。 */
export interface SectorRow {
  code: string
  name: string
  rank: number | null
  heat: number | null
  avgPct: number | null
  overseas: number | null
  leader: string
  /* 批次 A9：板块全景补全（proto SectorHeat 早已下发，归一曾丢弃）。
     advanceRatio 是份额口径（backend pkg/market/sector.go：上涨家数/memberCount），渲染走 ratioPct；
     amount 单位元（渲染走 compactAmount）。 */
  upLimitCount: number | null
  advanceRatio: number | null
  amount: number | null
  memberCount: number | null
  leaderReason: string
  /** 中军（E-02）：上涨成员里成交额最大、且不是龙头的一只；没有为空串 */
  core: string
  /** 连续几个交易日收盘排进热度前 10（含当日）；读历史失败为 null */
  topStreak: number | null
  /** 历史读到了头，实际天数可能更长（显示为「N+」） */
  topStreakCapped: boolean
  asOf: string
}

export interface FactorRow {
  symbol: string
  asOf: string
  /** close / intraday / auction / capital */
  kind: string
  values: Record<string, number | null>
  stale: boolean
}
