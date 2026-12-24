/**
 * 自动交易与风控页的纯计算（业务深度方案 + Wave 2 机构级压力测试与尾部风险）：
 * - 情景测试：支持多机制压力模拟（常规 -3%、急跌 -5%、自定义 -1%~-15%、T+1 锁仓连跌停、R17 流动性踩踏），
 *   含在途买单与 L2 条件单 What-if 开关、单票 T+1 冻结二日尾部损失 ((1 - limitPct)^2 - 1) 与边际风险贡献；
 * - 组合尾部风险：Acerbi-Tasche 经验 VaR/CVaR（95%/99%）与已核验年化波参数 VaR/CVaR + HHI 集中度；
 * - PB3 严重异动停牌空间（10日+100% / 30日+200%）防崩解析器；
 * - 待执行买单与 L2 条件单合并仓位估算、拒单按规则聚合、准入证据最近 N 日、条件单距触发距离。
 * 价格单位元，比例为小数。严守「没取到 ≠ 0」：缺价格/缺收益/缺波动率一律返回 null。
 */
import type { AdmissionDay } from '@/api/admission'
import type { ConditionalPlan } from '@/api/automation'
import type { PlaybookPosture } from '@/api/deep'
import type { RejectRecordItem, RiskLimitItem } from '@/api/risk'
import type { Position } from '@/api/types/trade'
import { limitRatio } from '@/utils/ashare-lot'

/* ── 情景压力测试 ─────────────────────────────────────────────────────── */

export type StressRegime = 'normal_3' | 'crash_5' | 'custom' | 't1_double_limit' | 'r17_stampede'

export interface StressOptions {
  /** 激活情景机制，默认 normal_3 */
  regime?: StressRegime
  /** 自定义跌幅（正小数，0.01~0.15 表示 -1%~-15%），默认 0.03 */
  shockPct?: number
  /** 是否计入在途买单与 L2 条件单（按新增 T+1 锁仓计入尾部风险） */
  includePending?: boolean
  /** 在途买单 + L2 sim_auto 买方条件单合计名义金额（元） */
  pendingNotional?: number
  /** 在途买单 + L2 条件单笔数 */
  pendingCount?: number
}

export interface ScenarioRow {
  key: string
  label: string
  /** 亏损金额（正数表示亏；有持仓但全部缺现价时为 null，严守 没取到 ≠ 0） */
  loss: number | null
  /** 占权益 */
  lossPct: number | null
  /** 会顶到当日亏损熔断 */
  breach: boolean
}

export interface ExposureRow {
  symbol: string
  value: number | null
  weight: number | null
  quantity: number | null
  available: number | null
  /** T+1 冻结（今天买的，明天才能卖） */
  frozen: number | null
  /** 跌停一次的亏损 */
  limitDownLoss: number | null
  limitPct: number
  /** T+1 冻结股数连续两日跌停尾部损失幅度 1 - (1 - limitPct)^2（即 -((1 - limitPct)^2 - 1)） */
  t1TailRate: number
  /** T+1 冻结股数二日连跌停尾部亏损金额（元）；无价格或冻结数未知时为 null */
  frozenTailLoss: number | null
  /** 组合两日情景（可卖首日跌停 + T+1 冻结连续两日跌停）总亏损（元） */
  t1CombinedLoss: number | null
  /** 当前所选压力机制下的估算亏损（元） */
  activeLoss: number | null
  /** 当前所选压力机制下对总亏损的边际贡献占比 */
  activeShare: number | null
}

export interface StressView {
  rows: ScenarioRow[]
  /** 扩展情景：T+1 锁仓连跌停 */
  t1TailRow: ScenarioRow
  /** 扩展情景：R17 流动性踩踏 */
  r17StampedeRow: ScenarioRow
  /** 当前交互控件选中的压力机制评估结果 */
  activeRow: ScenarioRow
  regime: StressRegime
  shockPct: number
  includePending: boolean
  pendingNotional: number
  pendingCount: number
  exposures: ExposureRow[]
  marketValue: number
  /** 已计价持仓市值 +（若启用）在途买单金额 */
  stressedExposure: number
  /** 成功取到有效价格的持仓只数 */
  pricedCount: number
  /** 组合市值 HHI 集中度（Σ(v_i / V)^2），无有效计价持仓时为 null */
  hhi: number | null
  /** T+1 冻结市值合计（元），无有效计价时为 null */
  frozenValue: number | null
  /** 至少一只持仓缺价格，汇总值偏小 */
  partial: boolean
}

function clampShock(raw: number | undefined): number {
  if (raw == null || !Number.isFinite(raw)) return 0.03
  return Math.max(0.01, Math.min(0.15, Math.abs(raw)))
}

export function buildStress(
  positions: Position[],
  equity: number | null,
  dailyLossLimit: number | null,
  options: StressOptions = {},
): StressView {
  const regime: StressRegime = options.regime ?? 'normal_3'
  const shockPct = clampShock(
    regime === 'normal_3' ? 0.03 : regime === 'crash_5' ? 0.05 : (options.shockPct ?? 0.03),
  )
  const includePending = Boolean(options.includePending)
  const pendingNotional =
    includePending && options.pendingNotional != null && Number.isFinite(options.pendingNotional) && options.pendingNotional > 0
      ? options.pendingNotional
      : 0
  const pendingCount =
    includePending && options.pendingCount != null && Number.isFinite(options.pendingCount) && options.pendingCount > 0
      ? Math.round(options.pendingCount)
      : 0

  let marketValue = 0
  let pricedCount = 0
  let partial = false
  let frozenValueAcc = 0
  let frozenKnownCount = 0

  const rawExposures = positions.map((p) => {
    const validPrice = p.lastPrice != null && Number.isFinite(p.lastPrice) && p.lastPrice > 0
    const validQty = p.quantity != null && Number.isFinite(p.quantity) && p.quantity >= 0
    const value = validPrice && validQty ? p.lastPrice! * p.quantity! : null
    if (value == null) {
      partial = true
    } else {
      marketValue += value
      pricedCount++
    }

    const lim = limitRatio(p.symbol)
    const t1TailRate = 1 - (1 - lim) * (1 - lim)
    const frozen =
      p.quantity != null && p.available != null && Number.isFinite(p.quantity) && Number.isFinite(p.available)
        ? Math.max(0, p.quantity - p.available)
        : null
    const avail = p.available != null && Number.isFinite(p.available) ? Math.max(0, p.available) : null

    const limitDownLoss = value != null ? value * lim : null
    const frozenVal = validPrice && frozen != null ? frozen * p.lastPrice! : null
    if (frozenVal != null) {
      frozenValueAcc += frozenVal
      frozenKnownCount++
    }
    const frozenTailLoss = frozenVal != null ? frozenVal * t1TailRate : null
    const t1CombinedLoss =
      validPrice && avail != null && frozen != null
        ? avail * p.lastPrice! * lim + frozen * p.lastPrice! * t1TailRate
        : limitDownLoss

    const stampedeRate = Math.min(0.95, Math.max(lim * 1.15, frozen && frozen > 0 ? t1TailRate : 0))
    const stampedeLoss = value != null ? value * stampedeRate : null

    let activeLoss: number | null = null
    if (value != null) {
      if (regime === 't1_double_limit') activeLoss = t1CombinedLoss
      else if (regime === 'r17_stampede') activeLoss = stampedeLoss
      else activeLoss = value * shockPct
    }

    return {
      symbol: p.symbol,
      value,
      weight: value != null && equity != null && equity > 0 ? value / equity : null,
      quantity: p.quantity,
      available: p.available,
      frozen,
      limitDownLoss,
      limitPct: lim,
      t1TailRate,
      frozenTailLoss,
      t1CombinedLoss,
      stampedeLoss,
      activeLoss,
    }
  })

  // 没取到 ≠ 0：当存在持仓但没有任何一只取到有效现价（且无在途纳入）时，汇总损失必须为 null
  const allUnpriced = positions.length > 0 && pricedCount === 0
  const hasAnyExposure = pricedCount > 0 || pendingNotional > 0
  const stressedExposure = marketValue + pendingNotional

  const limitLossBase = rawExposures.reduce((s, e) => s + (e.limitDownLoss ?? 0), 0)
  const t1TailBase = rawExposures.reduce((s, e) => s + (e.t1CombinedLoss ?? 0), 0)
  const stampedeBase = rawExposures.reduce((s, e) => s + (e.stampedeLoss ?? 0), 0)

  // 在途新买单按主板 10% 跌停计入（当日买入 T+1 冻结 -> 连跌停 1 - 0.9^2 = 19%；R17 踩踏按 12%）
  const pendingLimitLoss = pendingNotional * 0.1
  const pendingT1TailLoss = pendingNotional * (1 - 0.9 * 0.9)
  const pendingStampedeLoss = pendingNotional * 0.12

  const mk = (key: string, label: string, rawLoss: number): ScenarioRow => {
    if (allUnpriced && pendingNotional === 0) {
      return { key, label, loss: null, lossPct: null, breach: false }
    }
    const loss = hasAnyExposure ? rawLoss : 0
    const lossPct = equity != null && equity > 0 ? loss / equity : null
    return {
      key,
      label,
      loss,
      lossPct,
      breach: lossPct != null && dailyLossLimit != null && dailyLossLimit > 0 && lossPct >= dailyLossLimit,
    }
  }

  const d3Row = mk('d3', '整体跌 3%', stressedExposure * 0.03)
  const d5Row = mk('d5', '整体跌 5%', stressedExposure * 0.05)
  const limitRow = mk('limit', '全部跌停', limitLossBase + pendingLimitLoss)
  const t1TailRow = mk('t1_tail', 'T+1 锁仓连跌停', t1TailBase + pendingT1TailLoss)
  const r17StampedeRow = mk('r17_stampede', 'R17 流动性踩踏', stampedeBase + pendingStampedeLoss)

  let activeRow: ScenarioRow
  if (regime === 'normal_3') activeRow = d3Row
  else if (regime === 'crash_5') activeRow = d5Row
  else if (regime === 't1_double_limit') activeRow = t1TailRow
  else if (regime === 'r17_stampede') activeRow = r17StampedeRow
  else activeRow = mk('custom', `自定义冲击 −${(shockPct * 100).toFixed(1)}%`, stressedExposure * shockPct)

  const denomForShare = activeRow.loss != null && activeRow.loss > 0 ? activeRow.loss : null
  const exposures: ExposureRow[] = rawExposures
    .map((e) => ({
      symbol: e.symbol,
      value: e.value,
      weight: e.weight,
      quantity: e.quantity,
      available: e.available,
      frozen: e.frozen,
      limitDownLoss: e.limitDownLoss,
      limitPct: e.limitPct,
      t1TailRate: e.t1TailRate,
      frozenTailLoss: e.frozenTailLoss,
      t1CombinedLoss: e.t1CombinedLoss,
      activeLoss: e.activeLoss,
      activeShare: e.activeLoss != null && denomForShare != null ? e.activeLoss / denomForShare : null,
    }))
    .sort((a, b) => (b.value ?? -1) - (a.value ?? -1))

  let hhi: number | null = null
  if (pricedCount > 0 && marketValue > 0) {
    let sumSq = 0
    for (const e of exposures) {
      if (e.value != null && e.value > 0) {
        const share = e.value / marketValue
        sumSq += share * share
      }
    }
    hhi = sumSq
  }

  return {
    rows: [d3Row, d5Row, limitRow],
    t1TailRow,
    r17StampedeRow,
    activeRow,
    regime,
    shockPct,
    includePending,
    pendingNotional,
    pendingCount,
    exposures,
    marketValue,
    stressedExposure,
    pricedCount,
    hhi,
    frozenValue: frozenKnownCount > 0 ? frozenValueAcc : null,
    partial,
  }
}

/* ── 组合 VaR / CVaR (95% / 99%) 与 HHI 集中度 ─────────────────────────── */

export interface PortfolioTailRisk {
  method: 'empirical' | 'parametric' | 'unavailable'
  /** 日度 95% VaR（占权益正小数，未核对时 null） */
  var95: number | null
  /** 日度 95% Expected Shortfall / CVaR（占权益正小数，未核对时 null） */
  cvar95: number | null
  /** 日度 99% VaR（占权益正小数，未核对时 null） */
  var99: number | null
  /** 日度 99% Expected Shortfall / CVaR（占权益正小数，未核对时 null） */
  cvar99: number | null
  /** 组合市值 HHI 集中度 (0..1]，未核对或空仓时 null */
  hhi: number | null
  /** 有效持仓数 1 / HHI */
  effectiveN: number | null
  /** 95% VaR 相对 R15 日亏损熔断线的占用率 */
  r15Util95: number | null
  /** 99% CVaR 相对 R15 日亏损熔断线的占用率 */
  r15UtilCvar99: number | null
  /** 95% VaR 或 95% CVaR 超过 R15 熔断线 */
  breachR15: boolean
}

export interface TailRiskOptions {
  /** 历史日收益率序列（小数，如 -0.021 表示跌 2.1%）；≥10 条时走 Acerbi-Tasche 经验尾部计算 */
  dailyReturns?: number[]
  /** 已核验组合年化波动率（小数，如 0.16 表示 16%）；无收益序列时按实际总敞口换算日度参数 VaR/CVaR */
  annualVol?: number | null
}

/** Acerbi-Tasche 经验 VaR / CVaR（严格对齐 backend/pkg/backtest/metrics.go） */
function empiricalTail(returns: number[], alpha: number): { varLoss: number; cvarLoss: number } {
  const sorted = [...returns].sort((a, b) => a - b)
  const n = sorted.length
  const k = Math.max(1, Math.floor(alpha * n))
  const varLoss = Math.max(0, -sorted[k - 1]!)
  let tailSum = 0
  for (let i = 0; i < k; i++) {
    tailSum += sorted[i]!
  }
  const cvarLoss = Math.max(0, -(tailSum / k))
  return { varLoss, cvarLoss }
}

export function computePortfolioTailRisk(
  positions: Position[],
  equity: number | null,
  dailyLossLimit: number | null,
  options: TailRiskOptions = {},
): PortfolioTailRisk {
  let marketValue = 0
  let pricedCount = 0
  const values: number[] = []
  for (const p of positions) {
    if (p.lastPrice != null && p.lastPrice > 0 && p.quantity != null && p.quantity > 0) {
      const v = p.lastPrice * p.quantity
      marketValue += v
      pricedCount++
      values.push(v)
    }
  }

  let hhi: number | null = null
  let effectiveN: number | null = null
  if (pricedCount > 0 && marketValue > 0) {
    let sumSq = 0
    for (const v of values) {
      const w = v / marketValue
      sumSq += w * w
    }
    hhi = sumSq
    effectiveN = sumSq > 0 ? 1 / sumSq : null
  }

  const validReturns = (options.dailyReturns ?? []).filter((x) => Number.isFinite(x))
  let method: PortfolioTailRisk['method'] = 'unavailable'
  let var95: number | null = null
  let cvar95: number | null = null
  let var99: number | null = null
  let cvar99: number | null = null

  if (validReturns.length >= 10) {
    const t95 = empiricalTail(validReturns, 0.05)
    const t99 = empiricalTail(validReturns, 0.01)
    method = 'empirical'
    var95 = t95.varLoss
    cvar95 = t95.cvarLoss
    var99 = t99.varLoss
    cvar99 = t99.cvarLoss
  } else if (
    options.annualVol != null &&
    Number.isFinite(options.annualVol) &&
    options.annualVol > 0 &&
    pricedCount > 0 &&
    equity != null &&
    equity > 0
  ) {
    const grossExposure = marketValue / equity
    const dailySigma = (options.annualVol / Math.sqrt(252)) * grossExposure
    method = 'parametric'
    var95 = 1.64485 * dailySigma
    cvar95 = 2.06271 * dailySigma
    var99 = 2.32635 * dailySigma
    cvar99 = 2.66521 * dailySigma
  }

  const r15Ok = dailyLossLimit != null && Number.isFinite(dailyLossLimit) && dailyLossLimit > 0
  const r15Util95 = var95 != null && r15Ok ? var95 / dailyLossLimit! : null
  const r15UtilCvar99 = cvar99 != null && r15Ok ? cvar99 / dailyLossLimit! : null
  const breachR15 =
    r15Ok && ((var95 != null && var95 >= dailyLossLimit!) || (cvar95 != null && cvar95 >= dailyLossLimit!))

  return {
    method,
    var95,
    cvar95,
    var99,
    cvar99,
    hhi,
    effectiveN,
    r15Util95,
    r15UtilCvar99,
    breachR15,
  }
}

/* ── PB3 严重异动停牌空间防崩解析 ─────────────────────────────────────── */

export interface SevereAnomalyHeadroomView {
  symbol: string
  cumReturn10dPct: number | null
  cumReturn30dPct: number | null
  regNextUpHeadroomPct: number | null
  trimShares: number | null
  status: 'triggered' | 'armed' | 'safe' | 'unverified'
}

function asFiniteNum(raw: unknown): number | null {
  if (raw == null || raw === '') return null
  const n = Number(raw)
  return Number.isFinite(n) ? n : null
}

/**
 * 从 PlaybookPosture 防御性读取 PB3 单票严重异动停牌空间（兼容 camelCase 与 snake_case）。
 * 严守「没取到 ≠ 0」：缺项保持 null。
 */
export function extractPb3Headroom(posture: PlaybookPosture | null | undefined): SevereAnomalyHeadroomView[] {
  if (!posture || typeof posture !== 'object') return []
  const rec = posture as unknown as Record<string, unknown>
  let rawList = rec.severeAnomalyHeadroom ?? rec.severe_anomaly_headroom
  if (!Array.isArray(rawList) || !rawList.length) {
    const pb3 = (posture.playbooks ?? []).find(
      (p) => p.id === 'Playbook3_SevereAnomalyTrim' || (p.code || '').toUpperCase() === 'PB3',
    ) as unknown as Record<string, unknown> | undefined
    rawList = pb3?.severeAnomalyHeadroom ?? pb3?.severe_anomaly_headroom
  }
  if (!Array.isArray(rawList)) return []

  const out: SevereAnomalyHeadroomView[] = []
  for (const item of rawList) {
    if (!item || typeof item !== 'object') continue
    const r = item as Record<string, unknown>
    const symbol = typeof r.symbol === 'string' ? r.symbol.trim() : ''
    if (!symbol) continue
    const cum10 = asFiniteNum(r.cumReturn10dPct ?? r.cumReturn10DPct ?? r.cum_return_10d_pct)
    const cum30 = asFiniteNum(r.cumReturn30dPct ?? r.cumReturn30DPct ?? r.cum_return_30d_pct)
    const headroom = asFiniteNum(r.regNextUpHeadroomPct ?? r.reg_next_up_headroom_pct)
    const trim = asFiniteNum(r.trimShares ?? r.trim_shares)
    const rawStatus = typeof r.status === 'string' ? r.status.toLowerCase() : ''

    let status: SevereAnomalyHeadroomView['status'] = 'unverified'
    if (rawStatus === 'triggered' || rawStatus === 'armed' || rawStatus === 'safe' || rawStatus === 'unverified') {
      status = rawStatus
    } else if (headroom != null) {
      if (headroom < 4) status = 'triggered'
      else if (headroom < 8) status = 'armed'
      else status = 'safe'
    }

    out.push({
      symbol,
      cumReturn10dPct: cum10,
      cumReturn30dPct: cum30,
      regNextUpHeadroomPct: headroom,
      trimShares: trim != null && trim > 0 ? Math.round(trim) : trim === 0 ? 0 : null,
      status,
    })
  }

  return out.sort((a, b) => {
    const ah = a.regNextUpHeadroomPct ?? Number.POSITIVE_INFINITY
    const bh = b.regNextUpHeadroomPct ?? Number.POSITIVE_INFINITY
    return ah - bh || a.symbol.localeCompare(b.symbol)
  })
}

/* ── 待执行买单与 L2 条件单仓位估算 ───────────────────────────────────── */

export interface PendingExposure {
  count: number
  /** 待执行买单按建议仓位或条件单限额折算的金额 */
  addValue: number
  /** 当前总仓用量（元，风控口径） */
  used: number | null
  limit: number | null
  after: number | null
  ratioAfter: number | null
  /** 有买单没有建议仓位或名义金额，估算偏小 */
  partial: boolean
}

export function pendingExposure(
  pending: { side: string; positionPct?: number | null; notional?: number | null }[],
  equity: number | null,
  totalLimit: RiskLimitItem | undefined,
): PendingExposure {
  const buys = pending.filter((p) => p.side === 'buy')
  let partial = false
  let addValue = 0
  for (const p of buys) {
    if (p.notional != null && Number.isFinite(p.notional) && p.notional > 0) {
      addValue += p.notional
    } else if (p.positionPct != null && Number.isFinite(p.positionPct)) {
      if (equity != null) addValue += p.positionPct * equity
    } else {
      partial = true
    }
  }
  const used = totalLimit && totalLimit.used >= 0 ? totalLimit.used : null
  const limit = totalLimit && totalLimit.limit > 0 ? totalLimit.limit : null
  const after = used != null ? used + addValue : null
  return { count: buys.length, addValue, used, limit, after, ratioAfter: after != null && limit != null ? after / limit : null, partial }
}

/* ── 拒单按规则聚合 ───────────────────────────────────────────────────── */

export interface RuleRejects {
  rule: string
  name: string
  count: number
  lastAt: string
  symbols: string[]
}

export function groupRejects(items: RejectRecordItem[]): RuleRejects[] {
  const m = new Map<string, RuleRejects>()
  for (const it of items) {
    const key = it.rule || '—'
    const g = m.get(key) ?? { rule: key, name: it.ruleName || key, count: 0, lastAt: '', symbols: [] }
    g.count++
    if (!g.lastAt || it.createdAt > g.lastAt) g.lastAt = it.createdAt
    if (it.symbol && !g.symbols.includes(it.symbol)) g.symbols.push(it.symbol)
    m.set(key, g)
  }
  return [...m.values()].sort((a, b) => b.count - a.count || a.rule.localeCompare(b.rule))
}

/* ── 准入证据 ─────────────────────────────────────────────────────────── */

export interface AdmissionDot {
  day: string
  status: AdmissionDay['status']
  /** 鼠标悬停说明：健康时段 / 应有时段、缺失与异常、主要原因 */
  hint: string
}

export function admissionDots(days: AdmissionDay[], take = 20): AdmissionDot[] {
  return [...days]
    .sort((a, b) => a.trading_day.localeCompare(b.trading_day))
    .slice(-take)
    .map((d) => {
      const reasons = Object.entries(d.reasons || {})
        .sort((a, b) => b[1] - a[1])
        .slice(0, 2)
        .map(([k, v]) => `${k}×${v}`)
      return {
        day: d.trading_day,
        status: d.status,
        hint: `${d.trading_day}：健康 ${d.healthy_slots}/${d.required_slots} 个时段，缺失 ${d.missing_slots}、异常 ${d.unhealthy_slots}${d.closing_proof ? '，有收盘证明' : '，缺收盘证明'}${reasons.length ? `；${reasons.join('、')}` : ''}`,
      }
    })
}

/* ── 条件单距离 ───────────────────────────────────────────────────────── */

export interface PlanDistance {
  last: number | null
  /** 现价已在入场区间内 */
  inZone: boolean
  /** 到入场区间最近一端的距离（相对现价，正数表示还要涨，负数表示还要跌） */
  toEntry: number | null
  /** 现价距止损（相对现价） */
  toStop: number | null
  /** 已过有效期 */
  expired: boolean
}

export function planDistance(plan: ConditionalPlan, last: number | null, now = Date.now()): PlanDistance {
  const expired = !!plan.valid_until && Date.parse(plan.valid_until) < now
  if (last == null || !(last > 0)) return { last: null, inZone: false, toEntry: null, toStop: null, expired }
  const lo = plan.entry_low > 0 ? plan.entry_low : null
  const hi = plan.entry_high > 0 ? plan.entry_high : null
  let toEntry: number | null = null
  let inZone = false
  if (lo != null && hi != null) {
    if (last >= lo && last <= hi) inZone = true
    else toEntry = last < lo ? lo / last - 1 : hi / last - 1
  }
  return {
    last,
    inZone,
    toEntry,
    toStop: plan.stop_loss > 0 ? plan.stop_loss / last - 1 : null,
    expired,
  }
}
