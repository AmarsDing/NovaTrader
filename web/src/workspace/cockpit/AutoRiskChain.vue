<script setup lang="ts">
/**
 * 自动交易与风控 ·「风控链 R01–R17」机构级守卫面板（Wave 2）：
 * - 显式前置五大机构级护栏：
 *   1) R14 2025 合规三红线（阈值未核对时严格显示 —，绝不伪造 40%/3s/5%）；
 *   2) R17 四级危机降仓（Lv0–Lv3，离线/未核对时不展示虚假后缀）；
 *   3) 公司行动避雷器（08:30 强检联动 PB4）；
 *   4) VaR / CVaR (95%/99%) & HHI 集中度（对标 R15 熔断线，未核对显示 —）；
 *   5) PB3 严重异动停牌空间微仪表（10日+100% / 30日+200%，<8% 警戒 / <4% 50% 尾盘减半）；
 * - 支持 compactOffline 模式：嵌入中枢时折叠为紧致发丝线状态行，零重复虚线框；
 * - 降低容器查询断点至 560px，确保 1440px 下限额与 7 日拦截趋势左右并排不塌缩。
 */
import { computed, ref } from 'vue'
import type { PlaybookPosture } from '@/api/deep'
import type { RejectRecordItem, RejectTrend, RiskLimitItem } from '@/api/risk'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import { budgetTone, limitValueText } from '@/view/deck-pulse'
import {
  extractPb3Headroom,
  groupRejects,
  type PendingExposure,
  type PortfolioTailRisk,
} from '@/view/risk-scenario'
import { clock, ratioPct } from '@/utils/format'

interface RuleCatalogRow {
  code: string
  name: string
  effect: string
  summary: string
  highlight?: boolean
}

const R01_R17_CATALOG: RuleCatalogRow[] = [
  { code: 'R01', name: '授权与急停', effect: '阻断', summary: '模式与准入放行；急停仅放行人工卖出' },
  { code: 'R02', name: '行情与快照新鲜', effect: '阻断', summary: '行情延迟与账户快照时效硬闸门' },
  { code: 'R03', name: '可交易与公司行动', effect: '阻断', summary: '停牌/ST/上市天数 + 08:30 公司行动避雷黑名单' },
  { code: 'R04', name: '涨跌停与价格笼子', effect: '阻断', summary: '当日涨跌停与沪深京 2% 价格笼子钳位' },
  { code: 'R05', name: '手数规整', effect: '阻断', summary: '100 股整数倍与科创/北交最小申报单位' },
  { code: 'R06', name: '可卖与 T+1', effect: '阻断', summary: '卖出不超持仓可用，严守 T+1 锁定' },
  { code: 'R07', name: '单票仓位上限', effect: '缩量', summary: '单票市值 ≤ 权益 × max_single_pct' },
  { code: 'R08', name: '总仓与情绪系数', effect: '缩量', summary: '总持仓+在途 ≤ 权益 × max_total_pct' },
  { code: 'R09', name: '板块集中度', effect: '缩量', summary: '单板块 ≤ 权益 × max_sector_pct' },
  { code: 'R10', name: '当日开仓笔数', effect: '阻断', summary: '当日买入笔数 ≤ max_daily_buys' },
  { code: 'R11', name: '流动性参与率', effect: '缩量', summary: '成交额下限与日内参与率控制' },
  { code: 'R12', name: '可用资金校验', effect: '缩量', summary: '委托金额 ≤ 可用资金（扣在途）' },
  { code: 'R13', name: '禁止自成交', effect: '阻断', summary: '同账户同代码反向活动挂单拦截' },
  {
    code: 'R14',
    name: '2025 合规三红线',
    effect: '阻断',
    summary: '300笔/s·2万笔/日 + 撤单≤40% / 留存≥3s / 量比≤5%',
    highlight: true,
  },
  { code: 'R15', name: '日内亏损熔断', effect: '阻断', summary: '账户当日亏损锁存或市场熔断禁开仓' },
  { code: 'R16', name: '连亏保护锁定', effect: '阻断', summary: '同标的连亏或平仓冷却期内自动买单锁定' },
  {
    code: 'R17',
    name: '危机四级降仓',
    effect: '降仓',
    summary: '跌停≥50/微盘踩踏/贴水扩/DTL 触发 Lv1(60%)→Lv2(40%)→Lv3(≤20%)',
    highlight: true,
  },
]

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
  }>(),
  {
    offline: false,
    compactOffline: false,
    playbookPosture: null,
    crisisTier: null,
    riskParams: () => ({}),
    tailRisk: null,
    dailyLossLimit: null,
  },
)

const emit = defineEmits<{ (e: 'open-panel', id: string): void }>()

const viewTab = ref<'live' | 'catalog'>('live')

const byRule = computed(() => groupRejects(props.rejects))
const ruleCount = computed(() => new Map(byRule.value.map((g) => [g.rule, g.count])))

function ruleOf(it: RiskLimitItem): string {
  return /R\d{2}/.exec(it.note)?.[0] ?? /R\d{2}/.exec(it.key.toUpperCase())?.[0] ?? ''
}

const rows = computed(() =>
  props.limits
    .map((it) => {
      const unknown = it.used === -1 || it.limit <= 0
      const profitDay = it.unit === '%' && it.used < 0 && it.used !== -1
      const ratio = profitDay ? 0 : it.ratio >= 0 ? it.ratio : null
      const rule = ruleOf(it)
      return {
        key: it.key,
        name: it.name,
        note: it.note,
        rule,
        ratio,
        tone: budgetTone(ratio),
        used: unknown ? '—' : profitDay ? '今日盈利' : limitValueText(it.used, it.unit),
        limit: it.limit > 0 ? limitValueText(it.limit, it.unit) : '—',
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

/* ── R14 2025 合规三红线实时读数（严守 没取到 ≠ 0，未核对阈值一律展示 —） ─── */
function findLimit(patterns: RegExp[]): RiskLimitItem | undefined {
  return props.limits.find((it) => patterns.some((re) => re.test(it.key) || re.test(it.name) || re.test(it.note)))
}

function readParamNum(key: string): number | null {
  const params = props.riskParams || {}
  const raw = params[key] ?? params[`risk.${key}`]
  if (raw == null || raw === '') return null
  const n = Number(raw)
  return Number.isFinite(n) ? n : null
}

const r14Metrics = computed(() => {
  const cancelLim = findLimit([/cancel.*ratio/i, /撤单率/])
  const restLim = findLimit([/rest.*sec|min_order_rest/i, /留存/])
  const partLim = findLimit([/minute_part|participation/i, /量比|参与率/])
  const secLim = findLimit([/max_orders_per_sec/i, /每秒下单/])
  const dayLim = findLimit([/max_orders_per_day/i, /当日下单/])
  const r14Hits = props.rejectsReady ? (ruleCount.value.get('R14') ?? 0) : null

  const cancelMax = readParamNum('max_cancel_ratio') ?? (cancelLim && cancelLim.limit > 0 ? cancelLim.limit : null)
  const restMin = readParamNum('min_order_rest_sec') ?? (restLim && restLim.limit > 0 ? restLim.limit : null)
  const partMax = readParamNum('max_minute_participation') ?? (partLim && partLim.limit > 0 ? partLim.limit : null)
  const secMax = readParamNum('max_orders_per_sec') ?? (secLim && secLim.limit > 0 ? secLim.limit : null)
  const dayMax = readParamNum('max_orders_per_day') ?? (dayLim && dayLim.limit > 0 ? dayLim.limit : null)

  const fmtUsed = (it: RiskLimitItem | undefined, fallbackUnit: string): string => {
    if (!it || it.used < 0) return '—'
    return limitValueText(it.used, it.unit || fallbackUnit)
  }

  const fmtCount = (it: RiskLimitItem | undefined, cap: number | null): string => {
    const u = it && it.used >= 0 ? String(Math.round(it.used)) : '—'
    const c = cap != null ? String(Math.round(cap)) : '—'
    return `${u}/${c}`
  }

  const badgeTone: BadgeTone = r14Hits == null ? 'neutral' : r14Hits > 0 ? 'danger' : 'success'

  return {
    cancelLabel: cancelMax != null ? `撤单≤${ratioPct(cancelMax, 0)}` : '撤单≤—',
    restLabel: restMin != null ? `留存≥${Math.round(restMin)}s` : '留存≥—',
    partLabel: partMax != null ? `量比≤${ratioPct(partMax, 0)}` : '量比≤—',
    cancelUsed: fmtUsed(cancelLim, '%'),
    cancelTone: cancelLim && cancelLim.ratio >= 0 ? budgetTone(cancelLim.ratio) : 'ok',
    restUsed: fmtUsed(restLim, 's'),
    partUsed: fmtUsed(partLim, '%'),
    partTone: partLim && partLim.ratio >= 0 ? budgetTone(partLim.ratio) : 'ok',
    speedSecText: fmtCount(secLim, secMax),
    speedDayText: fmtCount(dayLim, dayMax),
    hits: r14Hits,
    badgeTone,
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
  if (tier === 0) return { label: 'Lv0 常态', capText: cap != null ? ratioPct(cap, 0) : '100%', tone: 'success', tier: 0 }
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
  return {
    label: '08:30 清朗',
    tone: 'success',
    blockedCount: cnt,
    detail: '配股 / 高红利税 / 面值退市 / 大额解禁均安全',
  }
})

/* ── VaR / CVaR & HHI 集中度护栏 ──────────────────────────────────────────── */
const varGuard = computed<{
  label: string
  tone: BadgeTone
  var95Text: string
  cvar95Text: string
  var99Text: string
  hhiText: string
  hhiTone: 'ok' | 'warn' | 'danger'
}>(() => {
  const tr = props.tailRisk
  const hhi = tr?.hhi ?? null
  const hhiTone: 'ok' | 'warn' | 'danger' =
    hhi == null ? 'ok' : hhi >= 0.5 ? 'danger' : hhi >= 0.35 ? 'warn' : 'ok'

  if (!tr || props.offline) {
    return {
      label: props.offline ? '离线' : '未核对',
      tone: 'neutral',
      var95Text: '—',
      cvar95Text: '—',
      var99Text: '—',
      hhiText: hhi != null ? hhi.toFixed(2) : '—',
      hhiTone,
    }
  }

  let label = '未核对'
  let tone: BadgeTone = 'neutral'
  if (tr.var95 != null) {
    if (tr.breachR15) {
      label = '越 R15 线'
      tone = 'danger'
    } else if (tr.r15Util95 != null && tr.r15Util95 >= 0.7) {
      label = '近 R15 线'
      tone = 'warn'
    } else {
      label = tr.method === 'empirical' ? '经验合规' : '参数合规'
      tone = 'success'
    }
  } else if (hhi != null) {
    label = hhiTone === 'danger' ? '集中度高' : hhiTone === 'warn' ? '集中度偏高' : '持仓分散'
    tone = hhiTone === 'danger' ? 'danger' : hhiTone === 'warn' ? 'warn' : 'success'
  }

  return {
    label,
    tone,
    var95Text: tr.var95 != null ? ratioPct(tr.var95, 2) : '—',
    cvar95Text: tr.cvar95 != null ? ratioPct(tr.cvar95, 2) : '—',
    var99Text: tr.var99 != null ? ratioPct(tr.var99, 2) : '—',
    hhiText: hhi != null ? hhi.toFixed(2) : '—',
    hhiTone,
  }
})

/* ── PB3 严重异动停牌空间微仪表（10日+100% / 30日+200%，<8% 警戒 / <4% 50%减半） ── */
const pb3Gauge = computed<{
  label: string
  tone: BadgeTone
  headroomPct: number | null
  barWidth: string
  symbol: string
  detail: string
  level: 'ok' | 'warn' | 'danger' | 'neutral'
}>(() => {
  const list = extractPb3Headroom(props.playbookPosture)
  const tightest = list[0] ?? null
  if (!tightest || props.offline) {
    return {
      label: props.offline ? '离线' : '未核对',
      tone: 'neutral',
      headroomPct: null,
      barWidth: '0%',
      symbol: '',
      detail: '10日+100% / 30日+200% · <8%警戒 <4%减半',
      level: 'neutral',
    }
  }
  const h = tightest.regNextUpHeadroomPct
  const c10 = tightest.cumReturn10dPct != null ? `+${tightest.cumReturn10dPct.toFixed(1)}%` : '—'
  const c30 = tightest.cumReturn30dPct != null ? `+${tightest.cumReturn30dPct.toFixed(1)}%` : '—'
  const trimNote = tightest.trimShares != null && tightest.trimShares > 0 ? ` · 减半 ${tightest.trimShares}股` : ''
  const proximity = h != null ? Math.max(0, Math.min(20, 20 - h)) : 0
  const barWidth = h != null ? `${Math.max(6, Math.round((proximity / 20) * 100))}%` : '0%'

  if (tightest.status === 'triggered' || (h != null && h < 4)) {
    return {
      label: '50% 减半触发',
      tone: 'danger',
      headroomPct: h,
      barWidth,
      symbol: tightest.symbol,
      detail: `10D ${c10} / 30D ${c30}${trimNote}`,
      level: 'danger',
    }
  }
  if (tightest.status === 'armed' || (h != null && h < 8)) {
    return {
      label: '异动警戒',
      tone: 'warn',
      headroomPct: h,
      barWidth,
      symbol: tightest.symbol,
      detail: `10D ${c10} / 30D ${c30}`,
      level: 'warn',
    }
  }
  return {
    label: h != null ? '安全裕度' : '待核对',
    tone: h != null ? 'success' : 'neutral',
    headroomPct: h,
    barWidth,
    symbol: tightest.symbol,
    detail: `10D ${c10} / 30D ${c30}`,
    level: h != null ? 'ok' : 'neutral',
  }
})

const catalogRows = computed(() =>
  R01_R17_CATALOG.map((item) => ({
    ...item,
    hits: props.rejectsReady ? (ruleCount.value.get(item.code) ?? 0) : null,
  })),
)
</script>

<template>
  <section class="rc-card nt-terminal-card" aria-label="风控链 R01–R17">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">风控链 R01–R17</h2>
        <NtHint
          text="Fail-Closed 确定性 Go 风控链（R01–R17）：大模型与 Kronos 永不绕过风控直接下单。显式涵盖 R14 2025 程序化交易合规三红线、R17 极端流动性四级阶梯降仓、08:30 公司行动避雷器、VaR/CVaR+HHI 集中度与 PB3 严重异动停牌空间（<8% 警戒 / <4% 尾盘减半）。"
        />
        <NtBadge v-if="offline" tone="warn">离线</NtBadge>
      </div>
      <div class="nt-card-head__actions">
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
            R01–R17 全景
          </button>
        </div>
        <button type="button" class="nd-link" @click="emit('open-panel', 'risk-chain')">规则</button>
        <button type="button" class="nd-link" @click="emit('open-panel', 'risk-report')">日报</button>
      </div>
    </header>

    <div class="rc-card__body">
      <div v-if="isCompactOfflineCollapsed" class="rc__offline-inline" role="status" aria-live="polite">
        <span class="t2">风控链 R01–R17 实时限额、拦截趋势与护栏未连接（均按 — 处理）</span>
        <span class="nt-tabular t3">R14 — · R17 — · VaR — · PB3 —</span>
      </div>

      <template v-else>
        <!-- 机构级五大硬护栏矩阵：上排 R14 / R17 / CA，下排 VaR+HHI / PB3 停牌空间 -->
        <div class="guards" aria-label="R14合规划线、R17危机降仓、公司行动避雷、VaR集中度与PB3停牌空间">
          <article class="guard">
            <div class="guard__head">
              <span class="guard__code nt-tabular">R14</span>
              <strong class="guard__title">2025 合规三红线</strong>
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

          <article class="guard">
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

          <article class="guard">
            <div class="guard__head">
              <span class="guard__code nt-tabular">CA</span>
              <strong class="guard__title">公司行动避雷器</strong>
              <NtBadge :tone="corpActionMeta.tone">{{ corpActionMeta.label }}</NtBadge>
            </div>
            <div class="guard__ca-detail" :title="corpActionMeta.detail">
              {{ corpActionMeta.detail }}
            </div>
          </article>

          <article class="guard guard--wide" aria-label="VaR/CVaR 与 HHI 集中度">
            <div class="guard__head">
              <span class="guard__code nt-tabular">VaR</span>
              <strong class="guard__title">VaR/CVaR &amp; HHI 集中度</strong>
              <NtBadge :tone="varGuard.tone">{{ varGuard.label }}</NtBadge>
            </div>
            <div class="guard__var-row nt-tabular">
              <span>
                <small class="t3">95% VaR</small>
                <strong :class="tailRisk?.breachR15 ? 'danger' : ''">{{ varGuard.var95Text }}</strong>
              </span>
              <span>
                <small class="t3">95% CVaR</small>
                <strong :class="tailRisk?.breachR15 ? 'danger' : ''">{{ varGuard.cvar95Text }}</strong>
              </span>
              <span>
                <small class="t3">99% VaR</small>
                <strong>{{ varGuard.var99Text }}</strong>
              </span>
              <span>
                <small class="t3">HHI</small>
                <strong :class="varGuard.hhiTone === 'danger' ? 'danger' : varGuard.hhiTone === 'warn' ? 'warn' : ''">
                  {{ varGuard.hhiText }}
                </strong>
              </span>
            </div>
          </article>

          <article class="guard guard--wide" :class="`is-pb3-${pb3Gauge.level}`" aria-label="PB3 严重异动停牌空间">
            <div class="guard__head">
              <span class="guard__code nt-tabular">PB3</span>
              <strong class="guard__title">严重异动停牌空间</strong>
              <NtBadge :tone="pb3Gauge.tone">{{ pb3Gauge.label }}</NtBadge>
            </div>
            <div class="guard__pb3">
              <div class="guard__pb3-top nt-tabular">
                <span v-if="pb3Gauge.symbol" class="guard__pb3-sym">{{ pb3Gauge.symbol }}</span>
                <span class="t3 guard__pb3-detail" :title="pb3Gauge.detail">{{ pb3Gauge.detail }}</span>
                <strong
                  class="guard__pb3-pct"
                  :class="pb3Gauge.level === 'danger' ? 'danger' : pb3Gauge.level === 'warn' ? 'warn' : ''"
                >
                  {{ pb3Gauge.headroomPct != null ? `余 ${pb3Gauge.headroomPct.toFixed(1)}%` : '—' }}
                </strong>
              </div>
              <div
                class="pb3-bar"
                role="img"
                :aria-label="`PB3 距 10日+100% / 30日+200% 停牌剩余空间 ${pb3Gauge.headroomPct != null ? `${pb3Gauge.headroomPct.toFixed(1)}%` : '未知'}`"
              >
                <i :style="{ width: pb3Gauge.barWidth }" />
              </div>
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
                <tr v-for="r in rows" :key="r.key" :class="`is-${r.tone}`">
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
              <li v-for="g in byRule.slice(0, 4)" :key="g.rule">
                <span class="nd-mono t3">{{ g.rule }}</span>
                <span>{{ g.name }}</span>
                <span class="nd-mono warn">{{ g.count }}</span>
                <span class="rules__syms t3">{{ g.symbols.slice(0, 3).join('、') }}</span>
              </li>
            </ul>
            <p v-else-if="rejectsReady" class="rc__empty-mini">今日 R01–R17 无拦截记录。</p>
            <p v-else class="rc__empty-mini">今日拦截记录：—（未返回）</p>

            <ul v-if="latest.length" class="recent">
              <li v-for="(r, i) in latest" :key="`${r.clientOrderId}-${i}`">
                <span class="nd-mono t3">{{ clock(r.createdAt) }}</span>
                <SymbolName :code="r.symbol" mode="inline" :clickable="false" />
                <span class="t2">{{ r.ruleName || r.rule }}</span>
                <span class="recent__why t3" :title="r.reason">{{ r.reason }}</span>
              </li>
            </ul>
          </div>
        </div>

        <!-- 视图 2：R01–R17 全景规则矩阵 -->
        <div v-else class="catalog-grid" aria-label="R01至R17完整规则链">
          <div
            v-for="item in catalogRows"
            :key="item.code"
            class="cat-row"
            :class="{ 'is-highlight': item.highlight, 'is-hit': (item.hits ?? 0) > 0 }"
            :title="item.summary"
          >
            <span class="cat-row__code nt-tabular">{{ item.code }}</span>
            <span class="cat-row__name">{{ item.name }}</span>
            <span class="cat-row__eff t3">{{ item.effect }}</span>
            <span class="cat-row__hit nt-tabular" :class="(item.hits ?? 0) > 0 ? 'warn' : 't3'">
              {{ item.hits == null ? '—' : item.hits }}
            </span>
          </div>
        </div>
      </template>
    </div>
  </section>
</template>

<style scoped>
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

.guard {
  grid-column: span 2;
  display: flex;
  flex-direction: column;
  gap: 5px;
  padding: 7px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  min-width: 0;
}

.guard--wide {
  grid-column: span 3;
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
  color: var(--nt-accent);
  flex-shrink: 0;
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

.guard__metrics span,
.guard__var-row span {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
}

.guard__metrics strong,
.guard__var-row strong {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.guard__var-row {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 4px;
  font-size: var(--nt-fs-micro);
}

.guard__metrics strong.warn,
.guard__var-row strong.warn {
  color: var(--nt-warn);
}

.guard__metrics strong.danger,
.guard__var-row strong.danger {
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
  background: var(--nt-success);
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

.guard__pb3 {
  display: flex;
  flex-direction: column;
  gap: 5px;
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
  background: var(--nt-success);
}

.guard.is-pb3-warn .pb3-bar > i {
  background: var(--nt-warn);
}

.guard.is-pb3-danger .pb3-bar > i {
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

.ubar > i {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--nt-success);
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

.rules li {
  display: grid;
  grid-template-columns: 32px minmax(0, auto) 28px minmax(0, 1fr);
  gap: 6px;
  align-items: baseline;
}

.rules__syms,
.recent__why {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.recent li {
  display: grid;
  grid-template-columns: 56px minmax(0, auto) minmax(0, auto) minmax(0, 1fr);
  gap: 6px;
  align-items: baseline;
}

.catalog-grid {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
}

.cat-row {
  display: grid;
  grid-template-columns: 30px minmax(0, 1fr) auto 24px;
  gap: 6px;
  align-items: center;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-micro);
}

.cat-row.is-highlight {
  border-color: var(--nt-accent-border);
  background: color-mix(in srgb, var(--nt-accent) 6%, var(--nt-data-bg));
}

.cat-row.is-hit {
  border-color: color-mix(in srgb, var(--nt-warn) 44%, var(--nt-border-0));
}

.cat-row__code {
  font-weight: 600;
  color: var(--nt-accent);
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

@container nd-pane (max-width: 560px) {
  .rc {
    grid-template-columns: minmax(0, 1fr);
  }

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
</style>
