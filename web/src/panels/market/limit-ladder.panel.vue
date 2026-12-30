<script setup lang="ts">
/**
 * 涨停梯队面板（M02 §5 涨停生态 + §6 情绪阶段）。
 * 全市场涨跌停列表 → 按连板高度分列；炸板单列；头部情绪细条（阶段/切换时点/仓位系数）+ 关键计数。
 * FE-L3：情绪轨道下沉为头部细条并删独立大组件（原 SentimentStages.vue）；
 * 切换时点接 GetEmotionPath（复盘面板外首次引用），全口径明细仍归复盘。
 * §2.4 目标形态收口：主体三页签——高度梯队（行内封板时间+封单额，FE-L2 排序选项
 * 按首封时间/按封单额，梯队行 SymbolName 默认点击已聚焦 quote-sidebar）/
 * 封板时间线（按首封时间排序的横道，横道长=封单额相对值）/ 溢价与晋级（昨板溢价双口径+晋级率）；
 * 炸板/跌停是跨页签的今日板面状态，常驻页签区外。页签与梯队排序入面板偏好档（浏览偏好）。
 */
import { computed, getCurrentInstance, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { getActivePinia } from 'pinia'
import * as httpMod from '@/api/http'
import {
  getEmotionPath,
  getLadder,
  getLimitPremium,
  getSentimentDetail,
  listLimits,
  type EmotionPath,
  type LadderSummary,
  type LimitBoard,
  type PremiumSummary,
  type Sentiment,
} from '@/api/market'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtLadderTiers, { type LadderTier } from '@/display/NtLadderTiers.vue'
import NtSegmented from '@/ui/NtSegmented.vue'
import NtStatCard from '@/display/NtStatCard.vue'
import NtTabs from '@/ui/NtTabs.vue'
import SymbolName from '@/display/SymbolName.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { useSecurityStore } from '@/stores/security'
import { usePanelLinkGroup } from '@/stores/symbol'
import { SENTIMENT_STAGES, compactAmount, intText, messageOf, phaseName, pnlClass, ppText, price, ratioPct } from '@/utils/format'
import { limitRatio } from '@/utils/limit'
import {
  withOfflineSettlement,
  type OfflineSettlementOptions,
  type OfflineSettlementResult,
} from '@/utils/offline-guard'
import { formatDate, formatMinute } from '@/utils/time'
import { serverNow } from '@/utils/server-clock'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import { dataFrame } from '@/ws/data-frame'
import * as wsHub from '@/ws/hub'
import { onPush, subscribe, type WsPushMessage } from '@/ws/hub'

/* §2.4 三页签 + FE-L2 排序选项：页签与梯队排序都是浏览偏好，入面板偏好档（键版勿改）。 */
type TabKey = 'tiers' | 'timeline' | 'premium'
type TierSort = 'time' | 'seal'
const PREFS_KEY = 'nt.prefs.panel.limit-ladder.v1'
const PREFS_ALLOW = {
  tab: ['tiers', 'timeline', 'premium'],
  sort: ['time', 'seal'],
} as const
const savedPrefs = loadPanelPrefs(PREFS_KEY, PREFS_ALLOW)
const tab = ref<TabKey>((savedPrefs.tab as TabKey | undefined) ?? 'tiers')
const tierSort = ref<TierSort>((savedPrefs.sort as TierSort | undefined) ?? 'time')
const tierSortOptions = [
  { value: 'time', label: '按首封时间' },
  { value: 'seal', label: '按封单额' },
]
watch([tab, tierSort], () => {
  savePanelPrefs(PREFS_KEY, PREFS_ALLOW, { tab: tab.value, sort: tierSort.value })
})

const detail = ref<Sentiment | null>(null)
const upBoards = ref<LimitBoard[]>([])
const downBoards = ref<LimitBoard[]>([])
const upReady = ref(false)
const downReady = ref(false)
/** 批次 A1：晋级率/昨日涨停今溢价（M02 跨日对比，接口与归一早已就绪，本批接线）。
 *  null=接口未返回（显缺口文案），不拿空对象冒充「无样本」（数据纪律）。 */
const ladder = ref<LadderSummary | null>(null)
const ladderReady = ref(false)
const premium = ref<PremiumSummary | null>(null)
const premiumReady = ref(false)
/** FE-L3 情绪细条的切换时点来源（GetEmotionPath 今日截面）；null=未取到，切换段显「—」不冒充。 */
const path = ref<EmotionPath | null>(null)
const error = ref('')
const offlineReason = ref('')
const loading = ref(false)
const pageEl = ref<HTMLElement | null>(null)
const panelId = ref('limit-ladder')
const activePinia = (() => {
  const inst = getCurrentInstance()
  const provides = inst?.appContext.provides
  const hasInjectedPinia = Boolean(
    provides && Object.getOwnPropertySymbols(provides).some((sym) => String(sym).includes('pinia')),
  )
  if (!hasInjectedPinia) return null
  return getActivePinia() ?? null
})()
const securityStore = activePinia ? useSecurityStore(activePinia) : null
const panelLink = activePinia ? usePanelLinkGroup(panelId) : null

function syncPanelIdFromDom() {
  const host = pageEl.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const detected = host?.dataset.ntPanelId?.trim()
  if (detected && detected !== panelId.value) panelId.value = detected
}

function broadcastLadderSymbol(symbol: string) {
  if (!symbol || !panelLink) return
  panelLink.broadcast(symbol, undefined, { forceSelfRefetch: false })
}
const hasHubLink = (() => {
  try {
    return Object.prototype.hasOwnProperty.call(wsHub, 'link') && Boolean((wsHub as { link?: unknown }).link)
  } catch {
    return false
  }
})()
const hasHttpApiError = (() => {
  try {
    return Object.prototype.hasOwnProperty.call(httpMod, 'ApiError') && Boolean((httpMod as { ApiError?: unknown }).ApiError)
  } catch {
    return false
  }
})()

const FALLBACK_OFFLINE_RE = /离线|未连接|无法连接|连接失败|超时|network|failed to fetch|econnrefused/i

async function settleRequest<T>(
  fn: (signal: AbortSignal) => Promise<T>,
  opts: OfflineSettlementOptions,
): Promise<OfflineSettlementResult<T>> {
  if (hasHttpApiError) return withOfflineSettlement(fn, opts)
  const ctrl = new AbortController()
  try {
    const data = await fn(ctrl.signal)
    return { ok: true, status: 'ready', data, offline: false, timedOut: false, error: null, reason: '' }
  } catch (err) {
    const msg = messageOf(err)
    const isOff = FALLBACK_OFFLINE_RE.test(msg)
    return {
      ok: false,
      status: isOff ? 'offline' : 'error',
      data: null,
      offline: isOff,
      timedOut: false,
      error: err,
      reason: msg,
    }
  }
}
/** 行情快照推送触发的整表重拉走数据帧统一调度（G1）：合帧、隐藏页降频、负载自适应。 */
const PUSH_RELOAD_MIN_INTERVAL_MS = 15000

function limitTierOf(symbol: string): { label: '10%' | '20%' | '30%'; tone: 'neutral' | 'accent' | 'warn' } {
  const ratio = limitRatio(symbol)
  if (ratio >= 0.3) return { label: '30%', tone: 'warn' }
  if (ratio >= 0.2) return { label: '20%', tone: 'accent' }
  return { label: '10%', tone: 'neutral' }
}

/** 封流比 = 封单额 / 流通市值（%）；严守「没取到 ≠ 0」，缺封单额或流通市值返回 null 显「—」。 */
function sealToFloatPct(sealAmount: number | null, symbol: string): number | null {
  if (sealAmount == null || sealAmount <= 0) return null
  const circMv = securityStore?.get(symbol)?.circMv ?? null
  if (circMv == null || circMv <= 0) return null
  return (sealAmount / circMv) * 100
}

function formatSealToFloat(val: number | null): string {
  return val == null ? '—' : `${val.toFixed(2)}%`
}

const sealed = computed(() => upBoards.value.filter((row) => row.status === 'SEALED'))
const broken = computed(() => upBoards.value.filter((row) => row.status === 'BROKEN'))

/** 已封板板块涨停档分布（10%/20%/30%）与均封流比（缺流通市值时显 —）。 */
const boardTierCounts = computed(() => {
  let t10 = 0
  let t20 = 0
  let t30 = 0
  for (const row of sealed.value) {
    const r = limitRatio(row.symbol)
    if (r >= 0.3) t30++
    else if (r >= 0.2) t20++
    else t10++
  }
  return { t10, t20, t30 }
})

const avgSealToFloat = computed<number | null>(() => {
  if (!upReady.value || !sealed.value.length) return null
  const vals: number[] = []
  for (const row of sealed.value) {
    const pct = sealToFloatPct(row.sealAmount, row.symbol)
    if (pct != null) vals.push(pct)
  }
  if (!vals.length) return null
  return vals.reduce((acc, v) => acc + v, 0) / vals.length
})

/* FE-L3 情绪细条（取代独立大组件 SentimentStages）：阶段+切换时点+仓位系数一行收编。 */
const phaseCode = computed(() => (tapeFlat.value ? '' : detail.value?.phase ?? ''))
const stageScale = computed(() => {
  if (tapeFlat.value) return null
  return detail.value?.positionScale ?? SENTIMENT_STAGES.find((s) => s.code === phaseCode.value)?.scale ?? null
})
/** 当日最近一次阶段切换（已落库截面推得）；路径未取到/只有一个截面如实显「—」，全天同阶段明说。 */
const switchText = computed(() => {
  const phased = (path.value?.points ?? []).filter((p) => p.phase)
  if (phased.length < 2) return '—'
  for (let i = phased.length - 1; i > 0; i--) {
    if (phased[i]!.phase !== phased[i - 1]!.phase) {
      const t = formatMinute(phased[i]!.time) || phased[i]!.time
      return `${t} 转 ${phaseName(phased[i]!.phase)}`
    }
  }
  return '全天未切换'
})

const tiers = computed<LadderTier[]>(() => {
  const groups = new Map<number, LimitBoard[]>()
  sealed.value.forEach((row) => {
    const height = row.consecutive && row.consecutive > 0 ? row.consecutive : 1
    const list = groups.get(height) ?? []
    list.push(row)
    groups.set(height, list)
  })
  return [...groups.entries()]
    .sort((a, b) => b[0] - a[0])
    .map(([height, rows]) => ({
      height,
      // FE-L2 排序选项：默认按首封时间（打板看带队先后），缺时间的按封单额兜底；
      // 切「按封单额」时金额优先（null 折叠 0 只用于排序，显示仍是「—」），同额回退时间序。
      stocks: [...rows]
        .sort((a, b) => {
          if (tierSort.value === 'seal') {
            const diff = (b.sealAmount ?? 0) - (a.sealAmount ?? 0)
            if (diff !== 0) return diff
          }
          const at = a.firstSealAt || ''
          const bt = b.firstSealAt || ''
          if (at && bt && at !== bt) return at.localeCompare(bt)
          if (at && !bt) return -1
          if (!at && bt) return 1
          return (b.sealAmount ?? 0) - (a.sealAmount ?? 0)
        })
        .map((row) => ({
          // 名称由梯队内的 SymbolName 从 security 名称字典解析，缺名显「名称未返回」（数据纪律）；
          // 行点击聚焦 quote-sidebar 由 SymbolName(stacked) 默认点击承接（FE-L2 行聚焦）。
          symbol: row.symbol,
          sealAmount: row.sealAmount,
          openCount: row.openCount,
          status: row.status,
          firstSealAt: row.firstSealAt,
        })),
    }))
})

/* 封板时间线（三页签之二）：全部涨停名单（封住+炸板）按首封时间升序横道；
   缺首封时间的排末段、时点显「—」（没取到≠0）；横道长=封单额相对最大值（缺额空轨不画条）。 */
const timelineRows = computed(() => {
  const maxSeal = Math.max(0, ...upBoards.value.map((row) => row.sealAmount ?? 0))
  return [...upBoards.value]
    .sort((a, b) => {
      const at = a.firstSealAt || ''
      const bt = b.firstSealAt || ''
      if (at && bt && at !== bt) return at.localeCompare(bt)
      if (at && !bt) return -1
      if (!at && bt) return 1
      return (b.sealAmount ?? 0) - (a.sealAmount ?? 0)
    })
    .map((row) => {
      const tier = limitTierOf(row.symbol)
      return {
        symbol: row.symbol,
        consecutive: row.consecutive ?? 0,
        status: row.status,
        openCount: row.openCount,
        sealAmount: row.sealAmount,
        sealToFloat: sealToFloatPct(row.sealAmount, row.symbol),
        limitTier: tier.label,
        limitTierTone: tier.tone,
        timeText: formatMinute(row.firstSealAt) || '—',
        barWidth: row.sealAmount != null && maxSeal > 0 ? `${Math.max(2, Math.round((row.sealAmount / maxSeal) * 100))}%` : '0%',
      }
    })
})

/* 页签计数跟随取数状态：名单未返回时不带计数（不拿 0 冒充）。 */
const tabItems = computed(() => [
  { value: 'tiers', label: `高度梯队${upReady.value ? ` ${sealed.value.length}` : ''}` },
  { value: 'timeline', label: `封板时间线${upReady.value ? ` ${upBoards.value.length}` : ''}` },
  { value: 'premium', label: '溢价与晋级' },
])

const sealedCount = computed(() => upReady.value ? sealed.value.length : (detail.value?.upCount ?? null))
const downCount = computed(() => downReady.value ? downBoards.value.filter((row) => row.status === 'SEALED').length : (detail.value?.downCount ?? null))
const brokenCount = computed(() => upReady.value ? broken.value.length : (detail.value?.brokenCount ?? null))
const tapeFlat = computed(() => !detail.value || detail.value.advance == null || detail.value.decline == null || (detail.value.advance === 0 && detail.value.decline === 0))
const noTape = computed(() => !detail.value?.asOf || tapeFlat.value)
const touchedCount = computed(() => sealedCount.value == null || brokenCount.value == null
  ? null : sealedCount.value + brokenCount.value)
const brokenRate = computed(() => {
  if (!upReady.value) return detail.value?.brokenRate ?? null
  return touchedCount.value ? broken.value.length / touchedCount.value : null
})
const maxHeight = computed(() => {
  if (upReady.value) return tiers.value.reduce((max, tier) => Math.max(max, tier.height), 0)
  return detail.value?.maxHeight ?? null
})
/** 全市场封单总额（已封板股票 sealAmount 之和）——情绪指标口径。
 * 「没取到≠0」（P3-10c 复核）：seal_amount 全链条非指针（东财缺键折叠 0 → DB Default(0) → proto 非 optional），
 * 后端恒发数值，api 层 num() 无 ?? 0，row.sealAmount == null 是契约漂移防线（当前死分支）；
 * 缺键股折叠为 0 参与求和不改变总额读数（求和加 0 无影响，仅该股封单未计入）。 */
const totalSealAmount = computed(() => {
  if (!upReady.value || sealed.value.some((row) => row.sealAmount == null)) return null
  return sealed.value.reduce((acc, row) => acc + row.sealAmount!, 0)
})
/** 最高连板标（梯队里第一梯队的带队股）。 */
const topLeader = computed(() => tiers.value[0]?.stocks[0] ?? null)
const asOf = computed(() => upReady.value ? upBoards.value[0]?.asOf : detail.value?.asOf)
/** NtFreshness 收 epoch 毫秒；asOf 是 ISO 串，解析失败按缺失（null）交给册件自述。 */
const asOfMs = computed(() => {
  const t = asOf.value ? Date.parse(asOf.value) : NaN
  return Number.isFinite(t) ? t : null
})

interface BrokenTableRow {
  symbol: string
  limitTier: '10%' | '20%' | '30%'
  limitTierTone: 'neutral' | 'accent' | 'warn'
  consecutive: number | null
  openCount: number | null
  sealToFloat: number | null
  lastSealAt: string
  [key: string]: unknown
}
const brokenColumns: NtTableColumn<BrokenTableRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '150px' },
  { key: 'limitTier', title: '档位', align: 'center', width: '64px' },
  { key: 'consecutive', title: '连板', align: 'right', mono: true, sortable: true },
  { key: 'openCount', title: '开板次数', align: 'right', mono: true, sortable: true },
  { key: 'sealToFloat', title: '封流比', align: 'right', mono: true, sortable: true },
  { key: 'lastSealAt', title: '最后封板', mono: true },
]
const brokenRows = computed<BrokenTableRow[]>(() =>
  broken.value.map((row) => {
    const tier = limitTierOf(row.symbol)
    return {
      symbol: row.symbol,
      limitTier: tier.label,
      limitTierTone: tier.tone,
      consecutive: row.consecutive,
      openCount: row.openCount,
      sealToFloat: sealToFloatPct(row.sealAmount, row.symbol),
      lastSealAt: row.lastSealAt,
    }
  }),
)

interface DownTableRow {
  symbol: string
  limitTier: '10%' | '20%' | '30%'
  limitTierTone: 'neutral' | 'accent' | 'warn'
  consecutive: number | null
  limitPrice: number | null
  sealAmount: number | null
  sealToFloat: number | null
  openCount: number | null
  status: string
  [key: string]: unknown
}
const downColumns: NtTableColumn<DownTableRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '150px' },
  { key: 'limitTier', title: '档位', align: 'center', width: '64px' },
  { key: 'consecutive', title: '连跌停', align: 'right', mono: true, sortable: true },
  { key: 'limitPrice', title: '跌停价', align: 'right', mono: true, sortable: true },
  { key: 'sealAmount', title: '封单额', align: 'right', mono: true, sortable: true },
  { key: 'sealToFloat', title: '封流比', align: 'right', mono: true, sortable: true },
  { key: 'openCount', title: '开板', align: 'right', mono: true, sortable: true },
  { key: 'status', title: '状态', align: 'center', width: '68px' },
]
const downRows = computed<DownTableRow[]>(() =>
  downBoards.value.map((row) => {
    const tier = limitTierOf(row.symbol)
    return {
      symbol: row.symbol,
      limitTier: tier.label,
      limitTierTone: tier.tone,
      consecutive: row.consecutive,
      limitPrice: row.limitPrice,
      sealAmount: row.sealAmount,
      sealToFloat: sealToFloatPct(row.sealAmount, row.symbol),
      openCount: row.openCount,
      status: row.status,
    }
  }),
)

/* ---------- 批次 A1：晋级率 / 昨日涨停今溢价（近 5 日跨日对比） ---------- */

interface LadderRow {
  step: string
  sample: string
  succeeded: string
  rate: string
  [key: string]: unknown
}
const ladderColumns: NtTableColumn<LadderRow>[] = [
  { key: 'step', title: '晋级' },
  { key: 'sample', title: '样本', align: 'right', mono: true },
  { key: 'succeeded', title: '成功', align: 'right', mono: true },
  { key: 'rate', title: '晋级率', align: 'right', mono: true },
]
/** rate 是比值口径（0.5=50%）；sample=0 显「无样本」不冒充 0%（与 monitor/detail.ts 同口径）。 */
const ladderRows = computed<LadderRow[]>(() =>
  (ladder.value?.total ?? []).map((step) => ({
    step: `${step.fromHeight} 进 ${step.fromHeight >= 3 ? '4+' : step.fromHeight + 1}`,
    sample: step.sample === 0 ? '无样本' : `${step.sample} 只`,
    succeeded: step.sample === 0 ? '—' : `${step.succeeded} 只`,
    rate: step.sample === 0 ? '—' : ratioPct(step.rate, 0),
  })),
)

/** 昨日涨停今日溢价摘要（分数口径：0.0323=3.23%）；再板率由真计数现算。 */
const premiumSummary = computed(() => premium.value?.summary ?? null)
const premiumAgainRate = computed(() => {
  const s = premiumSummary.value
  if (!s || s.sample === 0) return null
  return s.limitAgain / s.sample
})
interface PremiumTableRow {
  symbol: string
  consecutive: number
  openPremium: number | null
  closePremium: number | null
  highPremium: number | null
  limitAgain: string
  [key: string]: unknown
}
const premiumColumns: NtTableColumn<PremiumTableRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '150px' },
  { key: 'consecutive', title: '连板', align: 'right', mono: true },
  { key: 'openPremium', title: '开盘溢价', align: 'right', mono: true },
  { key: 'closePremium', title: '收盘溢价', align: 'right', mono: true },
  { key: 'highPremium', title: '最高溢价', align: 'right', mono: true },
  { key: 'limitAgain', title: '再板' },
]
/** 明细按收盘溢价倒序取前 8（面板是梯队速览，全量明细走监控大屏/复盘）。 */
const premiumRows = computed<PremiumTableRow[]>(() =>
  (premium.value?.rows ?? [])
    .map((row) => ({
      symbol: row.symbol,
      consecutive: row.consecutive,
      openPremium: row.open > 0 && row.baseClose > 0 ? row.openPremium : null,
      closePremium: row.hasClose ? row.closePremium : null,
      highPremium: row.hasClose && premiumSummary.value?.highAvg != null ? row.highPremium : null,
      limitAgain: row.hasClose && row.limitAgain ? '再板' : '—',
    }))
    .sort((a, b) => a.closePremium == null ? (b.closePremium == null ? 0 : 1)
      : b.closePremium == null ? -1 : b.closePremium - a.closePremium)
    .slice(0, 8),
)

let offPush: (() => void) | undefined
let unsubMarket: (() => void) | undefined
let unsubAlert: (() => void) | undefined
let marketFilterKey = ''
let loadSequence = 0
let disposed = false
let activeAbort: AbortController | null = null
const MAX_WS_LADDER_SYMBOLS = 60

/** 仅按当前涨跌停名单定向收窄订阅 market_filters，严禁无参裸订阅破坏全局收窄。 */
function syncMarketSubscription() {
  if (disposed) return
  const symbols = [...new Set([...upBoards.value, ...downBoards.value].map((r) => r.symbol).filter(Boolean))].slice(
    0,
    MAX_WS_LADDER_SYMBOLS,
  )
  const key = [...symbols].sort().join(',')
  if (key === marketFilterKey) return
  unsubMarket?.()
  unsubMarket = undefined
  marketFilterKey = key
  if (symbols.length > 0) {
    unsubMarket = subscribe('market', { symbols })
  }
}

async function load(forceRetry = false) {
  activeAbort?.abort()
  const ctrl = new AbortController()
  activeAbort = ctrl
  const sequence = ++loadSequence
  loading.value = true
  error.value = ''
  if (forceRetry) offlineReason.value = ''

  const settleOpts = {
    timeoutMs: 3500,
    fastFailIfOffline: !forceRetry && hasHubLink,
    signal: ctrl.signal,
  }

  const [sentimentRes, upRes, downRes, ladderRes, premiumRes, pathRes] = await Promise.all([
    settleRequest(() => getSentimentDetail(), settleOpts),
    settleRequest(() => listLimits('UP'), settleOpts),
    settleRequest(() => listLimits('DOWN'), settleOpts),
    settleRequest(() => getLadder(5), settleOpts),
    settleRequest(() => getLimitPremium(5, 50), settleOpts),
    settleRequest(() => getEmotionPath(formatDate(new Date(serverNow()))), settleOpts),
  ])
  if (disposed || sequence !== loadSequence) return

  detail.value = sentimentRes.ok ? sentimentRes.data : null
  upReady.value = upRes.ok
  upBoards.value = upRes.ok ? upRes.data : []
  downReady.value = downRes.ok
  downBoards.value = downRes.ok ? downRes.data : []
  ladderReady.value = ladderRes.ok
  ladder.value = ladderRes.ok ? ladderRes.data : null
  premiumReady.value = premiumRes.ok
  premium.value = premiumRes.ok ? premiumRes.data : null
  // 情绪路径独立成败：失败只让切换时点显「—」，不拖垮涨跌停主表的错误语义。
  path.value = pathRes.ok ? pathRes.data : null

  const allSymbols = [...upBoards.value, ...downBoards.value].map((r) => r.symbol).filter(Boolean)
  if (allSymbols.length) securityStore?.ensure(allSymbols)
  syncMarketSubscription()

  const primaries = [sentimentRes, upRes, downRes]
  const allPrimaryOffline = primaries.every((r) => !r.ok && r.offline)
  if (allPrimaryOffline) {
    const firstOffline = primaries.find((r) => !r.ok && r.offline)
    offlineReason.value = firstOffline && !firstOffline.ok ? firstOffline.reason : '后端服务离线或不可达'
    error.value = ''
  } else {
    offlineReason.value = ''
    const failed = primaries.find((r) => !r.ok)
    if (failed && !failed.ok) error.value = messageOf(failed.error)
  }
  loading.value = false
}

function onPushMessage(msg: WsPushMessage) {
  if (msg.topic !== 'market' && !(msg.topic === 'alert' && msg.event === 'move')) return
  dataFrame.scheduleThrottled('limit-ladder', PUSH_RELOAD_MIN_INTERVAL_MS, () => {
    if (!disposed) void load()
  })
}

onMounted(() => {
  syncPanelIdFromDom()
  window.addEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  void load()
  // alert/move 实时捕捉封板/炸板事件；market 走 syncMarketSubscription 按当前梯队标的定向收窄订阅。
  unsubAlert = subscribe('alert')
  offPush = onPush(onPushMessage)
})

onBeforeUnmount(() => {
  disposed = true
  loadSequence++
  activeAbort?.abort()
  activeAbort = null
  window.removeEventListener('nt:panel-id-assigned', syncPanelIdFromDom)
  offPush?.()
  unsubAlert?.()
  unsubMarket?.()
  unsubMarket = undefined
  marketFilterKey = ''
})
</script>

<template>
  <div ref="pageEl" class="nt-page limit-ladder-page">
    <header class="nt-head">
      <div class="title-row">
        <h1 class="nt-title">涨停梯队</h1>
        <NtHint text="三页签看高度梯队、封板时间线与昨板溢价；炸板与跌停常驻页签区外。" placement="bottom" />
      </div>
      <div class="nt-head__actions">
        <!-- 手搓「截至」换 NtFreshness 册件（直觉5 新鲜度锚点统一单源，stale 徽注自动带） -->
        <NtFreshness label="梯队" :at="asOfMs" :stale-after-ms="PUSH_RELOAD_MIN_INTERVAL_MS * 3" />
        <NtButton size="sm" :loading="loading" @click="load(true)">刷新</NtButton>
      </div>
    </header>

    <!-- FE-L3 情绪细条：五段轨道（当前阶段高亮）+ 切换时点（GetEmotionPath）+ 仓位系数；
         评分系数/风险等级全口径归复盘面板，此处不重复（L1 三处重复收编）。 -->
    <p class="tape-strip" :aria-label="`情绪阶段 ${phaseName(phaseCode)}`">
      <span class="tape-strip__label">情绪</span>
      <span class="tape-strip__track">
        <i
          v-for="s in SENTIMENT_STAGES"
          :key="s.code"
          class="tape-strip__seg"
          :class="{ on: s.code === phaseCode }"
          :title="s.label"
        />
      </span>
      <b>{{ phaseCode ? `${phaseName(phaseCode)} ${phaseCode}` : '—' }}</b>
      <span class="tape-strip__meta">切换 {{ switchText }}</span>
      <span class="tape-strip__meta">仓位系数 {{ stageScale == null ? '—' : `×${stageScale.toFixed(2)}` }}</span>
      <span v-if="noTape || detail?.stale" class="tape-strip__stale">快照过期</span>
    </p>

    <div class="nt-cards">
      <NtStatCard label="涨停" :value="intText(sealedCount)" tone="up" />
      <NtStatCard label="跌停" :value="intText(downCount)" tone="down" />
      <NtStatCard
        :label="upReady ? '炸板率 · 涨停名单' : detail ? '炸板率 · 情绪截面' : '炸板率'"
        :value="ratioPct(brokenRate)"
        :sub="brokenCount == null ? '炸板数量未返回' : `炸 ${intText(brokenCount)} / 触板 ${intText(touchedCount)} · ${formatMinute(asOf) || '—'}`"
        tone="warn"
      />
      <NtStatCard label="连板高度" :value="maxHeight == null ? '—' : `${maxHeight} 板`" tone="accent" />
      <NtStatCard
        label="赚钱效应"
        :value="ppText(detail?.profitEffect)"
        :tone="detail?.profitEffect == null ? 'neutral' : detail.profitEffect >= 0 ? 'up' : 'down'"
      />
      <NtStatCard
        label="封单总额"
        :value="compactAmount(totalSealAmount)"
        :sub="
          topLeader
            ? `最高标 ${topLeader.symbol} · ${tiers[0].height} 板 · 封 ${compactAmount(topLeader.sealAmount)}`
            : upReady ? '无封板' : '封板名单未返回'
        "
      />
    </div>

    <div v-if="offlineReason" class="offline-banner" role="status" aria-live="polite">
      <span class="nt-offline-state__badge">
        <NtIcon name="warning" :size="12" />
        <span>后端离线</span>
      </span>
      <span class="offline-banner__text">{{ offlineReason }} · 缺位读数以 — 表达</span>
      <NtButton size="sm" variant="quiet" icon="refresh" :loading="loading" @click="load(true)">重新连接</NtButton>
    </div>
    <NtErrorGuide v-else :error="error" />

    <!-- §2.4 目标形态：主体三页签——高度梯队 / 封板时间线 / 溢价与晋级（页签与梯队排序入偏好档） -->
    <NtTabs v-model="tab" :items="tabItems" class="tabs" />

    <section v-if="tab === 'tiers'" class="nt-panel">
      <div class="panel-head">
        <div class="panel-head__left">
          <h2 class="nt-panel__title">涨停梯队 · 按连板高度</h2>
          <div v-if="upReady && sealed.length" class="tier-chips">
            <NtBadge tone="neutral">10% {{ boardTierCounts.t10 }}</NtBadge>
            <NtBadge tone="accent">20% {{ boardTierCounts.t20 }}</NtBadge>
            <NtBadge tone="warn">30% {{ boardTierCounts.t30 }}</NtBadge>
            <span class="tier-chips__s2f">均封流比 {{ formatSealToFloat(avgSealToFloat) }}</span>
          </div>
        </div>
        <!-- FE-L2：梯队内排序选项（默认按首封时间=打板带队先后；偏好入档）。行点击聚焦侧栏由 SymbolName 默认点击承接。 -->
        <NtSegmented v-model="tierSort" size="sm" :options="tierSortOptions" />
      </div>
      <NtLadderTiers :tiers="tiers" :empty="upReady ? '今日无涨停梯队' : '涨停名单未返回，梯队未知'" />
    </section>

    <section v-else-if="tab === 'timeline'" class="nt-panel">
      <div class="panel-head">
        <div class="panel-head__left">
          <h2 class="nt-panel__title">封板时间线 · 按首封时间</h2>
          <NtHint text="横道长度为封单额相对最大值；封流比 = 封单额 / 流通市值；缺首封时间排末段显「—」。" />
        </div>
      </div>
      <p v-if="!upReady" class="nt-empty">涨停名单未返回，时间线未知。</p>
      <p v-else-if="!timelineRows.length" class="nt-empty">今日无涨停，时间线为空。</p>
      <template v-else>
        <ul class="timeline">
          <li
            v-for="row in timelineRows"
            :key="row.symbol"
            :class="{ broken: row.status === 'BROKEN' }"
            @click="broadcastLadderSymbol(row.symbol)"
          >
            <span class="timeline__time">{{ row.timeText }}</span>
            <span class="timeline__stock"><SymbolName :code="row.symbol" mode="inline" /></span>
            <NtBadge :tone="row.limitTierTone">{{ row.limitTier }}</NtBadge>
            <span class="timeline__height">{{ row.consecutive > 1 ? `${row.consecutive} 板` : '首板' }}</span>
            <span class="timeline__track"><i class="timeline__bar" :style="{ width: row.barWidth }" /></span>
            <span class="timeline__amount">{{ compactAmount(row.sealAmount) }}</span>
            <span class="timeline__s2f" title="封流比 = 封单额 / 流通市值">{{ formatSealToFloat(row.sealToFloat) }}</span>
            <span v-if="row.status === 'BROKEN'" class="timeline__flag warn">炸板</span>
            <span v-else-if="(row.openCount ?? 0) > 0" class="timeline__flag">再封 ×{{ row.openCount }}</span>
          </li>
        </ul>
      </template>
    </section>

    <template v-else>
      <!-- 批次 A1：昨日涨停今溢价 + 连板晋级率（超短情绪复盘核心两问；接口早已就绪，本批接线） -->
      <section class="nt-panel">
        <div class="panel-head">
          <div class="panel-head__left">
            <h2 class="nt-panel__title">昨日涨停 · 今日溢价</h2>
            <NtHint text="明细按收盘溢价降序取前 8，未补齐的价格显示为 —，缺收盘价的标的排在末尾。" />
          </div>
          <NtBadge v-if="premium?.live" tone="warn">实时口径</NtBadge>
        </div>
        <p v-if="!premiumReady" class="nt-empty">溢价快照未返回。</p>
        <template v-else-if="premium?.found && premiumSummary">
          <div class="premium-stats">
            <span>样本 <b>{{ premiumSummary.sample }}</b> 只（{{ premiumSummary.baseDate || '—' }} 涨停）</span>
            <span>开盘溢价 <b :class="pnlClass(premiumSummary.openAvg)">{{ premiumSummary.openAvg == null ? '—' : ratioPct(premiumSummary.openAvg, 2) }}</b></span>
            <span>收盘溢价 <b :class="pnlClass(premiumSummary.hasClose ? premiumSummary.closeAvg : null)">{{ premiumSummary.hasClose ? ratioPct(premiumSummary.closeAvg) : '收盘未补齐' }}</b></span>
            <span>最高溢价 <b :class="pnlClass(premiumSummary.highAvg)">{{ premiumSummary.highAvg == null ? '—' : ratioPct(premiumSummary.highAvg) }}</b></span>
            <span>再板 <b>{{ premiumSummary.limitAgain }}/{{ premiumSummary.sample }}</b><template v-if="premiumAgainRate != null">（{{ ratioPct(premiumAgainRate, 0) }}）</template></span>
          </div>
          <NtTable
            :columns="premiumColumns"
            :rows="premiumRows"
            row-key="symbol"
            dense
            :empty="premiumSummary.sample === 0 ? '昨日无涨停样本' : '明细未返回'"
          >
            <template #cell-openPremium="{ row }">
              <span :class="pnlClass(row.openPremium)">{{ ratioPct(row.openPremium, 2) }}</span>
            </template>
            <template #cell-closePremium="{ row }">
              <span :class="pnlClass(row.closePremium)">{{ ratioPct(row.closePremium, 2) }}</span>
            </template>
            <template #cell-highPremium="{ row }">
              <span :class="pnlClass(row.highPremium)">{{ ratioPct(row.highPremium, 2) }}</span>
            </template>
          </NtTable>
        </template>
        <p v-else class="nt-empty">昨日涨停快照未生成（盘前或快照任务未跑）。</p>
      </section>

      <section class="nt-panel">
        <div class="panel-head">
          <div class="panel-head__left">
            <h2 class="nt-panel__title">连板晋级率 · 近 5 日</h2>
            <NtHint text="基准日无连板数据的日期不纳入晋级率统计。" />
          </div>
          <span v-if="ladder?.days[0]" class="panel-meta">最近考察日 {{ ladder.days[0].tradeDate }}</span>
        </div>
        <p v-if="!ladderReady" class="nt-empty">晋级率未返回。</p>
        <template v-else>
          <NtTable :columns="ladderColumns" :rows="ladderRows" dense empty="近 5 日没有连板样本" />
        </template>
      </section>
    </template>

    <!-- 炸板/跌停：跨页签的今日板面状态，常驻页签区外 -->
    <section class="nt-panel">
      <h2 class="nt-panel__title">炸板 · {{ upReady ? broken.length : '—' }} 只</h2>
      <!-- 炸板明细可达数百行：virtual 只渲染窗口（借法 FreqUI/Perspective 大表范式）；
           连板/开板次数列可排序（打板审查高频按高度倒序）。 -->
      <NtTable
        :columns="brokenColumns"
        :rows="brokenRows"
        row-key="symbol"
        dense
        virtual
        height="320px"
        :empty="upReady ? '今日没有炸板' : '涨停名单未返回，炸板明细未知'"
      >
        <template #cell-limitTier="{ row }">
          <NtBadge :tone="row.limitTierTone">{{ row.limitTier }}</NtBadge>
        </template>
        <template #cell-sealToFloat="{ row }">
          <span>{{ formatSealToFloat(row.sealToFloat) }}</span>
        </template>
      </NtTable>
    </section>

    <section class="nt-panel">
      <h2 class="nt-panel__title">跌停 · {{ downReady ? downBoards.length : '—' }} 只</h2>
      <p v-if="!downReady" class="nt-empty">跌停名单未返回。</p>
      <p v-else-if="!downBoards.length" class="nt-empty">今日没有跌停。</p>
      <NtTable
        v-else
        :columns="downColumns"
        :rows="downRows"
        row-key="symbol"
        dense
        virtual
        height="260px"
      >
        <template #cell-limitTier="{ row }">
          <NtBadge :tone="row.limitTierTone">{{ row.limitTier }}</NtBadge>
        </template>
        <template #cell-consecutive="{ row }">
          <span>{{ row.consecutive != null && row.consecutive > 0 ? `${row.consecutive} 板` : '—' }}</span>
        </template>
        <template #cell-limitPrice="{ row }">
          <span>{{ row.limitPrice != null && row.limitPrice > 0 ? price(row.limitPrice, row.symbol) : '—' }}</span>
        </template>
        <template #cell-sealAmount="{ row }">
          <span>{{ compactAmount(row.sealAmount) }}</span>
        </template>
        <template #cell-sealToFloat="{ row }">
          <span>{{ formatSealToFloat(row.sealToFloat) }}</span>
        </template>
        <template #cell-openCount="{ row }">
          <span>{{ intText(row.openCount) }}</span>
        </template>
        <template #cell-status="{ row }">
          <NtBadge :tone="row.status === 'SEALED' ? 'down' : 'warn'">
            {{ row.status === 'SEALED' ? '封死' : row.status === 'BROKEN' ? '撬板' : '—' }}
          </NtBadge>
        </template>
      </NtTable>
    </section>
  </div>
</template>

<style scoped>
.limit-ladder-page {
  container-type: inline-size;
}

.title-row {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.nt-head__actions {
  display: flex;
  gap: 8px;
  align-items: center;
}

.offline-banner {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 12px;
  padding: 8px 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.offline-banner__text {
  flex: 1 1 auto;
  min-width: 0;
}

/* FE-L3 情绪细条：一行收编五段轨道+切换时点+仓位系数（取代独立大卡）。 */
.tape-strip {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px 12px;
  margin: 0;
  padding: 8px 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.tape-strip__label {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.tape-strip__track {
  display: inline-flex;
  gap: 4px;
}

.tape-strip__seg {
  width: 14px;
  height: 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-3);
}

.tape-strip__seg.on {
  background: var(--nt-accent);
}

.tape-strip b {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
}

.tape-strip__meta {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-3);
}

.tape-strip__stale {
  color: var(--nt-warn);
}

/* 跌停名称串：中文名走在 sans 上，仅保留长串折行。 */
.break {
  word-break: break-all;
}

/* 批次 A1：溢价摘要行——读数等宽右语义，红涨绿跌走 pnlClass。 */
.premium-stats {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 16px;
  margin: 0 0 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.premium-stats b {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
}

.premium-stats b.up {
  color: var(--nt-up);
}

.premium-stats b.down {
  color: var(--nt-down);
}

.foot {
  margin-top: 8px;
}

.tabs {
  margin-bottom: 2px;
}

.panel-head {
  display: flex;
  justify-content: space-between;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  margin-bottom: 8px;
}

.panel-head .nt-panel__title {
  margin: 0;
}

.panel-head__left {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.panel-meta {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tier-chips {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.tier-chips__s2f {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

/* 封板时间线：首封时间升序横道——横道长=封单额相对值，炸板灰显弱一档。 */
.timeline {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.timeline li {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-caption);
}

.timeline li:hover {
  background: var(--nt-bg-2);
}

.timeline__time {
  flex: none;
  width: 44px;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-3);
}

.timeline__stock {
  flex: none;
  width: 150px;
  min-width: 0;
}

.timeline__height {
  flex: none;
  width: 44px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-up);
}

.timeline__track {
  flex: 1;
  height: 8px;
  background: var(--nt-bg-2);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
}

.timeline__bar {
  display: block;
  height: 100%;
  background: var(--nt-up);
  border-radius: var(--nt-radius-s);
}

.timeline li.broken .timeline__bar {
  background: var(--nt-bg-3);
}

.timeline li.broken .timeline__height {
  color: var(--nt-text-3);
}

.timeline__amount {
  flex: none;
  width: 64px;
  text-align: right;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-2);
}

.timeline__s2f {
  flex: none;
  width: 52px;
  text-align: right;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.timeline__flag {
  flex: none;
  min-width: 52px;
  text-align: center;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.timeline__flag.warn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 18px;
  padding: 0 5px;
  border: 1px solid var(--nt-warn);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-warn);
  font-weight: 600;
  line-height: 1;
}

@container (max-width: 480px) {
  .timeline li {
    flex-wrap: wrap;
    row-gap: 4px;
    padding: 6px 8px;
  }

  .timeline__stock {
    width: auto;
    flex: 1 1 120px;
  }

  .timeline__track {
    flex: 1 1 120px;
    min-width: 80px;
  }

  .timeline__amount {
    width: auto;
  }

  .timeline__s2f {
    width: auto;
  }
}
</style>
