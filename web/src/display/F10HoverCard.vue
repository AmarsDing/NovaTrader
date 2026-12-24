<script setup lang="ts">
/**
 * F10 悬浮卡（方案 §6.5，W2-TG 升级：首帧预定位防闪跳 + 捕获滚动/缩放即收 + 200ms 悬停桥 + 板块/价/监管微上下文）：
 * - 严格遵守 CLAUDE.md §6 纯展示边界：零 @/stores/*、@/router/*、@/workspace/*、@/api/* 运行时导入；
 * - 宿主以 props.rect（触发元素视口坐标）挂入；首帧绘制前即完成视口钳位坐标计算，绝不闪现 (8,8)；
 * - 捕获阶段 scroll 与 resize 自动关闭（卡内自身滚动除外），200ms 悬停桥容忍鼠标跨隙移动；
 * - 头部呈现 <NtBoardTag> 板块章、ST 风险章、实时报价与监管异动微上下文（均来自 props 或 shell-bridge）。
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import NtBoardTag from '@/display/NtBoardTag.vue'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import {
  getShellBridge,
  type HoverContextAnnouncement,
  type HoverContextPayload,
  type SymbolSummary,
} from '@/ui/shell-bridge'
import { statusOf } from '@/ui/status-map'
import { useOverlay } from '@/ui/useOverlay'
import { compactAmount, pnlClass, price } from '@/utils/format'
import { formatMinute } from '@/utils/time'

const props = withDefaults(
  defineProps<{
    /** 证券代码（裸六位或全码均可）。 */
    code: string
    /** 触发元素的视口坐标。 */
    rect: { x: number; y: number; width: number; height: number }
    /** 可选显式基本面摘要（优先于 shell-bridge）。 */
    summary?: SymbolSummary | null
    /** 可选显式悬浮上下文（公告 / 异动 / 行情，优先于 shell-bridge）。 */
    context?: HoverContextPayload | null
  }>(),
  { summary: null, context: null },
)

const emit = defineEmits<{
  (e: 'close'): void
  (e: 'enter'): void
  (e: 'select-announcement', item: HoverContextAnnouncement): void
}>()

const GAP = 8
const FALLBACK_W = 312
const FALLBACK_H = 228
const HOVER_BRIDGE_MS = 200
const MISS = '—'

const anchorRef = ref<HTMLElement | null>(null)
const card = ref<HTMLElement | null>(null)

function computeCoords(
  r: { x: number; y: number; width: number; height: number },
  w: number,
  h: number,
  win: Window | null,
): { x: number; y: number } {
  const vw = win?.innerWidth ?? 1280
  const vh = win?.innerHeight ?? 800
  const clampedX = Math.min(Math.max(GAP, r.x), Math.max(GAP, vw - w - GAP))
  const below = r.y + r.height + GAP
  const canFlip = below + h > vh - GAP && r.y - GAP - h >= GAP
  const rawY = canFlip ? r.y - GAP - h : below
  const clampedY = Math.min(Math.max(GAP, rawY), Math.max(GAP, vh - h - GAP))
  return { x: clampedX, y: clampedY }
}

const initialCoords = computeCoords(
  props.rect,
  FALLBACK_W,
  FALLBACK_H,
  typeof window !== 'undefined' ? window : null,
)
const x = ref(initialCoords.x)
const y = ref(initialCoords.y)

const teleportTarget = computed<HTMLElement | string>(() => anchorRef.value?.ownerDocument?.body ?? 'body')

const overlay = useOverlay(() => emit('close'))

function hostWindow(): Window | null {
  return anchorRef.value?.ownerDocument?.defaultView ?? (typeof window !== 'undefined' ? window : null)
}

function place() {
  const win = hostWindow()
  if (!win) return
  const w = card.value?.offsetWidth || FALLBACK_W
  const h = card.value?.offsetHeight || FALLBACK_H
  const coords = computeCoords(props.rect, w, h, win)
  x.value = coords.x
  y.value = coords.y
}

/* ---------- 身份 4 行（props.summary 优先，回退 shell-bridge.resolveSymbol） ---------- */

const basic = computed<SymbolSummary | undefined>(() => {
  if (props.summary) return props.summary
  return props.code ? getShellBridge().resolveSymbol?.(props.code) : undefined
})

const stEntry = computed(() => (basic.value?.isSt ? statusOf('security.st') : null))
const industryText = computed(() => basic.value?.industry || MISS)
const circMvText = computed(() => (basic.value?.circMv ? compactAmount(basic.value.circMv) : MISS))
const peText = computed(() =>
  basic.value?.peTtm != null && Number.isFinite(basic.value.peTtm) ? basic.value.peTtm.toFixed(1) : MISS,
)
const pbText = computed(() =>
  basic.value?.pb != null && Number.isFinite(basic.value.pb) ? basic.value.pb.toFixed(2) : MISS,
)

/* ---------- 最新公告 / 报价 / 监管异动微上下文 ---------- */

const fetchedContext = ref<HoverContextPayload | null>(null)
const phase = ref<'loading' | 'ready' | 'failed'>('ready')
let disposed = false

const effectiveContext = computed<HoverContextPayload | null>(() => props.context ?? fetchedContext.value)

const quoteLast = computed(() => {
  const v = effectiveContext.value?.quote?.last
  return v != null && Number.isFinite(v) && v > 0 ? v : null
})
const quotePctChg = computed(() => {
  const v = effectiveContext.value?.quote?.pctChg
  return v != null && Number.isFinite(v) ? v : null
})

const regRiskBadge = computed<{ label: string; tone: BadgeTone } | null>(() => {
  const rr = effectiveContext.value?.regRisk
  if (!rr?.status) return null
  if (rr.status === 'severe') return { label: '严重异动', tone: 'danger' }
  if (rr.status === 'abnormal') return { label: '已达异动', tone: 'danger' }
  if (rr.status === 'near') return { label: '接近异动', tone: 'warn' }
  if (rr.status === 'normal') return { label: '异动正常', tone: 'success' }
  return null
})

const news = computed<HoverContextAnnouncement[]>(() => {
  const list = effectiveContext.value?.announcements ?? []
  return list.filter((it) => !it.kind || it.kind === 'announcement').slice(0, 2)
})

async function load() {
  if (props.context) {
    phase.value = 'ready'
    return
  }
  const code = props.code
  if (!code) return
  const fetcher = getShellBridge().fetchSymbolHoverContext
  if (!fetcher) {
    fetchedContext.value = null
    phase.value = 'ready'
    return
  }
  phase.value = 'loading'
  try {
    const payload = await fetcher(code)
    if (disposed || code !== props.code) return
    fetchedContext.value = payload
    phase.value = 'ready'
    await nextTick()
    place()
  } catch {
    if (disposed || code !== props.code) return
    phase.value = 'failed'
  }
}

function openAnnouncement(item: HoverContextAnnouncement) {
  emit('select-announcement', item)
  if (item.url) {
    const win = hostWindow() ?? window
    win.open(item.url, '_blank', 'noopener')
    return
  }
  getShellBridge().openPanel?.('intel', { symbol: props.code || undefined, highlight: item.id || undefined })
  emit('close')
}

/* ---------- 200ms 悬停桥与捕获阶段滚动/缩放即收 ---------- */

let leaveTimer: ReturnType<typeof setTimeout> | null = null
let boundWin: Window | null = null

function onPointerEnter() {
  if (leaveTimer) {
    clearTimeout(leaveTimer)
    leaveTimer = null
  }
  emit('enter')
}

function onPointerLeave() {
  if (leaveTimer) clearTimeout(leaveTimer)
  leaveTimer = setTimeout(() => emit('close'), HOVER_BRIDGE_MS)
}

function onViewportScroll(ev: Event) {
  const target = ev.target
  if (card.value && target instanceof Node && card.value.contains(target)) {
    return
  }
  emit('close')
}

function onViewportResize() {
  emit('close')
}

onMounted(async () => {
  // 首帧绘制前先以同步预定位放置，再于 nextTick 以真实尺寸精校
  place()
  overlay.open({ ownerDocument: anchorRef.value?.ownerDocument ?? null })
  boundWin = hostWindow()
  if (boundWin) {
    boundWin.addEventListener('scroll', onViewportScroll, true)
    boundWin.addEventListener('resize', onViewportResize)
  }
  await nextTick()
  place()
  void load()
})

watch(
  () => [props.rect.x, props.rect.y, props.rect.width, props.rect.height],
  () => {
    place()
    void nextTick(place)
  },
)

watch(
  () => [props.code, props.context],
  () => void load(),
)

onBeforeUnmount(() => {
  disposed = true
  if (leaveTimer) clearTimeout(leaveTimer)
  if (boundWin) {
    boundWin.removeEventListener('scroll', onViewportScroll, true)
    boundWin.removeEventListener('resize', onViewportResize)
    boundWin = null
  }
  overlay.close()
})
</script>

<template>
  <span ref="anchorRef" class="f10-hover-anchor" aria-hidden="true" />
  <Teleport :to="teleportTarget">
    <div
      v-if="overlay.visible.value"
      ref="card"
      class="f10-hover"
      role="dialog"
      aria-label="证券速览"
      :style="{ left: `${x}px`, top: `${y}px`, zIndex: overlay.zIndex.value }"
      @pointerenter="onPointerEnter"
      @pointerleave="onPointerLeave"
    >
      <header class="f10-hover__head">
        <div class="f10-hover__title">
          <SymbolName :code="code" :name="basic?.name" mode="inline" :clickable="false" />
          <NtBoardTag :code="code" />
          <NtBadge v-if="stEntry" :tone="stEntry.tone">{{ stEntry.text }}</NtBadge>
        </div>
        <div v-if="quoteLast !== null || regRiskBadge" class="f10-hover__micro">
          <span v-if="quoteLast !== null" class="f10-hover__px mono" :class="pnlClass(quotePctChg)">
            {{ price(quoteLast, code) }}
            <template v-if="quotePctChg !== null">
              {{ quotePctChg > 0 ? '+' : '' }}{{ quotePctChg.toFixed(2) }}%
            </template>
          </span>
          <NtBadge v-if="regRiskBadge" :tone="regRiskBadge.tone">{{ regRiskBadge.label }}</NtBadge>
        </div>
      </header>

      <dl class="f10-hover__rows">
        <div>
          <dt>行业</dt>
          <dd :class="{ miss: industryText === MISS }">{{ industryText }}</dd>
        </div>
        <div>
          <dt>流通市值</dt>
          <dd :class="{ miss: circMvText === MISS }">{{ circMvText }}</dd>
        </div>
        <div>
          <dt>PE(TTM)</dt>
          <dd :class="{ miss: peText === MISS }">{{ peText }}</dd>
        </div>
        <div>
          <dt>PB</dt>
          <dd :class="{ miss: pbText === MISS }">{{ pbText }}</dd>
        </div>
      </dl>

      <section class="f10-hover__news">
        <p v-if="phase === 'loading'" class="f10-hover__hint">加载中…</p>
        <p v-else-if="phase === 'failed'" class="f10-hover__hint">未返回</p>
        <p v-else-if="!news.length" class="f10-hover__hint">暂无公告。</p>
        <ul v-else>
          <li v-for="item in news" :key="item.id || (item.time || '') + item.title">
            <button type="button" class="f10-hover__row" @click="openAnnouncement(item)">
              <b class="time">{{ formatMinute(item.time) || MISS }}</b>
              <span class="title">{{ item.title }}</span>
              <NtBadge v-if="item.source" tone="neutral">{{ item.source }}</NtBadge>
            </button>
          </li>
        </ul>
      </section>
    </div>
  </Teleport>
</template>

<style scoped>
.f10-hover-anchor {
  display: none;
}

.f10-hover {
  position: fixed;
  display: flex;
  flex-direction: column;
  gap: 10px;
  width: 312px;
  max-width: calc(100vw - 16px);
  max-height: calc(100vh - 16px);
  overflow: auto;
  padding: 12px;
  background: var(--nt-overlay-bg);
  border: 1px solid var(--nt-overlay-border);
  border-radius: var(--nt-radius-m);
  box-shadow: var(--nt-edge-light), var(--nt-shadow-depth);
  -webkit-backdrop-filter: var(--nt-overlay-filter);
  backdrop-filter: var(--nt-overlay-filter);
}

.f10-hover__head {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-body);
}

.f10-hover__title {
  display: flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  flex-wrap: wrap;
}

.f10-hover__micro {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.f10-hover__px {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.f10-hover__px.up {
  color: var(--nt-up);
}

.f10-hover__px.down {
  color: var(--nt-down);
}

.f10-hover__rows {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: 8px 12px;
  margin: 0;
}

.f10-hover__rows > div {
  min-width: 0;
}

.f10-hover__rows dt {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.f10-hover__rows dd {
  margin: 2px 0 0;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-body);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.f10-hover__rows dd.miss {
  color: var(--nt-text-3);
}

.f10-hover__news {
  padding-top: 8px;
  border-top: 1px solid var(--nt-border-1);
}

.f10-hover__hint {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.f10-hover__news ul {
  display: flex;
  flex-direction: column;
  gap: 4px;
  list-style: none;
  margin: 0;
  padding: 0;
}

.f10-hover__row {
  display: flex;
  align-items: baseline;
  gap: 8px;
  width: 100%;
  min-height: 0;
  padding: 4px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.f10-hover__row:hover {
  background: var(--nt-accent-soft);
}

.f10-hover__row .time {
  flex: none;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 400;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.f10-hover__row .title {
  flex: 1;
  min-width: 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
