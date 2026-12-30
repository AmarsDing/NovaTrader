<script lang="ts">
export type EvidenceDockTab = 'attribution' | 'debate' | 'hitl'

export interface HitlReasonTag {
  code: string
  label: string
}

export interface HitlStatusSummary {
  count: number
  remainingSec: number | null
  tone: 'accent' | 'warn' | 'danger'
  expired: boolean
}

export const HITL_REASON_TAGS: readonly HitlReasonTag[] = [
  { code: 'macro_risk', label: '宏观外围突变' },
  { code: 'liquidity_thin', label: '流动性/封单不足' },
  { code: 'news_unverified', label: '消息证伪/兑现' },
  { code: 'thesis_confirmed', label: '主线龙头共振' },
  { code: 'size_control', label: '风控降仓控制' },
] as const

/** 根据命中的 L2 异常闸门推导最贴切的默认归因标签，减少交易员二次点选摩擦。 */
export function defaultHitlReasonFor(triggers: readonly { code?: string; name?: string; detail?: string }[]): string {
  const joined = triggers.map((g) => `${g.code ?? ''} ${g.name ?? ''} ${g.detail ?? ''}`).join(' ').toLowerCase()
  if (/封单|流动性|滑点|liquidity|seal|volume/.test(joined)) return 'liquidity_thin'
  if (/消息|公告|舆情|news|rumor|intel/.test(joined)) return 'news_unverified'
  if (/外围|宏观|情绪|熔断|macro|grai|regime|breaker/.test(joined)) return 'macro_risk'
  if (/仓位|集中|偏离|异动|分歧|size|hhi|cvar|r\d\d/.test(joined)) return 'size_control'
  return 'size_control'
}
</script>

<script setup lang="ts">
/**
 * 右侧证据与裁决舱（DeckEvidenceDock · 曜石 Obsidian）：
 * 紧凑 34px 单行三页签，零视觉堆砌：
 * - Tab 1：归因与排雷（真实 getDriverAttributions TreeSHAP 瀑布 base_prob -> final_prob + role_tag + invalidation_cond + 真实 listCalendar/listLimits/getRegRisk/listLhbSeatProfiles 驱动六大排雷 + 顶部 --nt-danger Veto 横幅压暗 Alpha 分）；
 * - Tab 2：红蓝对抗（NtDebatePanel 多方逻辑 / 空方事前验尸 / 裁决与证伪红线，真实推导 validatorPassed + @select-citation 完整跳转）；
 * - Tab 3：HITL 裁决票（L2 异常闸门 180s 倒计时 + 上下文默认归因标签 + 0s 到期自动刷新 + 减半仓预测股数预览）。
 * 严格遵循「没取到 ≠ 0」：彻底清除任何伪造 SHAP 公式或硬编码 validatorPassed=true。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  decideHitlTicket,
  listHitlPending,
  type HitlDecisionAction,
  type HitlTicket,
} from '@/api/hitl'
import { listCalendar, type CalendarEvent } from '@/api/intel'
import { getBars, getRegRisk, listLimits, type LimitBoard, type QuoteView, type RegRisk } from '@/api/market'
import { listLhbSeatProfiles, type LhbSeatProfile } from '@/api/regime'
import { getDriverAttributions, type DriverAttribution } from '@/api/strategy'
import NtDebatePanel, {
  type DebateCitation,
  type DebateJudgeReport,
  type DebateSideReport,
} from '@/display/NtDebatePanel.vue'
import NtRedFlagChecklist, { type RedFlagItem } from '@/display/NtRedFlagChecklist.vue'
import SymbolName from '@/display/SymbolName.vue'
import { useAuthStore } from '@/stores/auth'
import { useMarketStore } from '@/stores/market'
import { useSecurityStore } from '@/stores/security'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtModal from '@/ui/NtModal.vue'
import NtHint from '@/ui/NtHint.vue'
import { getShellBridge } from '@/ui/shell-bridge'
import { useToast } from '@/ui/useToast'
import { minBuyLot, roundBuyShares } from '@/utils/ashare-lot'
import { messageOf, price, ratioPct, sideLabel, strategyLabel } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { formatDate, parseTime } from '@/utils/time'
import type { DeskTicket } from '@/view/decision-desk'
import NtAttributionWaterfall, { type ShapDriverItem } from '@/viz/NtAttributionWaterfall.vue'
import DeckDebateHistory from './DeckDebateHistory.vue'

const HITL_DEFAULT_TTL_SEC = 180
const HITL_POLL_MS = 15_000

const props = withDefaults(
  defineProps<{
    ticket: DeskTicket | null
    symbol: string
    quote?: QuoteView | null
    /** 外部时钟（毫秒），驱动 HITL 倒计时平滑刷新。 */
    nowMs?: number
    /** 可选外部注入的 HITL 待裁决列表（不传则组件内部调用 listHitlPending 自动拉取）。 */
    externalPending?: HitlTicket[] | null
    /** 可选外部受控页签（用于 CommandDeck 右栏统一顶栏切换）。 */
    activeTab?: EvidenceDockTab
    /** 隐藏内部页签头（当宿主统一渲染右栏顶栏时设为 true）。 */
    hideHeader?: boolean
  }>(),
  {
    quote: null,
    nowMs: 0,
    externalPending: null,
    activeTab: undefined,
    hideHeader: false,
  },
)

const emit = defineEmits<{
  (e: 'open-ai'): void
  (e: 'hitl-decided', ticket: HitlTicket): void
  (e: 'select-citation', citation: DebateCitation): void
  (e: 'update:activeTab', tab: EvidenceDockTab): void
  (e: 'hitl-status', summary: HitlStatusSummary): void
}>()

const auth = useAuthStore()
const market = useMarketStore()
const security = useSecurityStore()
const toast = useToast()

const innerTab = ref<EvidenceDockTab>(props.activeTab ?? 'attribution')
watch(
  () => props.activeTab,
  (next) => {
    if (next) innerTab.value = next
  },
)
const activeTab = computed<EvidenceDockTab>({
  get: () => props.activeTab ?? innerTab.value,
  set: (tab) => {
    innerTab.value = tab
    emit('update:activeTab', tab)
  },
})

const localNow = ref(serverNow())
let tickTimer: ReturnType<typeof setInterval> | null = null
let pollTimer: ReturnType<typeof setInterval> | null = null
let disposed = false

const effectiveNow = computed(() => (props.nowMs && props.nowMs > 0 ? props.nowMs : localNow.value))
const activeSymbol = computed(() => (props.ticket?.symbol || props.symbol || '').trim().toUpperCase())

/* ── Tab 1: 真实 TreeSHAP 驱动归因（getDriverAttributions）+ 真实六大排雷源 ── */

const attribution = ref<DriverAttribution | null>(null)
const attributionLoading = ref(false)
const calendarEvents = ref<CalendarEvent[] | null>(null)
const limitBoards = ref<LimitBoard[] | null>(null)
const regRisk = ref<RegRisk | null>(null)
const lhbSeats = ref<LhbSeatProfile[] | null>(null)

const dailyBias = ref<{ close: number; ma5: number; time: string } | null>(null)
const detail = ref<{ title: string; text: string } | null>(null)

function showDriver(item: ShapDriverItem) {
  const contribution = item.contribution == null ? '—' : (item.contribution * 100).toFixed(2) + ' 个百分点'
  detail.value = { title: item.label, text: '原值 ' + (item.rawValue ?? '—') + ' · 贡献 ' + contribution }
}

function showFlag(item: RedFlagItem) {
  const threshold = item.threshold ? ' · 阈值 ' + item.threshold : ''
  detail.value = { title: item.label, text: (item.value ?? '未返回') + threshold + '。' + (item.detail ?? '') }
}

let evidenceSeq = 0
let evidenceCtrl: AbortController | null = null

async function loadEvidenceForSymbol(sym: string, forceRetry = false) {
  evidenceCtrl?.abort()
  const ctrl = new AbortController()
  evidenceCtrl = ctrl
  const seq = ++evidenceSeq

  dailyBias.value = null
  detail.value = null
  attribution.value = null
  calendarEvents.value = null
  limitBoards.value = null
  regRisk.value = null
  lhbSeats.value = null
  if (!sym) {
    attributionLoading.value = false
    return
  }

  attributionLoading.value = true
  const opts = { timeoutMs: 3000, fastFailIfOffline: !forceRetry, signal: ctrl.signal }
  const today = formatDate(serverNow())
  const endDate = formatDate(serverNow() + 30 * 86_400_000)

  const [attrRes, calRes, limRes, regRes, lhbRes, barsRes] = await Promise.all([
    typeof getDriverAttributions === 'function'
      ? withOfflineSettlement((sig) => getDriverAttributions(sym, 5, { signal: sig }), opts)
      : Promise.resolve({ ok: false as const, data: null }),
    typeof listCalendar === 'function'
      ? withOfflineSettlement((sig) => listCalendar({ start: today, end: endDate, symbol: sym, signal: sig }), opts)
      : Promise.resolve({ ok: false as const, data: null }),
    typeof listLimits === 'function'
      ? withOfflineSettlement((sig) => listLimits('UP', '', { signal: sig }), opts)
      : Promise.resolve({ ok: false as const, data: null }),
    typeof getRegRisk === 'function'
      ? withOfflineSettlement((sig) => getRegRisk(sym, { signal: sig }), opts)
      : Promise.resolve({ ok: false as const, data: null }),
    typeof listLhbSeatProfiles === 'function'
      ? withOfflineSettlement(() => listLhbSeatProfiles({ limit: 50 }), opts)
      : Promise.resolve({ ok: false as const, data: null }),
    withOfflineSettlement((sig) => getBars(sym, '1d', { limit: 5 }, { signal: sig }), opts),
  ])

  if (disposed || seq !== evidenceSeq || ctrl.signal.aborted) return
  attributionLoading.value = false
  if (barsRes.ok) {
    const bars = [...barsRes.data].sort((a, b) => a.time.localeCompare(b.time)).slice(-5)
    const latest = bars.at(-1)
    if (latest?.close && new Set(bars.map((bar) => bar.time)).size === 5 &&
      bars.every((bar) => bar.time && bar.close != null && bar.close > 0 && Number.isFinite(bar.close))) {
      const ma5 = bars.reduce((sum, bar) => sum + bar.close!, 0) / 5
      dailyBias.value = { close: latest.close, time: latest.time, ma5 }
    }
  }
  attribution.value = attrRes.ok ? attrRes.data.latest : null
  calendarEvents.value = calRes.ok ? calRes.data : null
  limitBoards.value = limRes.ok ? limRes.data : null
  regRisk.value = regRes.ok ? regRes.data : null
  lhbSeats.value = lhbRes.ok ? lhbRes.data.items : null
}

watch(
  activeSymbol,
  (sym) => {
    void loadEvidenceForSymbol(sym, false)
  },
  { immediate: true },
)

/**
 * 严格使用后端真实 TreeSHAP 归因（6 MultiFactorComposite 因子），绝不使用任何前端代理公式伪造贡献！
 * 若后端尚未产出归因，仅将票据中显式缺失的维度呈现为 missing 灰槽（contribution: null）。
 */
const shapDrivers = computed<ShapDriverItem[]>(() => {
  const attr = attribution.value
  if (attr && attr.shapDrivers.length > 0) {
    return attr.shapDrivers.map((d) => {
      const missingVal = d.value === null && Math.abs(d.contribution) < 1e-12
      return {
        key: d.feature || d.label,
        label: d.label || d.feature,
        contribution: missingVal ? null : d.contribution,
        rawValue: d.value != null && Number.isFinite(d.value) ? d.value.toFixed(2) : null,
        status: missingVal ? 'missing' : 'ok',
        note: missingVal ? '该因子本截面未取到原始值（没取到 ≠ 0）' : undefined,
      }
    })
  }
  // 后端尚未产出真实 TreeSHAP 时，不编造任何数值贡献，仅如实列出缺失维度槽位
  const t = props.ticket
  if (!t) return []
  return t.votes
    .filter((v) => v.score == null)
    .map((v) => ({
      key: `missing_${v.key}`,
      label: v.label,
      contribution: null,
      status: 'missing' as const,
      note: t.degraded ? '智脑降级，本维未参与复核' : '本维度未返回真实归因',
    }))
})

const redFlagItems = computed<RedFlagItem[]>(() => {
  const items: RedFlagItem[] = []
  const sym = activeSymbol.value
  const sec = sym ? security.get(sym) : null
  const q = props.quote?.symbol.toUpperCase() === sym ? props.quote : null
  // 同日K口径，取不复权日线末价与包含该日的五日均价。
  const daily = dailyBias.value
  const pct = daily ? (daily.close / daily.ma5 - 1) * 100 : null
  items.push({
    key: 'bias_rate',
    label: 'MA5 乖离',
    value: pct == null ? null : (pct > 0 ? '+' : '') + pct.toFixed(2) + '%',
    threshold: '绝对值≤15%',
    status: pct == null ? 'missing' : Math.abs(pct) > 15 ? 'fail' : Math.abs(pct) > 9 ? 'warn' : 'pass',
    veto: pct != null && Math.abs(pct) > 15,
    detail: daily
      ? daily.time.slice(0, 10) + ' 日线收盘 ' + daily.close.toFixed(2) + ' 相对 MA5 ' + daily.ma5.toFixed(2) + ' 的偏离。绝对值超过 9% 警戒，超过 15% 否决。'
      : '未取得五根有效日线，无法计算收盘价相对 MA5 的偏离。',
  })

  // 2. 解禁 / 减持（来自真实 listCalendar 未来 30 日事件日历）
  if (calendarEvents.value !== null) {
    const riskEvents = calendarEvents.value.filter(
      (ev) =>
        (!ev.symbol || ev.symbol.toUpperCase() === sym) &&
        (ev.kind === 'unlock' || ev.kind === 'holding_decrease'),
    )
    items.push({
      key: 'unlock_reduce',
      label: '解禁/减持',
      value: riskEvents.length > 0 ? `${riskEvents.length} 条预告` : '近30日无',
      threshold: '无大额(>5%)',
      status: riskEvents.length > 0 ? 'fail' : 'pass',
      veto: riskEvents.length > 0,
      detail: riskEvents.length > 0 ? riskEvents.map((e) => `${e.date} ${e.title}`).join('；') : undefined,
    })
  }

  // 3. ST / 停牌 / 严重异动停牌余量（来自 security 字典 + 真实 getRegRisk）
  const rr = regRisk.value
  if (sec || rr) {
    const stOrSusp = Boolean(sec?.st || sec?.suspended || rr?.st)
    const severeHeadroomFail = rr?.status === 'severe' || (rr?.nextUp != null && rr.nextUp < 4)
    const abnormalWarn = rr?.status === 'abnormal' || rr?.status === 'near' || (rr?.nextUp != null && rr.nextUp < 8)
    const labelVal = sec?.suspended
      ? '停牌中'
      : sec?.st || rr?.st
        ? 'ST 警示'
        : rr?.nextUp != null
          ? `余量 ${rr.nextUp.toFixed(1)}%`
          : rr?.status === 'severe'
            ? '严重异动'
            : '正常'
    items.push({
      key: 'st_regulatory',
      label: 'ST/监管异动',
      value: labelVal,
      threshold: '距停牌≥4%',
      status: stOrSusp || severeHeadroomFail ? 'fail' : abnormalWarn ? 'warn' : 'pass',
      veto: stOrSusp || severeHeadroomFail,
    })
  }

  // 4. 炸板率（来自实时 market.brokenRate）
  if (market.ready && market.brokenRate != null) {
    const br = market.brokenRate
    items.push({
      key: 'broken_rate',
      label: '炸板率',
      detail: '全市场炸板率超过 30% 警戒，超过 45% 否决。',
      value: ratioPct(br, 1),
      threshold: '≤30%',
      status: br > 0.45 ? 'fail' : br > 0.3 ? 'warn' : 'pass',
      veto: br > 0.45,
    })
  }

  // 5. 封成比（封单额 ÷ 成交额），缺少成交额时不得换用流通市值。
  if (limitBoards.value !== null && sym) {
    const hit = limitBoards.value.find((b) => b.symbol.toUpperCase() === sym)
    if (hit && hit.sealAmount != null && hit.sealAmount > 0) {
      const denom = q?.found && q.amount > 0 ? q.amount : null
      if (denom != null && denom > 0) {
        const ratio = hit.sealAmount / denom
        items.push({
          key: 'seal_to_amount',
          label: '封成比',
          detail: '封单额除以成交额，低于 1.5% 警戒，低于 1% 否决。',
          value: ratioPct(ratio, 2),
          threshold: '≥1.5%',
          status: ratio < 0.01 ? 'fail' : ratio < 0.015 ? 'warn' : 'pass',
          veto: ratio < 0.01,
        })
      }
    }
  }

  // 6. 量化 / 拉萨席位占比（来自真实 listLhbSeatProfiles）
  if (lhbSeats.value !== null && lhbSeats.value.length > 0) {
    const total = lhbSeats.value.length
    const quantLasa = lhbSeats.value.filter((s) => s.seatTag === 'quant' || s.seatTag === 'lasa').length
    const ratio = quantLasa / total
    items.push({
      key: 'quant_lasa_ratio',
      label: '量化/拉萨席位占比',
      detail: '全市场席位样本中量化和拉萨席位数量占比，样本数 ' + total + '。超过 35% 警戒，超过 50% 否决。',
      value: ratioPct(ratio, 1),
      threshold: '≤35%',
      status: ratio > 0.5 ? 'fail' : ratio > 0.35 ? 'warn' : 'pass',
      veto: ratio > 0.5,
    })
  }

  return items
})

const redFlagVetoReasons = computed<string[]>(() =>
  redFlagItems.value
    .filter((it) => it.status === 'fail' && it.veto)
    .map((it) => `${it.label} 红线否决（${it.value ?? '未通过'}）`),
)

const combinedVetoReasons = computed<string[]>(() => {
  const out: string[] = []
  const t = props.ticket
  if (t?.status.toLowerCase() === 'rejected') {
    out.push(t.reason || '风控或规则硬否决')
  }
  if (t?.risk.rule) {
    out.push(`触及风控规则 ${t.risk.rule}`)
  }
  if (attribution.value && !attribution.value.vetoPassed) {
    if (attribution.value.vetoReasons.length) {
      out.push(...attribution.value.vetoReasons)
    } else {
      out.push('TreeSHAP 策略硬否决未通过')
    }
  }
  out.push(...redFlagVetoReasons.value)
  return [...new Set(out)]
})

const anyVetoFailed = computed<boolean>(() => {
  const t = props.ticket
  const riskFailed = Boolean(t && (t.status.toLowerCase() === 'rejected' || Boolean(t.risk.rule)))
  const attrFailed = Boolean(attribution.value && attribution.value.vetoPassed === false)
  const rfFailed = redFlagVetoReasons.value.length > 0
  return riskFailed || attrFailed || rfFailed
})

const alphaHeadlineText = computed<string>(() => {
  if (attribution.value?.finalProb != null && Number.isFinite(attribution.value.finalProb)) {
    return `${(attribution.value.finalProb * 100).toFixed(1)}%`
  }
  if (props.ticket?.score != null) return `${props.ticket.score} 分`
  return '—'
})

/* ── Tab 2: 红蓝对抗（真实 validatorPassed 校验 + @select-citation 完整跳转） ── */

const bullReport = computed<DebateSideReport | null>(() => {
  const t = props.ticket
  if (!t) return null
  const supportVotes = t.votes.filter((v) => v.score != null && !v.against)
  const points = [
    ...t.reasons,
    ...supportVotes
      .filter((v) => v.comment)
      .map((v) => `${v.label}（${v.score}分）：${v.comment}`),
  ].slice(0, 5)
  const thesis =
    t.reasons[0] ||
    (supportVotes.length
      ? `${strategyLabel(t.strategy)} 模板触发，${supportVotes.map((v) => v.label).join('、')}形成正向共振。`
      : `${strategyLabel(t.strategy)} 规则触发，待结合盘口量能确认。`)
  const citations: DebateCitation[] = t.evidence.slice(0, 4).map((ev, idx) => ({
    id: `E${idx + 1}`,
    label: ev,
    source: '信号证据',
    verified: !t.degraded,
  }))
  return {
    thesis,
    points,
    confidence: t.score != null ? t.score / 100 : t.ruleScore != null ? t.ruleScore / 100 : null,
    citations,
  }
})

const bearReport = computed<DebateSideReport | null>(() => {
  const t = props.ticket
  if (!t) return null
  const againstVotes = t.votes.filter((v) => v.against)
  const points: string[] = [...t.objections]
  for (const v of againstVotes) {
    if (v.comment) points.push(`${v.label}预警：${v.comment}`)
  }
  if (t.stop != null && t.entry != null && t.entry > 0) {
    const riskPct = (((t.entry - t.stop) / t.entry) * 100).toFixed(1)
    points.push(`若跌破规则止损 ${price(t.stop, t.symbol)}（回撤约 ${riskPct}%），说明突破或承接失败。`)
  }
  const thesis = t.objections.length
    ? `事前验尸警告：已检出 ${t.objections.length} 项反方异议，需警惕高开兑现或接力承接衰减。`
    : '事前验尸假设：若次日竞价不及预期或盘中炸板无回封，应按五态退出机果断止损。'
  const bearConf =
    t.score != null ? Math.max(0.05, Math.min(0.95, (100 - t.score) / 100)) : null
  return {
    thesis,
    points: points.slice(0, 5),
    confidence: bearConf,
  }
})

const judgeReport = computed<DebateJudgeReport | null>(() => {
  const t = props.ticket
  if (!t) return null
  const actionBias = anyVetoFailed.value
    ? 'veto'
    : t.objections.length > 0 || t.degraded
      ? 'cautious'
      : t.side === 'buy'
        ? 'bullish'
        : 'neutral'
  const verdict =
    actionBias === 'veto'
      ? '硬否决 · 禁入'
      : actionBias === 'cautious'
        ? '谨慎观察 · 控仓试单'
        : actionBias === 'bullish'
          ? '多方占优 · 按规则价执行'
          : '中性执行'

  // 诚实推导 validatorPassed：绝不硬编码 true
  const hasConsistentPrices =
    t.entry != null &&
    t.stop != null &&
    t.take != null &&
    (t.side === 'buy' ? t.stop < t.entry && t.take > t.entry : t.stop > t.entry && t.take < t.entry)
  let validatorPassed: boolean | null = null
  let validatorNote = '尚未获取后端 TreeSHAP 归因核验，等待实证回执'
  if (anyVetoFailed.value) {
    validatorPassed = false
    validatorNote = combinedVetoReasons.value[0] || '触发风控或排雷硬否决'
  } else if (t.degraded) {
    validatorPassed = null
    validatorNote = '降级态未跑 LLM 数字自验证，价格仅采信规则引擎'
  } else if (attribution.value?.vetoPassed === true && hasConsistentPrices) {
    validatorPassed = true
    validatorNote = '后端 TreeSHAP 否决闸门与规则价位一致性校验通过'
  }

  return {
    verdict,
    summary: t.degraded
      ? '当前智脑降级，仅依据确定性规则评分与 M08 风控试算放行，严禁放宽止损。'
      : `综合评分 ${t.score ?? '—'}（规则 ${t.ruleScore ?? '—'} / 智脑 ${t.aiScore ?? '—'}），定价与仓位严格由规则引擎与 M08 风控锁定。`,
    conviction: t.score != null ? t.score / 100 : null,
    actionBias,
    invalidationPrice: t.stop,
    invalidationCondition:
      attribution.value?.invalidationCond ||
      (t.stop != null
        ? `有效跌破止损红线 ${price(t.stop, t.symbol)} 或触发 L2 异常闸门证伪条件时立即放弃/清仓。`
        : '未返回规则止损价，请先在执行舱设定止损红线后再开仓。'),
    symbol: t.symbol,
    validatorPassed,
    validatorNote,
  }
})

function handleSelectCitation(citation: DebateCitation) {
  emit('select-citation', citation)
  const bridge = getShellBridge()
  if (citation.url && /^https?:\/\//i.test(citation.url)) {
    window.open(citation.url, '_blank', 'noopener,noreferrer')
    return
  }
  const sym = activeSymbol.value
  if (sym && bridge.openSymbol) {
    bridge.openSymbol(sym, { source: 'evidence-citation', f10: true })
  } else if (bridge.openPanel) {
    bridge.openPanel('intel', { symbol: sym, citationId: citation.id })
  }
  window.dispatchEvent(new CustomEvent('nt:open-citation', { detail: { ...citation, symbol: sym } }))
}

/* ── Tab 3: HITL L2 异常闸门裁决票（上下文默认标签 + 0s 到期自动刷新 + 减半仓预测手数） ── */

const internalPending = ref<HitlTicket[]>([])
const hitlLoading = ref(false)
const hitlOffline = ref(false)
const hitlError = ref('')
const selectedTicketId = ref('')
const selectedReason = ref<string>(HITL_REASON_TAGS[4].code)
const decisionNote = ref('')
const decidingAction = ref<HitlDecisionAction | ''>('')
const expiredRefreshedIds = new Set<string>()

const pendingTickets = computed<HitlTicket[]>(() =>
  props.externalPending !== null ? props.externalPending : internalPending.value,
)

const activeHitl = computed<HitlTicket | null>(() => {
  if (!pendingTickets.value.length) return null
  return (
    pendingTickets.value.find((t) => t.id === selectedTicketId.value) ?? pendingTickets.value[0] ?? null
  )
})

const hitlPendingCount = computed(() => pendingTickets.value.length)

/** 切换工单时按命中闸门自动匹配最贴切的上下文默认归因标签。 */
watch(
  () => activeHitl.value?.id,
  () => {
    if (!activeHitl.value) return
    selectedReason.value = defaultHitlReasonFor(activeHitl.value.triggers)
  },
  { immediate: true },
)

async function loadHitlPending(forceRetry = false) {
  if (props.externalPending !== null) return
  hitlLoading.value = true
  hitlError.value = ''
  const res = await withOfflineSettlement(() => listHitlPending(), {
    timeoutMs: 3000,
    fastFailIfOffline: !forceRetry,
  })
  if (disposed) return
  hitlLoading.value = false
  if (res.ok) {
    hitlOffline.value = false
    internalPending.value = res.data
    if (res.data.length && !res.data.some((t) => t.id === selectedTicketId.value)) {
      selectedTicketId.value = res.data[0]!.id
    }
  } else if (res.offline) {
    hitlOffline.value = true
    hitlError.value = ''
  } else {
    hitlOffline.value = false
    hitlError.value = res.reason
  }
}

function remainingSecOf(ticket: HitlTicket): number | null {
  const exp = parseTime(ticket.expiresAt)?.getTime()
  if (exp != null) {
    return Math.max(0, Math.ceil((exp - effectiveNow.value) / 1000))
  }
  if (ticket.remainingSeconds != null) {
    return Math.max(0, Math.round(ticket.remainingSeconds))
  }
  return null
}

function ttlSecOf(ticket: HitlTicket): number {
  const created = parseTime(ticket.createdAt)?.getTime()
  const exp = parseTime(ticket.expiresAt)?.getTime()
  if (created != null && exp != null && exp > created) {
    return Math.max(1, Math.round((exp - created) / 1000))
  }
  return HITL_DEFAULT_TTL_SEC
}

const activeHitlRemaining = computed<number | null>(() =>
  activeHitl.value ? remainingSecOf(activeHitl.value) : null,
)

const activeHitlProgressPct = computed<number>(() => {
  const t = activeHitl.value
  const rem = activeHitlRemaining.value
  if (!t || rem == null) return 0
  return Math.max(0, Math.min(100, Math.round((rem / ttlSecOf(t)) * 100)))
})

const activeHitlExpired = computed(() => activeHitlRemaining.value !== null && activeHitlRemaining.value <= 0)

/** 倒计时归 0s 时自动静默拉取最新挂起队列，立即同步后端 Fail-Safe 自动放弃状态。 */
watch(
  () => [activeHitl.value?.id ?? '', activeHitlExpired.value] as const,
  ([id, expired]) => {
    if (id && expired && !expiredRefreshedIds.has(id)) {
      expiredRefreshedIds.add(id)
      void loadHitlPending(true)
    }
  },
)

/** 减半仓合法手数预测（对齐板块起买步长，不足起买则返回 0）。 */
const projectedHalvedShares = computed<number | null>(() => {
  const t = activeHitl.value
  if (!t || t.originalVolume == null || t.originalVolume <= 0) return null
  return roundBuyShares(t.symbol, Math.floor(t.originalVolume / 2))
})

const halveBlockedByMinLot = computed(
  () => projectedHalvedShares.value !== null && projectedHalvedShares.value < minBuyLot(activeHitl.value?.symbol || '600519.SH'),
)

const countdownTone = computed<'accent' | 'warn' | 'danger'>(() => {
  const rem = activeHitlRemaining.value
  if (rem == null || rem > 60) return 'accent'
  if (rem > 30) return 'warn'
  return 'danger'
})

function formatCountdown(sec: number | null): string {
  if (sec == null) return '—'
  const m = Math.floor(sec / 60)
  const s = sec % 60
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

/** 小幅修改草稿：切换工单时回到机器原建议；空值表示用户清空了输入框。 */
const adjustPrice = ref<number | null>(null)
const adjustVolume = ref<number | null>(null)
watch(
  () => activeHitl.value?.id,
  () => {
    adjustPrice.value = activeHitl.value?.price ?? null
    adjustVolume.value = activeHitl.value?.originalVolume ?? null
  },
  { immediate: true },
)

/** 只做提示与禁用；是否放行以后端的范围校验和完整风控为准。 */
const adjustBlock = computed<string>(() => {
  const t = activeHitl.value
  const b = t?.bounds
  if (!t || !b) return '这张单只能批准或否决'
  const p = Number(adjustPrice.value)
  const v = Number(adjustVolume.value)
  if (!(p > 0) || !Number.isInteger(v) || v <= 0) return '请填写改后的价格和数量'
  if (p === t.price && v === t.originalVolume) return '和原建议一样，直接批准即可'
  if (v < b.minVolume || v > b.maxVolume || p < b.minPrice || p > b.maxPrice) return '超出可调范围；要放宽请先到复盘页改设置，10 分钟后生效'
  return ''
})

async function submitHitlDecision(action: HitlDecisionAction) {
  const ticket = activeHitl.value
  if (!ticket || auth.isViewer() || decidingAction.value || activeHitlExpired.value) return
  if (action === 'halve' && halveBlockedByMinLot.value) return
  if (action === 'adjust' && adjustBlock.value) return
  decidingAction.value = action
  hitlError.value = ''
  try {
    const updated = await decideHitlTicket(ticket.id, {
      action,
      ...(action === 'adjust' ? { price: Number(adjustPrice.value), volume: Number(adjustVolume.value) } : {}),
      actor: auth.operatorName,
      reason_code: selectedReason.value,
      note: decisionNote.value.trim() || undefined,
    })
    const actionLabel = action === 'approve' ? '已批准放行' : action === 'halve' ? '已减半仓放行' : action === 'adjust' ? '已按修改后的价量放行' : '已否决拦截'
    void toast.success(`HITL 裁决完成：${actionLabel}`, `${ticket.symbol} · 归因 ${selectedReason.value}`)
    decisionNote.value = ''
    if (props.externalPending === null) {
      internalPending.value = internalPending.value.filter((t) => t.id !== ticket.id)
    }
    emit('hitl-decided', updated)
  } catch (err) {
    hitlError.value = `裁决提交失败：${messageOf(err)}`
    void toast.error('裁决没有提交成功', messageOf(err))
  } finally {
    decidingAction.value = ''
  }
}

watch(
  () => pendingTickets.value.length,
  (n) => {
    if (n > 0 && !selectedTicketId.value) {
      selectedTicketId.value = pendingTickets.value[0]!.id
    }
  },
)

watch(
  () =>
    [
      hitlPendingCount.value,
      activeHitlRemaining.value,
      countdownTone.value,
      activeHitlExpired.value,
    ] as const,
  ([count, remainingSec, tone, expired]) => {
    emit('hitl-status', { count, remainingSec, tone, expired })
  },
  { immediate: true },
)

onMounted(() => {
  void loadHitlPending(true)
  tickTimer = setInterval(() => {
    if (!document.hidden) localNow.value = serverNow()
  }, 1000)
  pollTimer = setInterval(() => {
    if (!document.hidden) void loadHitlPending()
  }, HITL_POLL_MS)
})

onBeforeUnmount(() => {
  disposed = true
  evidenceCtrl?.abort()
  if (tickTimer) clearInterval(tickTimer)
  if (pollTimer) clearInterval(pollTimer)
})
</script>

<template>
  <section class="edock" aria-label="证据与裁决舱">
    <!-- 紧凑 34px 单行页签头（独立挂载时显示；被 CommandDeck 统一右栏托管时隐藏） -->
    <header v-if="!hideHeader" class="edock__head">
      <div class="edock__tabs" role="tablist" aria-label="证据与裁决视图">
        <button
          type="button"
          role="tab"
          class="edock__tab"
          :class="{ 'is-active': activeTab === 'attribution' }"
          :aria-selected="activeTab === 'attribution'"
          @click="activeTab = 'attribution'"
        >
          归因与排雷
        </button>
        <button
          type="button"
          role="tab"
          class="edock__tab"
          :class="{ 'is-active': activeTab === 'debate' }"
          :aria-selected="activeTab === 'debate'"
          @click="activeTab = 'debate'"
        >
          红蓝对抗
        </button>
        <button
          type="button"
          role="tab"
          class="edock__tab"
          :class="{ 'is-active': activeTab === 'hitl' }"
          :aria-selected="activeTab === 'hitl'"
          @click="activeTab = 'hitl'"
        >
          <span>待你裁决</span>
          <span v-if="hitlPendingCount > 0" class="edock__badge mono">{{ hitlPendingCount }}</span>
        </button>
      </div>
      <div class="edock__tools">
        <NtHint text="归因与排雷：真实后端 TreeSHAP 驱动拆解与六大实源排雷；红蓝对抗：多空辩论与证伪红线；HITL 裁决票：L2 异常闸门 180 秒人工裁决。" />
      </div>
    </header>

    <div class="edock__body">
      <!-- Tab 1: 真实 TreeSHAP 归因与实源排雷 -->
      <div v-if="activeTab === 'attribution'" class="edock__pane" role="tabpanel" aria-label="归因与排雷">
        <!-- 顶部 --nt-danger Veto 横幅：R01–R19 或排雷红线否决时压暗 Alpha 评分 -->
        <div
          v-if="anyVetoFailed"
          class="edock__veto-banner"
          data-testid="evidence-veto-banner"
          role="alert"
        >
          <div class="edock__veto-top">
            <span class="edock__veto-pill">VETO 硬否决</span>
            <span class="edock__veto-alpha mono is-dimmed" data-testid="vetoed-alpha-score">
              Alpha {{ alphaHeadlineText }}
            </span>
          </div>
          <p class="edock__veto-msg">{{ combinedVetoReasons.join('；') }}</p>
        </div>

        <NtAttributionWaterfall
          :drivers="shapDrivers"
          :veto-passed="!anyVetoFailed"
          :veto-reasons="combinedVetoReasons"
          :base-prob="attribution?.baseProb ?? null"
          :final-prob="attribution?.finalProb ?? null"
          :base-score="attribution ? null : (ticket?.ruleScore ?? null)"
          :final-score="attribution ? null : (ticket?.score ?? null)"
          :score-unit="attribution ? 'prob' : 'score'"
          :role-tag="attribution?.roleTag || ''"
          :invalidation-cond="attribution?.invalidationCond || ''"
          :loading="attributionLoading && !shapDrivers.length"
          embedded
          title="因子归因瀑布"
          hide-veto-banner
          @select-driver="showDriver"
        />
        <NtRedFlagChecklist
          :items="redFlagItems"
          include-defaults
          compact
          embedded
          title="排雷核对清单"
          @select-item="showFlag"
        />
        <NtModal :open="detail !== null" :title="detail?.title" @update:open="detail = null">
          <div class="mono">{{ activeSymbol }}</div>
          <p>{{ detail?.text }}</p>
        </NtModal>
      </div>

      <!-- Tab 2: 红蓝对抗 -->
      <div v-else-if="activeTab === 'debate'" class="edock__pane" role="tabpanel" aria-label="红蓝对抗">
        <DeckDebateHistory :key="JSON.stringify([activeSymbol, ticket?.id, ticket?.traceId])">
          <template #actions>
            <NtButton size="sm" variant="ghost" @click="emit('open-ai')">✦ 深度辩论</NtButton>
          </template>
          <NtDebatePanel
            :bull="bullReport"
            :bear="bearReport"
            :judge="judgeReport"
            :degraded="Boolean(ticket?.degraded)"
            embedded
            @select-citation="handleSelectCitation"
          />
        </DeckDebateHistory>
      </div>

      <!-- Tab 3: HITL L2 裁决票 -->
      <div v-else class="edock__pane" role="tabpanel" aria-label="HITL 裁决票">
        <div class="hitl-top">
          <div v-if="pendingTickets.length > 1" class="hitl-queue" role="group" aria-label="挂起工单切换">
            <button
              v-for="item in pendingTickets"
              :key="item.id"
              type="button"
              class="hitl-qbtn mono"
              :class="{ 'is-active': activeHitl?.id === item.id }"
              @click="selectedTicketId = item.id"
            >
              {{ item.symbol }}
            </button>
          </div>
          <span v-else class="hitl-top__label">L2 异常闸门待裁决队列</span>
          <NtButton size="sm" variant="ghost" :loading="hitlLoading" @click="loadHitlPending(true)">刷新</NtButton>
        </div>

        <p v-if="hitlError" class="hitl-err" role="alert">{{ hitlError }}</p>

        <div v-if="hitlOffline && !activeHitl" class="nt-offline-state edock__offline">
          <span class="nt-offline-state__badge">OFFLINE</span>
          <span class="nt-offline-state__title">裁决服务离线 · 待审 —</span>
          <span class="nt-offline-state__meta">后端恢复后点击刷新同步 L2 异常闸门工单</span>
        </div>

        <template v-else-if="activeHitl">
          <div class="hitl-card">
            <div class="hitl-card__head">
              <div class="hitl-card__sym">
                <SymbolName :code="activeHitl.symbol" mode="inline" />
                <NtBadge :tone="activeHitl.side === 'buy' ? 'up' : 'down'">{{ sideLabel(activeHitl.side) }}</NtBadge>
                <NtBadge tone="warn">{{ activeHitl.autonomyLevel || 'L2' }}</NtBadge>
              </div>
              <div class="hitl-card__meta mono">
                <span>{{ price(activeHitl.price, activeHitl.symbol) }} × {{ activeHitl.originalVolume ?? '—' }} 股</span>
                <span>{{ strategyLabel(activeHitl.strategy) }}</span>
              </div>
            </div>

            <!-- 180s 倒计时进度条 -->
            <div class="hitl-timer" aria-live="polite">
              <div class="hitl-timer__row mono">
                <span class="hitl-timer__lbl">
                  {{ activeHitlExpired ? '已超时 · Fail-Safe 自动放弃' : '裁决倒计时（超时 Fail-Safe 放弃）' }}
                </span>
                <strong class="hitl-timer__val" :class="`is-${countdownTone}`">
                  {{ formatCountdown(activeHitlRemaining) }}
                </strong>
              </div>
              <div class="hitl-timer__track" aria-hidden="true">
                <span
                  class="hitl-timer__fill"
                  :class="`is-${countdownTone}`"
                  :style="{ width: `${activeHitlProgressPct}%` }"
                />
              </div>
            </div>

            <!-- 命中的 L2 异常闸门 -->
            <div v-if="activeHitl.triggers.length" class="hitl-triggers" aria-label="命中异常闸门">
              <NtBadge
                v-for="g in activeHitl.triggers"
                :key="g.code + g.name"
                tone="danger"
                :title="g.detail || g.name"
              >
                {{ g.code ? `${g.code} ` : '' }}{{ g.name }}
              </NtBadge>
            </div>

            <!-- 5 个结构化一键归因标签（按命中闸门自动预选默认标签） -->
            <div class="hitl-reasons">
              <span class="hitl-reasons__lbl">结构化归因标签（写入 Override Alpha）</span>
              <div class="hitl-tags" role="radiogroup" aria-label="人工裁决归因标签">
                <button
                  v-for="tag in HITL_REASON_TAGS"
                  :key="tag.code"
                  type="button"
                  role="radio"
                  class="hitl-tag"
                  :class="{ 'is-selected': selectedReason === tag.code }"
                  :aria-checked="selectedReason === tag.code"
                  @click="selectedReason = tag.code"
                >
                  {{ tag.label }}
                </button>
              </div>
              <input
                v-model="decisionNote"
                type="text"
                class="hitl-note"
                placeholder="补充备注（可选，记入人工干预审计）"
                aria-label="裁决备注"
              />
            </div>

            <!-- Approve / Half-Size (with projected halved lot preview) / Reject 三操作 -->
            <div class="hitl-actions">
              <NtButton
                variant="primary"
                size="md"
                class="hitl-act"
                :loading="decidingAction === 'approve'"
                :disabled="auth.isViewer() || Boolean(decidingAction) || activeHitlExpired"
                @click="submitHitlDecision('approve')"
              >
                批准
              </NtButton>
              <NtButton
                variant="ghost"
                size="md"
                class="hitl-act"
                data-testid="hitl-halve-btn"
                :loading="decidingAction === 'halve'"
                :disabled="auth.isViewer() || Boolean(decidingAction) || activeHitlExpired || halveBlockedByMinLot"
                :title="halveBlockedByMinLot ? `减半后不足板块起买手数 ${minBuyLot(activeHitl.symbol)} 股` : '按板块手数规整减半仓放行'"
                @click="submitHitlDecision('halve')"
              >
                <template v-if="projectedHalvedShares != null && !halveBlockedByMinLot">
                  减半仓 ({{ projectedHalvedShares }}股)
                </template>
                <template v-else-if="halveBlockedByMinLot">减半不足一手</template>
                <template v-else>减半仓</template>
              </NtButton>
              <NtButton
                variant="danger"
                size="md"
                class="hitl-act"
                :loading="decidingAction === 'veto'"
                :disabled="auth.isViewer() || Boolean(decidingAction) || activeHitlExpired"
                @click="submitHitlDecision('veto')"
              >
                否决
              </NtButton>
            </div>

            <div v-if="activeHitl.bounds" class="hitl-adjust" data-testid="hitl-adjust">
              <label>
                <span>限价</span>
                <input v-model.number="adjustPrice" type="number" step="0.01" class="hitl-note mono" :min="activeHitl.bounds.minPrice" :max="activeHitl.bounds.maxPrice" aria-label="改后限价" />
              </label>
              <label>
                <span>数量</span>
                <input v-model.number="adjustVolume" type="number" step="100" class="hitl-note mono" :min="activeHitl.bounds.minVolume" :max="activeHitl.bounds.maxVolume" aria-label="改后数量" />
              </label>
              <NtButton
                variant="ghost"
                size="md"
                data-testid="hitl-adjust-btn"
                :loading="decidingAction === 'adjust'"
                :disabled="auth.isViewer() || Boolean(decidingAction) || activeHitlExpired || Boolean(adjustBlock)"
                @click="submitHitlDecision('adjust')"
              >
                改后批准
              </NtButton>
              <p class="hitl-adjust__hint mono">
                可调 {{ activeHitl.bounds.minVolume }}–{{ activeHitl.bounds.maxVolume }} 股，{{ price(activeHitl.bounds.minPrice, activeHitl.symbol) }}–{{ price(activeHitl.bounds.maxPrice, activeHitl.symbol) }}；改后重新过风控。{{ adjustBlock }}
              </p>
            </div>
          </div>
        </template>

        <NtEmpty
          v-else
          state="empty"
          title="当前无挂起 HITL 裁决票"
          hint="L2 护栏半自动模式下，仅当信号命中五大异常闸门时在此挂起并触发 180 秒人工裁决。"
        />
      </div>
    </div>
  </section>
</template>

<style scoped>
.edock {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.edock__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 34px;
  padding: 0 12px;
  border-bottom: 1px solid var(--nt-border-1);
  flex-wrap: nowrap;
}

.edock__tabs {
  display: flex;
  align-items: stretch;
  gap: 4px;
  height: 100%;
  min-width: 0;
  flex-wrap: nowrap;
}

.edock__tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 0 8px;
  border: 0;
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.edock__tab:hover {
  color: var(--nt-text-1);
}

.edock__tab.is-active {
  color: var(--nt-text-0);
  font-weight: 600;
}

.edock__tab.is-active::after {
  content: '';
  position: absolute;
  left: 6px;
  right: 6px;
  bottom: 0;
  height: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.edock__tab:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
  border-radius: var(--nt-radius-s);
}

.edock__badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 16px;
  padding: 0 4px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-danger);
  color: var(--nt-on-danger);
  font-size: var(--nt-fs-micro);
  font-weight: 700;
}

.edock__tools {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
}

.edock__body {
  padding: 8px 10px;
}

.edock__pane {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.edock__veto-banner {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-danger);
  background: var(--nt-danger-soft);
}

.edock__veto-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.edock__veto-pill {
  padding: 2px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger);
  color: var(--nt-on-danger);
  font-size: var(--nt-fs-micro);
  font-weight: 700;
}

.edock__veto-alpha.is-dimmed {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  opacity: 0.45;
  text-decoration: line-through;
}

.edock__veto-msg {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-danger);
  line-height: 1.4;
}

.edock__offline {
  margin-top: 4px;
}

.hitl-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.hitl-top__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  font-weight: 600;
}

.hitl-queue {
  display: inline-flex;
  gap: 4px;
  flex-wrap: wrap;
}

.hitl-qbtn {
  height: 22px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.hitl-qbtn.is-active {
  border-color: var(--nt-accent);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.hitl-err {
  margin: 0;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-micro);
}

.hitl-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
}

.hitl-card__head {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.hitl-card__sym {
  display: flex;
  align-items: center;
  gap: 6px;
  flex-wrap: wrap;
}

.hitl-card__meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.hitl-timer {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.hitl-timer__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.hitl-timer__val {
  font-size: var(--nt-fs-body);
  font-weight: 700;
}

.hitl-timer__val.is-accent {
  color: var(--nt-accent);
}

.hitl-timer__val.is-warn {
  color: var(--nt-warn);
}

.hitl-timer__val.is-danger {
  color: var(--nt-danger);
}

.hitl-timer__track {
  height: 4px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
  overflow: hidden;
}

.hitl-timer__fill {
  display: block;
  height: 100%;
  border-radius: var(--nt-radius-pill);
}

.hitl-timer__fill.is-accent {
  background: var(--nt-accent);
}

.hitl-timer__fill.is-warn {
  background: var(--nt-warn);
}

.hitl-timer__fill.is-danger {
  background: var(--nt-danger);
}

.hitl-triggers {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.hitl-reasons {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.hitl-reasons__lbl {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.hitl-tags {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.hitl-tag {
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.hitl-tag.is-selected {
  border-color: var(--nt-accent);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-weight: 600;
}

.hitl-note {
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-micro);
  outline: none;
}

.hitl-note:focus {
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.hitl-actions {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
}

.hitl-act {
  min-width: 0;
}

.hitl-adjust {
  display: grid;
  grid-template-columns: 1fr 1fr auto;
  gap: 8px;
  align-items: end;
  margin-top: 8px;
}

.hitl-adjust label {
  display: grid;
  gap: 4px;
  min-width: 0;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

.hitl-adjust__hint {
  grid-column: 1 / -1;
  margin: 0;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}
</style>
