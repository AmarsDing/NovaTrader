/**
 * 复盘与机构级评估指标工具层（W4-E + 2C-Hub-Review 机构级归因升级）：
 * - 精准 28 项机构级深水指标标准化（支持后端 Metrics28Report 六大支柱完整水合、无静默 void 丢弃偏度/峰度）；
 * - 基准相对归因计算（Excess Alpha / Tracking Error / Information Ratio / Beta / Up-Down Capture + 对齐权益曲线）；
 * - Walk-Forward 样本外滚动验证解析（折间 IS vs OOS 收益与夏普、OOS 效率比、样本外衰减门禁、参数稳定性矩阵）；
 * - Brinson-Fachler 行业/板块归因（Allocation / Selection / Interaction）与盘后全链路 P&L 归因瀑布；
 * - What-If 本地确定性预演回退（与 backend/app/backtest/internal/biz/whatif.go 同源公式）；
 * - 一键导出复盘快照（Markdown 报告 / 曜石 Obsidian 高清 PNG 画布，零裸色值）。
 *
 * 严守「没取到 ≠ 0」：所有缺席统计量均为 null，绝不用 0 或伪造占位值掩盖。
 */
import { AI_DISCLOSURE } from '@/ui/NtAiLabel.vue'
import type { ArenaEntry, WhatIfPositionImpact, WhatIfPositionInput, WhatIfRequest, WhatIfResult } from '@/api/arena'
import type { FrozenEmotion, ProgramReview } from '@/api/brain'
import type { OverrideAlphaReport } from '@/api/hitl'
import type { JournalTrip } from '@/api/journal'
import type { Bar, PremiumSummary } from '@/api/market'
import type { RegimeSnapshot, RegimeStage } from '@/api/regime'
import type { ScoreVsPnl, StrategyPerformance } from '@/api/strategy'
import type { BacktestReport, BrinsonAttribution, EquityPoint, ShadowStats, TrustBar } from '@/api/backtest'
import type { Metric28Item, Metrics28PillarSummary, Metrics28Report, TcaCalibrationReport } from '@/api/deep'
import { colorWithAlpha, PALETTE } from '@/theme/tokens'
import { attributePnl, BOARD_LABEL } from '@/view/journal-view'
import { num, pick, type RawRecord } from '@/utils/format'

export type MetricCategory = 'risk' | 'alpha' | 'execution' | 'hitl'

export type MetricFormat = 'ratioPct' | 'signedPct' | 'num2' | 'num3' | 'bps' | 'days' | 'bool'

export interface InstitutionalMetricItem {
  key: string
  label: string
  shortLabel: string
  category: MetricCategory
  /** 对应后端 Metrics28 六大支柱键（alpha_return / risk_adjusted / tail_risk / trade_efficiency / execution_tca / regime_hitl） */
  pillar?: string
  value: number | boolean | null
  format: MetricFormat
  featured?: boolean
  /** 语义方向：higher=越大越好，lower=越小越好，neutral=中性 */
  polarity: 'higher' | 'lower' | 'neutral'
  goodThreshold?: number
  warnThreshold?: number
  /** 后端权威门禁状态（ok | warn | fail | missing），缺失时由阈值本地评估 */
  gateStatus?: 'ok' | 'warn' | 'fail' | 'missing'
  missingReason: string
  hint: string
}

export interface RegimeMatrixCell {
  stage: RegimeStage
  label: string
  sample: number | null
  totalReturn: number | null
  avgReturn: number | null
  winRate: number | null
  sharpe: number | null
  maxDrawdown: number | null
}

/** 分布高阶矩与后端额外门禁观测元数据（严禁静默 void 丢弃）。 */
export interface InstitutionalExtraMeta {
  skewness: number | null
  excessKurtosis: number | null
  preEventLeakage: number | null
  turnover: number | null
  lookaheadPass: boolean | null
  regimePositiveRatio: number | null
  totalReturn: number | null
  annualReturn: number | null
  passCount: number | null
  warnCount: number | null
  failCount: number | null
  pillars: Metrics28PillarSummary[]
  sourceTaskId: number | null
  sourceStrategy: string
}

export interface InstitutionalSnapshot {
  metrics: InstitutionalMetricItem[]
  regimeMatrix: RegimeMatrixCell[]
  availableCount: number
  totalCount: number
  extra: InstitutionalExtraMeta
}

export interface InstitutionalRawSources {
  rawReport?: RawRecord | null
  report?: BacktestReport | null
  trustBar?: TrustBar | null
  metrics28?: Metrics28Report | null
  perf?: StrategyPerformance | null
  shadow?: ShadowStats | null
  scoreVsPnl?: ScoreVsPnl | null
  overrideAlpha?: OverrideAlphaReport | null
  tca?: TcaCalibrationReport | null
  benchmark?: BenchmarkRelativeMetrics | null
  regimeHistory?: RegimeSnapshot[]
  navDays?: Array<{ date: string; ret: number | null }>
  /** 年化无风险利率（用于 Sortino / Sharpe 对齐后端 Compute，默认 0.02） */
  riskFree?: number
}

export const REGIME_STAGES: ReadonlyArray<{ stage: RegimeStage; label: string }> = [
  { stage: 'ice', label: '冰点 Ice' },
  { stage: 'recover', label: '修复 Recover' },
  { stage: 'warm', label: '发酵 Warm' },
  { stage: 'hot', label: '高潮 Hot' },
  { stage: 'fade', label: '退潮 Fade' },
]

export const PILLAR_LABELS: ReadonlyArray<{ key: string; label: string }> = [
  { key: 'alpha_return', label: '收益 Alpha' },
  { key: 'risk_adjusted', label: '风险调整' },
  { key: 'tail_risk', label: '尾部回撤' },
  { key: 'trade_efficiency', label: '交易效率' },
  { key: 'execution_tca', label: '执行 TCA' },
  { key: 'regime_hitl', label: '状态与校准' },
]

function asRecord(v: unknown): RawRecord {
  return v && typeof v === 'object' && !Array.isArray(v) ? (v as RawRecord) : {}
}

interface DerivedEquityMetrics {
  sortino: number | null
  tuwMaxDays: number | null
  tuwRatio: number | null
  cvar5: number | null
  cvar1: number | null
  skewness: number | null
  excessKurtosis: number | null
  navDays: Array<{ date: string; ret: number | null }>
}

/**
 * 从真实日频净值曲线派生确定性尾险与水下统计（样本不足严格返 null，绝不造数）。
 * 口径与 Go backend/pkg/backtest/metrics.go 对齐：
 * - Sortino 扣除日化无风险利率 mar = riskFree / 252；
 * - 样本二阶/三阶/四阶中心矩使用 n-1 无偏样本方差分母。
 */
function deriveMetricsFromEquity(equity?: EquityPoint[], riskFree = 0.02): DerivedEquityMetrics {
  const empty: DerivedEquityMetrics = {
    sortino: null,
    tuwMaxDays: null,
    tuwRatio: null,
    cvar5: null,
    cvar1: null,
    skewness: null,
    excessKurtosis: null,
    navDays: [],
  }
  if (!equity?.length) return empty

  const clean = equity.filter((p) => p.equity != null && Number.isFinite(p.equity) && p.equity > 0)
  if (clean.length < 2) return empty

  const rets: number[] = []
  const navDays: Array<{ date: string; ret: number | null }> = []
  let peak = clean[0]!.equity!
  let curUw = 0
  let maxUw = 0
  let uwDays = 0

  for (let i = 0; i < clean.length; i++) {
    const eq = clean[i]!.equity!
    const r = i > 0 ? eq / clean[i - 1]!.equity! - 1 : null
    navDays.push({ date: clean[i]!.day, ret: r })
    if (r != null && Number.isFinite(r)) rets.push(r)

    if (eq >= peak) {
      peak = eq
      curUw = 0
    } else {
      curUw++
      uwDays++
      if (curUw > maxUw) maxUw = curUw
    }
  }

  const n = rets.length
  const mean = n > 0 ? rets.reduce((a, b) => a + b, 0) / n : 0
  const mar = (Number.isFinite(riskFree) ? riskFree : 0.02) / 252

  // Sortino（扣除 MAR 下行波动，使用 n-1 样本自由度，需 ≥5 日且存在低于 MAR 的收益）
  let sortino: number | null = null
  const downSq = rets.reduce((acc, r) => {
    const diff = r - mar
    return diff < 0 ? acc + diff * diff : acc
  }, 0)
  if (n >= 5 && downSq > 0) {
    const downDev = Math.sqrt(downSq / (n - 1))
    if (downDev > 1e-12) sortino = ((mean - mar) / downDev) * Math.sqrt(252)
  }

  // CVaR 5%（需 ≥20 日）与 CVaR 1%（需 ≥50 日）
  const sorted = [...rets].sort((a, b) => a - b)
  const tailMean = (alpha: number, minN: number): number | null => {
    if (n < minN) return null
    const k = Math.max(1, Math.floor(n * alpha))
    let s = 0
    for (let i = 0; i < k; i++) s += sorted[i]!
    return s / k
  }

  // 偏度与超额峰度（样本方差 n-1，需 ≥10 日）
  let skewness: number | null = null
  let excessKurtosis: number | null = null
  if (n >= 10) {
    const sampleVar = rets.reduce((a, r) => a + (r - mean) ** 2, 0) / (n - 1)
    if (sampleVar > 1e-16) {
      const sd = Math.sqrt(sampleVar)
      const m3 = rets.reduce((a, r) => a + (r - mean) ** 3, 0) / (n - 1)
      const m4 = rets.reduce((a, r) => a + (r - mean) ** 4, 0) / (n - 1)
      skewness = m3 / (sd * sd * sd)
      excessKurtosis = m4 / (sampleVar * sampleVar) - 3
    }
  }

  return {
    sortino,
    tuwMaxDays: maxUw,
    tuwRatio: clean.length > 0 ? uwDays / clean.length : null,
    cvar5: tailMean(0.05, 20),
    cvar1: tailMean(0.01, 50),
    skewness,
    excessKurtosis,
    navDays,
  }
}

function indexMetrics28(rep?: Metrics28Report | null): Map<string, Metric28Item> {
  const map = new Map<string, Metric28Item>()
  if (!rep?.metrics?.length) return map
  for (const item of rep.metrics) {
    if (item.key) map.set(item.key, item)
  }
  return map
}

function m28Val(map: Map<string, Metric28Item>, key: string): number | null {
  const item = map.get(key)
  if (!item || item.status === 'missing' || item.value == null || !Number.isFinite(item.value)) return null
  return item.value
}

function m28Gate(map: Map<string, Metric28Item>, key: string): 'ok' | 'warn' | 'fail' | 'missing' | undefined {
  const s = map.get(key)?.status
  if (s === 'ok' || s === 'warn' || s === 'fail' || s === 'missing') return s
  return undefined
}

/** 从后端 Metrics28Report、原始回测报告与多路观测数据提取精准 28 项机构级指标，严守「没取到 ≠ 0」。 */
export function buildInstitutionalSnapshot(src: InstitutionalRawSources): InstitutionalSnapshot {
  const root = asRecord(src.rawReport)
  const reportObj = asRecord(root.report && typeof root.report === 'object' ? root.report : root)
  const rawMetrics = asRecord(reportObj.metrics)
  const rawDsr = asRecord(reportObj.dsr)
  const rawRankIc = asRecord(reportObj.rank_ic ?? reportObj.rankIc)
  const rawTca = asRecord(reportObj.tca)
  const rawExcursion = asRecord(reportObj.excursion)
  const rawTuw = asRecord(rawMetrics.tuw ?? reportObj.tuw)
  const rawEvent = asRecord(reportObj.event_study ?? reportObj.eventStudy)
  const rawCalib = asRecord(reportObj.calibration)
  const rawOptimize = asRecord(reportObj.optimize)
  const rawEvolve = asRecord(reportObj.evolve)

  const m28 = indexMetrics28(src.metrics28)
  const perfHasSample = (src.perf?.sample ?? 0) > 0
  const m = src.report?.metrics
  const derivedEq = deriveMetricsFromEquity(src.report?.equity, src.riskFree)

  const dsrVal = m28Val(m28, 'dsr') ?? num(pick(rawDsr, 'dsr', 'value')) ?? num(pick(rawMetrics, 'dsr'))
  // 严守「没取到 ≠ 0」：pboVal 缺席时保持 null，绝不因 pboVerified 伪造 0.25 数值
  const pboVal =
    m28Val(m28, 'pbo') ??
    num(pick(reportObj, 'pbo')) ??
    num(pick(rawOptimize, 'pbo')) ??
    num(pick(rawEvolve, 'pbo')) ??
    num(pick(rawMetrics, 'pbo'))
  const calmarVal =
    m28Val(m28, 'calmar') ??
    num(pick(rawMetrics, 'calmar')) ??
    (m?.annualReturn != null && m?.maxDrawdown != null && Math.abs(m.maxDrawdown) > 1e-9
      ? m.annualReturn / Math.abs(m.maxDrawdown)
      : null)
  const sortinoVal = m28Val(m28, 'sortino') ?? num(pick(rawMetrics, 'sortino')) ?? derivedEq.sortino
  const sharpeVal = m28Val(m28, 'sharpe') ?? m?.sharpe ?? num(pick(rawMetrics, 'sharpe'))
  const excessVal = m28Val(m28, 'excess_return') ?? num(pick(rawMetrics, 'excess')) ?? src.benchmark?.excessAlpha ?? null

  const rankIcVal = m28Val(m28, 'rank_ic') ?? num(pick(rawRankIc, 'mean_ic', 'meanIc', 'rank_ic', 'rankIc', 'ic'))
  const icirVal = m28Val(m28, 'icir') ?? num(pick(rawRankIc, 'icir', 'ic_ir'))
  const icHalfLifeVal =
    m28Val(m28, 'ic_half_life_days') ?? num(pick(rawRankIc, 'half_life_days', 'halfLifeDays', 'half_life', 'halfLife'))
  const scoreCorrVal =
    src.scoreVsPnl && src.scoreVsPnl.sample >= 2 && Number.isFinite(src.scoreVsPnl.pearson)
      ? src.scoreVsPnl.pearson
      : null
  const shadowMonoVal = src.shadow && (src.shadow.total ?? 0) > 0 ? src.shadow.monotonic : null

  const maxDdVal =
    m28Val(m28, 'max_drawdown') ??
    m?.maxDrawdown ??
    num(pick(rawMetrics, 'max_drawdown', 'maxDrawdown')) ??
    (perfHasSample ? src.perf!.maxDrawdown : null)
  const tuwMaxDays =
    m28Val(m28, 'tuw_max_days') ?? num(pick(rawTuw, 'max_days', 'maxDays', 'max_tuw_days', 'maxTuwDays')) ?? derivedEq.tuwMaxDays
  const tuwRatio = num(pick(rawTuw, 'underwater_ratio', 'underwaterRatio', 'ratio')) ?? derivedEq.tuwRatio
  const cvar5Val = m28Val(m28, 'cvar_5') ?? num(pick(rawMetrics, 'cvar_5', 'cvar5')) ?? derivedEq.cvar5
  const cvar1Val = m28Val(m28, 'cvar_1') ?? num(pick(rawMetrics, 'cvar_1', 'cvar1')) ?? derivedEq.cvar1
  const skewnessVal =
    m28Val(m28, 'skewness') ?? num(pick(rawMetrics, 'skewness')) ?? num(pick(rawDsr, 'skewness')) ?? derivedEq.skewness
  const kurtosisVal =
    m28Val(m28, 'excess_kurtosis') ??
    num(pick(rawMetrics, 'excess_kurtosis', 'excessKurtosis')) ??
    num(pick(rawDsr, 'excess_kurtosis', 'excessKurtosis')) ??
    derivedEq.excessKurtosis

  const tcaIsBps =
    m28Val(m28, 'implementation_shortfall_bps') ??
    num(
      pick(
        rawTca,
        'total_is_bps',
        'totalIsBps',
        'implementation_shortfall_bps',
        'implementationShortfallBps',
        'total_bps',
        'totalBps',
      ),
    ) ??
    src.tca?.totalIsBps ??
    null
  const tcaSlipBps =
    m28Val(m28, 'slippage_bps') ??
    num(pick(rawTca, 'slippage_bps', 'slippageBps')) ??
    src.tca?.slippageBps ??
    null // 不回退 trustBar.slippageBps：那是回测假设的滑点，不是实测成交
  const tcaFeeBps =
    num(pick(rawTca, 'explicit_fee_bps', 'explicitFeeBps', 'fee_bps', 'feeBps')) ??
    src.tca?.feesBps ??
    null
  const exitEffVal =
    m28Val(m28, 'exit_efficiency') ??
    num(pick(rawExcursion, 'exit_efficiency', 'exitEfficiency', 'mean_exit_efficiency', 'meanExitEfficiency')) ??
    src.tca?.excursion.avgExitEfficiency ??
    src.tca?.excursion.medianExitEfficiency ??
    null
  const mfeMaeRatio =
    m28Val(m28, 'edge_ratio') ??
    num(pick(rawExcursion, 'mfe_mae_ratio', 'mfeMaeRatio')) ??
    src.tca?.excursion.edgeRatio ??
    (() => {
      const mfe = num(pick(rawExcursion, 'mean_mfe', 'meanMfe', 'avg_mfe', 'avgMfe')) ?? src.tca?.excursion.avgMfe ?? null
      const mae = num(pick(rawExcursion, 'mean_mae', 'meanMae', 'avg_mae', 'avgMae')) ?? src.tca?.excursion.avgMae ?? null
      if (mfe != null && mae != null && Math.abs(mae) > 1e-9) return mfe / Math.abs(mae)
      return null
    })()

  const winRateVal =
    m28Val(m28, 'win_rate') ??
    m?.winRate ??
    num(pick(rawMetrics, 'win_rate', 'winRate')) ??
    (perfHasSample ? src.perf!.winRate : null)
  const profitFactorVal =
    m28Val(m28, 'profit_factor') ??
    m?.profitFactor ??
    num(pick(rawMetrics, 'profit_factor', 'profitFactor')) ??
    (perfHasSample && src.perf!.plRatio > 0 ? src.perf!.plRatio : null)
  const expectancyVal =
    m28Val(m28, 'expectancy') ?? num(pick(rawMetrics, 'expectancy')) ?? (perfHasSample ? src.perf!.avgReturn : null)
  const eventCarT5 = num(pick(rawEvent, 'car_t5', 'carT5', 'median_car_t5', 'medianCarT5'))
  const preEventLeakage = num(pick(rawEvent, 'pre_event_leakage', 'preEventLeakage', 'priced_in_ratio', 'pricedInRatio'))

  const oa = src.overrideAlpha
  const overrideAlphaT5 = oa?.meanOverrideAlphaT5 ?? null
  const vetoHitRate = (() => {
    if (!oa) return null
    const gv = oa.quadrants.goodVeto
    const mw = oa.quadrants.missedWinner
    if (gv == null || mw == null || gv + mw <= 0) return null
    return gv / (gv + mw)
  })()
  const eceVal =
    m28Val(m28, 'ece') ?? num(pick(rawCalib, 'ece', 'expected_calibration_error', 'expectedCalibrationError'))

  const turnoverVal = m28Val(m28, 'turnover') ?? num(pick(rawMetrics, 'turnover'))
  const lookaheadRaw = m28Val(m28, 'lookahead_pass')
  const lookaheadPass = lookaheadRaw != null ? lookaheadRaw >= 0.5 : null
  const regimePosRatio = m28Val(m28, 'regime_positive_ratio')
  const totalReturnVal = m28Val(m28, 'total_return') ?? m?.totalReturn ?? num(pick(rawMetrics, 'total_return', 'totalReturn'))
  const annualReturnVal = m28Val(m28, 'annual_return') ?? m?.annualReturn ?? num(pick(rawMetrics, 'annual_return', 'annualReturn'))

  // 精准编排 28 项机构深水指标（风险尾险 10 + 因子事件 Alpha 7 + TCA 与出场 8 + 人机校准 3 = 28，无尾部截断）
  const metrics: InstitutionalMetricItem[] = [
    // ── 核心 10 项（featured）──
    {
      key: 'dsr',
      label: '紧缩夏普 DSR',
      shortLabel: 'DSR',
      category: 'risk',
      pillar: 'risk_adjusted',
      value: dsrVal,
      format: 'ratioPct',
      featured: true,
      polarity: 'higher',
      goodThreshold: 0.95,
      warnThreshold: 0.7,
      gateStatus: m28Gate(m28, 'dsr'),
      missingReason: '需多路径回测样本',
      hint: 'Bailey & López de Prado 紧缩夏普概率，校正多次试参、偏度与峰度；≥95% 为显著有效。',
    },
    {
      key: 'pbo',
      label: '过拟合概率 PBO',
      shortLabel: 'PBO',
      category: 'risk',
      pillar: 'risk_adjusted',
      value: pboVal,
      format: 'ratioPct',
      featured: true,
      polarity: 'lower',
      goodThreshold: 0.3,
      warnThreshold: 0.5,
      gateStatus: m28Gate(m28, 'pbo'),
      missingReason: src.trustBar?.pboVerified
        ? 'CSCV 已过闸（未返回数值）'
        : src.trustBar
          ? 'CSCV 未验证'
          : '无多窗矩阵',
      hint: 'CSCV 组合对称交叉验证过拟合概率，<30% 过闸，≥50% 判为样本内过拟合。',
    },
    {
      key: 'rank_ic',
      label: '截面秩 IC',
      shortLabel: 'RankIC',
      category: 'alpha',
      pillar: 'alpha_return',
      value: rankIcVal,
      format: 'num3',
      featured: true,
      polarity: 'higher',
      goodThreshold: 0.04,
      warnThreshold: 0.015,
      gateStatus: m28Gate(m28, 'rank_ic'),
      missingReason: '需截面因子回测',
      hint: '因子打分与未来收益的 Spearman 秩相关均值，衡量多因子横截面预测力。',
    },
    {
      key: 'icir',
      label: '信息比率 ICIR',
      shortLabel: 'ICIR',
      category: 'alpha',
      pillar: 'alpha_return',
      value: icirVal,
      format: 'num2',
      featured: true,
      polarity: 'higher',
      goodThreshold: 0.5,
      warnThreshold: 0.2,
      gateStatus: m28Gate(m28, 'icir'),
      missingReason: '需 ≥2 期截面 IC',
      hint: 'RankIC 均值 / RankIC 标准差，衡量因子预测力的时间稳定性。',
    },
    {
      key: 'calmar',
      label: '卡玛比率 Calmar',
      shortLabel: 'Calmar',
      category: 'risk',
      pillar: 'risk_adjusted',
      value: calmarVal,
      format: 'num2',
      featured: true,
      polarity: 'higher',
      goodThreshold: 2.0,
      warnThreshold: 1.0,
      gateStatus: m28Gate(m28, 'calmar'),
      missingReason: '需年化与回撤样本',
      hint: '年化收益率 / 最大回撤，机构组合配权与生存能力的核心锚点。',
    },
    {
      key: 'tuw_max',
      label: '最长水下 TUW',
      shortLabel: 'TUW',
      category: 'risk',
      pillar: 'tail_risk',
      value: tuwMaxDays,
      format: 'days',
      featured: true,
      polarity: 'lower',
      goodThreshold: 20,
      warnThreshold: 45,
      gateStatus: m28Gate(m28, 'tuw_max_days'),
      missingReason: '需日频净值序列',
      hint: '净值创出新高后跌入回撤并重返新高的最长连续交易日数。',
    },
    {
      key: 'cvar5',
      label: '尾部亏损 CVaR 5%',
      shortLabel: 'CVaR 5%',
      category: 'risk',
      pillar: 'tail_risk',
      value: cvar5Val,
      format: 'signedPct',
      featured: true,
      polarity: 'higher',
      goodThreshold: -0.025,
      warnThreshold: -0.045,
      gateStatus: m28Gate(m28, 'cvar_5'),
      missingReason: '需 ≥20 日收益',
      hint: '最差 5% 交易日的平均收益率（Expected Shortfall），衡量左尾肥尾极端亏损。',
    },
    {
      key: 'tca_is',
      label: '实现缺口 TCA IS',
      shortLabel: 'TCA IS',
      category: 'execution',
      pillar: 'execution_tca',
      value: tcaIsBps,
      format: 'bps',
      featured: true,
      polarity: 'lower',
      goodThreshold: 15,
      warnThreshold: 35,
      gateStatus: m28Gate(m28, 'implementation_shortfall_bps'),
      missingReason: '需实盘/仿真成交 TCA',
      hint: 'Implementation Shortfall 四维归因（延迟+滑点+机会成本+显性税费），单位 bps。',
    },
    {
      key: 'exit_eff',
      label: '出场效率 ExitEff',
      shortLabel: '出场效率',
      category: 'execution',
      pillar: 'trade_efficiency',
      value: exitEffVal,
      format: 'ratioPct',
      featured: true,
      polarity: 'higher',
      goodThreshold: 0.55,
      warnThreshold: 0.35,
      gateStatus: m28Gate(m28, 'exit_efficiency'),
      missingReason: '需逐笔 MFE/MAE 归因',
      hint: '已实现收益占持仓期间最大浮盈（MFE）的比例，用于诊断卖飞与止盈退化。',
    },
    {
      key: 'override_alpha',
      label: '干预 Alpha T+5',
      shortLabel: 'Override α',
      category: 'hitl',
      pillar: 'regime_hitl',
      value: overrideAlphaT5,
      format: 'signedPct',
      featured: true,
      polarity: 'higher',
      goodThreshold: 0.005,
      warnThreshold: 0,
      missingReason: '需 T+5 影子对照评估',
      hint: '人工否决/减半/放行相对机器影子原决策在 T+5 的均值超额收益。',
    },

    // ── 风险与尾险补充（5 项，risk 共 10 项）──
    {
      key: 'sharpe',
      label: '夏普比率 Sharpe',
      shortLabel: 'Sharpe',
      category: 'risk',
      pillar: 'risk_adjusted',
      value: sharpeVal,
      format: 'num2',
      polarity: 'higher',
      goodThreshold: 1.5,
      warnThreshold: 0.8,
      gateStatus: m28Gate(m28, 'sharpe'),
      missingReason: '需收益波动样本',
      hint: '年化超额收益与年化波动率之比。',
    },
    {
      key: 'sortino',
      label: '索提诺 Sortino',
      shortLabel: 'Sortino',
      category: 'risk',
      pillar: 'risk_adjusted',
      value: sortinoVal,
      format: 'num2',
      polarity: 'higher',
      goodThreshold: 2.0,
      warnThreshold: 1.0,
      gateStatus: m28Gate(m28, 'sortino'),
      missingReason: '需下行波动样本',
      hint: '只惩罚下行波动的风险调整收益比率，对高弹性趋势策略更公平。',
    },
    {
      key: 'max_dd',
      label: '最大回撤 MaxDD',
      shortLabel: 'MaxDD',
      category: 'risk',
      pillar: 'tail_risk',
      value: maxDdVal != null ? -Math.abs(maxDdVal) : null,
      format: 'signedPct',
      polarity: 'higher',
      goodThreshold: -0.08,
      warnThreshold: -0.15,
      gateStatus: m28Gate(m28, 'max_drawdown'),
      missingReason: '无闭环回撤样本',
      hint: '历史最高净值至其后最低净值的最大跌幅。',
    },
    {
      key: 'tuw_ratio',
      label: '水下时间占比',
      shortLabel: '水下占比',
      category: 'risk',
      pillar: 'tail_risk',
      value: tuwRatio,
      format: 'ratioPct',
      polarity: 'lower',
      goodThreshold: 0.4,
      warnThreshold: 0.65,
      missingReason: '需日频净值序列',
      hint: '净值低于历史前高的交易日占总观察日的比例。',
    },
    {
      key: 'cvar1',
      label: '极端尾部 CVaR 1%',
      shortLabel: 'CVaR 1%',
      category: 'risk',
      pillar: 'tail_risk',
      value: cvar1Val,
      format: 'signedPct',
      polarity: 'higher',
      goodThreshold: -0.04,
      warnThreshold: -0.07,
      gateStatus: m28Gate(m28, 'cvar_1'),
      missingReason: '需 ≥50 日收益',
      hint: '最差 1% 交易日的均值收益，刻画黑天鹅/千股跌停压力。',
    },

    // ── 因子与事件 Alpha 补充（5 项，alpha 共 7 项）──
    {
      key: 'ic_halflife',
      label: 'IC 半衰期',
      shortLabel: 'IC 半衰期',
      category: 'alpha',
      pillar: 'alpha_return',
      value: icHalfLifeVal,
      format: 'days',
      polarity: 'neutral',
      gateStatus: m28Gate(m28, 'ic_half_life_days'),
      missingReason: '需多滞后期 IC',
      hint: '因子预测力衰减至一半所需的交易日数，用于匹配调仓周期。',
    },
    {
      key: 'score_corr',
      label: '评分-收益相关系数',
      shortLabel: '评分相关',
      category: 'alpha',
      pillar: 'alpha_return',
      value: scoreCorrVal,
      format: 'num2',
      polarity: 'higher',
      goodThreshold: 0.15,
      warnThreshold: 0,
      missingReason: '后验样本 <2',
      hint: '智脑/规则综合打分与后续真实收益的 Pearson 相关系数。',
    },
    {
      key: 'shadow_mono',
      label: '影子分桶单调性',
      shortLabel: '影子单调',
      category: 'alpha',
      pillar: 'alpha_return',
      value: shadowMonoVal,
      format: 'bool',
      polarity: 'higher',
      missingReason: '无影子后验样本',
      hint: '检验高分桶信号是否稳定跑赢低分桶与更长持有窗。',
    },
    {
      key: 'excess',
      label: '相对基准超额',
      shortLabel: '超额收益',
      category: 'alpha',
      pillar: 'alpha_return',
      value: excessVal,
      format: 'signedPct',
      polarity: 'higher',
      goodThreshold: 0.05,
      warnThreshold: 0,
      gateStatus: m28Gate(m28, 'excess_return'),
      missingReason: '未配置对比基准',
      hint: '组合累计收益减去同期基准指数收益。',
    },
    {
      key: 'event_car',
      label: '事件 CAR (T+5)',
      shortLabel: '事件 CAR',
      category: 'alpha',
      pillar: 'alpha_return',
      value: eventCarT5,
      format: 'signedPct',
      polarity: 'higher',
      goodThreshold: 0.02,
      warnThreshold: 0,
      missingReason: '需 Event Study 样本',
      hint: '重大催化事件触发后 T+5 累计异常超额收益中位数。',
    },

    // ── 执行与出场补充（6 项，execution 共 8 项）──
    {
      key: 'mfe_mae',
      label: 'MFE / MAE 比率',
      shortLabel: 'MFE/MAE',
      category: 'execution',
      pillar: 'trade_efficiency',
      value: mfeMaeRatio,
      format: 'num2',
      polarity: 'higher',
      goodThreshold: 1.5,
      warnThreshold: 1.0,
      gateStatus: m28Gate(m28, 'edge_ratio'),
      missingReason: '需逐笔极值追踪',
      hint: '平均最大有利偏移与最大不利偏移之比，衡量入场时点精确度。',
    },
    {
      key: 'slippage_bps',
      label: '执行滑点',
      shortLabel: '滑点',
      category: 'execution',
      pillar: 'execution_tca',
      value: tcaSlipBps,
      format: 'bps',
      polarity: 'lower',
      goodThreshold: 8,
      warnThreshold: 20,
      gateStatus: m28Gate(m28, 'slippage_bps'),
      missingReason: '未声明滑点口径',
      hint: '成交均价相对到达价（Arrival Price）的冲击成本（bps）。',
    },
    {
      key: 'fee_bps',
      label: '显性税费',
      shortLabel: '税费',
      category: 'execution',
      pillar: 'execution_tca',
      value: tcaFeeBps,
      format: 'bps',
      polarity: 'lower',
      goodThreshold: 6,
      warnThreshold: 15,
      missingReason: '未声明费率口径',
      hint: '双边佣金、过户费与卖出印花税折算基点。',
    },
    {
      key: 'win_rate',
      label: '闭环胜率',
      shortLabel: '胜率',
      category: 'execution',
      pillar: 'trade_efficiency',
      value: winRateVal,
      format: 'ratioPct',
      polarity: 'higher',
      goodThreshold: 0.55,
      warnThreshold: 0.42,
      gateStatus: m28Gate(m28, 'win_rate'),
      missingReason: '无已闭环交易',
      hint: '盈利回合占总已平仓回合的比例。',
    },
    {
      key: 'profit_factor',
      label: '盈亏比 PF',
      shortLabel: '盈亏比',
      category: 'execution',
      pillar: 'trade_efficiency',
      value: profitFactorVal,
      format: 'num2',
      polarity: 'higher',
      goodThreshold: 1.6,
      warnThreshold: 1.1,
      gateStatus: m28Gate(m28, 'profit_factor'),
      missingReason: '无盈亏对照样本',
      hint: '平均盈利 / 平均亏损，须与胜率联看。',
    },
    {
      key: 'expectancy',
      label: '单笔期望收益',
      shortLabel: '期望收益',
      category: 'execution',
      pillar: 'trade_efficiency',
      value: expectancyVal,
      format: 'signedPct',
      polarity: 'higher',
      goodThreshold: 0.01,
      warnThreshold: 0,
      gateStatus: m28Gate(m28, 'expectancy'),
      missingReason: '无已闭环交易',
      hint: '单笔完整交易的平均收益率期望。',
    },

    // ── 人机协同与概率校准补充（2 项，hitl 共 3 项；与上方 26 项合计精确 28 项）──
    {
      key: 'veto_hit_rate',
      label: '人工否决命中率',
      shortLabel: 'Veto 胜率',
      category: 'hitl',
      pillar: 'regime_hitl',
      value: vetoHitRate,
      format: 'ratioPct',
      polarity: 'higher',
      goodThreshold: 0.55,
      warnThreshold: 0.45,
      missingReason: '无已评估否决记录',
      hint: '有效否决（规避亏损）占总人工否决次数的比例。',
    },
    {
      key: 'ece',
      label: '概率校准误差 ECE',
      shortLabel: '校准 ECE',
      category: 'hitl',
      pillar: 'regime_hitl',
      value: eceVal,
      format: 'ratioPct',
      polarity: 'lower',
      goodThreshold: 0.05,
      warnThreshold: 0.1,
      gateStatus: m28Gate(m28, 'ece'),
      missingReason: '需校准分桶统计',
      hint: 'Expected Calibration Error，衡量模型输出置信概率与真实胜率的偏差。',
    },
  ]

  const availableCount = metrics.filter((item) => item.value !== null).length
  const effectiveNavDays = src.navDays?.length ? src.navDays : derivedEq.navDays
  const regimeMatrix = buildRegimeMatrix(reportObj.regime_matrix ?? reportObj.regimeMatrix, src.regimeHistory, effectiveNavDays)

  const extra: InstitutionalExtraMeta = {
    skewness: skewnessVal,
    excessKurtosis: kurtosisVal,
    preEventLeakage,
    turnover: turnoverVal,
    lookaheadPass,
    regimePositiveRatio:
      regimePosRatio ??
      (() => {
        const covered = regimeMatrix.filter((c) => c.totalReturn != null)
        if (!covered.length) return null
        return covered.filter((c) => (c.totalReturn ?? 0) > 0).length / covered.length
      })(),
    totalReturn: totalReturnVal,
    annualReturn: annualReturnVal,
    passCount: src.metrics28?.passCount ?? null,
    warnCount: src.metrics28?.warnCount ?? null,
    failCount: src.metrics28?.failCount ?? null,
    pillars: src.metrics28?.pillars ?? [],
    sourceTaskId: src.metrics28?.taskId ?? null,
    sourceStrategy: src.metrics28?.strategy ?? '',
  }

  return {
    metrics,
    regimeMatrix,
    availableCount,
    totalCount: metrics.length,
    extra,
  }
}

/** 构造 5 态情绪周期绩效热力矩阵（严格「没取到 ≠ 0」：无样本档全 null）。 */
export function buildRegimeMatrix(
  rawMatrix: unknown,
  regimeHistory?: RegimeSnapshot[],
  navDays?: Array<{ date: string; ret: number | null }>,
): RegimeMatrixCell[] {
  const byStage = new Map<RegimeStage, RegimeMatrixCell>()
  for (const s of REGIME_STAGES) {
    byStage.set(s.stage, {
      stage: s.stage,
      label: s.label,
      sample: null,
      totalReturn: null,
      avgReturn: null,
      winRate: null,
      sharpe: null,
      maxDrawdown: null,
    })
  }

  const mat = asRecord(rawMatrix)
  const rawBuckets = Array.isArray(mat.by_stage ?? mat.byStage ?? mat.cells ?? mat.stages)
    ? ((mat.by_stage ?? mat.byStage ?? mat.cells ?? mat.stages) as RawRecord[])
    : Object.entries(asRecord(mat.by_stage ?? mat.byStage ?? mat.stages)).map(([stage, v]) => ({
        stage,
        ...asRecord(v),
      }))

  let populatedFromReport = false
  for (const row of rawBuckets) {
    const st = String(pick(row, 'stage', 'regime', 'state') ?? '').trim().toLowerCase() as RegimeStage
    const target = byStage.get(st)
    if (!target) continue
    const sample = num(pick(row, 'days', 'sample', 'count', 'trades'))
    if (sample == null || sample <= 0) continue
    populatedFromReport = true
    target.sample = sample
    target.totalReturn = num(pick(row, 'total_return', 'totalReturn', 'cum_return', 'cumReturn'))
    target.avgReturn = num(pick(row, 'avg_return', 'avgReturn', 'mean_return', 'meanReturn'))
    target.winRate = num(pick(row, 'win_rate', 'winRate'))
    target.sharpe = num(pick(row, 'sharpe'))
    target.maxDrawdown = num(pick(row, 'max_drawdown', 'maxDrawdown'))
  }

  if (!populatedFromReport && regimeHistory?.length && navDays?.length) {
    const stageByDay = new Map<string, RegimeStage>()
    for (const snap of regimeHistory) {
      if (!snap.stage || !snap.asOf) continue
      stageByDay.set(snap.asOf.slice(0, 10), snap.stage)
    }
    const grouped = new Map<RegimeStage, number[]>()
    for (const d of navDays) {
      if (d.ret == null || !Number.isFinite(d.ret)) continue
      const st = stageByDay.get(d.date.slice(0, 10))
      if (!st) continue
      const arr = grouped.get(st) ?? []
      arr.push(d.ret)
      grouped.set(st, arr)
    }
    for (const [st, rets] of grouped.entries()) {
      const target = byStage.get(st)
      if (!target || !rets.length) continue
      let eq = 1
      let peak = 1
      let mdd = 0
      let wins = 0
      let sum = 0
      for (const r of rets) {
        eq *= 1 + r
        if (eq > peak) peak = eq
        const dd = (peak - eq) / peak
        if (dd > mdd) mdd = dd
        if (r > 0) wins++
        sum += r
      }
      const mean = sum / rets.length
      let sharpe: number | null = null
      if (rets.length >= 2) {
        const variance = rets.reduce((acc, r) => acc + (r - mean) ** 2, 0) / (rets.length - 1)
        if (variance > 1e-12) sharpe = (mean / Math.sqrt(variance)) * Math.sqrt(252)
      }
      target.sample = rets.length
      target.totalReturn = eq - 1
      target.avgReturn = mean
      target.winRate = wins / rets.length
      target.sharpe = sharpe
      target.maxDrawdown = -mdd
    }
  }

  return REGIME_STAGES.map((s) => byStage.get(s.stage)!)
}

export function formatMetricValue(item: InstitutionalMetricItem): string {
  const v = item.value
  if (v === null || v === undefined) return '—'
  if (item.format === 'bool') return v ? '成立' : '不成立'
  if (typeof v !== 'number' || !Number.isFinite(v)) return '—'
  switch (item.format) {
    case 'ratioPct':
      return `${(v * 100).toFixed(1)}%`
    case 'signedPct':
      return `${v > 0 ? '+' : ''}${(v * 100).toFixed(2)}%`
    case 'num2':
      return v.toFixed(2)
    case 'num3':
      return v.toFixed(3)
    case 'bps':
      return `${v.toFixed(1)} bps`
    case 'days':
      return `${v.toFixed(1)} 日`
    default:
      return String(v)
  }
}

export function metricToneClass(item: InstitutionalMetricItem): '' | 'tone-good' | 'tone-warn' | 'tone-bad' {
  const v = item.value
  if (v === null || v === undefined) return ''
  if (item.gateStatus === 'ok') return 'tone-good'
  if (item.gateStatus === 'warn') return 'tone-warn'
  if (item.gateStatus === 'fail') return 'tone-bad'
  if (typeof v === 'boolean') return v ? 'tone-good' : 'tone-warn'
  if (item.polarity === 'neutral') return ''
  if (item.polarity === 'higher') {
    if (item.goodThreshold != null && v >= item.goodThreshold) return 'tone-good'
    if (item.warnThreshold != null && v < item.warnThreshold) return 'tone-bad'
    return 'tone-warn'
  }
  if (item.goodThreshold != null && v <= item.goodThreshold) return 'tone-good'
  if (item.warnThreshold != null && v > item.warnThreshold) return 'tone-bad'
  return 'tone-warn'
}

/* ============================================================================
 * 基准相对归因计算（Excess Alpha / Tracking Error / IR / Beta / Up-Down Capture）
 * ============================================================================ */

export interface BenchmarkRelativeMetrics {
  benchmarkCode: string
  alignedDays: number
  alignedStartDate?: string
  alignedEndDate?: string
  portfolioReturn: number | null
  benchmarkReturn: number | null
  excessAlpha: number | null
  trackingError: number | null
  informationRatio: number | null
  beta: number | null
  upCapture: number | null
  downCapture: number | null
  alignedCurve: EquityPoint[]
}

/**
 * 将账本净值序列与基准日 K 线按交易日精确对齐：
 * - 组合区间收益与基准区间收益严格锚定在相同的首个与末个对齐交易日（避免跨窗错配）；
 * - 基准序列缩放至首个对齐日的组合净值口径，并附带逐日水下回撤 drawdown，直供 `<NtEquityCurve>`；
 * - 计算 Excess Alpha、年化 Tracking Error、Information Ratio、Beta 与上行/下行捕获率；
 * - 严守「没取到 ≠ 0」：对齐样本不足或分母为零时严格返回 null。
 */
export function computeBenchmarkRelative(
  navDays: Array<{ date: string; equity: number; ret: number | null; drawdown?: number }>,
  benchmarkBars: Array<Pick<Bar, 'time' | 'close'>>,
  benchmarkCode: string,
): BenchmarkRelativeMetrics {
  // 构造基准日期 → 收盘价映射
  const benchByDate = new Map<string, number>()
  for (const bar of benchmarkBars) {
    const d = (bar.time || '').slice(0, 10)
    if (d && bar.close != null && Number.isFinite(bar.close) && bar.close > 0) {
      benchByDate.set(d, bar.close)
    }
  }

  // 逐日水下回撤与基准同轴对齐（记录精确对齐的首末日期与组合/基准净值）
  let peak = 0
  let firstBenchClose: number | null = null
  let lastBenchClose: number | null = null
  let firstAlignedEquity: number | null = null
  let lastAlignedEquity: number | null = null
  let alignedStartDate = ''
  let alignedEndDate = ''
  let alignedDays = 0
  const alignedCurve: EquityPoint[] = []

  const pRets: number[] = []
  const bRets: number[] = []
  let prevBenchClose: number | null = null
  let prevAlignedEquity: number | null = null

  for (let i = 0; i < navDays.length; i++) {
    const day = navDays[i]!
    if (day.equity > peak) peak = day.equity
    const dd = day.drawdown != null ? day.drawdown : peak > 0 ? -(1 - day.equity / peak) : 0

    const bc = benchByDate.get(day.date) ?? null
    let scaledBench: number | null = null
    if (bc != null && day.equity > 0) {
      alignedDays++
      if (firstBenchClose == null) {
        firstBenchClose = bc
        firstAlignedEquity = day.equity
        alignedStartDate = day.date
      }
      lastBenchClose = bc
      lastAlignedEquity = day.equity
      alignedEndDate = day.date
      if (firstAlignedEquity != null && firstBenchClose > 0) {
        scaledBench = (bc / firstBenchClose) * firstAlignedEquity
      }
      if (prevBenchClose != null && prevBenchClose > 0 && prevAlignedEquity != null && prevAlignedEquity > 0) {
        const pRet = day.equity / prevAlignedEquity - 1
        const bRet = bc / prevBenchClose - 1
        if (Number.isFinite(pRet) && Number.isFinite(bRet)) {
          pRets.push(pRet)
          bRets.push(bRet)
        }
      }
      prevBenchClose = bc
      prevAlignedEquity = day.equity
    }

    alignedCurve.push({
      day: day.date,
      equity: day.equity,
      benchmark: scaledBench,
      drawdown: dd,
    })
  }

  const rawPortfolioReturn =
    navDays.length >= 2 && navDays[0]!.equity > 0
      ? navDays[navDays.length - 1]!.equity / navDays[0]!.equity - 1
      : null
  const alignedPortfolioReturn =
    alignedDays >= 2 && firstAlignedEquity != null && lastAlignedEquity != null && firstAlignedEquity > 0
      ? lastAlignedEquity / firstAlignedEquity - 1
      : null
  const portfolioReturn = alignedDays >= 2 ? alignedPortfolioReturn : rawPortfolioReturn
  const benchmarkReturn =
    alignedDays >= 2 && firstBenchClose != null && lastBenchClose != null && firstBenchClose > 0
      ? lastBenchClose / firstBenchClose - 1
      : null
  const excessAlpha =
    alignedPortfolioReturn != null && benchmarkReturn != null ? alignedPortfolioReturn - benchmarkReturn : null

  let trackingError: number | null = null
  let informationRatio: number | null = null
  let beta: number | null = null
  let upCapture: number | null = null
  let downCapture: number | null = null

  const n = pRets.length
  if (n >= 5) {
    const active = pRets.map((r, i) => r - bRets[i]!)
    const meanActive = active.reduce((a, b) => a + b, 0) / n
    const varActive = active.reduce((a, r) => a + (r - meanActive) ** 2, 0) / (n - 1)
    if (varActive > 1e-16) {
      const sdActive = Math.sqrt(varActive)
      trackingError = sdActive * Math.sqrt(252)
      informationRatio = (meanActive / sdActive) * Math.sqrt(252)
    }

    const meanP = pRets.reduce((a, b) => a + b, 0) / n
    const meanB = bRets.reduce((a, b) => a + b, 0) / n
    let cov = 0
    let varB = 0
    for (let i = 0; i < n; i++) {
      const db = bRets[i]! - meanB
      cov += (pRets[i]! - meanP) * db
      varB += db * db
    }
    if (varB > 1e-16) {
      beta = cov / varB
    }
  }

  if (n >= 2) {
    let upP = 0
    let upB = 0
    let upCnt = 0
    let dnP = 0
    let dnB = 0
    let dnCnt = 0
    for (let i = 0; i < n; i++) {
      if (bRets[i]! > 0) {
        upP += pRets[i]!
        upB += bRets[i]!
        upCnt++
      } else if (bRets[i]! < 0) {
        dnP += pRets[i]!
        dnB += bRets[i]!
        dnCnt++
      }
    }
    if (upCnt >= 1 && Math.abs(upB) > 1e-9) upCapture = upP / upB
    if (dnCnt >= 1 && Math.abs(dnB) > 1e-9) downCapture = dnP / dnB
  }

  return {
    benchmarkCode,
    alignedDays,
    alignedStartDate: alignedStartDate || undefined,
    alignedEndDate: alignedEndDate || undefined,
    portfolioReturn,
    benchmarkReturn,
    excessAlpha,
    trackingError,
    informationRatio,
    beta,
    upCapture,
    downCapture,
    alignedCurve,
  }
}

/* ============================================================================
 * Walk-Forward 样本外滚动验证解析（消费 backend/pkg/backtest WalkForwardResult）
 * ============================================================================ */

export interface WalkForwardWindowItem {
  fold: number
  label: string
  trainStart: string
  trainEnd: string
  testStart: string
  testEnd: string
  purgeDays: number | null
  embargoDays: number | null
  isReturn: number | null
  oosReturn: number | null
  isSharpe: number | null
  oosSharpe: number | null
  oosMaxDrawdown: number | null
  oosRounds: number | null
  robustness: number | null
  pbo: number | null
  bestParams: Record<string, number>
  returnEfficiency: number | null
  sharpeEfficiency: number | null
}

export interface WalkForwardParamRow {
  name: string
  values: Array<number | null>
  mean: number | null
  std: number | null
  cv: number | null
  min: number | null
  max: number | null
  stable: boolean | null
}

export interface WalkForwardSummary {
  taskId: string
  taskName: string
  strategy: string
  purgeDays: number | null
  embargoDays: number | null
  windows: WalkForwardWindowItem[]
  combinedReturn: number | null
  combinedSharpe: number | null
  combinedMaxDrawdown: number | null
  combinedRounds: number | null
  meanIsReturn: number | null
  meanOosReturn: number | null
  meanIsSharpe: number | null
  meanOosSharpe: number | null
  returnEfficiencyRatio: number | null
  sharpeEfficiencyRatio: number | null
  stitchedDsr: number | null
  flags: string[]
  hasOosDecay: boolean
  paramStability: WalkForwardParamRow[]
  stitchedEquity: EquityPoint[]
}

/** 解析后端 `/api/backtest/tasks/{id}/report` 中的 WalkForwardResult，严守「没取到 ≠ 0」。 */
export function parseWalkForwardReport(
  rawReport: unknown,
  meta: { taskId?: string; taskName?: string; strategy?: string } = {},
): WalkForwardSummary | null {
  const root = asRecord(rawReport)
  const reportObj = asRecord(root.report && typeof root.report === 'object' ? root.report : root)
  const wf = asRecord(reportObj.walk_forward ?? reportObj.walkForward ?? (Array.isArray(reportObj.windows) ? reportObj : {}))
  const rawWindows = Array.isArray(wf.windows) ? (wf.windows as RawRecord[]) : []
  if (!rawWindows.length) return null

  const windows: WalkForwardWindowItem[] = rawWindows.map((w, idx) => {
    const train = asRecord(w.train)
    const test = asRecord(w.test)
    const bestRaw = asRecord(w.best)
    const bestParams: Record<string, number> = {}
    for (const [k, v] of Object.entries(bestRaw)) {
      const n = num(v)
      if (n != null) bestParams[k] = n
    }

    const isReturn = num(pick(train, 'total_return', 'totalReturn'))
    const oosReturn = num(pick(test, 'total_return', 'totalReturn'))
    const isSharpe = num(pick(train, 'sharpe'))
    const oosSharpe = num(pick(test, 'sharpe'))
    const oosMaxDrawdown = num(pick(test, 'max_drawdown', 'maxDrawdown'))
    const oosRounds = num(pick(test, 'rounds'))
    const testStart = String(pick(w, 'test_start', 'testStart') ?? '').slice(0, 10)
    const testEnd = String(pick(w, 'test_end', 'testEnd') ?? '').slice(0, 10)

    return {
      fold: idx + 1,
      label: testStart ? `F${idx + 1} (${testStart.slice(5)})` : `F${idx + 1}`,
      trainStart: String(pick(w, 'train_start', 'trainStart') ?? '').slice(0, 10),
      trainEnd: String(pick(w, 'train_end', 'trainEnd') ?? '').slice(0, 10),
      testStart,
      testEnd,
      purgeDays: num(pick(w, 'purge_days', 'purgeDays')),
      embargoDays: num(pick(w, 'embargo_days', 'embargoDays')),
      isReturn,
      oosReturn,
      isSharpe,
      oosSharpe,
      oosMaxDrawdown,
      oosRounds,
      robustness: num(pick(w, 'robustness')),
      pbo: num(pick(w, 'pbo')),
      bestParams,
      returnEfficiency: isReturn != null && isReturn > 1e-9 && oosReturn != null ? oosReturn / isReturn : null,
      sharpeEfficiency: isSharpe != null && isSharpe > 1e-9 && oosSharpe != null ? oosSharpe / isSharpe : null,
    }
  })

  const avgOf = (vals: Array<number | null>): number | null => {
    const clean = vals.filter((v): v is number => v != null && Number.isFinite(v))
    if (!clean.length) return null
    return clean.reduce((a, b) => a + b, 0) / clean.length
  }

  const combined = asRecord(wf.combined ?? reportObj.metrics)
  const combinedReturn = num(pick(combined, 'total_return', 'totalReturn'))
  const combinedSharpe = num(pick(combined, 'sharpe'))
  const combinedMaxDrawdown = num(pick(combined, 'max_drawdown', 'maxDrawdown'))
  const combinedRounds = num(pick(combined, 'rounds'))

  const meanIsReturn = avgOf(windows.map((w) => w.isReturn))
  const meanOosReturn = avgOf(windows.map((w) => w.oosReturn))
  const meanIsSharpe = num(pick(wf, 'mean_is_sharpe', 'meanIsSharpe')) ?? avgOf(windows.map((w) => w.isSharpe))
  const meanOosSharpe = avgOf(windows.map((w) => w.oosSharpe))

  const returnEfficiencyRatio =
    meanIsReturn != null && meanIsReturn > 1e-9 && meanOosReturn != null ? meanOosReturn / meanIsReturn : null
  const sharpeEfficiencyRatio =
    num(pick(wf, 'sharpe_decay', 'sharpeDecay')) ??
    (meanIsSharpe != null && meanIsSharpe > 1e-9 && (combinedSharpe ?? meanOosSharpe) != null
      ? (combinedSharpe ?? meanOosSharpe)! / meanIsSharpe
      : null)

  const flags = Array.isArray(wf.flags)
    ? wf.flags.map(String)
    : Array.isArray(reportObj.warnings)
      ? reportObj.warnings.map(String)
      : []

  const hasOosDecay =
    flags.some((f) => f.includes('样本外衰减') || /oos.*decay/i.test(f)) ||
    (sharpeEfficiencyRatio != null && sharpeEfficiencyRatio < 0.5) ||
    (combinedReturn != null && combinedReturn <= 0)

  // 参数漂移与变异系数矩阵
  const paramNameSet = new Set<string>()
  for (const w of windows) {
    for (const k of Object.keys(w.bestParams)) paramNameSet.add(k)
  }
  const paramStability: WalkForwardParamRow[] = [...paramNameSet].sort().map((name) => {
    const values = windows.map((w) => (Object.prototype.hasOwnProperty.call(w.bestParams, name) ? w.bestParams[name]! : null))
    const valid = values.filter((v): v is number => v != null && Number.isFinite(v))
    if (!valid.length) {
      return { name, values, mean: null, std: null, cv: null, min: null, max: null, stable: null }
    }
    const mean = valid.reduce((a, b) => a + b, 0) / valid.length
    const min = Math.min(...valid)
    const max = Math.max(...valid)
    let std: number | null = null
    let cv: number | null = null
    if (valid.length >= 2) {
      const variance = valid.reduce((a, x) => a + (x - mean) ** 2, 0) / (valid.length - 1)
      std = Math.sqrt(variance)
      cv = Math.abs(mean) > 1e-9 ? std / Math.abs(mean) : std === 0 ? 0 : null
    }
    return {
      name,
      values,
      mean,
      std,
      cv,
      min,
      max,
      stable: cv != null ? cv <= 0.25 : null,
    }
  })

  const rawEq = Array.isArray(reportObj.equity) ? (reportObj.equity as RawRecord[]) : []
  let peak = 0
  const stitchedEquity: EquityPoint[] = rawEq.map((pt) => {
    const eq = num(pick(pt, 'equity'))
    // 此处是指数净值，缺日线时后端会给出零占位；策略本身的零收益仍需保留。
    const benchmark = num(pick(pt, 'benchmark'))
    if (eq != null && eq > peak) peak = eq
    const dd = num(pick(pt, 'drawdown')) ?? (eq != null && peak > 0 ? -(1 - eq / peak) : null)
    return {
      day: String(pick(pt, 'day') ?? '').slice(0, 10),
      equity: eq,
      benchmark: benchmark != null && benchmark > 0 ? benchmark : null,
      drawdown: dd,
    }
  })

  return {
    taskId: meta.taskId ?? '',
    taskName: meta.taskName ?? '',
    strategy: meta.strategy ?? '',
    purgeDays: num(pick(wf, 'purge_days', 'purgeDays')) ?? windows[0]?.purgeDays ?? null,
    embargoDays: num(pick(wf, 'embargo_days', 'embargoDays')) ?? windows[0]?.embargoDays ?? null,
    windows,
    combinedReturn,
    combinedSharpe,
    combinedMaxDrawdown,
    combinedRounds,
    meanIsReturn,
    meanOosReturn,
    meanIsSharpe,
    meanOosSharpe,
    returnEfficiencyRatio,
    sharpeEfficiencyRatio,
    stitchedDsr: num(pick(wf, 'stitched_dsr', 'stitchedDsr')),
    flags,
    hasOosDecay,
    paramStability,
    stitchedEquity,
  }
}

/* ============================================================================
 * Brinson-Fachler 行业/板块归因与盘后全链路 P&L 归因瀑布
 * ============================================================================ */

export interface BrinsonSectorInput {
  sector: string
  portfolioWeight: number | null
  benchmarkWeight: number | null
  portfolioReturn: number | null
  benchmarkReturn: number | null
  tradeCount?: number | null
  pnl?: number | null
}

export interface BrinsonSectorRow {
  sector: string
  portfolioWeight: number | null
  benchmarkWeight: number | null
  activeWeight: number | null
  portfolioReturn: number | null
  benchmarkReturn: number | null
  /** A_i = (w_p,i - w_b,i) * (r_b,i - R_b) */
  allocation: number | null
  /** S_i = w_b,i * (r_p,i - r_b,i) */
  selection: number | null
  /** I_i = (w_p,i - w_b,i) * (r_p,i - r_b,i) */
  interaction: number | null
  /** A_i + S_i + I_i */
  totalActive: number | null
  tradeCount: number | null
  pnl: number | null
}

export interface BrinsonAttributionResult {
  available: boolean
  hasBenchmarkWeights: boolean
  portfolioReturn: number | null
  benchmarkReturn: number | null
  activeReturn: number | null
  totalAllocation: number | null
  totalSelection: number | null
  totalInteraction: number | null
  sectors: BrinsonSectorRow[]
  missingReason: string
}

/**
 * Brinson-Fachler (BHB) 行业归因分解：
 * - Allocation A_i = (w_p,i - w_b,i) * (r_b,i - R_b)
 * - Selection  S_i = w_b,i * (r_p,i - r_b,i)
 * - Interaction I_i = (w_p,i - w_b,i) * (r_p,i - r_b,i)
 * - 恒等式：sum(A_i + S_i + I_i) === R_p - R_b
 * 严守「没取到 ≠ 0」：缺少基准行业权重或行业收益时，归因三项严格保持 null，绝不拿 0 假造基准权重！
 */
export function computeBrinsonAttribution(
  inputs: BrinsonSectorInput[],
  opts: { benchmarkTotalReturn?: number | null } = {},
): BrinsonAttributionResult {
  if (!inputs.length) {
    return {
      available: false,
      hasBenchmarkWeights: false,
      portfolioReturn: null,
      benchmarkReturn: opts.benchmarkTotalReturn ?? null,
      activeReturn: null,
      totalAllocation: null,
      totalSelection: null,
      totalInteraction: null,
      sectors: [],
      missingReason: '暂无可归因的交易板块/行业样本',
    }
  }

  const hasAllBench = inputs.every(
    (s) =>
      s.benchmarkWeight != null &&
      Number.isFinite(s.benchmarkWeight) &&
      s.benchmarkReturn != null &&
      Number.isFinite(s.benchmarkReturn),
  )

  const hasPortfolio = inputs.some(
    (s) =>
      s.portfolioWeight != null &&
      Number.isFinite(s.portfolioWeight) &&
      s.portfolioReturn != null &&
      Number.isFinite(s.portfolioReturn),
  )

  const portfolioReturn = hasPortfolio
    ? inputs.reduce((acc, s) => {
        if (s.portfolioWeight != null && s.portfolioReturn != null) {
          return acc + s.portfolioWeight * s.portfolioReturn
        }
        return acc
      }, 0)
    : null

  const benchmarkReturn = hasAllBench
    ? inputs.reduce((acc, s) => acc + s.benchmarkWeight! * s.benchmarkReturn!, 0)
    : opts.benchmarkTotalReturn ?? null

  const activeReturn =
    portfolioReturn != null && benchmarkReturn != null ? portfolioReturn - benchmarkReturn : null

  if (!hasAllBench || benchmarkReturn == null) {
    const sectors: BrinsonSectorRow[] = inputs.map((s) => ({
      sector: s.sector,
      portfolioWeight: s.portfolioWeight,
      benchmarkWeight: s.benchmarkWeight,
      activeWeight:
        s.portfolioWeight != null && s.benchmarkWeight != null ? s.portfolioWeight - s.benchmarkWeight : null,
      portfolioReturn: s.portfolioReturn,
      benchmarkReturn: s.benchmarkReturn,
      allocation: null,
      selection: null,
      interaction: null,
      totalActive: null,
      tradeCount: s.tradeCount ?? null,
      pnl: s.pnl ?? null,
    }))
    return {
      available: hasPortfolio,
      hasBenchmarkWeights: false,
      portfolioReturn,
      benchmarkReturn,
      activeReturn,
      totalAllocation: null,
      totalSelection: null,
      totalInteraction: null,
      sectors,
      missingReason: '基准行业成分权重未下发，Brinson 配置/选股/交互保持 —（绝不填 0 伪造）',
    }
  }

  let totalAllocation = 0
  let totalSelection = 0
  let totalInteraction = 0

  const sectors: BrinsonSectorRow[] = inputs.map((s) => {
    const wp = s.portfolioWeight
    const wb = s.benchmarkWeight!
    const rp = s.portfolioReturn
    const rb = s.benchmarkReturn!

    if (wp == null || rp == null || !Number.isFinite(wp) || !Number.isFinite(rp)) {
      return {
        sector: s.sector,
        portfolioWeight: wp,
        benchmarkWeight: wb,
        activeWeight: wp != null ? wp - wb : null,
        portfolioReturn: rp,
        benchmarkReturn: rb,
        allocation: null,
        selection: null,
        interaction: null,
        totalActive: null,
        tradeCount: s.tradeCount ?? null,
        pnl: s.pnl ?? null,
      }
    }

    const activeWeight = wp - wb
    const allocation = activeWeight * (rb - benchmarkReturn)
    const selection = wb * (rp - rb)
    const interaction = activeWeight * (rp - rb)
    const totalActive = allocation + selection + interaction

    totalAllocation += allocation
    totalSelection += selection
    totalInteraction += interaction

    return {
      sector: s.sector,
      portfolioWeight: wp,
      benchmarkWeight: wb,
      activeWeight,
      portfolioReturn: rp,
      benchmarkReturn: rb,
      allocation,
      selection,
      interaction,
      totalActive,
      tradeCount: s.tradeCount ?? null,
      pnl: s.pnl ?? null,
    }
  })

  sectors.sort((a, b) => Math.abs(b.totalActive ?? 0) - Math.abs(a.totalActive ?? 0))

  return {
    available: true,
    hasBenchmarkWeights: true,
    portfolioReturn,
    benchmarkReturn,
    activeReturn,
    totalAllocation,
    totalSelection,
    totalInteraction,
    sectors,
    missingReason: '',
  }
}

/** 从交易日志 JournalTrip 按板块/题材聚合组合权重与加权收益率，可选拼入基准板块权重/收益。 */
export function buildBrinsonInputsFromJournal(
  trips: JournalTrip[],
  benchmarkSectors?: Record<string, { weight: number; return: number }> | null,
): BrinsonSectorInput[] {
  const buckets = new Map<string, { notional: number; pnl: number; count: number }>()
  let totalNotional = 0

  for (const t of trips) {
    const notional = Math.abs(t.avgEntry * t.qty)
    if (!Number.isFinite(notional) || notional <= 0) continue
    const rawSector = t.tags[0]?.trim() || BOARD_LABEL[t.board] || t.board || '未分类'
    const cur = buckets.get(rawSector) ?? { notional: 0, pnl: 0, count: 0 }
    cur.notional += notional
    cur.pnl += t.pnl ?? 0
    cur.count += 1
    buckets.set(rawSector, cur)
    totalNotional += notional
  }

  const sectorNames = new Set<string>(buckets.keys())
  if (benchmarkSectors) {
    for (const k of Object.keys(benchmarkSectors)) sectorNames.add(k)
  }

  const out: BrinsonSectorInput[] = []
  for (const sector of sectorNames) {
    const port = buckets.get(sector)
    const bench = benchmarkSectors?.[sector]
    const portfolioWeight = totalNotional > 0 ? (port ? port.notional / totalNotional : 0) : null
    const portfolioReturn = port && port.notional > 0 ? port.pnl / port.notional : bench ? 0 : null
    out.push({
      sector,
      portfolioWeight,
      benchmarkWeight: bench ? bench.weight : null,
      portfolioReturn,
      benchmarkReturn: bench ? bench.return : null,
      tradeCount: port?.count ?? 0,
      pnl: port ? port.pnl : null,
    })
  }
  return out.sort((a, b) => (b.portfolioWeight ?? 0) - (a.portfolioWeight ?? 0))
}

/**
 * 将后端 BacktestReport.brinsonAttribution 归一为 BrinsonAttributionResult（优先权威口径）。
 * 严守「没取到 ≠ 0」：基准行业权重/收益缺失时归因项严格保持 null。
 */
export function normalizeBackendBrinson(raw?: BrinsonAttribution | null): BrinsonAttributionResult | null {
  if (!raw) return null
  const sectors: BrinsonSectorRow[] = (raw.sectors ?? []).map((s) => ({
    sector: s.sector || '未分类',
    portfolioWeight: s.portfolioWeight,
    benchmarkWeight: s.benchmarkWeight,
    activeWeight:
      s.activeWeight ??
      (s.portfolioWeight != null && s.benchmarkWeight != null ? s.portfolioWeight - s.benchmarkWeight : null),
    portfolioReturn: s.portfolioReturn,
    benchmarkReturn: s.benchmarkReturn,
    allocation: s.allocation,
    selection: s.selection,
    interaction: s.interaction,
    totalActive:
      s.totalEffect ??
      (s.allocation != null && s.selection != null && s.interaction != null
        ? s.allocation + s.selection + s.interaction
        : null),
    tradeCount: null,
    pnl: null,
  }))
  const hasBenchmarkWeights =
    sectors.length > 0
      ? sectors.every((s) => s.benchmarkWeight != null && s.benchmarkReturn != null)
      : raw.allocation != null || raw.selection != null || raw.interaction != null
  const available =
    sectors.length > 0 ||
    raw.portfolioReturn != null ||
    raw.excessReturn != null ||
    raw.allocation != null ||
    raw.selection != null
  if (!available) return null
  return {
    available,
    hasBenchmarkWeights,
    portfolioReturn: raw.portfolioReturn,
    benchmarkReturn: raw.benchmarkReturn,
    activeReturn:
      raw.excessReturn ??
      (raw.portfolioReturn != null && raw.benchmarkReturn != null ? raw.portfolioReturn - raw.benchmarkReturn : null),
    totalAllocation: hasBenchmarkWeights ? raw.allocation : null,
    totalSelection: hasBenchmarkWeights ? raw.selection : null,
    totalInteraction: hasBenchmarkWeights ? raw.interaction : null,
    sectors,
    missingReason: hasBenchmarkWeights
      ? ''
      : '报告未下发基准行业成分权重，Brinson 配置/选股/交互保持 —（绝不填 0 伪造）',
  }
}

export interface PostTradeWaterfallStep {
  key: string
  label: string
  /** 收益率口径小数（如 +0.024 = +2.40%）；null 严守「没取到 ≠ 0」 */
  value: number | null
  status: 'ok' | 'missing'
  category: 'brinson' | 'execution' | 'hitl' | 'residual' | 'net'
  note: string
  /** 只作参考、不进加总：分母与净收益不同（TCA 按成交额、干预 Alpha 按每次决策），相加没有意义。 */
  memo?: boolean
}

export interface PostTradeWaterfallInput {
  brinson?: BrinsonAttributionResult | null
  trips?: JournalTrip[]
  tca?: TcaCalibrationReport | null
  overrideAlpha?: OverrideAlphaReport | null
  benchmark?: BenchmarkRelativeMetrics | null
  /** 统一期间权益分母（可选，缺省时用已平仓名义本金统一折算） */
  periodEquity?: number | null
}

/**
 * 构建盘后全链路 P&L 归因瀑布：只加总分母与净收益相同的组件，其余标 memo 只作参考。
 * - 净值取自 Brinson / 基准超额：组合收益本身已扣费，只加配置、选股、交互；
 * - 净值取自交易日志：滑点与费用同以期间分母折算，可以加总。
 * 恒等：非 memo 组件之和 + residual === netReturn（组件全缺或 netReturn 为 null 时 residual 为 null）。
 */
export function buildPostTradeWaterfall(input: PostTradeWaterfallInput): PostTradeWaterfallStep[] {
  const closedTrips = (input.trips ?? []).filter((t) => t.status === 'closed' && t.pnl != null)
  const closedNotional = closedTrips.reduce((s, t) => s + Math.abs(t.avgEntry * t.qty), 0)
  const periodDenom =
    input.periodEquity != null && Number.isFinite(input.periodEquity) && input.periodEquity > 0
      ? input.periodEquity
      : closedNotional > 0
        ? closedNotional
        : null
  const pnlAttr = closedTrips.length ? attributePnl(closedTrips) : null

  const slipFromTca = input.tca?.slippageBps != null ? -input.tca.slippageBps / 10_000 : null
  const slipFromJournal =
    pnlAttr && periodDenom != null && pnlAttr.trades > 0 ? pnlAttr.slippage / periodDenom : null

  const feesFromTca = input.tca?.feesBps != null ? -input.tca.feesBps / 10_000 : null
  const feesFromJournal =
    pnlAttr && periodDenom != null && pnlAttr.trades > 0 ? pnlAttr.fees / periodDenom : null

  const overrideImpact = input.overrideAlpha?.meanOverrideAlphaT5 ?? null
  const benchmarkBased =
    input.brinson?.activeReturn ?? input.benchmark?.excessAlpha ?? input.brinson?.portfolioReturn ?? null
  const netReturn = benchmarkBased ?? (pnlAttr && periodDenom != null ? pnlAttr.net / periodDenom : null)
  const costsAddUp = benchmarkBased == null
  const slippageImpact = costsAddUp ? (slipFromJournal ?? slipFromTca) : (slipFromTca ?? slipFromJournal)
  const feesImpact = costsAddUp ? (feesFromJournal ?? feesFromTca) : (feesFromTca ?? feesFromJournal)
  const slippageMemo = !(costsAddUp && slipFromJournal != null)
  const feesMemo = !(costsAddUp && feesFromJournal != null)

  const alloc = input.brinson?.totalAllocation ?? null
  const sel = input.brinson?.totalSelection ?? null
  const inter = input.brinson?.totalInteraction ?? null

  const componentVals = [
    alloc,
    sel,
    inter,
    slippageMemo ? null : slippageImpact,
    feesMemo ? null : feesImpact,
  ].filter(
    (v): v is number => v != null && Number.isFinite(v),
  )
  const residualVal =
    netReturn != null && Number.isFinite(netReturn) && componentVals.length > 0
      ? netReturn - componentVals.reduce((acc, v) => acc + v, 0)
      : null

  const makeStep = (
    key: string,
    label: string,
    value: number | null,
    category: PostTradeWaterfallStep['category'],
    note: string,
    memo = false,
  ): PostTradeWaterfallStep => ({
    key,
    label: memo && value != null ? `${label} · 参考` : label,
    value: value != null && Number.isFinite(value) ? value : null,
    status: value != null && Number.isFinite(value) ? 'ok' : 'missing',
    category,
    note: memo && value != null ? `${note}；分母不同，不计入加总` : note,
    ...(memo ? { memo: true } : {}),
  })

  return [
    makeStep(
      'allocation',
      'Brinson 配置效应',
      alloc,
      'brinson',
      input.brinson?.hasBenchmarkWeights ? 'A = Σ(w_p - w_b)(r_b - R_b)' : '需基准行业成分权重',
    ),
    makeStep(
      'selection',
      'Brinson 选股效应',
      sel,
      'brinson',
      input.brinson?.hasBenchmarkWeights ? 'S = Σw_b(r_p - r_b)' : '需基准行业成分收益',
    ),
    makeStep(
      'interaction',
      'Brinson 交互效应',
      inter,
      'brinson',
      input.brinson?.hasBenchmarkWeights ? 'I = Σ(w_p - w_b)(r_p - r_b)' : '需基准行业成分数据',
    ),
    makeStep(
      'tca_slippage',
      '执行冲击滑点 (TCA)',
      slippageImpact,
      'execution',
      slippageImpact == null ? '需成交滑点样本' : slippageImpact === slipFromTca ? '源自 TCA 盘口滑点 bps' : '源自交易日志信号滑点（统一期间分母）',
      slippageMemo,
    ),
    makeStep(
      'tca_fees',
      '显性税费与佣金',
      feesImpact,
      'execution',
      feesImpact == null ? '需实盘/仿真费用样本' : feesImpact === feesFromTca ? '源自 TCA 双边税费 bps' : '源自交易日志实付费用（统一期间分母）',
      feesMemo,
    ),
    makeStep(
      'hitl_override',
      'HITL 干预 Alpha (T+5)',
      overrideImpact,
      'hitl',
      overrideImpact != null ? '人工否决/放行相对影子原单均值超额' : '待 T+5 影子对照评估',
      true,
    ),
    makeStep(
      'residual',
      '残差与跨期对平 Residual',
      residualVal,
      'residual',
      residualVal != null ? '净收益 − 已归因组件之和（确保瀑布恒等对平）' : '需净收益与至少一项已归因组件',
    ),
    makeStep(
      'net_active',
      input.brinson?.activeReturn != null || input.benchmark?.excessAlpha != null ? '净主动超额收益' : '组合闭环净收益',
      netReturn,
      'net',
      netReturn != null ? '扣费后可归因净表现（与上方组件及残差恒等）' : '需净值或闭环交易样本',
    ),
  ]
}

/* ============================================================================
 * What-If 压力沙盘：与 Go 后端 whatif.go 同源的本地确定性预演回退
 * ============================================================================ */

interface SectorSensitivity {
  beta: number
  oil: number
  fx: number
  vix: number
  rate: number
}

function sectorSens(sector: string): SectorSensitivity {
  const s = sector.trim().toLowerCase()
  if (/(油|能源|coal|energy|oil)/.test(s)) return { beta: 0.9, oil: 0.45, fx: -0.1, vix: -0.001, rate: -0.0001 }
  if (/(黄金|贵金属|gold)/.test(s)) return { beta: 0.45, oil: 0.15, fx: 0.35, vix: 0.0025, rate: -0.0004 }
  if (/(航空|化工|aviation|chem)/.test(s)) return { beta: 1.05, oil: -0.35, fx: -0.4, vix: -0.002, rate: -0.0002 }
  if (/(半导体|科技|ai|算力|tech|semi)/.test(s)) return { beta: 1.35, oil: -0.08, fx: -0.45, vix: -0.0035, rate: -0.0006 }
  if (/(银行|公用|红利|bank|util)/.test(s)) return { beta: 0.65, oil: -0.02, fx: -0.1, vix: -0.0008, rate: 0.0002 }
  if (/(国债|bond|treasury)/.test(s)) return { beta: -0.1, oil: -0.02, fx: 0.05, vix: 0.0015, rate: -0.0008 }
  return { beta: 1.05, oil: -0.06, fx: -0.25, vix: -0.002, rate: -0.00025 }
}

function aShareLimitPct(symbol: string): number {
  const code = symbol.trim().toUpperCase().split('.')[0] || ''
  if (code.startsWith('300') || code.startsWith('301') || code.startsWith('688') || code.startsWith('689')) return 0.2
  if (code.startsWith('4') || code.startsWith('8') || code.startsWith('920')) return 0.3
  return 0.1
}

function round2(v: number): number {
  return Math.round(v * 100) / 100
}

function round5(v: number): number {
  return Math.round(v * 1e5) / 1e5
}

/** 演练用参考样例持仓（仅当用户主动开启演练组合时使用，绝不伪装为实盘持仓）。 */
export const DEMO_STRESS_POSITIONS: ReadonlyArray<WhatIfPositionInput> = [
  { symbol: '688981.SH', name: '中芯国际', sector: '半导体', quantity: 600, price: 88.5 },
  { symbol: '300308.SZ', name: '中际旭创', sector: 'AI算力', quantity: 300, price: 148.0 },
  { symbol: '601857.SH', name: '中国石油', sector: '能源油气', quantity: 4000, price: 8.6 },
  { symbol: '600547.SH', name: '山东黄金', sector: '黄金', quantity: 1000, price: 27.2 },
  { symbol: '601111.SH', name: '中国国航', sector: '航空', quantity: 3000, price: 7.5 },
]

/** 解析行业定向冲击：精确键优先，否则仅取首个子串命中，避免类似 'AI算力' + '算力' 双重叠加。 */
function resolveSectorShock(sector: string, shocksMap?: Record<string, number>): number {
  if (!sector || !shocksMap) return 0
  if (Object.prototype.hasOwnProperty.call(shocksMap, sector)) {
    return shocksMap[sector] ?? 0
  }
  const lower = sector.toLowerCase()
  for (const [key, val] of Object.entries(shocksMap)) {
    if (key && lower.includes(key.toLowerCase())) {
      return val
    }
  }
  return 0
}

/** 本地确定性 What-If 压力回退计算（后端离线时使用，显式标注 degraded=true）。 */
export function computeLocalWhatIf(
  req: WhatIfRequest,
  fallbackPositions: WhatIfPositionInput[],
  fallbackEquity: number | null = null,
  note = '本地确定性预演（后端 /api/backtest/what-if 离线降级）',
): WhatIfResult {
  const positions = (req.positions?.length ? req.positions : fallbackPositions).filter((p) => p.quantity > 0 && p.price > 0)
  const baseEquity = req.total_equity ?? fallbackEquity
  const shocks = req.shocks
  const out: WhatIfResult = {
    scenarioName: req.scenario_name || 'custom_stress_scenario',
    asOf: new Date().toISOString(),
    book: req.book || 'paper',
    positionsCount: positions.length,
    degraded: true,
    note,
    baseEquity,
    stressedEquity: null,
    totalMarketValue: null,
    estimatedPnl: null,
    portfolioDrawdownPct: null,
    limitDownLockedCount: null,
    suggestedR17Tier: '',
    recommendations: [],
    positions: [],
  }

  if (!positions.length) {
    out.note = '当前账本无持仓样本，无法计算组合压力回撤（可勾选演练组合进行沙盘推演）'
    out.recommendations.push('请先同步持仓快照，或开启演练组合测试压力情景')
    return out
  }

  let totalMV = 0
  let totalPnL = 0
  let lockedCount = 0
  const impacts: WhatIfPositionImpact[] = []

  for (const pos of positions) {
    const mv = pos.quantity * pos.price
    totalMV += mv
    const sector = pos.sector || ''
    const sens = sectorSens(sector)
    const beta = pos.beta != null && Number.isFinite(pos.beta) ? pos.beta : sens.beta

    const indexEffect = beta * (shocks.index_pct ?? 0)
    const oilEffect = sens.oil * (shocks.crude_oil_pct ?? 0)
    const fxEffect = sens.fx * (shocks.usdcnh_pct ?? 0)
    const vixEffect = sens.vix * (shocks.vix_delta ?? 0)
    const rateEffect = sens.rate * (shocks.rate_bps ?? 0)
    const sectorEffect = resolveSectorShock(sector, shocks.sector_shocks)
    const liqEffect = -(shocks.liquidity_haircut ?? 0)
    const rawRet = indexEffect + oilEffect + fxEffect + vixEffect + rateEffect + sectorEffect + liqEffect
    const limitPct = aShareLimitPct(pos.symbol)
    let locked = false
    let clamped = rawRet
    if (clamped <= -limitPct) {
      clamped = -limitPct
      locked = true
      lockedCount++
    } else if (clamped >= limitPct) {
      clamped = limitPct
    }

    const pnl = mv * clamped
    totalPnL += pnl
    impacts.push({
      symbol: pos.symbol.toUpperCase(),
      name: pos.name || pos.symbol,
      sector: sector || '综合',
      marketValue: round2(mv),
      stressedPrice: round2(pos.price * (1 + clamped)),
      estimatedReturnPct: round5(clamped),
      estimatedPnl: round2(pnl),
      limitDownLocked: locked,
      limitPct,
      factorBreakdown: {
        index: round5(indexEffect),
        oil: round5(oilEffect),
        fx: round5(fxEffect),
        vix: round5(vixEffect),
        rate: round5(rateEffect),
        sector: round5(sectorEffect),
        liquidity: round5(liqEffect),
      },
    })
  }

  impacts.sort((a, b) => (a.estimatedPnl ?? 0) - (b.estimatedPnl ?? 0))
  out.positions = impacts
  out.positionsCount = impacts.length
  out.totalMarketValue = round2(totalMV)
  out.estimatedPnl = round2(totalPnL)
  out.limitDownLockedCount = lockedCount

  const denom = baseEquity != null && baseEquity > 0 ? baseEquity : totalMV
  if (baseEquity != null && baseEquity > 0) {
    out.stressedEquity = round2(baseEquity + totalPnL)
  }
  if (denom > 0) {
    const dd = Math.max(0, round5(-totalPnL / denom))
    out.portfolioDrawdownPct = dd
    if (dd >= 0.08 || lockedCount >= 2) {
      out.suggestedR17Tier = 'lv3_20pct_defensive'
      out.recommendations.push('触发 R17 三级危机预警：建议总仓位降至 ≤20%，切入国债/黄金/尾盘逆回购防御')
    } else if (dd >= 0.05 || lockedCount >= 1) {
      out.suggestedR17Tier = 'lv2_40pct'
      out.recommendations.push('触发 R17 二级降仓预警：建议压缩高 Beta 仓位至 ≤40%，对跌停风险标的提前设条件单')
    } else if (dd >= 0.03) {
      out.suggestedR17Tier = 'lv1_60pct'
      out.recommendations.push('触发 R17 一级观察预警：建议总仓位控制在 ≤60%，暂停新开追高卫星单')
    } else {
      out.suggestedR17Tier = 'normal'
      out.recommendations.push('当前压力情景下组合回撤可控，维持常规风控护栏')
    }
  }
  if (lockedCount > 0) {
    out.recommendations.push(`检测到 ${lockedCount} 只持仓可能触及跌停流动性锁死，禁止盘中反复撤重，保留次日竞价逃生预案`)
  }
  return out
}

/* ============================================================================
 * 一键导出复盘快照（Markdown / PNG）
 * ============================================================================ */

export interface ReviewExportPayload {
  date: string
  book?: string
  windowDays?: number
  benchmarkLabel?: string
  reportError?: string
  title?: string
  frozen?: FrozenEmotion | null
  premium?: PremiumSummary | null
  review?: ProgramReview | null
  institutional?: InstitutionalSnapshot | null
  arenaEntries?: ArenaEntry[]
  overrideAlpha?: OverrideAlphaReport | null
  whatIf?: WhatIfResult | null
  walkForward?: WalkForwardSummary | null
  brinson?: BrinsonAttributionResult | null
  benchmark?: BenchmarkRelativeMetrics | null
}

function fmtPct(v: number | null | undefined, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${(v * 100).toFixed(digits)}%`
}

function fmtRatio(v: number | null | undefined, digits = 1): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${(v * 100).toFixed(digits)}%`
}

function fmtNum(v: number | null | undefined, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return v.toFixed(digits)
}

/** 生成结构化复盘 Markdown 快照（含 Walk-Forward、Brinson 与基准归因；所有缺失项严格显示 —）。 */
export function buildReviewMarkdown(payload: ReviewExportPayload): string {
  const scopeNote = [
    payload.book && `账本：${payload.book}`,
    payload.windowDays && `回看窗口：${payload.windowDays}D`,
    payload.benchmarkLabel && `基准：${payload.benchmarkLabel}`,
  ].filter(Boolean).map((s) => ` · ${s}`).join('')
  const lines: string[] = [
    `# ${payload.title || 'NovaTrader 复盘与绩效快照'} (${payload.date})`,
    '',
    `> 导出时间：${new Date().toISOString()}${scopeNote} · 数据纪律：没取到 ≠ 0（缺失一律显示 \`—\`）`,
    '',
  ]

  if (payload.reportError) lines.push(`> 查询异常 · ${payload.reportError}`, '')
  if (payload.frozen?.date === payload.date) {
    const f = payload.frozen
    const sealText = f.sealRate == null ? '—' : f.sealRate > 1 ? `${f.sealRate.toFixed(1)}%` : fmtRatio(f.sealRate, 1)
    lines.push(
      '## 1. 收盘情绪定稿',
      '',
      '| 涨停 | 跌停 | 炸板 | 封板率 | 空间最高板 |',
      '| ---: | ---: | ---: | ---: | ---: |',
      `| ${f.upCount ?? '—'} | ${f.downCount ?? '—'} | ${f.brokenCount ?? '—'} | ${sealText} | ${f.maxHeight != null ? `${f.maxHeight}板` : '—'} |`,
      '',
    )
  }

  if (payload.premium?.tradeDate === payload.date && payload.premium.summary?.tradeDate === payload.date) {
    const s = payload.premium.summary
    lines.push(
      '## 2. 昨日涨停今日溢价',
      '',
      `- 溢价日：${s.tradeDate} · 基准日：${s.baseDate || '—'}`,
      `- 样本：${s.sample} · 再涨停：${s.hasClose ? s.limitAgain : '—'} · 开盘溢价：${fmtPct(s.openAvg)} · 最高溢价：${fmtPct(s.highAvg)} · 收盘溢价：${s.hasClose ? fmtPct(s.closeAvg) : '—'}`,
      '',
    )
  } else if (payload.windowDays) lines.push(`## 2. 昨日涨停今日溢价`, '', `- ${payload.date} · 未取得当日溢价`, '')

  if (payload.institutional) {
    const inst = payload.institutional
    if (payload.windowDays) lines.push('> 以下为导出时的账户、策略与回测快照，历史复盘日仅用于收盘定稿和溢价。', '')
    lines.push(
      `## 3. 28 项机构级深水指标（已就绪 ${inst.availableCount}/${inst.totalCount}）`,
      '',
      '| 指标 | 读数 | 说明 |',
      '| :--- | ---: | :--- |',
    )
    for (const item of inst.metrics) {
      lines.push(`| ${item.label} | ${formatMetricValue(item)} | ${item.value === null ? item.missingReason : item.shortLabel} |`)
    }
    if (inst.extra.skewness != null || inst.extra.excessKurtosis != null) {
      lines.push(
        '',
        `- 分布高阶矩：偏度 ${fmtNum(inst.extra.skewness, 2)} · 超额峰度 ${fmtNum(inst.extra.excessKurtosis, 2)} · 换手 ${fmtNum(inst.extra.turnover, 1)}x`,
      )
    }
    lines.push('', '### 5 态 Regime 绩效矩阵', '', '| 周期状态 | 样本 | 区间收益 | 均日收益 | 胜率 | 夏普 |', '| :--- | ---: | ---: | ---: | ---: | ---: |')
    for (const cell of inst.regimeMatrix) {
      lines.push(
        `| ${cell.label} | ${cell.sample ?? '—'} | ${fmtPct(cell.totalReturn)} | ${fmtPct(cell.avgReturn)} | ${fmtRatio(cell.winRate)} | ${cell.sharpe != null ? cell.sharpe.toFixed(2) : '—'} |`,
      )
    }
    lines.push('')
  }

  if (payload.benchmark) {
    const b = payload.benchmark
    lines.push(
      `## 4. 基准相对归因 (${b.benchmarkCode})`,
      '',
      `- 对齐交易日：${b.alignedDays} · 组合收益：${fmtPct(b.portfolioReturn)} · 基准收益：${fmtPct(b.benchmarkReturn)} · 超额 Alpha：${fmtPct(b.excessAlpha)}`,
      `- 跟踪误差 TE：${fmtRatio(b.trackingError, 2)} · 信息比率 IR：${fmtNum(b.informationRatio, 2)} · Beta：${fmtNum(b.beta, 2)} · 上行/下行捕获：${fmtRatio(b.upCapture, 0)} / ${fmtRatio(b.downCapture, 0)}`,
      '',
    )
  }

  if (payload.walkForward) {
    const wf = payload.walkForward
    lines.push(
      `## 5. Walk-Forward 样本外滚动验证 (${wf.taskName || wf.strategy || wf.taskId})`,
      '',
      `- 折数：${wf.windows.length} · 合并 OOS 收益：${fmtPct(wf.combinedReturn)} · 合并 OOS 夏普：${fmtNum(wf.combinedSharpe, 2)} · OOS/IS 效率比：${fmtRatio(wf.sharpeEfficiencyRatio, 1)} · 门禁：${wf.hasOosDecay ? '样本外衰减' : '稳健通过'}`,
      '',
      '| 折次 | 测试区间 | IS 收益 | OOS 收益 | IS 夏普 | OOS 夏普 | 稳健度 |',
      '| :--- | :--- | ---: | ---: | ---: | ---: | ---: |',
    )
    for (const w of wf.windows) {
      lines.push(
        `| F${w.fold} | ${w.testStart || '—'}~${w.testEnd || '—'} | ${fmtPct(w.isReturn)} | ${fmtPct(w.oosReturn)} | ${fmtNum(w.isSharpe)} | ${fmtNum(w.oosSharpe)} | ${fmtRatio(w.robustness, 0)} |`,
      )
    }
    lines.push('')
  }

  if (payload.brinson) {
    const br = payload.brinson
    lines.push(
      '## 6. Brinson-Fachler 行业归因',
      '',
      `- 主动超额：${fmtPct(br.activeReturn)} · 配置效应 A：${fmtPct(br.totalAllocation)} · 选股效应 S：${fmtPct(br.totalSelection)} · 交互效应 I：${fmtPct(br.totalInteraction)}`,
      '',
    )
    if (br.sectors.length) {
      lines.push(
        '| 板块/行业 | 组合权重 | 基准权重 | 组合收益 | 配置 A | 选股 S | 交互 I |',
        '| :--- | ---: | ---: | ---: | ---: | ---: | ---: |',
      )
      for (const s of br.sectors.slice(0, 10)) {
        lines.push(
          `| ${s.sector} | ${fmtRatio(s.portfolioWeight, 1)} | ${fmtRatio(s.benchmarkWeight, 1)} | ${fmtPct(s.portfolioReturn)} | ${fmtPct(s.allocation)} | ${fmtPct(s.selection)} | ${fmtPct(s.interaction)} |`,
        )
      }
      lines.push('')
    }
  }

  if (payload.arenaEntries?.length) {
    lines.push(
      '## 7. Live Arena 多策略/模型赛马榜',
      '',
      '| 排名 | 名称 | 类型 | 总收益 | 最大回撤 | 夏普 | 胜率 | 20日 SIM 进度 |',
      '| ---: | :--- | :--- | ---: | ---: | ---: | ---: | ---: |',
    )
    for (const e of payload.arenaEntries.slice(0, 10)) {
      const sim = `${e.simAdmission.completedDays ?? '—'}/${e.simAdmission.requiredDays ?? 20}`
      lines.push(
        `| ${e.rank ?? '—'} | ${e.title || e.name} | ${e.kind} | ${fmtPct(e.totalReturn)} | ${fmtPct(e.maxDrawdown != null ? -Math.abs(e.maxDrawdown) : null)} | ${e.sharpe != null ? e.sharpe.toFixed(2) : '—'} | ${fmtRatio(e.winRate)} | ${sim} |`,
      )
    }
    lines.push('')
  }

  if (payload.overrideAlpha) {
    const oa = payload.overrideAlpha
    lines.push(
      '## 8. Override Alpha 人机干预四象限',
      '',
      `- 总干预：${oa.totalOverrides ?? '—'} · 已评估：${oa.evaluatedSamples ?? '—'} · T+5 均值 Alpha：${fmtPct(oa.meanOverrideAlphaT5)} · 胜率：${fmtRatio(oa.winRateT5)}`,
      `- 有效否决：${oa.quadrants.goodVeto ?? '—'} · 错失牛股：${oa.quadrants.missedWinner ?? '—'} · 人机双赢：${oa.quadrants.goodApprove ?? '—'} · 放行失误：${oa.quadrants.badApprove ?? '—'}`,
      '',
    )
  }

  if (payload.whatIf) {
    const w = payload.whatIf
    lines.push(
      '## 9. What-If 压力沙盘',
      '',
      `- 情景：${w.scenarioName}（${w.degraded ? '降级/本地预演' : '后端实时'}）`,
      `- 预估组合回撤：${fmtPct(w.portfolioDrawdownPct != null ? -Math.abs(w.portfolioDrawdownPct) : null)} · 预估盈亏：${w.estimatedPnl != null ? w.estimatedPnl.toFixed(2) : '—'} · 跌停锁死：${w.limitDownLockedCount ?? '—'} 只 · R17 档位：${w.suggestedR17Tier || '—'}`,
      '',
    )
  }

  if (payload.review?.lessons?.length) {
    // 教训要点只有 AI 复盘才有；导出后看不到页面标识，写进正文。
    lines.push(`## 10. 明日纪律（报告日 ${payload.review.date}）`, '', `> ${AI_DISCLOSURE}`, '')
    payload.review.lessons.forEach((l, i) => lines.push(`${i + 1}. ${l}`))
    lines.push('')
  }

  return lines.join('\n')
}

export function downloadBlob(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  a.remove()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}

export function downloadMarkdownSnapshot(payload: ReviewExportPayload, filename?: string): string {
  const md = buildReviewMarkdown(payload)
  const safeDate = (payload.date || 'snapshot').replace(/[^0-9A-Za-z_-]/g, '_')
  const name = filename || `NovaTrader-Review-${safeDate}.md`
  downloadBlob(new Blob([md], { type: 'text/markdown;charset=utf-8' }), name)
  return md
}

/** 渲染曜石 Obsidian 主题 PNG 复盘快照卡片（1280×860，含 10 项核心指标 + Walk-Forward + Brinson + Arena + 四象限 + Regime，零裸色）。 */
export async function exportReviewPngSnapshot(payload: ReviewExportPayload, filename?: string): Promise<boolean> {
  if (typeof document === 'undefined') return false
  const canvas = document.createElement('canvas')
  const W = 1280
  const H = 860
  const dpr = Math.min(2, window.devicePixelRatio || 1)
  canvas.width = W * dpr
  canvas.height = H * dpr
  const ctx = canvas.getContext('2d')
  if (!ctx) return false
  ctx.scale(dpr, dpr)

  const p = PALETTE
  const monoFont = '12px "IBM Plex Mono", "JetBrains Mono", Consolas, monospace'
  const sansFont = '12px "Inter", "Noto Sans SC", "Microsoft YaHei", sans-serif'

  ctx.fillStyle = p.bg0
  ctx.fillRect(0, 0, W, H)

  ctx.fillStyle = p.bg1
  ctx.strokeStyle = p.border2
  ctx.lineWidth = 1
  ctx.fillRect(20, 20, W - 40, H - 40)
  ctx.strokeRect(20.5, 20.5, W - 41, H - 41)

  ctx.fillStyle = p.text0
  ctx.font = '600 20px "Inter", "Noto Sans SC", "Microsoft YaHei", sans-serif'
  ctx.fillText(payload.title || 'NovaTrader · 机构复盘与绩效归因快照', 44, 56)

  ctx.fillStyle = p.accent
  ctx.font = '600 13px "IBM Plex Mono", Consolas, monospace'
  const badgeText = [
    payload.book || 'SIM', payload.date || '—', payload.windowDays && `${payload.windowDays}D`,
    payload.benchmarkLabel || payload.benchmark?.benchmarkCode,
  ].filter(Boolean).join(' · ')
  ctx.textAlign = 'right'
  ctx.fillText(badgeText, W - 44, 56)
  ctx.textAlign = 'left'

  ctx.strokeStyle = p.border1
  ctx.beginPath()
  ctx.moveTo(44, 72)
  ctx.lineTo(W - 44, 72)
  ctx.stroke()

  // 1. 10 项核心深水指标（5x2 布局）
  const featured = (payload.institutional?.metrics ?? []).filter((m) => m.featured).slice(0, 10)
  ctx.fillStyle = p.text2
  ctx.font = '600 12px "Inter", "Noto Sans SC", sans-serif'
  ctx.fillText(`核心指标节选 ${featured.length}/${payload.institutional?.totalCount ?? '—'} · 导出时的账户与策略快照 · 缺失值显示 —`, 44, 96)

  const cardW = (W - 88 - 4 * 12) / 5
  featured.forEach((m, idx) => {
    const col = idx % 5
    const row = Math.floor(idx / 5)
    const x = 44 + col * (cardW + 12)
    const y = 108 + row * 68
    ctx.fillStyle = p.bg2
    ctx.strokeStyle = p.border1
    ctx.fillRect(x, y, cardW, 58)
    ctx.strokeRect(x + 0.5, y + 0.5, cardW - 1, 57)

    ctx.fillStyle = p.text3
    ctx.font = '11px "Inter", "Noto Sans SC", sans-serif'
    ctx.fillText(m.shortLabel, x + 12, y + 20)

    ctx.fillStyle = m.value === null ? p.text3 : p.text0
    ctx.font = '600 16px "IBM Plex Mono", Consolas, monospace'
    ctx.fillText(formatMetricValue(m), x + 12, y + 46)
  })

  // 2. Walk-Forward OOS & Brinson 归因双栏摘要
  const midY = 268
  const halfW = (W - 88 - 16) / 2
  ctx.fillStyle = p.text2
  ctx.font = '600 12px "Inter", "Noto Sans SC", sans-serif'
  ctx.fillText('Walk-Forward 样本外稳定性', 44, midY)
  ctx.fillStyle = p.bg2
  ctx.strokeStyle = p.border1
  ctx.fillRect(44, midY + 10, halfW, 96)
  ctx.strokeRect(44.5, midY + 10.5, halfW - 1, 95)

  const wf = payload.walkForward
  ctx.font = monoFont
  ctx.fillStyle = wf ? p.text1 : p.text3
  ctx.fillText(
    wf
      ? `折数 ${wf.windows.length} · OOS/IS 效率 ${fmtRatio(wf.sharpeEfficiencyRatio, 1)} · 门禁 ${wf.hasOosDecay ? '样本外衰减' : '稳健'}`
      : '暂无 Walk-Forward 样本外报告（—）',
    60,
    midY + 42,
  )
  ctx.fillStyle = p.text2
  ctx.fillText(
    wf
      ? `合并 OOS 收益 ${fmtPct(wf.combinedReturn)} · 夏普 ${fmtNum(wf.combinedSharpe)} · 回撤 ${fmtPct(wf.combinedMaxDrawdown != null ? -Math.abs(wf.combinedMaxDrawdown) : null)}`
      : 'OOS 收益 — · 夏普 — · 回撤 —',
    60,
    midY + 74,
  )

  const rightX = 44 + halfW + 16
  ctx.fillStyle = p.text2
  ctx.font = '600 12px "Inter", "Noto Sans SC", sans-serif'
  ctx.fillText('Brinson-Fachler 归因与基准相对表现', rightX, midY)
  ctx.fillStyle = p.bg2
  ctx.strokeStyle = p.border1
  ctx.fillRect(rightX, midY + 10, halfW, 96)
  ctx.strokeRect(rightX + 0.5, midY + 10.5, halfW - 1, 95)

  const br = payload.brinson
  const bm = payload.benchmark
  ctx.font = monoFont
  ctx.fillStyle = p.text1
  ctx.fillText(
    `主动超额 ${fmtPct(br?.activeReturn ?? bm?.excessAlpha)} · IR ${fmtNum(bm?.informationRatio)} · Beta ${fmtNum(bm?.beta)}`,
    rightX + 16,
    midY + 42,
  )
  ctx.fillStyle = p.text2
  ctx.fillText(
    `配置 A ${fmtPct(br?.totalAllocation)} · 选股 S ${fmtPct(br?.totalSelection)} · 交互 I ${fmtPct(br?.totalInteraction)}`,
    rightX + 16,
    midY + 74,
  )

  // 3. Live Arena Top 5 + Override Alpha 四象限
  const row3Y = 404
  ctx.fillStyle = p.text2
  ctx.font = '600 12px "Inter", "Noto Sans SC", sans-serif'
  ctx.fillText('Live Arena 赛马榜 Top 5', 44, row3Y)
  ctx.fillStyle = p.bg2
  ctx.strokeStyle = p.border1
  ctx.fillRect(44, row3Y + 12, 680, 210)
  ctx.strokeRect(44.5, row3Y + 12.5, 679, 209)

  const entries = (payload.arenaEntries ?? []).slice(0, 5)
  if (!entries.length) {
    ctx.fillStyle = p.text3
    ctx.font = sansFont
    ctx.fillText('暂无赛马榜记录', 64, row3Y + 50)
  } else {
    entries.forEach((e, idx) => {
      const y = row3Y + 44 + idx * 36
      ctx.fillStyle = p.text3
      ctx.font = monoFont
      ctx.fillText(`#${e.rank ?? idx + 1}`, 60, y)
      ctx.fillStyle = p.text1
      ctx.font = sansFont
      ctx.fillText((e.title || e.name).slice(0, 28), 96, y)
      ctx.fillStyle = e.totalReturn == null ? p.text3 : e.totalReturn >= 0 ? p.up : p.down
      ctx.font = monoFont
      ctx.fillText(fmtPct(e.totalReturn, 1), 430, y)
      ctx.fillStyle = p.text2
      ctx.fillText(`SR ${e.sharpe != null ? e.sharpe.toFixed(2) : '—'}`, 530, y)
      ctx.fillStyle = e.simAdmission.ready ? p.success : p.accent
      ctx.fillText(`${e.simAdmission.completedDays ?? '—'}/${e.simAdmission.requiredDays ?? 20}d`, 630, y)
    })
  }

  const oaX = 744
  ctx.fillStyle = p.text2
  ctx.font = '600 12px "Inter", "Noto Sans SC", sans-serif'
  ctx.fillText('Override Alpha 人机归因四象限', oaX, row3Y)
  const oa = payload.overrideAlpha
  const quads = [
    { label: '有效否决 Veto α', val: oa?.quadrants.goodVeto ?? null, color: p.success },
    { label: '错失牛股 Missed', val: oa?.quadrants.missedWinner ?? null, color: p.warn },
    { label: '人机双赢 Dual-Win', val: oa?.quadrants.goodApprove ?? null, color: p.accent },
    { label: '放行失误 Unblocked', val: oa?.quadrants.badApprove ?? null, color: p.danger },
  ]
  const qW = (W - 44 - oaX - 12) / 2
  quads.forEach((q, idx) => {
    const col = idx % 2
    const row = Math.floor(idx / 2)
    const x = oaX + col * (qW + 12)
    const y = row3Y + 12 + row * 108
    ctx.fillStyle = colorWithAlpha(q.color, 0.1)
    ctx.strokeStyle = colorWithAlpha(q.color, 0.35)
    ctx.fillRect(x, y, qW, 98)
    ctx.strokeRect(x + 0.5, y + 0.5, qW - 1, 97)

    ctx.fillStyle = p.text2
    ctx.font = '12px "Inter", "Noto Sans SC", sans-serif'
    ctx.fillText(q.label, x + 14, y + 28)
    ctx.fillStyle = q.val == null ? p.text3 : q.color
    ctx.font = '600 24px "IBM Plex Mono", Consolas, monospace'
    ctx.fillText(q.val != null ? String(q.val) : '—', x + 14, y + 72)
  })

  // 4. 5 态情绪周期绩效热力矩阵
  const row4Y = 660
  ctx.fillStyle = p.text2
  ctx.font = '600 12px "Inter", "Noto Sans SC", sans-serif'
  ctx.fillText('5 态市场情绪周期绩效热力矩阵', 44, row4Y)
  const cells = payload.institutional?.regimeMatrix ?? []
  const rW = (W - 88 - 4 * 12) / 5
  cells.forEach((c, idx) => {
    const x = 44 + idx * (rW + 12)
    const y = row4Y + 12
    const tint =
      c.totalReturn == null
        ? p.bg2
        : colorWithAlpha(c.totalReturn >= 0 ? p.up : p.down, Math.min(0.24, Math.abs(c.totalReturn) * 2 + 0.08))
    ctx.fillStyle = tint
    ctx.strokeStyle = p.border1
    ctx.fillRect(x, y, rW, 112)
    ctx.strokeRect(x + 0.5, y + 0.5, rW - 1, 111)

    ctx.fillStyle = p.text1
    ctx.font = '600 13px "Inter", "Noto Sans SC", sans-serif'
    ctx.fillText(c.label, x + 14, y + 28)

    ctx.fillStyle = c.totalReturn == null ? p.text3 : c.totalReturn >= 0 ? p.up : p.down
    ctx.font = '600 18px "IBM Plex Mono", Consolas, monospace'
    ctx.fillText(fmtPct(c.totalReturn, 1), x + 14, y + 60)

    ctx.fillStyle = p.text3
    ctx.font = '11px "IBM Plex Mono", Consolas, monospace'
    ctx.fillText(`胜率 ${fmtRatio(c.winRate, 0)} · n=${c.sample ?? '—'}`, x + 14, y + 90)
  })

  ctx.fillStyle = p.text3
  ctx.font = '11px "IBM Plex Mono", Consolas, monospace'
  ctx.fillText(
    `NovaTrader Obsidian Institutional Review Snapshot · Generated ${new Date().toISOString().slice(0, 19).replace('T', ' ')}`,
    44,
    H - 34,
  )

  const safeDate = (payload.date || 'snapshot').replace(/[^0-9A-Za-z_-]/g, '_')
  const name = filename || `NovaTrader-Review-${safeDate}.png`
  if (typeof canvas.toBlob === 'function') {
    const blob = await new Promise<Blob | null>((resolve) => canvas.toBlob(resolve, 'image/png'))
    if (!blob) return false
    downloadBlob(blob, name)
    return true
  }
  return false
}
