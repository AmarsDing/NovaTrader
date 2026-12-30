<script setup lang="ts">
/**
 * 作战中枢 · 36px 紧凑单行工作台工具条（DeckTelemetryStrip）：
 * - 严格 ≤5 组遥测项 + 单一焦点盈亏大数（--nt-text-0，≤20px，绝不 40px）；
 * - 左侧：4 时段焦点胶囊（盘前/竞价/盘中/盘后）+ 6 节点「今日链路」圆点条（异常节点直显芯片与 aria-label；点击 via useOverlay() LIFO Esc 弹层展开完整链路 / 连板晋级与亏钱效应 / 智脑晨报）；
 * - 中右：等宽 tabular KPIs（盈亏焦点 / 涨跌 / 炸板 / 建议仓位上限）— 修复 1121–1220px 静默裁剪；
 * - 09:15–09:25 集合竞价上下文内按需展示「09:20 锁单倒计时」；
 * - 严守「没取到 ≠ 0」：离线或未核对字段一律渲染「—」，绝不伪造 0。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type { Briefing } from '@/api/brain'
import type { LadderSummary, PremiumSummary } from '@/api/market'
import type { DayPnl } from '@/api/trade'
import NtChainSpine, { type ChainNode } from '@/display/NtChainSpine.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { useOverlay } from '@/ui/useOverlay'
import { amount, clock, pnlClass, ratioPct, signed } from '@/utils/format'
import { callAuctionPhaseOf, isNoCancelWindow, noCancelWindowCountdown } from '@/utils/limit'
import { sessionOf, SESSION_TEXT, shanghaiParts } from '@/utils/time'
import { resolveAutoSession } from '@/view/decision-desk'
import { buildLossEffect, buildPromoteRows, type Trend } from '@/view/deck-pulse'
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
    /** 连板梯队晋级率（可选，在遥测弹层内呈现） */
    ladder?: LadderSummary | null
    /** 昨涨停溢价与亏钱效应（可选，在遥测弹层内呈现） */
    premium?: PremiumSummary | null
    offline?: boolean
    offlineReason?: string
    loading?: boolean
  }>(),
  {
    asOf: '',
    marketStale: false,
    ladder: null,
    premium: null,
    offline: false,
    offlineReason: '',
    loading: false,
  },
)

const emit = defineEmits<{
  (e: 'update:override', value: DeckFocusSession | ''): void
  (e: 'focus-session', session: DeckFocusSession): void
  (e: 'select-node', id: string): void
  (e: 'select-symbol', symbol: string): void
  (e: 'open-intel'): void
  (e: 'refresh'): void
}>()

const chainWrapRef = ref<HTMLElement | null>(null)
const popoverOverlay = useOverlay(() => {
  popoverOverlay.close()
})
const popoverOpen = computed(() => popoverOverlay.visible.value)

const marketSession = computed(() => sessionOf(props.nowMs))

const autoSession = computed<DeckFocusSession>(() => resolveAutoSession(props.nowMs))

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

function resetAutoSession() {
  emit('update:override', '')
  emit('focus-session', autoSession.value)
}

/* ── 链路异常节点直显（aria-label + 紧凑异常节点芯片） ───────────────── */
const degradedNodes = computed(() =>
  props.spineNodes.filter((n) => n.status === 'block' || n.status === 'warn'),
)

const primaryIssueNode = computed<ChainNode | null>(
  () =>
    props.spineNodes.find((n) => n.status === 'block') ??
    props.spineNodes.find((n) => n.status === 'warn') ??
    null,
)

const chainAriaLabel = computed(() => {
  if (props.offline) return '今日链路：离线，点击查看完整链路详情'
  if (degradedNodes.value.length > 0) {
    const summary = degradedNodes.value.map((n) => `${n.cn}(${n.metric})`).join('、')
    return `今日链路：${summary}异常，点击查看完整链路详情`
  }
  return `今日链路：${props.verdict.label}，点击查看完整链路、连板晋级与智脑晨报`
})

/* ── 09:15–09:25 集合竞价「09:20 锁单倒计时」上下文胶囊 ────────────────── */
function fmtMmSs(totalSec: number): string {
  const s = Math.max(0, Math.floor(totalSec))
  const m = Math.floor(s / 60)
  const rem = s % 60
  return `${String(m).padStart(2, '0')}:${String(rem).padStart(2, '0')}`
}

const auctionLockBadge = computed<{ text: string; tone: 'warn' | 'danger'; title: string } | null>(() => {
  if (callAuctionPhaseOf(props.nowMs) !== 'open') return null
  const info = noCancelWindowCountdown(props.nowMs)
  const parts = shanghaiParts(props.nowMs)
  if (!parts) return null
  const secOfDay = parts.hour * 3600 + parts.minute * 60 + parts.second
  const lockSec = 9 * 3600 + 20 * 60
  if (secOfDay < lockSec) {
    const toLock = lockSec - secOfDay
    const urgent = isNoCancelWindow(props.nowMs)
    return {
      text: `09:20 锁单 ${fmtMmSs(toLock)}`,
      tone: urgent ? 'danger' : 'warn',
      title: urgent ? info.warning : '09:15–09:20 可撤单窗口，09:20 起交易所锁单不可撤销',
    }
  }
  return {
    text: `09:20 已锁单 · ${fmtMmSs(info.remainingSeconds)}`,
    tone: 'danger',
    title: info.warning || '09:20–09:25 集合竞价不可撤单锁定期',
  }
})

/* ── 连板天梯晋级率 & 亏钱效应（弹层内渲染，严格没取到 ≠ 0） ───────────── */
const promoteRows = computed(() => (props.offline ? [] : buildPromoteRows(props.ladder ?? null)))
const lossEffect = computed(() =>
  props.offline
    ? null
    : buildLossEffect(props.premium ?? null, [], props.down, props.brokenRate),
)

const TREND_GLYPH: Record<Trend, string> = { up: '↑', down: '↓', flat: '→' }

function trendCls(t: Trend | null): string {
  if (!t || t === 'flat') return 'is-dim'
  return t === 'up' ? 'up' : 'down'
}

/* ── 核心 KPIs ─────────────────────────────────────────────────────────── */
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
  if (popoverOverlay.visible.value) {
    popoverOverlay.close()
  } else {
    popoverOverlay.open()
  }
}

function closePopover() {
  popoverOverlay.close()
}

function onDocMouseDown(ev: MouseEvent) {
  if (!popoverOverlay.visible.value) return
  const root = chainWrapRef.value
  if (root && !root.contains(ev.target as Node)) {
    closePopover()
  }
}

onMounted(() => {
  document.addEventListener('mousedown', onDocMouseDown)
})

onBeforeUnmount(() => {
  document.removeEventListener('mousedown', onDocMouseDown)
  closePopover()
})
</script>

<template>
  <header class="tstrip" role="region" aria-label="作战遥测总览条">
    <!-- 项 1：四时段焦点胶囊 -->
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
        @click="resetAutoSession"
      >
        自动
      </button>
    </div>

    <span class="tstrip__sep" aria-hidden="true" />

    <!-- 项 2：6 节点今日链路圆点条（异常节点直显 + 点击展开完整链路/连板晋级与亏钱效应/智脑晨报） -->
    <div ref="chainWrapRef" class="tstrip__chain-wrap">
      <button
        type="button"
        class="tstrip__chain-btn"
        :class="{ 'is-open': popoverOpen, 'is-block': verdict.tone === 'block', 'is-offline': offline }"
        :aria-expanded="popoverOpen"
        aria-haspopup="dialog"
        :aria-label="chainAriaLabel"
        :title="chainAriaLabel"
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
          v-if="!offline && primaryIssueNode"
          class="tstrip__issue-chip"
          :class="`is-${primaryIssueNode.status}`"
          data-testid="chain-issue-chip"
        >
          {{ primaryIssueNode.cn }}·{{ primaryIssueNode.metric }}
        </span>
        <span
          class="tstrip__verdict"
          :class="offline ? 'is-offline' : verdict.tone === 'block' ? 'is-block' : 'is-ok'"
        >
          {{ offline ? '离线' : verdict.label }} · {{ book === 'LIVE' ? '实盘' : '模拟' }}
        </span>
      </button>

      <!-- 机构浮层（统一 16px gutter + useOverlay LIFO Esc） -->
      <div
        v-if="popoverOpen"
        class="tstrip__popover"
        role="dialog"
        aria-label="今日链路、连板晋级与账户拆解详情"
        :style="{ zIndex: popoverOverlay.zIndex.value }"
      >
        <div class="tstrip__pop-head">
          <div class="tstrip__pop-pnl">
            <span class="tstrip__pop-k">{{ heroLabel }}</span>
            <span class="tstrip__pop-book mono">{{ book }} · {{ SESSION_TEXT[marketSession] }}</span>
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

        <!-- 连板天梯晋级率 & 亏钱效应（16px 统一左右内边距） -->
        <div class="tstrip__pop-pulse" aria-label="连板天梯晋级率与亏钱效应">
          <div class="pop-pulse__col">
            <div class="pop-pulse__head">
              <span class="pop-pulse__title">连板天梯晋级率</span>
              <NtHint text="昨日 N 板今日继续封板的比例（1→2 / 2→3 / 3板及以上再进），对比上一交易日与近 5 日；无样本显示 —。" />
            </div>
            <div v-if="promoteRows.length" class="pop-promo mono">
              <div v-for="row in promoteRows" :key="row.from" class="pop-promo__row">
                <span class="pop-promo__lbl">{{ row.label }}</span>
                <strong class="pop-promo__val">
                  {{ row.latest ? ratioPct(row.latest.rate, 0) : '—' }}
                  <em v-if="row.trend" :class="trendCls(row.trend)">{{ TREND_GLYPH[row.trend] }}</em>
                </strong>
                <span class="pop-promo__meta">
                  {{ row.latest ? `${row.latest.succeeded}/${row.latest.sample}` : '—' }}
                  · 5日 {{ row.total ? ratioPct(row.total.rate, 0) : '—' }}
                </span>
              </div>
            </div>
            <div v-else class="pop-pulse__empty">连板晋级率暂未返回（读数 —）</div>
          </div>

          <div class="pop-pulse__col">
            <div class="pop-pulse__head">
              <span class="pop-pulse__title">亏钱效应</span>
              <NtHint text="昨日涨停股今日收盘跌超 5%（大跌）、红盘率以及当日跌停与炸板率；盘中未收盘时大跌显示 —。" />
            </div>
            <div class="pop-loss mono">
              <div class="pop-loss__cell">
                <span class="pop-loss__k">昨板大跌</span>
                <strong :class="(lossEffect?.bigDrop?.ratio ?? 0) >= 0.3 ? 'is-danger' : ''">
                  <template v-if="lossEffect?.bigDrop">
                    {{ lossEffect.bigDrop.count }}/{{ lossEffect.bigDrop.sample }} ({{ ratioPct(lossEffect.bigDrop.ratio, 0) }})
                  </template>
                  <template v-else>—</template>
                </strong>
              </div>
              <div class="pop-loss__cell">
                <span class="pop-loss__k">昨板红盘率</span>
                <strong>
                  {{ lossEffect?.closeWin != null ? ratioPct(lossEffect.closeWin, 0) : '—' }}
                  <em v-if="lossEffect?.closeWinTrend" :class="trendCls(lossEffect.closeWinTrend)">
                    {{ TREND_GLYPH[lossEffect.closeWinTrend] }}
                  </em>
                </strong>
              </div>
              <div class="pop-loss__cell">
                <span class="pop-loss__k">跌停家数</span>
                <strong :class="(lossEffect?.down ?? 0) >= 10 ? 'is-danger' : ''">
                  {{ lossEffect?.down != null ? lossEffect.down : '—' }}
                </strong>
              </div>
              <div class="pop-loss__cell">
                <span class="pop-loss__k">炸板率</span>
                <strong :class="(lossEffect?.brokenRate ?? 0) > 0.35 ? 'is-warn' : ''">
                  {{ lossEffect?.brokenRate != null ? ratioPct(lossEffect.brokenRate, 1) : '—' }}
                </strong>
              </div>
            </div>
          </div>
        </div>

        <div class="tstrip__pop-brief">
          <DeckBriefingCard
            :briefing="briefing"
            @open-intel="() => { closePopover(); emit('open-intel') }"
            @select-symbol="(s) => { closePopover(); emit('select-symbol', s) }"
          />
        </div>
      </div>
    </div>

    <span class="tstrip__sep" aria-hidden="true" />

    <!-- 项 3：核心等宽 KPI 组（单一焦点盈亏大数 + 3 组辅助指标；零 overflow:hidden 裁剪） -->
    <div class="tstrip__kpis mono">
      <div class="tstrip__kpi tstrip__kpi--focal" :title="`${book} ${heroLabel}`">
        <span class="tstrip__kpi-k">{{ heroLabel === '浮动盈亏' ? '浮盈' : '日盈' }}</span>
        <strong class="tstrip__kpi-v tstrip__kpi-v--focal" :class="pnlToneClass">{{ pnlDisplay }}</strong>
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

    <!-- 项 4（上下文按需）：仅 09:15–09:25 显式呈现 09:20 锁单倒计时 -->
    <span
      v-if="auctionLockBadge"
      class="tstrip__lock mono"
      :class="`is-${auctionLockBadge.tone}`"
      role="status"
      data-testid="auction-lock-countdown"
      :title="auctionLockBadge.title"
    >
      {{ auctionLockBadge.text }}
    </span>

    <!-- 项 5：时钟 + 刷新 + 说明 -->
    <div class="tstrip__right">
      <span class="tstrip__clock mono" :title="offline ? (offlineReason || '后端离线') : (asOf ? `最近同步 ${asOf}` : '等待同步')">
        {{ SESSION_TEXT[marketSession] }} {{ clock(nowMs) || '—' }}
      </span>
      <NtButton size="sm" variant="ghost" :loading="loading" title="手动刷新作战台数据" @click="emit('refresh')">
        刷新
      </NtButton>
      <NtHint text="作战工作台工具条：四时段焦点、6 节点今日链路（点击展开详版、连板晋级、亏钱效应与智脑晨报）及核心等宽 KPI；09:15–09:25 自动提示 09:20 锁单倒计时，缺失字段一律显示「—」。" />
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

.tstrip__issue-chip {
  padding: 1px 5px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.tstrip__issue-chip.is-warn {
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
}

.tstrip__issue-chip.is-block {
  color: var(--nt-danger);
  background: var(--nt-danger-soft);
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
  --nt-gutter: 16px;
  position: absolute;
  top: calc(100% + 8px);
  left: 0;
  width: min(820px, calc(100vw - 120px));
  max-height: min(76dvh, 600px);
  overflow-y: auto;
  border-radius: var(--nt-radius-l);
  border: 1px solid var(--nt-overlay-border);
  background: var(--nt-overlay-bg);
  backdrop-filter: var(--nt-overlay-filter);
  box-shadow: var(--nt-shadow-depth);
  z-index: 90;
}

.tstrip__pop-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  padding: 12px 16px;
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
  font-size: 20px;
  line-height: 24px;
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
  padding: 12px 16px;
  background: var(--nt-data-bg);
}

/* ── 弹层内：连板天梯晋级率与亏钱效应（16px gutter） ── */
.tstrip__pop-pulse {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 16px;
  padding: 12px 16px;
  border-top: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
}

.pop-pulse__col {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.pop-pulse__head {
  display: flex;
  align-items: center;
  gap: 6px;
}

.pop-pulse__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.pop-pulse__empty {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.pop-promo {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
}

.pop-promo__row {
  display: grid;
  grid-template-columns: 76px auto minmax(0, 1fr);
  align-items: baseline;
  gap: 8px;
}

.pop-promo__lbl {
  font-family: var(--nt-font-sans);
  color: var(--nt-text-2);
}

.pop-promo__val {
  color: var(--nt-text-1);
  font-weight: 600;
}

.pop-promo__val em {
  font-style: normal;
  margin-left: 2px;
}

.pop-promo__meta {
  text-align: right;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.pop-loss {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.pop-loss__cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
}

.pop-loss__k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.pop-loss__cell strong {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.pop-loss__cell strong em {
  font-style: normal;
  margin-left: 2px;
}

.tstrip__pop-brief {
  border-top: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
}

/* ── 核心等宽 KPI 组（无 overflow:hidden 裁剪） ── */
.tstrip__kpis {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  min-width: 0;
  flex: 1 1 auto;
}

.tstrip__kpi {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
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

/* 单一焦点盈亏大数：--nt-text-0，严格 ≤20px（绝不 40px） */
.tstrip__kpi-v--focal {
  font-size: 20px;
  line-height: 22px;
  font-weight: 700;
  letter-spacing: -0.02em;
  color: var(--nt-text-0);
}

.tstrip__kpi-v.is-dim,
.is-dim {
  color: var(--nt-text-3);
}

.tstrip__kpi-v.up,
.tstrip__kpi-v .is-up,
.tstrip__pop-val.up,
.tstrip__pop-sub em.up,
.up {
  color: var(--nt-up);
}

.tstrip__kpi-v.down,
.tstrip__kpi-v .is-down,
.tstrip__pop-val.down,
.tstrip__pop-sub em.down,
.down {
  color: var(--nt-down);
}

.tstrip__kpi-v.is-warn,
.is-warn {
  color: var(--nt-warn);
}

.is-danger {
  color: var(--nt-danger);
}

.tstrip__kpi-v.is-accent {
  color: var(--nt-accent);
}

.tstrip__colon {
  margin: 0 2px;
  color: var(--nt-text-3);
}

/* ── 09:15–09:25 上下文锁单倒计时 ── */
.tstrip__lock {
  display: inline-flex;
  align-items: center;
  height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  font-weight: 700;
  white-space: nowrap;
  flex-shrink: 0;
}

.tstrip__lock.is-warn {
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 45%, var(--nt-border-0));
}

.tstrip__lock.is-danger {
  color: var(--nt-danger);
  background: var(--nt-danger-soft);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 55%, var(--nt-border-0));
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

/* 1121–1260px 紧凑收紧，杜绝 KPI 静默截断 */
@container (max-width: 1260px) {
  .tstrip {
    gap: 6px;
    padding: 0 8px;
  }

  .tstrip__pill {
    padding: 0 5px;
  }

  .tstrip__kpis {
    gap: 8px;
  }

  .tstrip__kpi-v--focal {
    font-size: 17px;
    line-height: 20px;
  }

  .tstrip__right {
    gap: 6px;
  }
}

@container (max-width: 1120px) {
  .tstrip {
    gap: 4px;
  }

  .tstrip__sep {
    display: none;
  }

  .tstrip__pop-pulse {
    grid-template-columns: minmax(0, 1fr);
  }
}

/* 智脑并排时保留时段、链路结论和刷新入口，节点详情从链路按钮展开。 */
@container (max-width: 960px) {
  .tstrip__dots,
  .tstrip__chain-lbl,
  .tstrip:has(.tstrip__lock) .tstrip__clock {
    display: none;
  }

  .tstrip__kpis {
    gap: 8px;
    overflow-x: auto;
    scrollbar-width: thin;
  }

  .tstrip__chain-btn,
  .tstrip__pill {
    padding-inline: 4px;
    gap: 4px;
  }
}

@container (max-width: 759px) {
  .tstrip {
    height: auto;
    max-height: none;
    padding: 4px 8px;
    flex-wrap: wrap;
  }

}
</style>
