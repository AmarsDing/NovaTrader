<script setup lang="ts">
/**
 * 自动交易与风控 ·「风控链 R01–R19」机构级守卫面板（Wave 2 Track D）：
 * - 完整对齐后端 R01–R19 风控规则链（导入 @/api/risk 的 RISK_RULE_CATALOG 与 RISK_DEFAULTS）；
 * - 真实读取 getRiskLimits() 的 risk.max_stock_hhi (0.15) / risk.max_sector_hhi (0.25) / risk.max_portfolio_cvar (2.5%)，
 *   严守「没取到 ≠ 0」（null / <0 一律展示 —，彻底移除危险的 0.35 / 0.50 硬编码漂移）；
 * - 呈现个股 HHI + 板块 HHI + R19 CVaR(95%) 三条实时利用率条、R04 ±2% 价格笼子与 R09 分板块敞口拆解；
 * - 渲染 PB3 全部 severeAnomalyHoldings 持仓行（绝不截断为 list[0]）；
 * - 任何限额行、R01–R19 规则卡或拦截记录均可点击在卡片内抽屉下钻明细（零 Dock 弹出）；
 * - 遵循 90-8-2 静默至越界原则（健康态中性静默，仅警戒与越界点亮）及双层 34px 标题 + 28px 副栏。
 */
import { computed, nextTick, ref } from 'vue'
import type { PlaybookPosture } from '@/api/deep'
import {
  getRiskRuleMeta,
  RISK_DEFAULTS,
  RISK_RULE_CATALOG,
  type RejectRecordItem,
  type RejectTrend,
  type RiskLimitItem,
} from '@/api/risk'
import type { Position } from '@/api/types/trade'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { budgetTone, limitValueText } from '@/view/deck-pulse'
import {
  buildSectorExposure,
  buildStress,
  extractPb3Headroom,
  groupRejects,
  type PendingExposure,
  type PortfolioTailRisk,
  type SevereAnomalyHeadroomView,
} from '@/view/risk-scenario'
import { amount, clock, ratioPct } from '@/utils/format'

const R01_R19_CATALOG = RISK_RULE_CATALOG.filter((item) => item.code !== 'R00')

const props = withDefaults(
  defineProps<{
    limits: RiskLimitItem[]
    limitsReady: boolean
    rejects: RejectRecordItem[]
    rejectsReady: boolean
    trend: RejectTrend | null
    pending: PendingExposure
    offline?: boolean
    compactOffline?: boolean
    playbookPosture?: PlaybookPosture | null
    crisisTier?: number | null
    riskParams?: Record<string, unknown>
    tailRisk?: PortfolioTailRisk | null
    dailyLossLimit?: number | null
    positions?: Position[]
    equity?: number | null
    sectorMap?: Record<string, string | undefined>
  }>(),
  {
    offline: false,
    compactOffline: false,
    playbookPosture: null,
    crisisTier: null,
    riskParams: () => ({}),
    tailRisk: null,
    dailyLossLimit: null,
    positions: () => [],
    equity: null,
    sectorMap: () => ({}),
  },
)

const emit = defineEmits<{ (e: 'open-panel', id: string): void }>()

const viewTab = ref<'live' | 'catalog' | 'cage_sector'>('live')
const drillRuleCode = ref<string>('')

const byRule = computed(() => groupRejects(props.rejects))
const ruleCount = computed(() => new Map(byRule.value.map((g) => [g.rule, g.count])))

function ruleOf(it: RiskLimitItem): string {
  return /R\d{2}/.exec(it.note)?.[0] ?? /R\d{2}/.exec(it.key.toUpperCase())?.[0] ?? ''
}

function formatLimitVal(v: number, unit: string): string {
  if (unit === 'HHI') return v.toFixed(2)
  return limitValueText(v, unit)
}

function findLimitByKey(key: string): RiskLimitItem | undefined {
  return props.limits.find((it) => it.key === key)
}

function findLimit(patterns: RegExp[]): RiskLimitItem | undefined {
  return props.limits.find((it) => patterns.some((re) => re.test(it.key) || re.test(it.name) || re.test(it.note)))
}

function readParamNum(key: string): number | null {
  const params = props.riskParams || {}
  const raw = params[key] ?? params[`risk.${key}`]
  if (raw == null || raw === '') return null
  const n = Number(raw)
  return Number.isFinite(n) && n >= 0 ? n : null
}

function validNonNeg(v: number | null | undefined): number | null {
  if (v == null || !Number.isFinite(v) || v < 0) return null
  return v
}

function validPos(v: number | null | undefined): number | null {
  if (v == null || !Number.isFinite(v) || v <= 0) return null
  return v
}

const rows = computed(() =>
  props.limits
    .map((it) => {
      const usedVal = it.used
      const limitVal = it.limit
      const ratioVal = it.ratio
      const usedKnown = usedVal != null && usedVal !== -1 && (it.unit === '%' || usedVal >= 0)
      const limitKnown = limitVal != null && limitVal > 0
      const unknown = !usedKnown || !limitKnown
      const profitDay = it.unit === '%' && usedKnown && usedVal < 0
      const ratio = profitDay ? 0 : ratioVal != null && ratioVal >= 0 ? ratioVal : null
      const rule = ruleOf(it)
      return {
        key: it.key,
        name: it.name,
        note: it.note,
        rule,
        ratio,
        tone: budgetTone(ratio),
        used: unknown ? '—' : profitDay ? '今日盈利' : formatLimitVal(usedVal, it.unit),
        limit: limitKnown ? formatLimitVal(limitVal, it.unit) : '—',
        hits: props.rejectsReady ? (ruleCount.value.get(rule) ?? 0) : null,
      }
    })
    .sort((a, b) => (b.ratio ?? -1) - (a.ratio ?? -1)),
)

const trendDays = computed(() => props.trend?.trend ?? [])
const maxRejected = computed(() => Math.max(1, ...trendDays.value.map((d) => d.rejected)))
const latest = computed(() => props.rejects.slice(0, 6))

const isCompactOfflineCollapsed = computed(
  () =>
    props.offline &&
    props.compactOffline &&
    !props.limits.length &&
    !props.rejects.length &&
    !trendDays.value.length &&
    viewTab.value === 'live',
)

const totalRejectsToday = computed<number | null>(() =>
  props.rejectsReady ? props.rejects.length : null,
)

/* ── R14 程序化交易自设保守线实时读数（严守 没取到 ≠ 0，未核对阈值一律展示 —） ─── */
const r14Metrics = computed(() => {
  const cancelLim = findLimit([/cancel.*ratio/i, /撤单率/])
  const restLim = findLimit([/rest.*sec|min_order_rest/i, /留存/])
  const partLim = findLimit([/minute_part|participation/i, /量比|参与率/])
  const secLim = findLimit([/max_orders_per_sec/i, /每秒下单/])
  const dayLim = findLimit([/max_orders_per_day/i, /当日下单/])
  const r14Hits = props.rejectsReady ? (ruleCount.value.get('R14') ?? 0) : null

  const cancelMax = readParamNum('max_cancel_ratio') ?? validPos(cancelLim?.limit)
  const restMin = readParamNum('min_order_rest_sec') ?? validPos(restLim?.limit)
  const partMax = readParamNum('max_minute_participation') ?? validPos(partLim?.limit)
  const secMax = readParamNum('max_orders_per_sec') ?? validPos(secLim?.limit)
  const dayMax = readParamNum('max_orders_per_day') ?? validPos(dayLim?.limit)

  const fmtUsed = (it: RiskLimitItem | undefined, fallbackUnit: string): string => {
    const u = validNonNeg(it?.used)
    if (u == null) return '—'
    return formatLimitVal(u, it?.unit || fallbackUnit)
  }

  const fmtCount = (it: RiskLimitItem | undefined, cap: number | null): string => {
    const uVal = validNonNeg(it?.used)
    const u = uVal != null ? String(Math.round(uVal)) : '—'
    const c = cap != null ? String(Math.round(cap)) : '—'
    return `${u}/${c}`
  }

  // 90-8-2 静默至越界：未核对与 0 拦截均保持中性，仅真实拦截点亮
  const badgeTone: BadgeTone = r14Hits != null && r14Hits > 0 ? 'danger' : 'neutral'
  const cancelRatio = validNonNeg(cancelLim?.ratio)
  const partRatio = validNonNeg(partLim?.ratio)

  return {
    cancelLabel: cancelMax != null ? `撤单≤${ratioPct(cancelMax, 0)}` : '撤单≤—',
    restLabel: restMin != null ? `留存≥${Math.round(restMin)}s` : '留存≥—',
    partLabel: partMax != null ? `量比≤${ratioPct(partMax, 0)}` : '量比≤—',
    cancelUsed: fmtUsed(cancelLim, '%'),
    cancelTone: cancelRatio != null ? budgetTone(cancelRatio) : 'unknown',
    restUsed: fmtUsed(restLim, 's'),
    partUsed: fmtUsed(partLim, '%'),
    partTone: partRatio != null ? budgetTone(partRatio) : 'unknown',
    speedSecText: fmtCount(secLim, secMax),
    speedDayText: fmtCount(dayLim, dayMax),
    hits: r14Hits,
    badgeTone,
    alerted: (r14Hits ?? 0) > 0 || (cancelRatio ?? 0) >= 0.7 || (partRatio ?? 0) >= 0.7,
  }
})

/* ── R17 四级危机降仓态势 ─────────────────────────────────────────────────── */
const activeCrisisTier = computed<number | null>(() => {
  if (props.crisisTier != null && Number.isFinite(props.crisisTier)) return props.crisisTier
  const pTier = props.playbookPosture?.activeCrisisTier
  if (pTier != null && Number.isFinite(pTier)) return pTier
  return null
})

const r17Meta = computed<{ label: string; capText: string; tone: BadgeTone; tier: number | null }>(() => {
  const tier = activeCrisisTier.value
  const cap = props.playbookPosture?.effectivePosCap
  if (tier == null) {
    return { label: props.offline ? '离线' : '未核对', capText: '—', tone: 'neutral', tier: null }
  }
  const pb5 = props.playbookPosture?.playbooks.find((p) => p.code.toUpperCase() === 'PB5')
  if (tier === 0 && pb5?.status === 'degraded_unverified') {
    return { label: '危机档未核', capText: '—', tone: 'warn', tier: null }
  }
  // 90-8-2：Lv0 常态走中性静默，仅 Lv1/Lv2/Lv3 危机降仓点亮
  if (tier === 0) return { label: 'Lv0 常态', capText: cap != null ? ratioPct(cap, 0) : '—', tone: 'neutral', tier: 0 }
  if (tier === 1) return { label: 'Lv1 警戒', capText: cap != null ? ratioPct(cap, 0) : '60%', tone: 'warn', tier: 1 }
  if (tier === 2) return { label: 'Lv2 收缩', capText: cap != null ? ratioPct(cap, 0) : '40%', tone: 'danger', tier: 2 }
  return { label: `Lv${tier} 防御`, capText: cap != null ? ratioPct(cap, 0) : '≤20%', tone: 'danger', tier: 3 }
})

/* ── 公司行动避雷器态势（联动 PB4） ───────────────────────────────────────── */
const corpActionMeta = computed<{ label: string; tone: BadgeTone; blockedCount: number | null; detail: string }>(() => {
  const pb4 = props.playbookPosture?.playbooks.find(
    (p) => p.id === 'Playbook4_CorpActionMinefield' || p.code.toUpperCase() === 'PB4',
  )
  if (!pb4) {
    return {
      label: props.offline ? '离线' : '待核对',
      tone: 'neutral',
      blockedCount: null,
      detail: '08:30 强检：配股 / 红利税 / 面值<¥1.20 / 解禁>5%',
    }
  }
  const st = pb4.status.toLowerCase()
  const cnt = pb4.triggeredSymbols.length
  if (st === 'triggered') {
    return {
      label: `拦截 ${cnt} 标的`,
      tone: 'danger',
      blockedCount: cnt,
      detail: pb4.triggeredSymbols.slice(0, 3).join('、') || pb4.reasons[0] || '命中公司行动暗礁',
    }
  }
  if (st === 'armed') {
    return {
      label: '警戒关注',
      tone: 'warn',
      blockedCount: cnt,
      detail: pb4.reasons[0] || '存在临近股权登记/解禁标的',
    }
  }
  // 只有明确待命才算安全；缺数据（degraded_unverified）写成「均安全」会让人带着配股、解禁过夜。
  if (st !== 'standby') {
    return {
      label: '缺数据未核',
      tone: 'warn',
      blockedCount: null,
      detail: pb4.reasons[0] || '公司行动数据没取到，配股、红利税、解禁均未核对',
    }
  }
  return {
    label: '08:30 清朗',
    tone: 'neutral',
    blockedCount: cnt,
    detail: '配股 / 高红利税 / 面值退市 / 大额解禁均安全',
  }
})

/* ── R18 HHI（个股 0.15 / 板块 0.25） & R19 CVaR(95%)（2.5%）利用率仪表 ───────── */
interface UtilMeter {
  key: string
  rule: string
  label: string
  usedText: string
  limitText: string
  ratio: number | null
  pctWidth: string
  tone: 'ok' | 'warn' | 'danger' | 'unknown'
}

const r18R19Meters = computed<{
  label: string
  tone: BadgeTone
  meters: UtilMeter[]
  var95Text: string
  cvar95Text: string
  var99Text: string
}>(() => {
  const stockLim = findLimitByKey('risk.max_stock_hhi')
  const sectorLim = findLimitByKey('risk.max_sector_hhi')
  const cvarLim = findLimitByKey('risk.max_portfolio_cvar')

  const stockLimitVal =
    validPos(stockLim?.limit) ?? readParamNum('max_stock_hhi') ?? (props.limitsReady ? RISK_DEFAULTS.maxStockHhi : null)
  const sectorLimitVal =
    validPos(sectorLim?.limit) ?? readParamNum('max_sector_hhi') ?? (props.limitsReady ? RISK_DEFAULTS.maxSectorHhi : null)
  const cvarLimitVal =
    validPos(cvarLim?.limit) ?? readParamNum('max_portfolio_cvar') ?? (props.limitsReady ? RISK_DEFAULTS.maxPortfolioCvar : null)

  // 用量严格优先后端 limits（null / <0 为未知），个股 HHI 其次回退 tailRisk.hhi，板块 HHI 回退 sectorExposure.sectorHhi
  const stockUsed = validNonNeg(stockLim?.used) ?? (props.offline ? null : (props.tailRisk?.hhi ?? null))
  const sectorUsed = validNonNeg(sectorLim?.used) ?? (props.offline ? null : sectorSummary.value.sectorHhi)
  const cvarUsed = validNonNeg(cvarLim?.used) ?? (props.offline ? null : (props.tailRisk?.cvar95 ?? null))

  const calcRatio = (limItem: RiskLimitItem | undefined, used: number | null, limit: number | null): number | null => {
    const r = validNonNeg(limItem?.ratio)
    if (r != null) return r
    if (used != null && limit != null && limit > 0) return used / limit
    return null
  }

  const mkMeter = (
    key: string,
    rule: string,
    label: string,
    used: number | null,
    limit: number | null,
    ratio: number | null,
    fmt: (v: number) => string,
  ): UtilMeter => ({
    key,
    rule,
    label,
    usedText: used != null ? fmt(used) : '—',
    limitText: limit != null ? fmt(limit) : '—',
    ratio,
    pctWidth: ratio != null ? `${Math.max(4, Math.min(100, Math.round(ratio * 100)))}%` : '0%',
    tone: budgetTone(ratio),
  })

  const stockRatio = calcRatio(stockLim, stockUsed, stockLimitVal)
  const sectorRatio = calcRatio(sectorLim, sectorUsed, sectorLimitVal)
  const cvarRatio = calcRatio(cvarLim, cvarUsed, cvarLimitVal)

  const meters: UtilMeter[] = [
    mkMeter('stock_hhi', 'R18', '个股 HHI', stockUsed, stockLimitVal, stockRatio, (v) => v.toFixed(2)),
    mkMeter('sector_hhi', 'R18', '板块 HHI', sectorUsed, sectorLimitVal, sectorRatio, (v) => v.toFixed(2)),
    mkMeter('portfolio_cvar', 'R19', 'CVaR(95%)', cvarUsed, cvarLimitVal, cvarRatio, (v) => ratioPct(v, 2)),
  ]

  let label = props.offline ? '离线' : '待核对'
  let tone: BadgeTone = 'neutral'
  const anyDanger = meters.some((m) => m.tone === 'danger') || Boolean(props.tailRisk?.breachR15)
  const anyWarn = meters.some((m) => m.tone === 'warn')
  const anyVerified = meters.some((m) => m.ratio != null)

  if (!props.offline) {
    if (anyDanger) {
      label = '预算告警'
      tone = 'danger'
    } else if (anyWarn) {
      label = '近红线'
      tone = 'warn'
    } else if (anyVerified) {
      label = '预算内'
      tone = 'neutral'
    }
  }

  return {
    label,
    tone,
    meters,
    var95Text: !props.offline && props.tailRisk?.var95 != null ? ratioPct(props.tailRisk.var95, 2) : '—',
    cvar95Text: !props.offline && cvarUsed != null ? ratioPct(cvarUsed, 2) : '—',
    var99Text: !props.offline && props.tailRisk?.var99 != null ? ratioPct(props.tailRisk.var99, 2) : '—',
  }
})

/* ── PB3 严重异动停牌空间：渲染全部 severeAnomalyHoldings 行（绝不截断 list[0]） ── */
const pb3AllRows = computed<SevereAnomalyHeadroomView[]>(() =>
  props.offline ? [] : extractPb3Headroom(props.playbookPosture),
)

const pb3Summary = computed<{
  label: string
  tone: BadgeTone
  level: 'ok' | 'warn' | 'danger' | 'neutral'
}>(() => {
  if (props.offline || !pb3AllRows.value.length) {
    return { label: props.offline ? '离线' : '未核对', tone: 'neutral', level: 'neutral' }
  }
  const hasTriggered = pb3AllRows.value.some(
    (x) => x.status === 'triggered' || (x.regNextUpHeadroomPct != null && x.regNextUpHeadroomPct < 4),
  )
  if (hasTriggered) return { label: '50% 减半触发', tone: 'danger', level: 'danger' }
  const hasArmed = pb3AllRows.value.some(
    (x) => x.status === 'armed' || (x.regNextUpHeadroomPct != null && x.regNextUpHeadroomPct < 8),
  )
  if (hasArmed) return { label: '异动警戒', tone: 'warn', level: 'warn' }
  return { label: `监控 ${pb3AllRows.value.length} 标的`, tone: 'neutral', level: 'ok' }
})

function pb3RowLevel(item: SevereAnomalyHeadroomView): 'ok' | 'warn' | 'danger' | 'neutral' {
  const h = item.regNextUpHeadroomPct
  if (item.status === 'triggered' || (h != null && h < 4)) return 'danger'
  if (item.status === 'armed' || (h != null && h < 8)) return 'warn'
  return h != null ? 'ok' : 'neutral'
}

function pb3BarWidth(h: number | null): string {
  if (h == null || !Number.isFinite(h)) return '0%'
  const proximity = Math.max(0, Math.min(20, 20 - h))
  return `${Math.max(6, Math.round((proximity / 20) * 100))}%`
}

/* ── R04 ±2% 价格笼子 & R09 分板块敞口拆解 ────────────────────────────────── */
const r04Hits = computed<number | null>(() => (props.rejectsReady ? (ruleCount.value.get('R04') ?? 0) : null))
const r09Hits = computed<number | null>(() => (props.rejectsReady ? (ruleCount.value.get('R09') ?? 0) : null))
const r09LimitCny = computed<number | null>(() => validPos(findLimitByKey('risk.max_sector_pct')?.limit))

const sectorSummary = computed(() => {
  const stress = buildStress(props.positions, props.equity, props.dailyLossLimit)
  return buildSectorExposure(stress.exposures, props.sectorMap, props.equity, r09LimitCny.value)
})

const catalogRows = computed(() =>
  R01_R19_CATALOG.map((item) => ({
    ...item,
    hits: props.rejectsReady ? (ruleCount.value.get(item.code) ?? 0) : null,
  })),
)

/* ── 内联规则 / 拒单下钻抽屉（零 Dock 弹出） ─────────────────────────────── */
const drillDrawer = ref<HTMLElement | null>(null)
let drillTrigger: HTMLElement | null = null

function openRiskSettings() {
  window.dispatchEvent(new CustomEvent('nt:open-config', { detail: { category: 'risk' } }))
}

function closeRuleDrill() {
  drillRuleCode.value = ''
  drillTrigger?.focus()
  drillTrigger = null
}

async function openRuleDrill(code: string, event: Event) {
  const norm = code.trim().toUpperCase()
  if (!norm) return
  if (drillRuleCode.value === norm) return closeRuleDrill()
  drillTrigger = event.currentTarget as HTMLElement
  drillRuleCode.value = norm
  await nextTick()
  drillDrawer.value?.focus({ preventScroll: true })
  drillDrawer.value?.scrollIntoView?.({ block: 'nearest' })
}

const drillMeta = computed(() => (drillRuleCode.value ? getRiskRuleMeta(drillRuleCode.value) ?? null : null))
const drillLimits = computed(() =>
  drillRuleCode.value ? rows.value.filter((r) => r.rule === drillRuleCode.value) : [],
)
const drillRejects = computed(() =>
  drillRuleCode.value
    ? props.rejects.filter((r) => (r.rule || '').toUpperCase() === drillRuleCode.value)
    : [],
)
</script>

<template>
  <section class="rc-card nt-terminal-card" aria-label="风控链 R01–R19">
    <!-- 一层 34px 标题栏 -->
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">风控链 R01–R19</h2>
        <NtHint
          text="Fail-Closed 确定性 Go 风控链（R01–R19）：大模型与 Kronos 永不绕过风控直接下单。涵盖 R04 ±2% 价格笼子、R09 板块集中度、R14 程序化交易保守线（本系统自设，交易所未公布对应数值，低于它不等于合规）、R17 四级危机降仓、R18 个股(≤0.15)/板块(≤0.25) HHI 集中度与 R19 组合 CVaR(95% ≤2.5%) 预算，以及 PB3 严重异动停牌空间。"
        />
        <NtBadge v-if="offline" tone="warn">离线</NtBadge>
        <NtBadge v-else-if="(totalRejectsToday ?? 0) > 0" tone="warn">
          今日拦截 {{ totalRejectsToday }}
        </NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <button type="button" class="nd-link" @click="openRiskSettings">参数</button>
        <button type="button" class="nd-link" @click="emit('open-panel', 'risk-report')">日报</button>
      </div>
    </header>

    <!-- 二层 28px 副栏：视图切换与 R18/R19 快览 -->
    <div class="nt-card-subbar rc-subbar">
      <div class="nd-seg" role="tablist" aria-label="风控链视图">
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="viewTab === 'live'"
          @click="viewTab = 'live'"
        >
          限额与拦截
        </button>
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="viewTab === 'catalog'"
          @click="viewTab = 'catalog'"
        >
          R01–R19 全景
        </button>
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="viewTab === 'cage_sector'"
          @click="viewTab = 'cage_sector'"
        >
          R04 笼子 &amp; R09 板块
        </button>
      </div>
      <span class="nt-tabular t3 rc-subbar__meta">
        点击规则或拒单可在内联抽屉下钻明细
      </span>
    </div>

    <div class="rc-card__body">
      <div v-if="isCompactOfflineCollapsed" class="rc__offline-inline" role="status" aria-live="polite">
        <span class="t2">风控链 R01–R19 实时限额、拦截趋势与护栏未连接（均按 — 处理）</span>
        <span class="nt-tabular t3">R14 — · R17 — · R18 HHI — · R19 CVaR —</span>
      </div>

      <template v-else>
        <!-- 机构级五大硬护栏矩阵（90-8-2 静默至越界） -->
        <div class="guards" aria-label="R14自设保守线、R17危机降仓、公司行动避雷、R18/R19集中度与尾部预算、PB3停牌空间">
          <article class="guard" :class="{ 'is-alert': r14Metrics.alerted }" tabindex="0" @keydown.enter.self="openRuleDrill('R14', $event)" @click="openRuleDrill('R14', $event)">
            <div class="guard__head">
              <span class="guard__code nt-tabular">R14</span>
              <strong class="guard__title">程序化保守线（自设）</strong>
              <NtBadge :tone="r14Metrics.badgeTone">
                {{ r14Metrics.hits != null ? `拦 ${r14Metrics.hits}` : '—' }}
              </NtBadge>
            </div>
            <div class="guard__metrics nt-tabular">
              <span>
                <small class="t3">{{ r14Metrics.cancelLabel }}</small>
                <strong :class="r14Metrics.cancelTone === 'danger' ? 'danger' : r14Metrics.cancelTone === 'warn' ? 'warn' : ''">
                  {{ r14Metrics.cancelUsed }}
                </strong>
              </span>
              <span>
                <small class="t3">{{ r14Metrics.restLabel }}</small>
                <strong>{{ r14Metrics.restUsed }}</strong>
              </span>
              <span>
                <small class="t3">{{ r14Metrics.partLabel }}</small>
                <strong :class="r14Metrics.partTone === 'danger' ? 'danger' : r14Metrics.partTone === 'warn' ? 'warn' : ''">
                  {{ r14Metrics.partUsed }}
                </strong>
              </span>
            </div>
            <div class="guard__speed nt-tabular t3">
              <span>秒速 {{ r14Metrics.speedSecText }}</span>
              <span>日单 {{ r14Metrics.speedDayText }}</span>
            </div>
          </article>

          <article class="guard" :class="{ 'is-alert': (r17Meta.tier ?? 0) >= 1 }" tabindex="0" @keydown.enter.self="openRuleDrill('R17', $event)" @click="openRuleDrill('R17', $event)">
            <div class="guard__head">
              <span class="guard__code nt-tabular">R17</span>
              <strong class="guard__title">四级危机降仓</strong>
              <NtBadge :tone="r17Meta.tone">{{ r17Meta.label }}</NtBadge>
            </div>
            <div class="guard__r17">
              <div class="r17-steps" role="img" :aria-label="`R17 危机档位 ${r17Meta.label}`">
                <i
                  v-for="lv in [0, 1, 2, 3]"
                  :key="lv"
                  :class="{
                    'is-on': r17Meta.tier !== null && lv <= r17Meta.tier,
                    'is-lv0': lv === 0,
                    'is-lv1': lv === 1,
                    'is-lv2': lv === 2,
                    'is-lv3': lv === 3,
                  }"
                />
              </div>
              <span class="nt-tabular t2 guard__r17-cap">
                权益上限 <strong>{{ r17Meta.capText }}</strong><template v-if="r17Meta.tier !== null"> · 60/40/20%</template>
              </span>
            </div>
          </article>

          <article
            class="guard"
            :class="{ 'is-alert': corpActionMeta.tone === 'warn' || corpActionMeta.tone === 'danger' }"
            tabindex="0"
            @keydown.enter.self="openRuleDrill('R03', $event)"
            @click="openRuleDrill('R03', $event)"
          >
            <div class="guard__head">
              <span class="guard__code nt-tabular">R03</span>
              <strong class="guard__title">公司行动避雷器</strong>
              <NtBadge :tone="corpActionMeta.tone">{{ corpActionMeta.label }}</NtBadge>
            </div>
            <div class="guard__ca-detail" :title="corpActionMeta.detail">
              {{ corpActionMeta.detail }}
            </div>
          </article>

          <!-- R18 HHI (0.15 / 0.25) + R19 CVaR (2.5%) 利用率条 -->
          <article
            class="guard guard--wide"
            :class="{ 'is-alert': r18R19Meters.tone === 'warn' || r18R19Meters.tone === 'danger' }"
            aria-label="R18 HHI 集中度与 R19 CVaR 预算"
          >
            <div class="guard__head">
              <span class="guard__code nt-tabular">R18/R19</span>
              <strong class="guard__title">HHI 集中度 &amp; VaR/CVaR 预算</strong>
              <NtBadge :tone="r18R19Meters.tone">{{ r18R19Meters.label }}</NtBadge>
            </div>
            <div class="hhi-meters">
              <button
                v-for="m in r18R19Meters.meters"
                :key="m.key"
                type="button"
                class="hhi-meter"
                :class="`is-${m.tone}`"
                @click="openRuleDrill(m.rule, $event)"
              >
                <span class="hhi-meter__top nt-tabular">
                  <span class="t3">{{ m.label }}</span>
                  <strong>{{ m.usedText }} <small class="t3">/ {{ m.limitText }}</small></strong>
                </span>
                <span class="ubar" :aria-label="`${m.label} 利用率 ${m.ratio != null ? ratioPct(m.ratio, 0) : '未知'}`">
                  <i :style="{ width: m.pctWidth }" />
                </span>
              </button>
            </div>
            <div class="guard__var-foot nt-tabular t3">
              <span>95% VaR {{ r18R19Meters.var95Text }}</span>
              <span>95% CVaR {{ r18R19Meters.cvar95Text }}</span>
              <span>99% VaR {{ r18R19Meters.var99Text }}</span>
            </div>
          </article>

          <!-- PB3 严重异动停牌空间：渲染全部 severeAnomalyHoldings 行 -->
          <article class="guard guard--wide" :class="`is-pb3-${pb3Summary.level}`" aria-label="PB3 严重异动停牌空间">
            <div class="guard__head">
              <span class="guard__code nt-tabular">PB3</span>
              <strong class="guard__title">严重异动停牌空间</strong>
              <NtBadge :tone="pb3Summary.tone">{{ pb3Summary.label }}</NtBadge>
            </div>
            <div v-if="pb3AllRows.length" class="pb3-list">
              <div
                v-for="item in pb3AllRows"
                :key="item.symbol"
                class="pb3-item"
                :class="`is-${pb3RowLevel(item)}`"
              >
                <div class="guard__pb3-top nt-tabular">
                  <span class="guard__pb3-sym">{{ item.symbol }}</span>
                  <span class="t3 guard__pb3-detail">
                    10D {{ item.cumReturn10dPct != null ? `+${item.cumReturn10dPct.toFixed(1)}%` : '—' }}
                    / 30D {{ item.cumReturn30dPct != null ? `+${item.cumReturn30dPct.toFixed(1)}%` : '—' }}
                    <template v-if="item.trimShares != null && item.trimShares > 0">
                      · 减半 {{ item.trimShares }}股
                    </template>
                  </span>
                  <strong
                    class="guard__pb3-pct"
                    :class="pb3RowLevel(item) === 'danger' ? 'danger' : pb3RowLevel(item) === 'warn' ? 'warn' : ''"
                  >
                    {{ item.regNextUpHeadroomPct != null ? `余 ${item.regNextUpHeadroomPct.toFixed(1)}%` : '—' }}
                  </strong>
                </div>
                <div
                  class="pb3-bar"
                  role="img"
                  :aria-label="`${item.symbol} 距停牌剩余空间 ${item.regNextUpHeadroomPct != null ? `${item.regNextUpHeadroomPct.toFixed(1)}%` : '未知'}`"
                >
                  <i :style="{ width: pb3BarWidth(item.regNextUpHeadroomPct) }" />
                </div>
              </div>
            </div>
            <div v-else class="guard__ca-detail">
              10日+100% / 30日+200% · &lt;8%警戒 &lt;4%尾盘减半（当前：{{ offline ? '离线' : '无异动持仓' }}）
            </div>
          </article>
        </div>

        <!-- 视图 1：实时限额用量 + 7日拦截趋势与明细 -->
        <div v-if="viewTab === 'live'" class="rc">
          <div class="rc__limits">
            <table v-if="rows.length" class="nd-tbl rc__tbl">
              <thead>
                <tr>
                  <th scope="col">限额</th>
                  <th scope="col" class="r">已用 / 上限</th>
                  <th scope="col" class="bar-col">用量</th>
                  <th scope="col" class="r">今日拦截</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="r in rows"
                  :key="r.key"
                  :class="[`is-${r.tone}`, { 'is-selected-row': drillRuleCode && r.rule === drillRuleCode }]"
                  tabindex="0"
                  @click="r.rule && openRuleDrill(r.rule, $event)"
                  @keydown.enter.prevent="r.rule && openRuleDrill(r.rule, $event)"
                >
                  <td :title="r.note">{{ r.name }} <span v-if="r.rule" class="t3 nd-mono">{{ r.rule }}</span></td>
                  <td class="r nd-mono">{{ r.used }}<span class="t3"> / {{ r.limit }}</span></td>
                  <td class="bar-col">
                    <span class="ubar" :aria-label="r.ratio != null ? `用量 ${ratioPct(r.ratio, 0)}` : '用量未知'">
                      <i :style="{ width: r.ratio != null ? `${Math.max(2, Math.min(100, r.ratio * 100))}%` : '0%' }" />
                    </span>
                  </td>
                  <td class="r nd-mono" :class="r.hits ? 'warn' : 't3'">{{ r.hits != null && r.hits > 0 ? r.hits : '—' }}</td>
                </tr>
              </tbody>
            </table>
            <div v-else-if="offline && !compactOffline" class="nt-offline-state rc__offline">
              <span class="nt-offline-state__badge">离线 · 没取到 ≠ 0</span>
              <span class="nt-offline-state__title">实时风控限额未返回（已用 / 上限均按 — 处理）</span>
            </div>
            <p v-else class="nd-blank">{{ offline ? '实时风控限额：—（离线）' : limitsReady ? '风控没有返回限额。' : '风控限额暂未返回。' }}</p>

            <p class="pend">
              <template v-if="pending.count">
                待执行买单与 L2 条件单 {{ pending.count }} 笔全部成交后，总仓约
                <strong class="nd-mono" :class="pending.ratioAfter != null && pending.ratioAfter > 1 ? 'danger' : ''">
                  {{ ratioPct(pending.ratioAfter, 0) }}
                </strong>
                的上限<span v-if="pending.partial" class="t3">（部分缺建议仓位）</span>
                <span v-if="pending.ratioAfter != null && pending.ratioAfter > 1" class="danger">，将触发 R08 拦截</span>
              </template>
              <template v-else>{{ offline ? '待执行买单敞口：—（离线未核对）' : '当前无待执行买单与 L2 买方敞口' }}</template>
            </p>
          </div>

          <div class="rc__rejects">
            <div v-if="trendDays.length" class="trend" role="img" :aria-label="`近 ${trendDays.length} 日拦截单数`">
              <div
                v-for="d in trendDays"
                :key="d.date"
                class="trend__col"
                :title="`${d.date}：检查 ${d.checks} 单，拦截 ${d.rejected} 单（${ratioPct(d.rejectRate, 0)}）`"
              >
                <span class="trend__bar"><i :style="{ height: `${(d.rejected / maxRejected) * 100}%` }" /></span>
                <span class="trend__n nd-mono">{{ d.rejected }}</span>
                <span class="trend__d nd-mono">{{ d.date.slice(5) }}</span>
              </div>
            </div>
            <p v-else class="rc__empty-mini">
              {{ offline ? '近 7 日拦截趋势：—（后端离线）' : '近 7 日拦截趋势暂未返回。' }}
            </p>

            <ul v-if="byRule.length" class="rules">
              <li
                v-for="g in byRule.slice(0, 5)"
                :key="g.rule"
                class="rules__item"
                tabindex="0"
                @click="openRuleDrill(g.rule, $event)"
                @keydown.enter.prevent="openRuleDrill(g.rule, $event)"
              >
                <span class="nd-mono t3">{{ g.rule }}</span>
                <span>{{ g.name }}</span>
                <span class="nd-mono warn">{{ g.count }}</span>
                <span class="rules__syms t3">{{ g.symbols.slice(0, 3).join('、') }}</span>
              </li>
            </ul>
            <p v-else-if="rejectsReady" class="rc__empty-mini">今日 R01–R19 无拦截记录。</p>
            <p v-else class="rc__empty-mini">今日拦截记录：—（未返回）</p>

            <ul v-if="latest.length" class="recent">
              <li
                v-for="(r, i) in latest"
                :key="`${r.clientOrderId}-${i}`"
                class="recent__item"
                tabindex="0"
                @click="openRuleDrill(r.rule, $event)"
                @keydown.enter.prevent="openRuleDrill(r.rule, $event)"
              >
                <span class="nd-mono t3">{{ clock(r.createdAt) }}</span>
                <SymbolName :code="r.symbol" mode="inline" :clickable="false" />
                <span class="t2">{{ r.ruleName || r.rule }}</span>
                <span class="recent__why t3" :title="r.reason">{{ r.reason }}</span>
              </li>
            </ul>
          </div>
        </div>

        <!-- 视图 2：R01–R19 全景规则矩阵（可点击内联下钻） -->
        <div v-else-if="viewTab === 'catalog'" class="catalog-grid" aria-label="R01至R19完整规则链">
          <button
            v-for="item in catalogRows"
            :key="item.code"
            type="button"
            class="cat-row"
            :class="{
              'is-hit': (item.hits ?? 0) > 0,
              'is-selected': drillRuleCode === item.code,
            }"
            :aria-pressed="drillRuleCode === item.code"
            :title="item.summary"
            @click="openRuleDrill(item.code, $event)"
          >
            <span class="cat-row__code nt-tabular">{{ item.code }}</span>
            <span class="cat-row__name">{{ item.name }}</span>
            <span class="cat-row__eff t3">{{ item.effect }}</span>
            <span class="cat-row__hit nt-tabular" :class="(item.hits ?? 0) > 0 ? 'warn' : 't3'">
              {{ item.hits == null ? '—' : item.hits }}
            </span>
          </button>
        </div>

        <!-- 视图 3：R04 ±2% 价格笼子 & R09 分板块敞口拆解 -->
        <div v-else class="rc-split" aria-label="R04价格笼子与R09分板块敞口">
          <section class="rc-panel">
            <div class="rc-panel__head">
              <strong class="rc-panel__title">R04 涨跌停 &amp; ±2% 价格笼子</strong>
              <NtBadge :tone="(r04Hits ?? 0) > 0 ? 'danger' : 'neutral'">
                今日拦截 {{ r04Hits ?? '—' }}
              </NtBadge>
            </div>
            <div class="cage-grid nt-tabular">
              <div class="cage-cell">
                <span class="t3">沪深主板 / 创业 / 科创</span>
                <strong>连续竞价 ±2%（买 ≤ 卖一×1.02 · 卖 ≥ 买一×0.98）</strong>
              </div>
              <div class="cage-cell">
                <span class="t3">北交所（.BJ）</span>
                <strong>连续竞价 ±5%（不低于基准价 ±10 个最小价位）</strong>
              </div>
              <div class="cage-cell">
                <span class="t3">保护机制</span>
                <strong>Go EMS 强制钳位 · 越界报单阻断防乌龙指与废单</strong>
              </div>
            </div>
            <div class="rc-panel__foot">
              <button type="button" class="nd-link" @click="openRuleDrill('R04', $event)">查看 R04 拦截明细</button>
            </div>
          </section>

          <section class="rc-panel">
            <div class="rc-panel__head">
              <strong class="rc-panel__title">R09 分板块敞口（HHI {{ sectorSummary.sectorHhi != null ? sectorSummary.sectorHhi.toFixed(2) : '—' }}）</strong>
              <NtBadge :tone="(r09Hits ?? 0) > 0 ? 'warn' : 'neutral'">
                今日拦截 {{ r09Hits ?? '—' }}
              </NtBadge>
            </div>
            <table v-if="sectorSummary.rows.length" class="nd-tbl rc__tbl">
              <thead>
                <tr>
                  <th scope="col">板块</th>
                  <th scope="col" class="r">标的数</th>
                  <th scope="col" class="r">市值</th>
                  <th scope="col" class="r">占权益</th>
                  <th scope="col" class="bar-col">R09 用量</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="sec in sectorSummary.rows" :key="sec.sector" :class="`is-${budgetTone(sec.limitRatio)}`">
                  <td>{{ sec.sector }}</td>
                  <td class="r nt-tabular">{{ sec.count }}</td>
                  <td class="r nt-tabular">{{ amount(sec.value) }}</td>
                  <td class="r nt-tabular">{{ ratioPct(sec.equityWeight, 1) }}</td>
                  <td class="bar-col">
                    <span class="ubar">
                      <i :style="{ width: sec.limitRatio != null ? `${Math.max(4, Math.min(100, sec.limitRatio * 100))}%` : '0%' }" />
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
            <p v-else class="rc__empty-mini">当前账本无有效计价持仓板块敞口。</p>
          </section>
        </div>

        <!-- 内联规则 / 拒单下钻抽屉（零 Dock 弹出） -->
        <aside v-if="drillRuleCode" ref="drillDrawer" tabindex="-1" class="rc-drawer" aria-label="规则与拒单下钻抽屉" @keydown.esc.stop.prevent="closeRuleDrill">
          <div class="rc-drawer__head">
            <div class="rc-drawer__title">
              <span class="guard__code nt-tabular">{{ drillRuleCode }}</span>
              <strong>{{ drillMeta?.name || '风控规则详情' }}</strong>
              <NtBadge v-if="drillMeta" tone="neutral">{{ drillMeta.effect }}</NtBadge>
              <NtBadge :tone="drillRejects.length > 0 ? 'warn' : 'neutral'">
                命中 {{ rejectsReady ? drillRejects.length : '—' }}
              </NtBadge>
            </div>
            <NtButton size="sm" variant="quiet" @click="closeRuleDrill">收起</NtButton>
          </div>
          <p v-if="drillMeta?.summary" class="rc-drawer__sum">规则说明（参考） · {{ drillMeta.summary }}</p>
          <div v-if="drillLimits.length" class="rc-drawer__lims nt-tabular">
            <strong>账户限额（已用 / 上限）</strong>
            <span v-for="lim in drillLimits" :key="lim.key" class="rc-drawer__lim">
              {{ lim.name }}：{{ lim.used }} / {{ lim.limit }}
            </span>
          </div>
          <div v-if="drillRejects.length" class="rc-drawer__table-wrap">
            <table class="nd-tbl rc__tbl">
              <thead>
                <tr>
                  <th scope="col">时间</th>
                  <th scope="col">标的</th>
                  <th scope="col" class="r">申报/放行</th>
                  <th scope="col">拦截原因</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(rj, idx) in drillRejects.slice(0, 12)" :key="`${rj.clientOrderId}-${idx}`">
                  <td class="nt-tabular t3">{{ clock(rj.createdAt) }}</td>
                  <td><SymbolName :code="rj.symbol" mode="inline" :clickable="false" /></td>
                  <td class="r nt-tabular">{{ rj.volumeReq }} → {{ rj.volumeFinal }}</td>
                  <td class="recent__why" :title="rj.reason">{{ rj.reason || '—' }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p v-else class="rc__empty-mini">今日 {{ drillRuleCode }} {{ rejectsReady ? '暂无拒单记录。' : '拒单记录未返回。' }}</p>
        </aside>
      </template>
    </div>
  </section>
</template>

<style scoped>
.rc-subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 28px;
  min-height: 28px;
  padding: 0 var(--nt-sp-3);
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.rc-subbar__meta {
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.rc-card__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.rc__offline-inline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
}

.guards {
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
  gap: var(--nt-sp-2);
}

.guard:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.guard {
  grid-column: span 2;
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  min-width: 0;
  cursor: pointer;
}

.guard:hover {
  border-color: var(--nt-border-2);
}

.guard--wide {
  grid-column: span 3;
  cursor: default;
}

.guard.is-alert {
  border-color: color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-0));
}

.guard.is-pb3-warn {
  border-color: color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-0));
}

.guard.is-pb3-danger {
  border-color: color-mix(in srgb, var(--nt-danger) 48%, var(--nt-border-0));
  background: color-mix(in srgb, var(--nt-danger) 6%, var(--nt-data-bg));
}

.guard__head {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.guard__code {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-2);
  flex-shrink: 0;
}

.guard.is-alert .guard__code,
.guard.is-pb3-warn .guard__code {
  color: var(--nt-warn);
}

.guard.is-pb3-danger .guard__code {
  color: var(--nt-danger);
}

.guard__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  flex: 1 1 auto;
  min-width: 0;
}

.guard__metrics {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 4px;
  font-size: var(--nt-fs-micro);
}

.guard__metrics span {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
}

.guard__metrics strong {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.guard__metrics strong.warn {
  color: var(--nt-warn);
}

.guard__metrics strong.danger {
  color: var(--nt-danger);
}

.guard__speed {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
}

.guard__r17 {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.r17-steps {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 4px;
  height: 5px;
}

.r17-steps i {
  display: block;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
}

.r17-steps i.is-on.is-lv0 {
  background: var(--nt-text-3);
}

.r17-steps i.is-on.is-lv1 {
  background: var(--nt-warn);
}

.r17-steps i.is-on.is-lv2,
.r17-steps i.is-on.is-lv3 {
  background: var(--nt-danger);
}

.guard__r17-cap {
  font-size: var(--nt-fs-micro);
}

.guard__r17-cap strong {
  color: var(--nt-text-1);
}

.guard__ca-detail {
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* R18 HHI & R19 CVaR 三条利用率微条 */
.hhi-meters {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.hhi-meter {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 4px 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.hhi-meter:hover {
  border-color: var(--nt-border-2);
}

.hhi-meter__top {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  overflow-wrap: anywhere;
  gap: 4px;
  font-size: var(--nt-fs-micro);
}

.hhi-meter__top strong {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.hhi-meter.is-warn .hhi-meter__top strong {
  color: var(--nt-warn);
}

.hhi-meter.is-danger .hhi-meter__top strong {
  color: var(--nt-danger);
}

.guard__var-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
}

/* PB3 全部持仓行 */
.pb3-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
  max-height: 140px;
  overflow-y: auto;
}

.pb3-item {
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.guard__pb3-top {
  display: flex;
  align-items: baseline;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  min-width: 0;
}

.guard__pb3-sym {
  font-weight: 600;
  color: var(--nt-text-1);
  flex-shrink: 0;
}

.guard__pb3-detail {
  flex: 1 1 auto;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.guard__pb3-pct {
  flex-shrink: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.pb3-bar {
  height: 4px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
  overflow: hidden;
}

.pb3-bar > i {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--nt-text-3);
}

.pb3-item.is-warn .pb3-bar > i {
  background: var(--nt-warn);
}

.pb3-item.is-danger .pb3-bar > i {
  background: var(--nt-danger);
}

.rc {
  display: grid;
  grid-template-columns: minmax(0, 1.15fr) minmax(0, 1fr);
  gap: var(--nt-sp-2);
  min-width: 0;
}

.rc__limits,
.rc__rejects {
  min-width: 0;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-bg);
}

.rc__limits {
  overflow-x: auto;
}

.rc__rejects {
  padding: 10px 12px;
}

.rc__tbl th:first-child,
.rc__tbl td:first-child {
  padding-left: 10px;
}

.rc__tbl th:last-child,
.rc__tbl td:last-child {
  padding-right: 10px;
}

.rc__tbl td {
  height: 30px;
  font-size: var(--nt-fs-caption);
}

.rc__tbl tr.is-selected-row {
  background: var(--nt-bg-3);
}

.rc__offline {
  margin: var(--nt-sp-2);
}

.bar-col {
  width: 72px;
}

.ubar {
  display: block;
  height: 4px;
  overflow: hidden;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
}

/* 90-8-2 静默至越界：正常态中性灰，仅 warn / danger 点亮 */
.ubar > i {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--nt-text-3);
}

.is-warn .ubar > i {
  background: var(--nt-warn);
}

.is-danger .ubar > i {
  background: var(--nt-danger);
}

.pend {
  margin: 0;
  padding: 8px 10px 9px;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.trend {
  display: flex;
  align-items: flex-end;
  gap: 6px;
  height: 78px;
  padding-top: 4px;
}

.trend__col {
  flex: 1;
  display: grid;
  justify-items: center;
  gap: 2px;
  min-width: 0;
}

.trend__bar {
  display: flex;
  align-items: flex-end;
  width: 100%;
  max-width: 22px;
  height: 44px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  overflow: hidden;
}

.trend__bar > i {
  display: block;
  width: 100%;
  background: var(--nt-warn);
}

.trend__n {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.trend__d {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.rc__empty-mini {
  margin: 0 0 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.rules,
.recent {
  display: grid;
  gap: 4px;
  margin: 8px 0 0;
  padding: 8px 0 0;
  border-top: 1px solid var(--nt-border-0);
  list-style: none;
  font-size: var(--nt-fs-micro);
}

.rules__item {
  display: grid;
  grid-template-columns: 32px minmax(0, auto) 28px minmax(0, 1fr);
  gap: 6px;
  align-items: baseline;
  padding: 2px 4px;
  border-radius: var(--nt-radius-s);
  cursor: pointer;
}

.rules__item:hover,
.recent__item:hover {
  background: var(--nt-bg-2);
}

.rules__syms,
.recent__why {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.recent__item {
  display: grid;
  grid-template-columns: 56px minmax(0, auto) minmax(0, auto) minmax(0, 1fr);
  gap: 6px;
  align-items: baseline;
  padding: 2px 4px;
  border-radius: var(--nt-radius-s);
  cursor: pointer;
}

.catalog-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
}

.cat-row {
  display: grid;
  grid-template-columns: 32px minmax(0, 1fr) auto 24px;
  gap: 6px;
  align-items: center;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  color: inherit;
  font: inherit;
  font-size: var(--nt-fs-micro);
  text-align: left;
  cursor: pointer;
}

.cat-row:hover {
  border-color: var(--nt-border-2);
  background: var(--nt-bg-2);
}

.cat-row.is-selected {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.cat-row.is-hit {
  border-color: color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-0));
}

.cat-row__code {
  font-weight: 600;
  color: var(--nt-text-2);
}

.cat-row.is-hit .cat-row__code {
  color: var(--nt-warn);
}

.cat-row__name {
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.cat-row__eff {
  white-space: nowrap;
}

.cat-row__hit {
  text-align: right;
  font-weight: 600;
}

/* R04 笼子 & R09 板块视图 */
.rc-split {
  display: grid;
  grid-template-columns: minmax(0, 1fr) minmax(0, 1.2fr);
  gap: var(--nt-sp-2);
}

.rc-panel {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  min-width: 0;
}

.rc-panel__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
}

.rc-panel__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.rc-panel__foot {
  display: flex;
  justify-content: flex-end;
}

.cage-grid {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.cage-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  border: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
}

.cage-cell strong {
  color: var(--nt-text-1);
  font-weight: 500;
}

/* 内联下钻抽屉 */
.rc-drawer {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: 10px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-data-inset);
}

.rc-drawer__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
}

.rc-drawer__title {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.rc-drawer__sum {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.rc-drawer__lims {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-1);
}

.rc-drawer__lim {
  padding: 2px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-0);
}

.rc-drawer__table-wrap {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-bg);
  overflow-x: auto;
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

.warn {
  color: var(--nt-warn);
}

.danger {
  color: var(--nt-danger);
}

@container nd-pane (max-width: 920px) {
  .rc,
  .rc-split {
    grid-template-columns: minmax(0, 1fr);
  }

  .guard--wide {
    grid-column: span 6;
  }
}

@container nd-pane (max-width: 560px) {
  .catalog-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }

  .guards {
    grid-template-columns: minmax(0, 1fr);
  }

  .guard,
  .guard--wide {
    grid-column: span 1;
  }
}

@container nd-pane (max-width: 440px) {
  .hhi-meters {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
