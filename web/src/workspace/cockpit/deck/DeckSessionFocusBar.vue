<script lang="ts">
export type DeckFocusSession = 'pre' | 'auction' | 'intraday' | 'post'

export interface SessionFocusItem {
  id: DeckFocusSession
  label: string
  window: string
  focusHint: string
}

export const DECK_SESSIONS: readonly SessionFocusItem[] = [
  { id: 'pre', label: '盘前态势', window: '08:15–09:15', focusHint: '高亮今日链路与智脑晨报，完成盘前排雷与计划核对' },
  { id: 'auction', label: '集合竞价', window: '09:15–09:30', focusHint: '高亮竞价雷达与盘面温度，盯紧昨板溢价与抢筹方向' },
  { id: 'intraday', label: '盘中实战', window: '09:30–15:00', focusHint: '高亮主线异动、信号队列与随行执行/证据舱' },
  { id: 'post', label: '盘后复盘', window: '15:00–24:00', focusHint: '高亮收盘清点、智脑简报与复盘入口' },
] as const
</script>

<script setup lang="ts">
/**
 * @deprecated V1 独立四时段焦点条已被 `DeckTelemetryStrip.vue` 内联承载。
 * 保留组件与 `DeckFocusSession` / `DECK_SESSIONS` 导出以维持既有单测与类型引用 100% 兼容。
 *
 * 作战航道 · 四时段动态焦点条（曜石 Obsidian）：
 * - 盘前态势（<09:15）→ 集合竞价（09:15–09:30）→ 盘中实战（09:30–15:00）→ 盘后复盘（≥15:00）
 * - 默认随服务端上海时钟自动判定当前时段，并柔和高亮对应核心卡片（绝不隐藏任何其他区块）；
 * - 支持手动点选任一时段焦点快速定位，点击「自动」回到时钟跟随。
 */
import { computed } from 'vue'
import NtHint from '@/ui/NtHint.vue'
import { clock } from '@/utils/format'
import { sessionOf, SESSION_TEXT, shanghaiParts } from '@/utils/time'

const props = defineProps<{
  nowMs: number
  /** 用户手动指定的时段；空串表示按服务器时钟自动跟随。 */
  override: DeckFocusSession | ''
  asOf?: string
}>()

const emit = defineEmits<{
  (e: 'update:override', value: DeckFocusSession | ''): void
  (e: 'jump-focus', session: DeckFocusSession): void
}>()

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
    return
  }
  emit('update:override', id)
  emit('jump-focus', id)
}
</script>

<template>
  <div class="sf-bar" role="region" aria-label="四时段作战焦点">
    <div class="sf-bar__left">
      <span class="sf-bar__tag">作战焦点</span>
      <div class="sf-pills" role="tablist" aria-label="全天候四时段">
        <button
          v-for="item in DECK_SESSIONS"
          :key="item.id"
          type="button"
          role="tab"
          class="sf-pill"
          :class="{
            'is-active': activeSession === item.id,
            'is-live': autoSession === item.id,
          }"
          :aria-selected="activeSession === item.id"
          :title="`${item.label}（${item.window}）：${item.focusHint}`"
          @click="pickSession(item.id)"
        >
          <i v-if="autoSession === item.id" class="sf-pill__dot" aria-hidden="true" />
          <span>{{ item.label }}</span>
          <span class="sf-pill__win mono">{{ item.window }}</span>
        </button>
      </div>
      <button
        v-if="override"
        type="button"
        class="sf-reset"
        title="恢复按服务器时间自动高亮当前时段"
        @click="emit('update:override', '')"
      >
        自动跟随
      </button>
      <NtHint text="按 A 股全天候四时段柔和聚焦对应核心卡片，绝不隐藏任何其他区块；点击任意时段可手动切换聚焦并快速定位。" />
    </div>

    <div class="sf-bar__right mono">
      <span class="sf-clock">{{ SESSION_TEXT[marketSession] }} · {{ clock(nowMs) || '—' }}</span>
      <span v-if="asOf" class="sf-sync">同步 {{ asOf }}</span>
    </div>
  </div>
</template>

<style scoped>
.sf-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  min-height: 36px;
  padding: 4px var(--nt-gutter, 20px);
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-bg-1);
  flex-wrap: nowrap;
}

.sf-bar__left {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  overflow-x: auto;
  flex-wrap: nowrap;
}

.sf-bar__tag {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
  white-space: nowrap;
  flex-shrink: 0;
}

.sf-pills {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  box-shadow: inset 0 0 0 1px var(--nt-border-0);
  flex-shrink: 0;
}

.sf-pill {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  height: 24px;
  padding: 0 10px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    color var(--nt-transition);
}

.sf-pill:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.sf-pill.is-active {
  color: var(--nt-text-0);
  background: var(--nt-bg-3);
  box-shadow: inset 0 -2px 0 var(--nt-accent);
}

.sf-pill:focus-visible,
.sf-reset:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.sf-pill__dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
  flex-shrink: 0;
}

.sf-pill__win {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.sf-pill.is-active .sf-pill__win {
  color: var(--nt-text-2);
}

.sf-reset {
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-accent);
  font: inherit;
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.sf-reset:hover {
  background: var(--nt-accent-soft);
}

.sf-bar__right {
  display: inline-flex;
  align-items: center;
  gap: 12px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  flex-shrink: 0;
}

.sf-clock {
  color: var(--nt-text-2);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 1120px) {
  .sf-pill__win {
    display: none;
  }
}
</style>
