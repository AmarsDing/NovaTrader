<script setup lang="ts">
/**
 * 作战中枢 · 36px 紧凑单行工作台工具条（DeckTelemetryStrip）：
 * - 左侧：4 时段焦点胶囊（盘前/竞价/盘中/盘后）+ 6 节点「今日链路」圆点条（点击展开机构浮层查看完整链路/盈亏拆解/智脑晨报）；
 * - 中右：等宽 tabular KPIs（盈亏 / 涨跌 / 炸板 / 建议仓位上限）+ 时钟与刷新；
 * - 不再重复渲染已由 NtRegimeRibbon / CommandBar 托管的 5 态情绪条与离线徽标，释放首屏纵向高度；
 * - 严守「没取到 ≠ 0」：离线或未核对字段一律渲染「—」，绝不伪造 0。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type { Briefing } from '@/api/brain'
import type { DayPnl } from '@/api/trade'
import NtChainSpine, { type ChainNode } from '@/display/NtChainSpine.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { amount, clock, pnlClass, signed } from '@/utils/format'
import { sessionOf, SESSION_TEXT, shanghaiParts } from '@/utils/time'
import DeckBriefingCard from './DeckBriefingCard.vue'
import type { DeckFocusSession } from './DeckSessionFocusBar.vue'

interface CompactSession {
  id: DeckFocusSession
  short: string
  full: string
  window: string
}

const COMPACT_SESSIONS: readonly CompactSession[] = [
  { id: 'pre', short: '盘前', full: '盘前态势', window: '08:15–09:15' },
  { id: 'auction', short: '竞价', full: '集合竞价', window: '09:15–09:30' },
  { id: 'intraday', short: '盘中', full: '盘中实战', window: '09:30–15:00' },
  { id: 'post', short: '盘后', full: '盘后复盘', window: '15:00–24:00' },
] as const

const props = withDefaults(
  defineProps<{
    nowMs: number
    override: DeckFocusSession | ''
    asOf?: string
    book: 'SIM' | 'LIVE'
    accountOk: boolean
    heroLabel: string
    heroPnl: number | null
    realized: number | null
    unrealized: number | null
    equity: number | null
    cash: number | null
    daySplitOk: boolean
    daySplit: DayPnl | null
    spineNodes: ChainNode[]
    verdict: { tone: 'ok' | 'block'; label: string }
    gapWarnings: string[]
    gapBlockers: string[]
    phase: string
    positionScale: number | null
    up: number | null
    down: number | null
    brokenRate: number | null
    marketReady: boolean
    marketStale?: boolean
    briefing: Briefing | null
    offline?: boolean
    offlineReason?: string
    loading?: boolean
  }>(),
  {
    asOf: '',
    marketStale: false,
    offline: false,
    offlineReason: '',
    loading: false,
  },
)

const emit = defineEmits<{
  (e: 'update:override', value: DeckFocusSession | ''): void
  (e: 'focus-session', session: DeckFocusSession): void
  (e: 'select-node', id: string): void
  (e: 'open-intel'): void
  (e: 'refresh'): void
}>()

const popoverOpen = ref(false)
const chainWrapRef = ref<HTMLElement | null>(null)

const marketSession = computed(() => sessionOf(props.nowMs))

const autoSession = computed<DeckFocusSession>(() => {
  const s = marketSession.value
  if (s === 'pre') return 'pre'
  if (s === 'auction') return 'auction'
  if (s === 'morning' || s === 'noon' || s === 'afternoon') return 'intraday'
  const parts = shanghaiParts(props.nowMs)
  return parts && parts.hour >= 15 ? 'post' : 'pre'
})

const activeSession = computed<DeckFocusSession>(() => props.override || autoSession.value)

function pickSession(id: DeckFocusSession) {
  if (props.override === id) {
    emit('update:override', '')
    emit('focus-session', autoSession.value)
    return
  }
  emit('update:override', id)
  emit('focus-session', id)
}

const noTape = computed(
  () =>
    props.offline ||
    !props.marketReady ||
    (props.up == null && props.down == null) ||
    (props.up === 0 && props.down === 0),
)

const capPctText = computed(() => {
  if (props.offline || props.positionScale == null || !Number.isFinite(props.positionScale)) return '—'
  return `${Math.round(props.positionScale * 100)}%`
})

const brokenPctText = computed(() => {
  if (noTape.value || props.brokenRate == null || !Number.isFinite(props.brokenRate)) return '—'
  return `${(props.brokenRate * 100).toFixed(1)}%`
})

const pnlDisplay = computed(() => {
  if (props.offline || !props.accountOk || props.heroPnl == null) return '—'
  return signed(props.heroPnl)
})

const pnlToneClass = computed(() => {
  if (props.offline || !props.accountOk || props.heroPnl == null) return 'is-dim'
  return pnlClass(props.heroPnl)
})

function togglePopover() {
  popoverOpen.value = !popoverOpen.value
}

function closePopover() {
  popoverOpen.value = false
}

function onDocMouseDown(ev: MouseEvent) {
  if (!popoverOpen.value) return
  const root = chainWrapRef.value
  if (root && !root.contains(ev.target as Node)) {
    popoverOpen.value = false
  }
}

function onDocKeyDown(ev: KeyboardEvent) {
  if (ev.key === 'Escape' && popoverOpen.value) {
    ev.stopPropagation()
    popoverOpen.value = false
  }
}

onMounted(() => {
  document.addEventListener('mousedown', onDocMouseDown)
  document.addEventListener('keydown', onDocKeyDown)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocMouseDown)
  document.removeEventListener('keydown', onDocKeyDown)
})
</script>

<template>
  <header class="tstrip" role="region" aria-label="作战遥测总览条">
    <!-- 左段：四时段焦点胶囊 -->
    <div class="tstrip__group">
      <div class="tstrip__pills" role="tablist" aria-label="四时段作战焦点">
        <button
          v-for="item in COMPACT_SESSIONS"
          :key="item.id"
          type="button"
          role="tab"
          class="tstrip__pill"
          :class="{ 'is-active': activeSession === item.id, 'is-live': autoSession === item.id }"
          :aria-selected="activeSession === item.id"
          :title="`${item.full}（${item.window}）`"
          @click="pickSession(item.id)"
        >
          <i v-if="autoSession === item.id" class="tstrip__live-dot" aria-hidden="true" />
          <span>{{ item.short }}</span>
        </button>
      </div>
      <button
        v-if="override"
        type="button"
        class="tstrip__reset"
        title="恢复按服务器时钟自动跟随"
        @click="emit('update:override', '')"
      >
        自动
      </button>
    </div>

    <span class="tstrip__sep" aria-hidden="true" />

    <!-- 中左：6 节点今日链路圆点条（点击展开完整链路/盈亏拆解/智脑简报浮层） -->
    <div ref="chainWrapRef" class="tstrip__chain-wrap">
      <button
        type="button"
        class="tstrip__chain-btn"
        :class="{ 'is-open': popoverOpen, 'is-block': verdict.tone === 'block', 'is-offline': offline }"
        :aria-expanded="popoverOpen"
        aria-haspopup="dialog"
        title="点击查看完整今日链路、账户盈亏拆解与智脑晨报"
        @click="togglePopover"
      >
        <span class="tstrip__chain-lbl">链路</span>
        <span class="tstrip__dots" aria-hidden="true">
          <i
            v-for="node in spineNodes"
            :key="node.id"
            class="tstrip__dot"
            :class="`is-${node.status}`"
            :title="`${node.cn}: ${node.metric} (${node.note})`"
          />
        </span>
        <span
          class="tstrip__verdict"
          :class="offline ? 'is-offline' : verdict.tone === 'block' ? 'is-block' : 'is-ok'"
        >
          {{ offline ? '离线' : verdict.label }}
        </span>
      </button>

      <!-- 机构浮层：完整 6 节点链路 + 盈亏拆解 + 智脑简报 -->
      <div
        v-if="popoverOpen"
        class="tstrip__popover"
        role="dialog"
        aria-label="今日链路与账户拆解详情"
      >
        <div class="tstrip__pop-head">
          <div class="tstrip__pop-pnl">
            <span class="tstrip__pop-k">{{ heroLabel }}</span>
            <span class="tstrip__pop-book mono">{{ book }}</span>
            <strong class="tstrip__pop-val mono" :class="pnlToneClass">{{ pnlDisplay }}</strong>
          </div>
          <div class="tstrip__pop-sub mono">
            <template v-if="daySplitOk && daySplit && !offline">
              <span>已实现 <em :class="pnlClass(daySplit.realized)">{{ signed(daySplit.realized) }}</em></span>
              <span>浮动 <em :class="pnlClass(daySplit.floating)">{{ signed(daySplit.floating) }}</em></span>
              <span>费用 <em>{{ daySplit.fees != null ? amount(daySplit.fees) : '—' }}</em></span>
            </template>
            <template v-else>
              <span>权益 <em>{{ !offline && accountOk ? amount(equity) : '—' }}</em></span>
              <span>可用 <em>{{ !offline && accountOk ? amount(cash) : '—' }}</em></span>
              <span>已实现 <em>{{ !offline && accountOk ? signed(realized) : '—' }}</em></span>
            </template>
          </div>
          <button type="button" class="tstrip__pop-close" aria-label="关闭链路详情" @click="closePopover">✕</button>
        </div>

        <div class="tstrip__pop-spine">
          <NtChainSpine
            :nodes="spineNodes"
            :verdict="verdict"
            :warnings="gapWarnings"
            :blockers="gapBlockers"
            :as-of="asOf"
            @select="(id) => { closePopover(); emit('select-node', id) }"
          />
        </div>

        <div class="tstrip__pop-brief">
          <DeckBriefingCard
            :briefing="briefing"
            @open-intel="() => { closePopover(); emit('open-intel') }"
          />
        </div>
      </div>
    </div>

    <span class="tstrip__sep" aria-hidden="true" />

    <!-- 中右：核心等宽 KPI 组（严守没取到 ≠ 0） -->
    <div class="tstrip__kpis mono">
      <div class="tstrip__kpi" :title="`${book} ${heroLabel}`">
        <span class="tstrip__kpi-k">{{ heroLabel === '浮动盈亏' ? '浮盈' : '日盈' }}</span>
        <strong class="tstrip__kpi-v" :class="pnlToneClass">{{ pnlDisplay }}</strong>
      </div>

      <div class="tstrip__kpi" title="全市场上涨家数 : 下跌家数">
        <span class="tstrip__kpi-k">涨跌</span>
        <strong class="tstrip__kpi-v">
          <template v-if="!noTape && up != null && down != null">
            <span class="is-up">{{ up }}</span><span class="tstrip__colon">:</span><span class="is-down">{{ down }}</span>
          </template>
          <template v-else>—</template>
        </strong>
      </div>

      <div class="tstrip__kpi" title="全市场实时炸板率">
        <span class="tstrip__kpi-k">炸板</span>
        <strong
          class="tstrip__kpi-v"
          :class="!noTape && brokenRate != null && brokenRate > 0.35 ? 'is-warn' : ''"
        >
          {{ brokenPctText }}
        </strong>
      </div>

      <div class="tstrip__kpi" title="当前情绪周期建议总仓位上限">
        <span class="tstrip__kpi-k">上限</span>
        <strong class="tstrip__kpi-v is-accent">{{ capPctText }}</strong>
      </div>
    </div>

    <!-- 右段：时钟 + 刷新 + 极小说明 -->
    <div class="tstrip__right">
      <span class="tstrip__clock mono" :title="offline ? (offlineReason || '后端离线') : (asOf ? `最近同步 ${asOf}` : '等待同步')">
        {{ SESSION_TEXT[marketSession] }} {{ clock(nowMs) || '—' }}
      </span>
      <NtButton size="sm" variant="ghost" :loading="loading" title="手动刷新作战台数据" @click="emit('refresh')">
        刷新
      </NtButton>
      <NtHint text="作战工作台工具条：四时段焦点、6 节点今日链路（点击展开详版与智脑晨报）及核心等宽 KPI；情绪 5 态与通道离线状态由顶栏统一承接，缺失字段一律显示「—」。" />
    </div>
  </header>
</template>

<style scoped>
.tstrip {
  position: relative;
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 36px;
  height: 36px;
  max-height: 36px;
  padding: 0 10px;
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  min-width: 0;
  flex-wrap: nowrap;
  flex: none;
  z-index: 20;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.tstrip__group {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.tstrip__pills {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-0);
}

.tstrip__pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 7px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition:
    background var(--nt-dur-1) var(--nt-ease),
    color var(--nt-dur-1) var(--nt-ease);
}

.tstrip__pill:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.tstrip__pill.is-active {
  color: var(--nt-text-0);
  background: var(--nt-bg-3);
  box-shadow: inset 0 -2px 0 var(--nt-accent);
  font-weight: 600;
}

.tstrip__pill:focus-visible,
.tstrip__reset:focus-visible,
.tstrip__chain-btn:focus-visible,
.tstrip__pop-close:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.tstrip__live-dot {
  width: 5px;
  height: 5px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
  flex-shrink: 0;
}

.tstrip__reset {
  height: 24px;
  padding: 0 6px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-accent);
  font: inherit;
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
}

.tstrip__reset:hover {
  background: var(--nt-accent-soft);
}

.tstrip__sep {
  width: 1px;
  height: 20px;
  background: var(--nt-border-1);
  flex-shrink: 0;
}

/* ── 6-Node 今日链路圆点触发器 & 浮层 ── */
.tstrip__chain-wrap {
  position: relative;
  flex-shrink: 0;
}

.tstrip__chain-btn {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  white-space: nowrap;
  cursor: pointer;
  transition:
    border-color var(--nt-dur-1) var(--nt-ease),
    background var(--nt-dur-1) var(--nt-ease);
}

.tstrip__chain-btn:hover,
.tstrip__chain-btn.is-open {
  border-color: var(--nt-accent-border);
  background: var(--nt-bg-2);
}

.tstrip__chain-btn.is-block {
  border-color: color-mix(in srgb, var(--nt-danger) 48%, var(--nt-border-1));
}

.tstrip__chain-lbl {
  color: var(--nt-text-2);
  font-weight: 500;
}

.tstrip__dots {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.tstrip__dot {
  width: 7px;
  height: 7px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-border-2);
}

.tstrip__dot.is-ok {
  background: var(--nt-success);
}

.tstrip__dot.is-warn {
  background: var(--nt-warn);
}

.tstrip__dot.is-block {
  background: var(--nt-danger);
}

.tstrip__dot.is-idle {
  background: var(--nt-border-2);
}

.tstrip__verdict {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.tstrip__verdict.is-ok {
  color: var(--nt-success);
  background: var(--nt-success-soft);
}

.tstrip__verdict.is-block {
  color: var(--nt-danger);
  background: var(--nt-danger-soft);
}

.tstrip__verdict.is-offline {
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
}

.tstrip__popover {
  position: absolute;
  top: calc(100% + 8px);
  left: 0;
  width: min(820px, calc(100vw - 120px));
  max-height: min(74dvh, 560px);
  overflow-y: auto;
  border-radius: var(--nt-radius-l);
  border: 1px solid var(--nt-overlay-border);
  background: var(--nt-overlay-bg);
  backdrop-filter: var(--nt-overlay-filter);
  box-shadow: var(--nt-shadow-depth);
  z-index: 60;
}

.tstrip__pop-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 10px 16px;
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
}

.tstrip__pop-pnl {
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
}

.tstrip__pop-k {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.tstrip__pop-book {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.tstrip__pop-val {
  font-size: var(--nt-fs-num-lg);
  font-weight: 600;
  color: var(--nt-text-0);
}

.tstrip__pop-sub {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.tstrip__pop-sub em {
  font-style: normal;
  color: var(--nt-text-1);
  margin-left: 4px;
}

.tstrip__pop-close {
  width: 24px;
  height: 24px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  cursor: pointer;
}

.tstrip__pop-close:hover {
  color: var(--nt-text-0);
  border-color: var(--nt-border-2);
}

.tstrip__pop-spine {
  padding: 14px 16px;
  background: var(--nt-data-bg);
}

.tstrip__pop-brief {
  border-top: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
}

/* ── 核心等宽 KPI 组 ── */
.tstrip__kpis {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
  overflow: hidden;
  flex: 1 1 auto;
}

.tstrip__kpi {
  display: inline-flex;
  align-items: baseline;
  gap: 5px;
  white-space: nowrap;
  flex-shrink: 0;
}

.tstrip__kpi-k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tstrip__kpi-v {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.tstrip__kpi-v.is-dim {
  color: var(--nt-text-3);
}

.tstrip__kpi-v.up,
.tstrip__kpi-v .is-up,
.tstrip__pop-val.up,
.tstrip__pop-sub em.up {
  color: var(--nt-up);
}

.tstrip__kpi-v.down,
.tstrip__kpi-v .is-down,
.tstrip__pop-val.down,
.tstrip__pop-sub em.down {
  color: var(--nt-down);
}

.tstrip__kpi-v.is-warn {
  color: var(--nt-warn);
}

.tstrip__kpi-v.is-accent {
  color: var(--nt-accent);
}

.tstrip__colon {
  margin: 0 2px;
  color: var(--nt-text-3);
}

/* ── 右段：时钟 + 刷新 ── */
.tstrip__right {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  white-space: nowrap;
}

.tstrip__clock {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

@container (max-width: 1120px) {
  .tstrip {
    height: auto;
    max-height: none;
    padding: 5px 10px;
    flex-wrap: wrap;
  }

  .tstrip__sep {
    display: none;
  }
}
</style>
