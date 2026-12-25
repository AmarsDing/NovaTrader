<script setup lang="ts">
/**
 * 情报与追踪 · A 股涨停生态、连板梯队、炸板池 / 跌停池与涨停题材（Wave 2 Track C）：
 * - 消费真实 getLadder() 1→2 / 2→3 / 3+ 晋级率（sample=0 严格显 —，绝不伪造 0%）；
 * - 展示非 ST vs ST 封板广度拆分、炸板率、跌停数；
 * - 高度分层连板梯队（空间板 / N连板 / 首板，含首封时间、封单额、封流比）与专用炸板池 / 跌停池
 *   （炸板统一使用空心 --nt-warn「炸」章，绝不用实心 --nt-up 红色）；
 * - 支持一键预填建单联动 Lane 1 作战台（autoExecute: false）与 F10 全景；
 * - 全量请求接入 withOfflineSettlement() + AbortSignal 透传，离线 <1s 收敛。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { listLimitReasons, saveLimitReason } from '@/api/intel'
import { getLadder, listLimits, listSectors, type LadderSummary, type SectorRow } from '@/api/market'
import type { LimitBoard } from '@/api/types/market'
import { sectorMembership, type SectorMembershipItem } from '@/api/membership'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtInput from '@/ui/NtInput.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import { useToast } from '@/ui/useToast'
import { useAuthStore } from '@/stores/auth'
import { useF10Store } from '@/stores/f10'
import { useSecurityStore } from '@/stores/security'
import { clock, compactAmount, messageOf, price, ratioPct } from '@/utils/format'
import { withOfflineSettlement, type SettlementStatus } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { normalizeCode } from '@/utils/symbol'
import { formatDate } from '@/utils/time'
import NtSparkline from '@/viz/NtSparkline.vue'
import {
  buildBrokenPool,
  buildLimitDownPool,
  extractLadderPromotions,
  groupLimitLadder,
  groupLimitThemes,
  summarizeLimitBreadth,
  themeHistory,
  type SymbolBasicMeta,
  type ThemeDay,
} from '@/view/limit-themes'

export type LimitEcologyTab = 'ladder' | 'themes' | 'broken' | 'down'

const props = withDefaults(
  defineProps<{
    defaultTab?: LimitEcologyTab
    compact?: boolean
  }>(),
  {
    defaultTab: 'themes',
    compact: false,
  },
)

const emit = defineEmits<{
  (e: 'inspect-symbol', symbol: string): void
  (e: 'stage-order', payload: { symbol: string; side: 'buy' | 'sell'; price?: number | null; autoExecute: false }): void
  (e: 'open-f10', symbol: string): void
}>()

const SETTLE_TIMEOUT_MS = 900
const HISTORY_DAYS = 5

const auth = useAuthStore()
const f10 = useF10Store()
const security = useSecurityStore()
const toast = useToast()

const activeTab = ref<LimitEcologyTab>(props.defaultTab)
const boards = ref<LimitBoard[]>([])
const downBoards = ref<LimitBoard[]>([])
const ladder = ref<LadderSummary | null>(null)
const members = ref<SectorMembershipItem[]>([])
const heat = ref<SectorRow[]>([])
const status = ref<SettlementStatus>('loading')
const offlineReason = ref('')
const day = ref('')
/** 当天的人工修正：代码 → 题材 */
const overrides = ref(new Map<string, string>())
/** 前 5 个交易日的涨停池与修正（由早到晚），算题材历史 */
const pastDays = ref<ThemeDay[]>([])
const pastMembers = ref<SectorMembershipItem[]>([])

const fixModalOpen = ref(false)
const fixCode = ref('')
const fixTheme = ref('')
const fixBusy = ref(false)

let loadSeq = 0
let activeCtrl: AbortController | null = null

function toMap(rows: { symbol: string; theme: string; date: string }[], date: string): Map<string, string> {
  return new Map(rows.filter((r) => r.date === date && r.theme).map((r) => [r.symbol, r.theme]))
}

function metaLookup(symbol: string): SymbolBasicMeta | undefined {
  const b = security.get(symbol)
  if (!b) return undefined
  return { name: b.name, isSt: b.st, circMv: b.circMv }
}

async function load(force = false): Promise<void> {
  const seq = ++loadSeq
  activeCtrl?.abort()
  const ctrl = new AbortController()
  activeCtrl = ctrl

  status.value = 'loading'
  offlineReason.value = ''

  const [upRes, downRes, ladRes] = await Promise.all([
    withOfflineSettlement((signal) => listLimits('UP', '', { signal }), {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: ctrl.signal,
    }),
    withOfflineSettlement((signal) => listLimits('DOWN', '', { signal }), {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: ctrl.signal,
    }),
    withOfflineSettlement((signal) => getLadder(HISTORY_DAYS + 1, { signal }), {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: ctrl.signal,
    }),
  ])

  if (seq !== loadSeq || ctrl.signal.aborted) return

  if (!upRes.ok && !downRes.ok && !ladRes.ok) {
    if (upRes.offline || downRes.offline || ladRes.offline) {
      status.value = 'offline'
      offlineReason.value = upRes.reason || ladRes.reason || '后端离线'
    } else {
      status.value = 'error'
    }
    return
  }

  let upList = upRes.ok ? upRes.data : []
  let downList = downRes.ok ? downRes.data : []
  const ladData = ladRes.ok ? ladRes.data : null
  ladder.value = ladData
  day.value = ''

  const ladderDays = (ladData?.days ?? []).map((d) => d.tradeDate).filter(Boolean)
  if (!upList.length && ladderDays[0]) {
    const last = ladderDays[0]
    const [prevUp, prevDown] = await Promise.all([
      withOfflineSettlement((signal) => listLimits('UP', last, { signal }), {
        timeoutMs: SETTLE_TIMEOUT_MS,
        fastFailIfOffline: !force,
        signal: ctrl.signal,
      }),
      withOfflineSettlement((signal) => listLimits('DOWN', last, { signal }), {
        timeoutMs: SETTLE_TIMEOUT_MS,
        fastFailIfOffline: !force,
        signal: ctrl.signal,
      }),
    ])
    if (seq !== loadSeq || ctrl.signal.aborted) return
    if (prevUp.ok) {
      upList = prevUp.data
      day.value = last
    }
    if (prevDown.ok) downList = prevDown.data
  }

  boards.value = upList
  downBoards.value = downList
  const allSyms = [...new Set([...upList.map((b) => b.symbol), ...downList.map((b) => b.symbol)])]
  if (allSyms.length) security.ensure(allSyms.slice(0, 200))

  const current = day.value || formatDate(serverNow())
  const past = ladderDays.filter((d) => d < current).slice(0, HISTORY_DAYS).reverse()

  const [mRes, hRes, rRes, ...prevRes] = await Promise.all([
    withOfflineSettlement(() => sectorMembership([...new Set(upList.map((b) => b.symbol))].slice(0, 200)), {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: ctrl.signal,
    }),
    withOfflineSettlement((signal) => listSectors(50, { signal }), {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: ctrl.signal,
    }),
    withOfflineSettlement((signal) => listLimitReasons(past[0] || current, current, { signal }), {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: !force,
      signal: ctrl.signal,
    }),
    ...past.map((d) =>
      withOfflineSettlement((signal) => listLimits('UP', d, { signal }), {
        timeoutMs: SETTLE_TIMEOUT_MS,
        fastFailIfOffline: !force,
        signal: ctrl.signal,
      }),
    ),
  ])

  if (seq !== loadSeq || ctrl.signal.aborted) return

  members.value = mRes.ok ? mRes.data.items : []
  heat.value = hRes.ok ? hRes.data : []
  const reasons = rRes.ok ? rRes.data : []
  overrides.value = toMap(reasons, current)
  status.value = 'ready'

  const days: ThemeDay[] = past.map((d, i) => ({
    date: d,
    boards: prevRes[i]?.ok ? prevRes[i]!.data : [],
    overrides: toMap(reasons, d),
  }))
  const known = new Set(upList.map((b) => b.symbol))
  const extra = [...new Set(days.flatMap((d) => d.boards.map((b) => b.symbol)))].filter((x) => !known.has(x)).slice(0, 200)
  if (extra.length) {
    const emRes = await withOfflineSettlement(() => sectorMembership(extra), {
      timeoutMs: SETTLE_TIMEOUT_MS,
      fastFailIfOffline: true,
      signal: ctrl.signal,
    })
    if (seq !== loadSeq || ctrl.signal.aborted) return
    pastMembers.value = [...members.value, ...(emRes.ok ? emRes.data.items : [])]
  } else {
    pastMembers.value = [...members.value]
  }
  pastDays.value = days
}

onMounted(() => {
  void load(false)
})

onBeforeUnmount(() => {
  activeCtrl?.abort()
  activeCtrl = null
})

defineExpose({ refresh: () => load(true) })

const promotions = computed(() => extractLadderPromotions(ladder.value))
const breadth = computed(() => summarizeLimitBreadth(boards.value, downBoards.value, metaLookup))
const ladderTiers = computed(() => groupLimitLadder(boards.value, metaLookup))
const brokenPool = computed(() => buildBrokenPool(boards.value, metaLookup))
const downPool = computed(() => buildLimitDownPool(downBoards.value, metaLookup))
const themes = computed(() => groupLimitThemes(boards.value, members.value, heat.value, overrides.value))
const history = computed(() => themeHistory(themes.value, pastDays.value, pastMembers.value))

/** 题材历史 + 今天：前几天都是 0 的算「新起」 */
function trendOf(g: (typeof themes.value)[number]): { series: number[]; fresh: boolean } {
  const past = history.value.get(g) ?? []
  return { series: [...past, g.sealed], fresh: past.length > 0 && past.every((n) => n === 0) }
}

function handleOpenF10(symbol: string) {
  emit('open-f10', symbol)
  f10.openFor(symbol, 'quote')
}

function handleStageOrder(symbol: string, side: 'buy' | 'sell', limitPrice?: number | null) {
  emit('stage-order', { symbol, side, price: limitPrice ?? null, autoExecute: false })
  emit('inspect-symbol', symbol)
}

function fmtSealTime(ts: string): string {
  if (!ts) return '—'
  if (/^\d{2}:\d{2}(:\d{2})?$/.test(ts.trim())) return ts.trim().slice(0, 5)
  return clock(ts).slice(0, 5) || ts
}

async function saveFix(): Promise<void> {
  if (fixBusy.value || auth.isViewer()) return
  const sym = normalizeCode(fixCode.value.trim())
  if (!sym || !boards.value.some((b) => b.symbol === sym)) {
    toast.warn('只能修正当天涨停池里的票')
    return
  }
  fixBusy.value = true
  try {
    const date = day.value || formatDate(serverNow())
    await saveLimitReason({ date, symbol: sym, theme: fixTheme.value.trim(), operator: auth.operatorName })
    const next = new Map(overrides.value)
    if (fixTheme.value.trim()) next.set(sym, fixTheme.value.trim())
    else next.delete(sym)
    overrides.value = next
    toast.success(fixTheme.value.trim() ? `${sym} 改归「${fixTheme.value.trim()}」` : `${sym} 回到机器归类`)
    fixCode.value = ''
    fixTheme.value = ''
    fixModalOpen.value = false
  } catch (e) {
    toast.error('没有保存', messageOf(e))
  } finally {
    fixBusy.value = false
  }
}
</script>

<template>
  <section class="limit-eco" :class="{ 'limit-eco--compact': compact }" aria-label="A股涨停生态与连板梯队">
    <header class="limit-eco__head nt-card-head">
      <div class="limit-eco__title-wrap">
        <h2 class="limit-eco__title">连板梯队与炸板生态</h2>
        <NtHint
          text="展示 A 股当日涨停连板梯队（空间板 / N连板 / 首板，含首封时刻、封单额、封流比）、非ST/ST 封板广度拆分、真实 1→2 / 2→3 / 3+ 晋级率、专用炸板池（空心黄琥珀「炸」章）与跌停池，以及按题材汇总的涨停龙虎梯队。点「建单」仅预填作战台，不自动发单。"
        />
        <span v-if="day" class="limit-eco__day mono">{{ day }}</span>
        <NtBadge v-if="status === 'offline'" tone="warn" dot>离线</NtBadge>
      </div>

      <div class="limit-eco__actions">
        <div class="limit-eco__promos mono" aria-label="连板晋级率">
          <span
            v-for="p in promotions"
            :key="p.fromHeight"
            class="promo-chip"
            :title="p.sample > 0 ? `${p.label}：昨日 ${p.sample} 只晋级 ${p.succeeded} 只` : `${p.label}：昨日无样本`"
          >
            <span class="promo-chip__k">{{ p.label }}</span>
            <strong v-if="p.rate !== null" :class="p.rate >= 0.35 ? 'is-up' : ''">{{ ratioPct(p.rate, 0) }}</strong>
            <NtMissing v-else label="—" />
            <span v-if="p.sample > 0" class="promo-chip__n">({{ p.succeeded }}/{{ p.sample }})</span>
          </span>
        </div>

        <NtButton
          v-if="!auth.isViewer() && boards.length"
          size="sm"
          variant="quiet"
          @click="fixModalOpen = true"
        >
          题材改归
        </NtButton>
        <NtButton
          size="sm"
          variant="quiet"
          aria-label="刷新涨停生态"
          title="刷新涨停生态"
          :loading="status === 'loading'"
          @click="load(true)"
        >
          <NtIcon name="refresh" :size="14" />
        </NtButton>
      </div>
    </header>

    <!-- 28px 次级切换与非ST/ST广度拆分带 -->
    <div class="limit-eco__subbar nt-card-subbar">
      <div class="limit-tabs" role="tablist" aria-label="涨停生态视图">
        <button
          type="button"
          role="tab"
          class="limit-tab"
          :class="{ 'is-active': activeTab === 'ladder' }"
          :aria-selected="activeTab === 'ladder'"
          @click="activeTab = 'ladder'"
        >
          连板梯队 <span class="mono">{{ breadth.sealedUp }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="limit-tab"
          :class="{ 'is-active': activeTab === 'broken' }"
          :aria-selected="activeTab === 'broken'"
          @click="activeTab = 'broken'"
        >
          炸板池 <span class="mono">{{ brokenPool.length }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="limit-tab"
          :class="{ 'is-active': activeTab === 'down' }"
          :aria-selected="activeTab === 'down'"
          @click="activeTab = 'down'"
        >
          跌停池 <span class="mono">{{ downPool.length }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="limit-tab"
          :class="{ 'is-active': activeTab === 'themes' }"
          :aria-selected="activeTab === 'themes'"
          @click="activeTab = 'themes'"
        >
          涨停题材 <span class="mono">{{ themes.length }}</span>
        </button>
      </div>

      <div class="limit-breadth mono" aria-label="涨跌停广度拆分">
        <span>非ST封 <strong class="is-up">{{ breadth.nonStSealed }}</strong></span>
        <span>ST封 <strong>{{ breadth.stSealed }}</strong></span>
        <span>
          炸板 <strong class="is-warn">{{ breadth.brokenUp }}</strong>
          <template v-if="breadth.brokenRate !== null"> ({{ ratioPct(breadth.brokenRate, 0) }})</template>
        </span>
        <span>跌停 <strong class="is-down">{{ breadth.downCount }}</strong></span>
        <span v-if="breadth.maxHeight != null">最高 <strong class="is-up">{{ breadth.maxHeight }}板</strong></span>
      </div>
    </div>

    <div v-if="status === 'offline'" class="limit-eco__state" role="status">
      <span>暂无数据 · 离线（{{ offlineReason || '后端不可达' }}）</span>
      <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
    </div>
    <div v-else-if="status === 'loading' && !boards.length && !downBoards.length" class="limit-eco__state">
      读取涨停梯队与炸板池中…
    </div>
    <div v-else-if="status === 'error'" class="limit-eco__state" role="alert">
      <span>涨停生态接口返回异常。</span>
      <NtButton size="sm" variant="quiet" @click="load(true)">重试</NtButton>
    </div>

    <!-- Tab 1: 连板梯队（空间板 / N连板 / 首板） -->
    <div v-else-if="activeTab === 'ladder'" class="limit-eco__body">
      <p v-if="!ladderTiers.length" class="limit-eco__blank">当前交易日暂无封板涨停股。</p>
      <div v-else class="ladder-tiers">
        <div v-for="tier in ladderTiers" :key="tier.key" class="ladder-tier">
          <div class="ladder-tier__head">
            <NtBadge :tone="tier.isSpaceBoard ? 'up' : tier.height >= 2 ? 'accent' : 'neutral'">
              {{ tier.label }}
            </NtBadge>
            <span class="ladder-tier__cnt mono">{{ tier.items.length }} 只</span>
          </div>
          <div class="ladder-cards">
            <div v-for="item in tier.items.slice(0, compact ? 12 : 24)" :key="item.symbol" class="ladder-card">
              <div class="ladder-card__top">
                <button type="button" class="sym-btn" @click="handleOpenF10(item.symbol)">
                  <SymbolName :code="item.symbol" mode="inline" :clickable="false" />
                </button>
                <NtBadge v-if="item.isSt" tone="warn">ST</NtBadge>
              </div>
              <div class="ladder-card__meta mono">
                <span title="首次封板时刻">封 {{ fmtSealTime(item.firstSealAt) }}</span>
                <span title="封单金额">单 {{ item.sealAmount != null ? compactAmount(item.sealAmount) : '—' }}</span>
                <span title="封流比 = 封单额 / 流通市值">
                  封流 {{ item.sealFloatRatio != null ? ratioPct(item.sealFloatRatio, 1) : '—' }}
                </span>
              </div>
              <div class="ladder-card__acts">
                <button
                  type="button"
                  class="stage-btn"
                  title="预填买入至 Lane 1 作战台（不自动下单）"
                  @click="handleStageOrder(item.symbol, 'buy', item.limitPrice)"
                >
                  建单
                </button>
                <button type="button" class="link-btn" @click="handleOpenF10(item.symbol)">全景</button>
              </div>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- Tab 2: 炸板池（空心 --nt-warn「炸」徽章，绝不用实心 --nt-up 红色） -->
    <div v-else-if="activeTab === 'broken'" class="limit-eco__body">
      <p v-if="!brokenPool.length" class="limit-eco__blank">当前交易日暂无炸板回落标的。</p>
      <table v-else class="nd-tbl limit-tbl">
        <thead>
          <tr>
            <th scope="col">标的</th>
            <th scope="col" class="r">冲击高度</th>
            <th scope="col" class="r">开板次数</th>
            <th scope="col" class="r">首封时刻</th>
            <th scope="col" class="r">最后开板</th>
            <th scope="col" class="r">涨停价</th>
            <th scope="col" class="r">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in brokenPool" :key="item.symbol">
            <td>
              <span class="broken-cell">
                <span class="broken-badge" title="当日触板未封（炸板）">炸</span>
                <button type="button" class="sym-btn" @click="handleOpenF10(item.symbol)">
                  <SymbolName :code="item.symbol" mode="inline" :clickable="false" />
                </button>
                <NtBadge v-if="item.isSt" tone="warn">ST</NtBadge>
              </span>
            </td>
            <td class="r nd-mono">{{ item.consecutive != null ? `${item.consecutive}板` : '首板' }}</td>
            <td class="r nd-mono is-warn">{{ item.openCount != null ? `${item.openCount}次` : '—' }}</td>
            <td class="r nd-mono t3">{{ fmtSealTime(item.firstSealAt) }}</td>
            <td class="r nd-mono">{{ fmtSealTime(item.lastBreakAt) }}</td>
            <td class="r nd-mono">{{ item.limitPrice != null ? price(item.limitPrice, item.symbol) : '—' }}</td>
            <td class="r">
              <span class="row-acts">
                <button
                  type="button"
                  class="stage-btn"
                  title="预填至 Lane 1 作战台（不自动下单）"
                  @click="handleStageOrder(item.symbol, 'buy', item.limitPrice)"
                >
                  建单
                </button>
                <button type="button" class="link-btn" @click="handleOpenF10(item.symbol)">全景</button>
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- Tab 3: 跌停池 -->
    <div v-else-if="activeTab === 'down'" class="limit-eco__body">
      <p v-if="!downPool.length" class="limit-eco__blank">当前交易日暂无跌停标的。</p>
      <table v-else class="nd-tbl limit-tbl">
        <thead>
          <tr>
            <th scope="col">标的</th>
            <th scope="col">状态</th>
            <th scope="col" class="r">连板</th>
            <th scope="col" class="r">开板次数</th>
            <th scope="col" class="r">封单额</th>
            <th scope="col" class="r">跌停价</th>
            <th scope="col" class="r">操作</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="item in downPool" :key="item.symbol">
            <td>
              <span class="broken-cell">
                <NtBadge tone="down">跌</NtBadge>
                <button type="button" class="sym-btn" @click="handleOpenF10(item.symbol)">
                  <SymbolName :code="item.symbol" mode="inline" :clickable="false" />
                </button>
                <NtBadge v-if="item.isSt" tone="warn">ST</NtBadge>
              </span>
            </td>
            <td>
              <NtBadge :tone="item.status === 'broken' ? 'warn' : 'down'">
                {{ item.status === 'broken' ? '翘板' : '封跌停' }}
              </NtBadge>
            </td>
            <td class="r nd-mono">{{ item.consecutive != null ? `${item.consecutive}板` : '—' }}</td>
            <td class="r nd-mono">{{ item.openCount != null ? `${item.openCount}次` : '—' }}</td>
            <td class="r nd-mono">{{ item.sealAmount != null ? compactAmount(item.sealAmount) : '—' }}</td>
            <td class="r nd-mono">{{ item.limitPrice != null ? price(item.limitPrice, item.symbol) : '—' }}</td>
            <td class="r">
              <span class="row-acts">
                <button
                  type="button"
                  class="stage-btn"
                  title="预填卖出至 Lane 1 作战台（不自动下单）"
                  @click="handleStageOrder(item.symbol, 'sell', item.limitPrice)"
                >
                  建单
                </button>
                <button type="button" class="link-btn" @click="handleOpenF10(item.symbol)">全景</button>
              </span>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- Tab 4: 涨停题材汇总 -->
    <div v-else class="limit-eco__body">
      <p v-if="!themes.length" class="limit-eco__blank">还没有涨停股。</p>
      <table v-else class="nd-tbl limit-tbl">
        <thead>
          <tr>
            <th scope="col">题材</th>
            <th scope="col" class="r">封板</th>
            <th scope="col">近 5 日</th>
            <th scope="col" class="r">炸板</th>
            <th scope="col" class="r">最高</th>
            <th scope="col">龙头</th>
            <th scope="col">成员</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="g in themes.slice(0, 12)" :key="g.code || g.name">
            <td>
              {{ g.name }}<span v-if="g.rank" class="t3 nd-mono"> #{{ g.rank }}</span>
              <span v-if="g.manual" class="nd-tag nd-tag--ai">人工</span>
            </td>
            <td class="r nd-mono">{{ g.sealed }}</td>
            <td class="trend">
              <NtSparkline
                v-if="trendOf(g).series.length >= 2"
                :values="trendOf(g).series"
                :width="56"
                :height="18"
                :stroke="trendOf(g).fresh ? 'var(--nt-warn)' : 'var(--nt-text-3)'"
              />
              <span v-if="trendOf(g).fresh" class="nd-tag nd-tag--warn">新起</span>
            </td>
            <td class="r nd-mono t3">{{ g.broken || '—' }}</td>
            <td class="r nd-mono">{{ g.maxHeight ? `${g.maxHeight} 板` : '—' }}</td>
            <td>
              <span v-if="g.leader" class="row-acts">
                <button type="button" class="sym-btn" @click="handleOpenF10(g.leader)">
                  <SymbolName :code="g.leader" mode="inline" :clickable="false" />
                </button>
                <button type="button" class="stage-btn" @click="handleStageOrder(g.leader, 'buy')">建单</button>
              </span>
              <span v-else class="t3">—</span>
            </td>
            <td class="wrap">
              <div class="members">
                <button
                  v-for="m in g.members.filter((x) => x.symbol !== g.leader).slice(0, 4)"
                  :key="m.symbol"
                  type="button"
                  class="sym-btn"
                  :class="{ broken: !m.sealed }"
                  @click="handleOpenF10(m.symbol)"
                >
                  <span v-if="!m.sealed" class="broken-badge broken-badge--sm">炸</span>
                  <SymbolName :code="m.symbol" mode="inline" :clickable="false" />
                </button>
                <span v-if="g.members.length > 5" class="t3">+{{ g.members.length - 5 }}</span>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <!-- 人工改归弹框 -->
    <NtModal v-model:open="fixModalOpen" title="涨停题材人工修正" width="420px">
      <div class="fix-modal">
        <label class="fix-modal__field">
          <span>涨停股代码</span>
          <NtInput v-model="fixCode" mono placeholder="例如 600519.SH" aria-label="要修正的涨停股代码" />
        </label>
        <label class="fix-modal__field">
          <span>目标题材（留空保存即撤销人工修正）</span>
          <NtInput
            v-model="fixTheme"
            placeholder="例如 商业航天 / 机器人"
            aria-label="题材，留空为撤销修正"
            @keydown.enter.prevent="saveFix"
          />
        </label>
      </div>
      <template #footer>
        <NtButton variant="quiet" @click="fixModalOpen = false">取消</NtButton>
        <NtButton variant="primary" :loading="fixBusy" @click="saveFix">保存改归</NtButton>
      </template>
    </NtModal>
  </section>
</template>

<style scoped>
.limit-eco {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  min-width: 0;
}

.limit-eco__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  height: var(--nt-card-head-h, 34px);
  max-height: 34px;
  padding: 0 0 6px;
  background: transparent;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.limit-eco__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.limit-eco__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.3;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.limit-eco__day {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.limit-eco__actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.limit-eco__promos {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-wrap: nowrap;
}

.promo-chip {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  height: 22px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
}

.promo-chip__k {
  color: var(--nt-text-3);
}

.promo-chip__n {
  color: var(--nt-text-3);
}

.limit-eco__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  height: 28px;
  flex-wrap: nowrap;
  overflow-x: auto;
  scrollbar-width: none;
}

.limit-eco__subbar::-webkit-scrollbar {
  display: none;
}

.limit-tabs {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.limit-tab {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}

.limit-tab:hover {
  color: var(--nt-text-1);
  border-color: var(--nt-border-2);
}

.limit-tab.is-active {
  color: var(--nt-accent);
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.limit-breadth {
  display: inline-flex;
  align-items: center;
  gap: 10px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.limit-breadth strong {
  color: var(--nt-text-1);
  font-weight: 600;
}

.limit-eco__state {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  padding: 16px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.limit-eco__body {
  min-width: 0;
  overflow-x: auto;
}

.limit-eco--compact .limit-eco__body {
  max-height: 260px;
  overflow-y: auto;
}

.limit-eco__blank {
  margin: 0;
  padding: 14px 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  text-align: center;
}

.ladder-tiers {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ladder-tier {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.ladder-tier__head {
  display: flex;
  align-items: center;
  gap: 8px;
}

.ladder-tier__cnt {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ladder-cards {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 6px;
}

.ladder-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
}

.ladder-card__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
}

.ladder-card__meta {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ladder-card__acts {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}

/* 炸板徽章：空心 --nt-warn 描边，绝不使用实心 --nt-up 红底 */
.broken-badge {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 18px;
  height: 18px;
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-warn);
  background: transparent;
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  line-height: 1;
  flex-shrink: 0;
}

.broken-badge--sm {
  min-width: 16px;
  height: 16px;
  margin-right: 4px;
}

.broken-cell {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.limit-tbl th:first-child,
.limit-tbl td:first-child {
  padding-left: 8px;
}

.limit-tbl th:last-child,
.limit-tbl td:last-child {
  padding-right: 8px;
}

.row-acts {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.stage-btn {
  height: 20px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}

.stage-btn:hover {
  border-color: var(--nt-accent);
  color: var(--nt-text-0);
}

.link-btn {
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-2);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.link-btn:hover {
  color: var(--nt-accent);
  text-decoration: underline;
}

.sym-btn {
  display: inline-flex;
  align-items: center;
  min-height: 0;
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.sym-btn.broken {
  color: var(--nt-text-3);
}

.sym-btn:hover {
  color: var(--nt-accent);
}

.trend {
  display: flex;
  align-items: center;
  gap: 4px;
}

.members {
  display: flex;
  flex-wrap: wrap;
  gap: 4px 10px;
}

.fix-modal {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.fix-modal__field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

.is-up {
  color: var(--nt-up);
}

.is-down {
  color: var(--nt-down);
}

.is-warn {
  color: var(--nt-warn);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
