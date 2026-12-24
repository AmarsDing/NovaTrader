<script setup lang="ts">
/**
 * 个股全景抽屉（F10，业务深度方案第一期 D3 升级，2026-12-07）：右锚 Teleport 浮层，订阅 stores/f10。
 * 页签：盘面 / 资金 / 基本面 / 公告 / 信号 / 我的 / 智脑，各页签内容在 workspace/panorama/。
 * 以下为 F10 抽屉原有说明（方案 §6.5）：
 * - 唤出：宿主经 f10.openFor(code, tab?)；遮罩点击 / Esc（useOverlay 栈顶）→ close()；
 * - 页签 ↔ store.tab 双向同步（NtTabs 既有件）：
 *   · 概况 = security 字典身份（代码/名称/市场/行业 + ST·停牌章）+ 估值（PE(TTM)/PB/流通市值/总市值，
 *     缺显「—」；总市值=字典日级 total_mv 原样透传，禁 total_share×现价派生），角落标注来源「security 字典」；
 *   · 公告 = intel.timeline 过滤 kind==='announcement' 全列（标题+时间+来源章）；
 *     有 url 新窗口打开，无 url 走内链 intel 面板；
 *   · 财务摘要 = 附录 B-3 端点未接入，显式占位不展示任何指标（避免虚构）；
 *   · AI 研判 = 证据链未接入本抽屉，接入前不呈现结论。
 */
import { computed, nextTick, ref, watch } from 'vue'
import { timeline, type IntelItem } from '@/api/intel'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtTabs from '@/ui/NtTabs.vue'
import { statusOf } from '@/ui/status-map'
import { useOverlay } from '@/ui/useOverlay'
import { useAiRequestStore, type AiTask } from '@/stores/ai-request'
import { useF10Store, type F10Tab } from '@/stores/f10'
import { normalizeCode, useSecurityStore } from '@/stores/security'
import { useSymbolStore } from '@/stores/symbol'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import { formatDateTime } from '@/utils/time'
import { getWorkbench } from '@/workspace/inject'
import PanoFundamentals from '@/workspace/panorama/PanoFundamentals.vue'
import PanoMine from '@/workspace/panorama/PanoMine.vue'
import PanoMoney from '@/workspace/panorama/PanoMoney.vue'
import PanoQuote from '@/workspace/panorama/PanoQuote.vue'
import PanoSignals from '@/workspace/panorama/PanoSignals.vue'

const store = useF10Store()
const security = useSecurityStore()
const symbolStore = useSymbolStore()
const overlay = useOverlay(() => store.close())

/** 字段无数据源/字典缺行统一显「—」（数据纪律，禁虚构禁派生）。 */
const MISS = '—'

const sheet = ref<HTMLElement | null>(null)
const code = computed(() => store.code)
const symbolInput = ref('')
const switchError = ref('')

const VALID_SYMBOL_RE = /^\d{6}\.(SH|SZ|BJ)$/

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
  getWorkbench()?.openPanel('market', { symbol: code.value })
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

const TABS = [
  { value: 'quote', label: '盘面' },
  { value: 'chips', label: '资金' },
  { value: 'overview', label: '基本面' },
  { value: 'announce', label: '公告' },
  { value: 'signals', label: '信号' },
  { value: 'mine', label: '我的' },
  { value: 'ai', label: '智脑' },
]

/** 页签与 store.tab 双向同步。 */
const tab = computed({
  get: () => store.tab,
  set: (value: string | number) => {
    store.tab = value as F10Tab
  },
})

// W3-2 面板偏好持久化：键版勿改，旧档自然失效。
const PREFS_KEY = 'nt.prefs.f10.v2'
const PREFS_ALLOW = { tab: ['quote', 'chips', 'overview', 'announce', 'signals', 'mine', 'ai'] } as const
// drawer 挂载在宿主任何 openFor 之前：此刻 store.tab 仍是初始默认即说明宿主未显式指定页签，
// 用存档值刷入；之后经 openFor(code, nextTab) 的显式指定与用户点签，由下方 watch 统一收档不被覆盖。
const savedTab = loadPanelPrefs(PREFS_KEY, PREFS_ALLOW).tab
if (savedTab && store.tab === 'quote') store.tab = savedTab as F10Tab
watch(
  () => store.tab,
  (value) => {
    savePanelPrefs(PREFS_KEY, PREFS_ALLOW, { tab: value })
  },
)

watch(
  () => store.open,
  async (value) => {
    if (value) {
      overlay.open()
      await nextTick()
      sheet.value?.focus()
    } else {
      overlay.close()
    }
  },
  { immediate: true },
)

/* 身份与估值已移到「基本面」页签（workspace/panorama/PanoFundamentals.vue）；这里只留 ST / 停牌章 */

const basic = computed(() => (code.value ? security.get(code.value) : undefined))

/** ST/停牌章：文案/tone 收口 §7.1 status-map 册，缺省不显（quote-sidebar 同口径）。 */
const stBadge = computed(() => (basic.value?.st ? statusOf('security.st') : null))
const suspendBadge = computed(() => (basic.value?.suspended ? statusOf('security.suspended') : null))

/* ---------- 公告页：timeline 过滤 announcement 全列 ---------- */

const news = ref<IntelItem[]>([])
const newsPhase = ref<'idle' | 'loading' | 'ready' | 'failed'>('idle')
let loadSeq = 0

async function loadAnnouncements() {
  const sym = code.value
  if (!sym || !store.open) return
  const seq = ++loadSeq
  newsPhase.value = 'loading'
  try {
    const res = await timeline(sym)
    if (seq !== loadSeq || sym !== code.value) return
    news.value = res.items.filter((it) => it.kind === 'announcement')
    newsPhase.value = 'ready'
  } catch {
    if (seq !== loadSeq) return
    newsPhase.value = 'failed'
  }
}

watch(
  [() => store.open, code],
  ([opened, sym]) => {
    if (opened && sym) {
      security.ensure([sym])
      void loadAnnouncements()
    }
  },
  { immediate: true },
)

/** 智脑页签：登记任务后收起抽屉，让随行智脑抽屉显示结果；事件推演取最近一条公告做上下文 */
const aiRequest = useAiRequestStore()
function askAi(task: AiTask) {
  const ctx = task === 'event' ? news.value[0]?.title || '' : ''
  aiRequest.ask(task, code.value, ctx)
  store.close()
}

/** 五档点价：带到作战中枢执行舱（与行情侧栏同一事件），并收起抽屉让位。 */
function onPickPrice(px: number, side: 'buy' | 'sell') {
  window.dispatchEvent(new CustomEvent('nt:quick-price', { detail: { symbol: code.value, price: px, side } }))
  store.close()
}

/** 打开公告：有 url 新窗口（noopener 防反链）；无 url 内链 intel 面板并收抽屉让位。 */
function openAnnouncement(item: IntelItem) {
  if (item.url) {
    window.open(item.url, '_blank', 'noopener')
    return
  }
  getWorkbench()?.openPanel('intel', { symbol: code.value || undefined, highlight: item.id || undefined })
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
        <header class="f10-drawer__head">
          <div class="f10-drawer__identity">
            <SymbolName v-if="code" :code="code" mode="stacked" :clickable="false" />
            <div class="f10-drawer__badges">
              <NtBadge v-if="stBadge" :tone="stBadge.tone">{{ stBadge.text }}</NtBadge>
              <NtBadge v-if="suspendBadge" :tone="suspendBadge.tone">{{ suspendBadge.text }}</NtBadge>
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
            <NtButton size="sm" variant="ghost" @click="goKline">去K线</NtButton>
            <NtButton size="sm" variant="ghost" @click="prefillOrder">预填下单</NtButton>
            <NtButton size="sm" variant="primary" @click="askAi('diagnose')">智脑诊断</NtButton>
            <NtButton class="f10-drawer__close" variant="quiet" size="sm" aria-label="关闭" @click="store.close()">
              <NtIcon name="close" :size="16" />
            </NtButton>
          </div>
        </header>
        <p v-if="switchError" class="f10-switch-err" role="alert">{{ switchError }}</p>

        <div class="f10-tabs">
          <NtTabs v-model="tab" :items="TABS" />
        </div>

        <div class="f10-drawer__body">
          <PanoQuote v-if="tab === 'quote' && code" :code="code" @pick-price="onPickPrice" />
          <PanoMoney v-else-if="tab === 'chips' && code" :code="code" />
          <PanoFundamentals v-else-if="(tab === 'overview' || tab === 'finance') && code" :code="code" />
          <PanoSignals v-else-if="tab === 'signals' && code" :code="code" />
          <PanoMine v-else-if="tab === 'mine' && code" :code="code" />
          <section v-else-if="tab === 'announce'" class="f10-sec">
            <!-- 三分态（R-UI 空态纪律）：idle 不冒充「加载中」，failed 给明确重试出口。 -->
            <p v-if="newsPhase === 'loading'" class="f10-empty">公告读取中…</p>
            <p v-else-if="newsPhase === 'idle'" class="f10-empty">待拉取公告 · <NtButton variant="quiet" size="sm" @click="loadAnnouncements">读取</NtButton></p>
            <p v-else-if="newsPhase === 'failed'" class="f10-empty">
              公告未返回 · <NtButton variant="quiet" size="sm" @click="loadAnnouncements">重试</NtButton>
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

          <section v-else class="f10-sec">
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
/* 右锚抽屉浮层：与 NtModal/FunctionIndexOverlay 同一条玻璃弹层语言，无 hero 级效果。 */
.f10-mask {
  position: fixed;
  inset: 0;
  display: flex;
  justify-content: flex-end;
  background: var(--nt-scrim);
  transition: opacity var(--nt-transition);
}

.f10-drawer {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  width: min(760px, 100vw);
  height: 100%;
  padding: 14px 16px;
  background: var(--nt-overlay-bg); /* 浮层统一配方，见 theme/skin-obsidian.css */
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
  border-left: 1px solid var(--nt-overlay-border);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  outline: none;
  transition: transform var(--nt-transition);
}

.f10-drawer__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  padding-bottom: 10px;
  flex-wrap: wrap;
}

.f10-drawer__identity {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  flex: 1 1 auto;
}

.f10-drawer__badges {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.f10-switcher {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
}

.f10-switcher__input {
  width: 112px;
  height: 26px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
  transition: border-color var(--nt-transition);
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
  margin: -4px 0 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-danger);
}

.f10-drawer__actions {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.f10-drawer__close {
  flex: none;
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
  margin: 0 0 8px;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-3);
}

.f10-sec__title + .pairs {
  margin-bottom: 16px;
}

/* 对齐 quote-sidebar .pairs 布局（令牌字号替代裸 px）。 */
.pairs {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 4px 16px;
  margin: 0;
  font-size: var(--nt-fs-body);
}

.pairs dt {
  color: var(--nt-text-3);
}

.pairs dd {
  margin: 0;
  text-align: right;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

.pairs dd.miss {
  color: var(--nt-text-3);
}

.f10-src {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  text-align: right;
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

.f10-ai-card__head .f10-sec__title {
  margin: 0;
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

/* 即刻显隐兜底：全局 [data-motion='reduced'] 已归零 transition，此处显式对齐抽屉合同。 */
:root[data-motion='reduced'] .f10-mask,
:root[data-motion='reduced'] .f10-drawer {
  transition: none;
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
