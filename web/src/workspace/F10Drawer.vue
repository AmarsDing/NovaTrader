<script setup lang="ts">
/**
 * 个股全景抽屉（F10 2 秒买入前排雷全景）：右锚 Teleport 浮层，订阅 stores/f10。
 * - Sticky 顶栏：证券标识 + <NtBoardTag> + 板块涨跌幅档位（主板 10% / 创业 20% / 科创 20% / 北交 30% / ST）
 *   + 实时价/涨跌额·幅（3 位小数适配 ETF/可转债，prevClose<=0 严显 —）+ 响应式「自选」开关 + 监管异动胶囊；
 * - 28px 排雷副栏：实时聚合 ST/停牌/异动/解禁/减持/业绩窗/雷区公告，点击直达对应页签；
 * - 页签面板包裹 <KeepAlive :max="7"> 实现 0ms 零延迟切签；公告页签按需惰性加载；
 * - 键盘合同：F10 开关关闭（preventDefault 抑制 WebView2 焦点劫持）、受保护的 `[` / `]` 与 `Alt+1..7` 切签
 *   （绝不劫持 .f10-switcher__input 等可编辑输入框）。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch, type Component } from 'vue'
import { listCalendar, timeline, type CalendarEvent, type IntelItem } from '@/api/intel'
import {
  getQuote,
  getRegRisk,
  getWatchlist,
  setWatchlist,
  type QuoteView,
  type RegRisk,
} from '@/api/market'
import NtBoardTag from '@/display/NtBoardTag.vue'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtTabs from '@/ui/NtTabs.vue'
import { getShellBridge } from '@/ui/shell-bridge'
import { statusOf } from '@/ui/status-map'
import { createModalFocus } from '@/ui/modal-focus'
import { useOverlay } from '@/ui/useOverlay'
import { useToast } from '@/ui/useToast'
import { useAiRequestStore, type AiTask } from '@/stores/ai-request'
import { useAuthStore } from '@/stores/auth'
import { useF10Store, type F10Tab } from '@/stores/f10'
import { normalizeCode, useSecurityStore } from '@/stores/security'
import { useSymbolStore } from '@/stores/symbol'
import { pnlClass, price } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import { can, type Capability } from '@/utils/product'
import { serverNow } from '@/utils/server-clock'
import { formatDate, formatDateTime } from '@/utils/time'
import { boardLimitLabel, extractMinefieldPills, rangeStart, sameSymbol } from '@/view/panorama'
import { getWorkbench } from '@/workspace/inject'
import { isComposingEvent, isEditableTarget } from '@/workspace/shortcut-registry'
import PanoFundamentals from '@/workspace/panorama/PanoFundamentals.vue'
import PanoMine from '@/workspace/panorama/PanoMine.vue'
import PanoMoney from '@/workspace/panorama/PanoMoney.vue'
import PanoQuote from '@/workspace/panorama/PanoQuote.vue'
import PanoSignals from '@/workspace/panorama/PanoSignals.vue'

const store = useF10Store()
const auth = useAuthStore()
const security = useSecurityStore()
const symbolStore = useSymbolStore()
const aiRequest = useAiRequestStore()
const toast = useToast()
const modalFocus = createModalFocus()
const overlay = useOverlay(() => store.close())

const MISS = '—'

const sheet = ref<HTMLElement | null>(null)
const code = computed(() => store.code)
const symbolInput = ref('')
const switchError = ref('')

const VALID_SYMBOL_RE = /^\d{6}\.(SH|SZ|BJ)$/

const TAB_NEEDS: Partial<Record<F10Tab, Capability>> = { signals: 'stock_signals', mine: 'trading', ai: 'ai_analysis' }
const ALL_TABS: Array<{ value: Exclude<F10Tab, 'finance'>; label: string }> = [
  { value: 'quote', label: '盘面' },
  { value: 'chips', label: '资金' },
  { value: 'overview', label: '基本面' },
  { value: 'announce', label: '公告' },
  { value: 'signals', label: '信号' },
  { value: 'mine', label: '我的' },
  { value: 'ai', label: '智脑' },
]
const TABS = ALL_TABS.filter((t) => {
  const need = TAB_NEEDS[t.value]
  return !need || can(need)
})
if (!TABS.some((t) => t.value === store.tab) && store.tab !== 'finance') store.tab = 'quote'

const PANO_COMPONENTS: Partial<Record<F10Tab, Component>> = {
  quote: PanoQuote,
  chips: PanoMoney,
  overview: PanoFundamentals,
  finance: PanoFundamentals,
  signals: PanoSignals,
  mine: PanoMine,
}

const tab = computed({
  get: () => store.tab,
  set: (value: string | number) => {
    store.tab = value as F10Tab
  },
})

const activePanoComponent = computed<Component | null>(() => PANO_COMPONENTS[tab.value] ?? null)

const PREFS_KEY = 'nt.prefs.f10.v2'
const PREFS_ALLOW = { tab: ['quote', 'chips', 'overview', 'announce', 'signals', 'mine', 'ai'] } as const
const savedTab = loadPanelPrefs(PREFS_KEY, PREFS_ALLOW).tab
if (savedTab && store.tab === 'quote' && (savedTab === 'finance' || TABS.some((t) => t.value === savedTab))) store.tab = savedTab as F10Tab
watch(
  () => store.tab,
  (value) => {
    savePanelPrefs(PREFS_KEY, PREFS_ALLOW, { tab: value })
  },
)

watch(
  [() => store.open, code],
  ([opened, sym]) => {
    if (opened && sym) {
      symbolInput.value = sym
      switchError.value = ''
    }
  },
  { immediate: true },
)

watch(
  () => store.open,
  async (value) => {
    if (value) {
      overlay.open()
      await nextTick()
      if (store.open) modalFocus.activate(sheet.value, () => store.close(), { initial: sheet.value, isTop: overlay.isTopModal, esc: false })
    } else {
      modalFocus.deactivate()
      overlay.close()
    }
  },
  { immediate: true },
)

/* ---------- 头部实时价、板块档位、监管风险、排雷胶囊、自选开关 ---------- */

const basic = computed(() => (code.value ? security.get(code.value) : undefined))
const stBadge = computed(() => (basic.value?.st ? statusOf('security.st') : null))
const suspendBadge = computed(() =>
  basic.value?.suspended || headQuote.value?.tradeStatus === 'SUSPEND' ? statusOf('quote.suspended') : null,
)
const limitTierText = computed(() =>
  code.value ? boardLimitLabel(code.value, { st: Boolean(basic.value?.st || headRegRisk.value?.st) }) : '',
)

const headQuote = ref<QuoteView | null>(null)
const headRegRisk = ref<RegRisk | null>(null)
const headCalendar = ref<CalendarEvent[]>([])
const headScanFailed = ref(false)
let headSeq = 0

const headHasValidPrevClose = computed(() => Boolean(headQuote.value && headQuote.value.prevClose > 0))
const headLastText = computed(() =>
  headQuote.value && headQuote.value.last > 0 ? price(headQuote.value.last, code.value) : MISS,
)
const headChgText = computed(() => {
  const q = headQuote.value
  if (!q || !headHasValidPrevClose.value) return MISS
  return `${q.chg > 0 ? '+' : ''}${price(q.chg, code.value)}`
})
const headPctText = computed(() => {
  const q = headQuote.value
  if (!q || !headHasValidPrevClose.value) return MISS
  return `${q.pctChg > 0 ? '+' : ''}${q.pctChg.toFixed(2)}%`
})
const headPriceTone = computed(() => (headHasValidPrevClose.value ? pnlClass(headQuote.value?.pctChg) : ''))

const regSeverityPill = computed<{ label: string; tone: BadgeTone } | null>(() => {
  const status = headRegRisk.value?.status
  if (!status || status === 'unknown') return null
  if (status === 'severe') return { label: '严重异动', tone: 'danger' }
  if (status === 'abnormal') return { label: '已达异动', tone: 'danger' }
  if (status === 'near') return { label: '接近异动', tone: 'warn' }
  return { label: '异动正常', tone: 'success' }
})

const minefieldPills = computed(() =>
  extractMinefieldPills({
    regRisk: headRegRisk.value,
    announcements: newsLoadedFor.value === code.value ? news.value : [],
    calendar: headCalendar.value,
    st: basic.value?.st,
    suspended: basic.value?.suspended || headQuote.value?.tradeStatus === 'SUSPEND',
  }),
)

/* ---------- 响应式自选开关 ---------- */

const ownerName = computed(() => auth.operatorName || 'web')
const watchlistSymbols = ref<string[]>([])
const watchlistLoaded = ref(false)
const watchlistBusy = ref(false)

const isWatched = computed(() => Boolean(code.value && watchlistSymbols.value.some((s) => sameSymbol(s, code.value))))

async function loadWatchlistState() {
  const settled = await withOfflineSettlement(
    (signal) => getWatchlist(ownerName.value, { signal }),
    { fastFailIfOffline: false },
  )
  watchlistLoaded.value = settled.ok
  if (settled.ok) {
    const mine = settled.data.find((l) => l.owner === ownerName.value)
    watchlistSymbols.value = (mine?.symbols ?? []).map(normalizeCode).filter(Boolean)
  }
}

async function toggleWatchlist() {
  const sym = code.value
  if (!sym || auth.isViewer() || watchlistBusy.value) return
  watchlistBusy.value = true
  try {
    const norm = normalizeCode(sym)
    // 写入是整份覆盖：先读最新名单，读不到就不写，避免把原有自选冲掉。
    const removing = isWatched.value
    await loadWatchlistState()
    if (!watchlistLoaded.value) {
      toast.warn('自选没读到，未改动', '请稍后重试')
      return
    }
    const next = removing
      ? watchlistSymbols.value.filter((s) => !sameSymbol(s, norm))
      : [...new Set([...watchlistSymbols.value, norm])]
    const settled = await withOfflineSettlement(
      (signal) => setWatchlist(ownerName.value, next, { signal }),
      { fastFailIfOffline: false },
    )
    if (!settled.ok) {
      toast.warn('自选更新失败', settled.reason || '请稍后重试')
      return
    }
    watchlistSymbols.value = next
    watchlistLoaded.value = true
    window.dispatchEvent(new CustomEvent('nt:watchlist-updated', { detail: { owner: ownerName.value, symbols: next, symbol: norm } }))
    toast.success(removing ? '已移出自选' : '已加入自选', norm)
  } finally {
    watchlistBusy.value = false
  }
}

async function loadHeaderContext(sym: string) {
  const my = ++headSeq
  headQuote.value = null
  headRegRisk.value = null
  headCalendar.value = []
  headScanFailed.value = false
  const today = formatDate(serverNow())
  const end = rangeStart(today, -60)

  const [qRes, rRes, cRes] = await Promise.all([
    withOfflineSettlement((signal) => getQuote(sym, { signal }), { fastFailIfOffline: false }),
    withOfflineSettlement((signal) => getRegRisk(sym, { signal }), { fastFailIfOffline: false }),
    withOfflineSettlement((signal) => listCalendar({ symbol: sym, start: today, end, signal }), { fastFailIfOffline: false }),
  ])
  if (my !== headSeq || sym !== code.value) return
  headQuote.value = qRes.ok ? qRes.data : null
  headRegRisk.value = rRes.ok ? rRes.data : null
  headCalendar.value = cRes.ok ? cRes.data.filter((e) => sameSymbol(e.symbol, sym)) : []
  headScanFailed.value = !qRes.ok || !rRes.ok || !cRes.ok
}

/* ---------- 公告页：按需惰性加载（仅 tab === 'announce' 或显式触发时拉取） ---------- */

const news = ref<IntelItem[]>([])
const newsPhase = ref<'idle' | 'loading' | 'ready' | 'failed'>('idle')
const newsLoadedFor = ref('')
let loadSeq = 0

async function loadAnnouncements(force = false) {
  const sym = code.value
  if (!sym || !store.open) return
  if (!force && newsLoadedFor.value === sym && newsPhase.value === 'ready') return
  const seq = ++loadSeq
  newsPhase.value = 'loading'
  const settled = await withOfflineSettlement(
    (signal) => timeline(sym, { signal }),
    { fastFailIfOffline: false },
  )
  if (seq !== loadSeq || sym !== code.value) return
  if (settled.ok) {
    news.value = settled.data.items.filter((it) => it.kind === 'announcement')
    newsLoadedFor.value = sym
    newsPhase.value = 'ready'
  } else {
    newsPhase.value = 'failed'
  }
}

watch(
  [() => store.open, code],
  ([opened, sym]) => {
    if (opened && sym) {
      security.ensure([sym])
      void loadHeaderContext(sym)
      void loadWatchlistState()
      if (newsLoadedFor.value !== sym) {
        news.value = []
        newsPhase.value = 'idle'
      }
      if (tab.value === 'announce') {
        void loadAnnouncements()
      }
    }
  },
  { immediate: true },
)

watch(tab, (nextTab) => {
  if (store.open && code.value && nextTab === 'announce' && newsLoadedFor.value !== code.value) {
    void loadAnnouncements()
  }
})

/* ---------- 键盘合同：F10 开关关闭 + 受保护的 [ / ] 与 Alt+1..7 切签 ---------- */

function onWindowKeydown(ev: KeyboardEvent) {
  if (!store.open || ev.defaultPrevented || isComposingEvent(ev)) return

  // F10 开关关闭：始终 preventDefault 抑制 WebView2 原生菜单栏聚焦
  if (ev.key === 'F10' && !ev.ctrlKey && !ev.metaKey && !ev.altKey && !ev.shiftKey) {
    ev.preventDefault()
    ev.stopPropagation()
    store.close()
    return
  }

  // 绝不劫持 .f10-switcher__input 或任何可编辑输入态
  if (isEditableTarget(ev.target)) return

  if (ev.altKey && !ev.ctrlKey && !ev.metaKey && !ev.shiftKey && /^[1-7]$/.test(ev.key)) {
    const idx = Number(ev.key) - 1
    const target = TABS[idx]
    if (target) {
      ev.preventDefault()
      tab.value = target.value
    }
    return
  }

  if (!ev.ctrlKey && !ev.metaKey && !ev.altKey && (ev.key === '[' || ev.key === ']')) {
    const curIdx = TABS.findIndex((t) => t.value === (tab.value === 'finance' ? 'overview' : tab.value))
    if (curIdx >= 0) {
      ev.preventDefault()
      const delta = ev.key === '[' ? -1 : 1
      const nextIdx = (curIdx + delta + TABS.length) % TABS.length
      tab.value = TABS[nextIdx]!.value
    }
  }
}

onMounted(() => {
  window.addEventListener('keydown', onWindowKeydown)
})

onBeforeUnmount(() => {
  window.removeEventListener('keydown', onWindowKeydown)
  overlay.close()
})

/* ---------- 快捷动作（模式感知，严守 autoExecute: false） ---------- */

function openPanelSmart(panelId: string, params?: Record<string, unknown>) {
  const bridgeOpen = getShellBridge().openPanel
  if (bridgeOpen) {
    bridgeOpen(panelId, params)
    return
  }
  getWorkbench()?.openPanel(panelId, params)
}

function submitSymbolSwitch() {
  const normalized = normalizeCode(symbolInput.value)
  if (!VALID_SYMBOL_RE.test(normalized)) {
    switchError.value = '请输入 6 位代码或全码（如 600519.SH）'
    return
  }
  switchError.value = ''
  symbolInput.value = normalized
  store.openFor(normalized, store.tab)
}

function goKline() {
  if (!code.value) return
  symbolStore.setSymbol(code.value, 'f10-drawer')
  openPanelSmart('market', { symbol: code.value })
  store.close()
}

function prefillOrder() {
  if (!code.value) return
  symbolStore.setSymbol(code.value, 'f10-drawer')
  const detail = {
    symbol: code.value,
    side: 'buy' as const,
    triggerTrial: true,
    readOnlyPrefill: true,
    autoExecute: false as const,
    source: 'f10-drawer',
  }
  window.dispatchEvent(new CustomEvent('nt:quick-price', { detail }))
  window.dispatchEvent(new CustomEvent('nt:prefill-order-trial', { detail }))
  store.close()
}

function askAi(task: AiTask) {
  const ctx = task === 'event' && newsLoadedFor.value === code.value ? news.value[0]?.title || '' : ''
  aiRequest.ask(task, code.value, ctx)
  store.close()
}

function onPickPrice(px: number, side: 'buy' | 'sell') {
  window.dispatchEvent(
    new CustomEvent('nt:quick-price', {
      detail: { symbol: code.value, price: px, side, autoExecute: false, readOnlyPrefill: true },
    }),
  )
  store.close()
}

function openAnnouncement(item: IntelItem) {
  if (item.url) {
    window.open(item.url, '_blank', 'noopener')
    return
  }
  openPanelSmart('intel', { symbol: code.value || undefined, highlight: item.id || undefined })
  store.close()
}
</script>

<template>
  <Teleport to="body">
    <div
      v-if="store.open"
      class="f10-mask"
      :style="{ zIndex: overlay.zIndex.value }"
      @mousedown.self="store.close()"
    >
      <aside ref="sheet" class="f10-drawer" role="dialog" aria-modal="true" aria-label="个股全景" tabindex="-1">
        <!-- Sticky 顶栏：证券标识 + 板块/涨跌幅档 + 实时价 + 自选开关 + 监管异动胶囊 -->
        <div class="f10-sticky">
          <header class="f10-drawer__head">
            <div class="f10-drawer__identity">
              <SymbolName v-if="code" :code="code" mode="stacked" :clickable="false" />
              <div class="f10-drawer__badges">
                <NtBoardTag v-if="code" :code="code" />
                <NtBadge v-if="limitTierText" tone="neutral">{{ limitTierText }}</NtBadge>
                <NtBadge v-if="stBadge" :tone="stBadge.tone">{{ stBadge.text }}</NtBadge>
                <NtBadge v-if="suspendBadge" :tone="suspendBadge.tone">{{ suspendBadge.text }}</NtBadge>
                <NtBadge v-if="regSeverityPill" :tone="regSeverityPill.tone">{{ regSeverityPill.label }}</NtBadge>
              </div>
              <div v-if="headQuote" class="f10-head-quote mono" :class="headPriceTone" aria-label="实时报价">
                <strong>{{ headLastText }}</strong>
                <span>{{ headChgText }} {{ headPctText }}</span>
              </div>
            </div>

            <form class="f10-switcher" @submit.prevent="submitSymbolSwitch">
              <input
                v-model="symbolInput"
                type="text"
                class="f10-switcher__input mono"
                :class="{ 'is-err': Boolean(switchError) }"
                placeholder="600519.SH"
                aria-label="快速切换标的代码"
                :title="switchError || '输入 6 位代码或全码后按回车切换'"
                @input="switchError = ''"
              />
            </form>

            <div class="f10-drawer__actions" role="toolbar" aria-label="标的快捷动作">
              <button
                type="button"
                class="f10-watch-btn"
                :class="{ 'is-on': isWatched }"
                :disabled="auth.isViewer() || watchlistBusy || !code"
                :aria-pressed="isWatched"
                @click="toggleWatchlist"
              >
                <span>{{ isWatched ? '★ 已自选' : '☆ 自选' }}</span>
              </button>
              <NtButton size="sm" variant="ghost" @click="goKline">去K线</NtButton>
              <NtButton size="sm" variant="ghost" @click="prefillOrder">预填下单</NtButton>
              <NtButton size="sm" variant="primary" @click="askAi('diagnose')">智脑诊断</NtButton>
              <NtButton class="f10-drawer__close" variant="quiet" size="sm" aria-label="关闭" @click="store.close()">
                <NtIcon name="close" :size="16" />
              </NtButton>
            </div>
          </header>

          <p v-if="switchError" class="f10-switch-err" role="alert">{{ switchError }}</p>

          <!-- 2 秒买入前排雷副栏 (28px) -->
          <div class="f10-minefield-bar" aria-label="2秒买入前排雷摘要">
            <span class="f10-minefield-bar__label">2s 排雷</span>
            <template v-if="minefieldPills.length">
              <button
                v-for="pill in minefieldPills"
                :key="pill.id"
                type="button"
                class="f10-mine-pill"
                :class="`is-${pill.tone}`"
                :title="pill.detail"
                @click="tab = pill.targetTab"
              >
                {{ pill.label }}
              </button>
            </template>
            <span v-else-if="headScanFailed" class="f10-mine-clean is-warn">部分排雷未返回</span>
            <span v-else class="f10-mine-clean">未见明显硬雷</span>
            <span class="f10-kbd-hint mono" title="支持 [ / ] 或 Alt+1..7 切签，F10 关闭">[ ] · Alt+1-7</span>
          </div>

          <div class="f10-tabs">
            <NtTabs v-model="tab" :items="TABS" />
          </div>
        </div>

        <div class="f10-drawer__body">
          <KeepAlive :max="7">
            <component
              :is="activePanoComponent"
              v-if="activePanoComponent && code"
              :key="tab === 'finance' ? 'overview' : tab"
              :code="code"
              @pick-price="onPickPrice"
            />
          </KeepAlive>

          <section v-if="tab === 'announce'" class="f10-sec">
            <p v-if="newsPhase === 'loading'" class="f10-empty">公告读取中…</p>
            <p v-else-if="newsPhase === 'idle'" class="f10-empty">
              待拉取公告 · <NtButton variant="quiet" size="sm" @click="loadAnnouncements(true)">读取</NtButton>
            </p>
            <p v-else-if="newsPhase === 'failed'" class="f10-empty">
              公告未返回 · <NtButton variant="quiet" size="sm" @click="loadAnnouncements(true)">重试</NtButton>
            </p>
            <p v-else-if="!news.length" class="f10-empty">暂无公告记录</p>
            <ul v-else class="f10-news">
              <li v-for="item in news" :key="item.id || item.time + item.title">
                <button type="button" class="f10-news__row" @click="openAnnouncement(item)">
                  <b class="time">{{ formatDateTime(item.time) || MISS }}</b>
                  <span class="title">{{ item.title }}</span>
                  <NtBadge v-if="item.source" tone="neutral">{{ item.source }}</NtBadge>
                </button>
              </li>
            </ul>
          </section>

          <section v-else-if="tab === 'ai'" class="f10-sec">
            <div class="f10-ai-card">
              <div class="f10-ai-card__head">
                <span class="f10-sec__title">随行智脑快捷研判</span>
                <NtHint text="智脑仅产出评分、理由与证据溯源，不直接下单；结果在右侧随行智脑抽屉内流式呈现。" />
              </div>
              <div class="f10-ai">
                <NtButton size="sm" variant="primary" @click="askAi('diagnose')">诊断这只票</NtButton>
                <NtButton size="sm" variant="ghost" @click="askAi('event')">最近消息推演</NtButton>
              </div>
            </div>
          </section>
        </div>
      </aside>
    </div>
  </Teleport>
</template>

<style scoped>
.f10-mask {
  position: fixed;
  inset: 0;
  display: flex;
  justify-content: flex-end;
  background: var(--nt-scrim);
}

.f10-drawer {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  width: min(760px, 100vw);
  height: 100%;
  padding: 0 16px 14px;
  background: var(--nt-overlay-bg);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  border-left: 1px solid var(--nt-overlay-border);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  outline: none;
}

.f10-sticky {
  position: sticky;
  top: 0;
  z-index: 4;
  flex-shrink: 0;
  padding-top: 12px;
  background: var(--nt-overlay-bg);
}

.f10-drawer__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-bottom: 8px;
  flex-wrap: wrap;
}

.f10-drawer__identity {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1 1 auto;
  flex-wrap: wrap;
}

.f10-drawer__badges {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  flex-wrap: wrap;
}

.f10-head-quote {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
  white-space: nowrap;
}

.f10-head-quote strong {
  font-size: var(--nt-fs-body);
  font-weight: 600;
}

.f10-head-quote.up {
  color: var(--nt-up);
}

.f10-head-quote.down {
  color: var(--nt-down);
}

.f10-switcher {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
}

.f10-switcher__input {
  width: 108px;
  height: 26px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
}

.f10-switcher__input:focus {
  outline: none;
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.f10-switcher__input.is-err {
  border-color: var(--nt-danger);
}

.f10-switch-err {
  margin: -2px 0 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-danger);
}

.f10-drawer__actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.f10-watch-btn {
  display: inline-flex;
  align-items: center;
  min-height: 26px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  cursor: pointer;
}

.f10-watch-btn:hover:not(:disabled) {
  border-color: var(--nt-accent-border);
  color: var(--nt-text-1);
}

.f10-watch-btn.is-on {
  border-color: color-mix(in srgb, var(--nt-warn) 50%, var(--nt-border-1));
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.f10-watch-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.f10-drawer__close {
  flex: none;
}

/* 28px 排雷副栏 */
.f10-minefield-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  min-height: 28px;
  padding: 2px 8px;
  margin-bottom: 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  overflow-x: auto;
  scrollbar-width: none;
  flex-wrap: nowrap;
}

.f10-minefield-bar::-webkit-scrollbar {
  display: none;
}

.f10-minefield-bar__label {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.f10-mine-pill {
  display: inline-flex;
  align-items: center;
  min-height: 20px;
  padding: 0 7px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.f10-mine-pill.is-danger {
  border-color: color-mix(in srgb, var(--nt-danger) 55%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.f10-mine-pill.is-warn {
  border-color: color-mix(in srgb, var(--nt-warn) 55%, transparent);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.f10-mine-pill.is-accent {
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.f10-mine-clean {
  font-size: var(--nt-fs-micro);
  color: var(--nt-success);
  white-space: nowrap;
}

.f10-mine-clean.is-warn {
  color: var(--nt-text-3);
}

.f10-kbd-hint {
  margin-left: auto;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.f10-tabs {
  flex-shrink: 0;
  min-width: 0;
}

.f10-tabs :deep(.nt-tabs) {
  overflow-x: auto;
  scrollbar-width: none;
  flex-wrap: nowrap;
}

.f10-tabs :deep(.nt-tabs::-webkit-scrollbar) {
  display: none;
}

.f10-tabs :deep(.nt-tabs__item) {
  white-space: nowrap;
  flex-shrink: 0;
  padding: 0 12px;
}

.f10-drawer__body {
  container-type: inline-size;
  flex: 1;
  min-height: 0;
  overflow: auto;
  padding-top: 12px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.f10-sec__title {
  margin: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-3);
}

.f10-empty {
  margin: 0;
  padding: 10px 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  line-height: 1.5;
}

.f10-ai-card {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
}

.f10-ai-card__head {
  display: flex;
  align-items: center;
  gap: 6px;
}

.f10-news {
  display: flex;
  flex-direction: column;
  gap: 4px;
  list-style: none;
  margin: 0;
  padding: 0;
}

.f10-news__row {
  display: flex;
  align-items: baseline;
  gap: 8px;
  width: 100%;
  padding: 4px 8px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.f10-news__row:hover {
  background: var(--nt-accent-soft);
}

.f10-news__row .time {
  flex: none;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 400;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.f10-news__row .title {
  flex: 1;
  min-width: 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.f10-ai {
  display: flex;
  gap: 8px;
}

@container (max-width: 560px) {
  .f10-drawer__actions {
    width: 100%;
    justify-content: flex-end;
    flex-wrap: wrap;
  }
}
</style>
