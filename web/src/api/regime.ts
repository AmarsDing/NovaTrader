/**
 * 双轴市场状态机（内盘 5 态 + 外盘 GRAI Overlay 3 态）与龙虎榜四维席位画像 API。
 *
 * 严格遵循「没取到 ≠ 0」数据纪律：所有可能缺失的读数均保持 number | null，绝不用 0 伪造。
 * 上游路由：backend/app/market/internal/service/regime.go（经 admin gateway `/api/market/*` 转发）。
 */
import { request } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export type RegimeStage = 'ice' | 'recover' | 'warm' | 'hot' | 'fade'

export type OverlayState = 'normal' | 'risk_off' | 'crisis_shock'

export type LhbSeatTag = 'institution' | 'hot_money' | 'quant' | 'lasa'

export interface StructuralScissors {
  /** 沪深 300 - 中证 2000 涨跌幅剪刀差（小数比率）。 */
  csi300VsCsi2000: number | null
  /** 红利 vs 科创 50 剪刀差（小数比率）。 */
  dividendVsStar: number | null
  /** 前三板块成交凝聚度 / HHI（0..1）。 */
  top3SectorHhi: number | null
  /** 宽基 ETF 异常放量托底倍数（当日量 / 5 日均量）。 */
  broadEtfVolSupport: number | null
}

export interface CrossAssetAlert {
  code: string
  title: string
  severity: 'warn' | 'critical' | string
  implication: string
  evidence: Record<string, number | null>
}

export interface RegimeSnapshot {
  asOf: string
  stage: RegimeStage | ''
  hmmProbs: Record<string, number | null>
  limitUpCnt: number | null
  brokenRate: number | null
  prevLimitPremium: number | null
  maxStreak: number | null
  turnoverCrowdP90: number | null
  overlayState: OverlayState | ''
  graiZscore: number | null
  cnOffshoreZscore: number | null
  styleScissors: number | null
  structuralScissors: StructuralScissors
  graiBuckets: Record<string, number | null>
  crossAssetAlerts: CrossAssetAlert[]
  suggestedMaxPos: number | null
}

export interface RegimeLatestResponse {
  found: boolean
  snapshot: RegimeSnapshot | null
}

export interface RegimeHistoryQuery {
  from?: string
  to?: string
  days?: number
  limit?: number
}

export interface RegimeHistoryResponse {
  count: number
  items: RegimeSnapshot[]
}

export interface LhbSeatProfile {
  seatName: string
  seatTag: LhbSeatTag | string
  winRateT1: number | null
  avgPremiumT1: number | null
  sampleCnt: number | null
  updatedAt: string
}

export interface LhbSeatProfileList {
  count: number
  items: LhbSeatProfile[]
}

const VALID_STAGES = new Set<string>(['ice', 'recover', 'warm', 'hot', 'fade'])
const VALID_OVERLAYS = new Set<string>(['normal', 'risk_off', 'crisis_shock'])

function asRecord(v: unknown): RawRecord {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as RawRecord) : {}
}

function normalizeNumMap(v: unknown): Record<string, number | null> {
  const rec = asRecord(v)
  const out: Record<string, number | null> = {}
  for (const [k, val] of Object.entries(rec)) {
    out[k] = num(val)
  }
  return out
}

function normalizeStage(raw: unknown): RegimeStage | '' {
  const s = String(raw ?? '').trim().toLowerCase()
  return VALID_STAGES.has(s) ? (s as RegimeStage) : ''
}

function normalizeOverlay(raw: unknown): OverlayState | '' {
  const s = String(raw ?? '').trim().toLowerCase()
  return VALID_OVERLAYS.has(s) ? (s as OverlayState) : ''
}

function normalizeScissors(raw: unknown): StructuralScissors {
  const rec = asRecord(raw)
  return {
    csi300VsCsi2000: num(pick(rec, 'csi300VsCsi2000', 'csi300_vs_csi2000')),
    dividendVsStar: num(pick(rec, 'dividendVsStar', 'dividend_vs_star')),
    top3SectorHhi: num(pick(rec, 'top3SectorHhi', 'top3_sector_hhi')),
    broadEtfVolSupport: num(pick(rec, 'broadEtfVolSupport', 'broad_etf_vol_support')),
  }
}

function normalizeCrossAssetAlert(raw: RawRecord): CrossAssetAlert {
  return {
    code: pick<string>(raw, 'code') || '',
    title: pick<string>(raw, 'title') || '',
    severity: pick<string>(raw, 'severity') || 'warn',
    implication: pick<string>(raw, 'implication') || '',
    evidence: normalizeNumMap(raw.evidence),
  }
}

/** 归一化双轴市场状态快照（供 REST API 与 WS 实时推送共用）。 */
export function normalizeRegimeSnapshot(raw: unknown): RegimeSnapshot {
  const rec = asRecord(raw)
  return {
    asOf: pick<string>(rec, 'asOf', 'as_of') || '',
    stage: normalizeStage(pick(rec, 'stage')),
    hmmProbs: normalizeNumMap(rec.hmmProbs ?? rec.hmm_probs),
    limitUpCnt: num(pick(rec, 'limitUpCnt', 'limit_up_cnt')),
    brokenRate: num(pick(rec, 'brokenRate', 'broken_rate')),
    prevLimitPremium: num(pick(rec, 'prevLimitPremium', 'prev_limit_premium')),
    maxStreak: num(pick(rec, 'maxStreak', 'max_streak')),
    turnoverCrowdP90: num(pick(rec, 'turnoverCrowdP90', 'turnover_crowd_p90')),
    overlayState: normalizeOverlay(pick(rec, 'overlayState', 'overlay_state')),
    graiZscore: num(pick(rec, 'graiZscore', 'grai_zscore')),
    cnOffshoreZscore: num(pick(rec, 'cnOffshoreZscore', 'cn_offshore_zscore')),
    styleScissors: num(pick(rec, 'styleScissors', 'style_scissors')),
    structuralScissors: normalizeScissors(rec.structuralScissors ?? rec.structural_scissors),
    graiBuckets: normalizeNumMap(rec.graiBuckets ?? rec.grai_buckets),
    crossAssetAlerts: asList<RawRecord>(rec, 'crossAssetAlerts', 'cross_asset_alerts').map(normalizeCrossAssetAlert),
    suggestedMaxPos: num(pick(rec, 'suggestedMaxPos', 'suggested_max_pos')),
  }
}

/** 获取最新双轴市场状态快照；库与实时引擎均无数据时 found=false, snapshot=null。 */
export async function getLatestRegime(): Promise<RegimeLatestResponse> {
  const data = asRecord(await request('/api/market/regime/latest'))
  const found = Boolean(data.found)
  const snapRaw = data.snapshot
  if (!found || !snapRaw || typeof snapRaw !== 'object') {
    return { found: false, snapshot: null }
  }
  return {
    found: true,
    snapshot: normalizeRegimeSnapshot(snapRaw),
  }
}

/** 获取双轴市场状态历史序列。 */
export async function getRegimeHistory(query: RegimeHistoryQuery = {}): Promise<RegimeHistoryResponse> {
  const data = asRecord(
    await request('/api/market/regime/history', {
      query: {
        from: query.from || undefined,
        to: query.to || undefined,
        days: query.days,
        limit: query.limit,
      },
    }),
  )
  const items = asList<RawRecord>(data, 'items').map(normalizeRegimeSnapshot)
  return {
    count: num(pick(data, 'count')) ?? items.length,
    items,
  }
}

/** 获取龙虎榜四维席位画像列表（institution / hot_money / quant / lasa）。 */
export async function listLhbSeatProfiles(opts: { tag?: LhbSeatTag | ''; limit?: number } = {}): Promise<LhbSeatProfileList> {
  const data = asRecord(
    await request('/api/market/lhb/seats', {
      query: {
        tag: opts.tag || undefined,
        limit: opts.limit,
      },
    }),
  )
  const items: LhbSeatProfile[] = asList<RawRecord>(data, 'items').map((row) => ({
    seatName: pick<string>(row, 'seatName', 'seat_name') || '',
    seatTag: pick<string>(row, 'seatTag', 'seat_tag') || '',
    winRateT1: num(pick(row, 'winRateT1', 'win_rate_t1')),
    avgPremiumT1: num(pick(row, 'avgPremiumT1', 'avg_premium_t1')),
    sampleCnt: num(pick(row, 'sampleCnt', 'sample_cnt')),
    updatedAt: pick<string>(row, 'updatedAt', 'updated_at') || '',
  }))
  return {
    count: num(pick(data, 'count')) ?? items.length,
    items,
  }
}
