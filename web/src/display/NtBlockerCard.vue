<script setup lang="ts">
// NtBlockerCard：闸门就绪引导卡（W3b；UI 宪法 R-UI-30/36）。
// 只展示与发导航意图：deeplink 原样 emit 给接线面板，本件不碰 router/store（组件三层纪律）。
// 「没取到≠0」：state=unknown 显「未证实」暗点，不显绿；progress 缺省不画条。
// GATE_LABEL/GATE_STATE_LABEL 册唯一出处在 utils/gate-labels.ts（W3c 归一，勿回抄本地）。
import { GATE_LABEL, GATE_STATE_LABEL } from '@/utils/gate-labels'
export interface BlockerItem {
  gate: string
  state: 'ok' | 'warn' | 'down' | 'unknown'
  severity?: 'danger' | 'warn'
  why?: string
  deeplink?: string
  progress?: { done: number; total: number }
}

const props = withDefaults(
  defineProps<{
    ready: boolean
    blockers: BlockerItem[]
    asOf?: string
    title?: string
  }>(),
  { asOf: '', title: '就绪检查' },
)

const emit = defineEmits<{ (e: 'navigate', deeplink: string): void }>()

function labelOf(gate: string): string {
  return GATE_LABEL[gate] || gate
}

function stateLabel(b: BlockerItem): string {
  return GATE_STATE_LABEL[b.state] || b.state
}

/** 进度百分比；total 缺失或非正时不画条（缺数不伪造 0%）。 */
function pctOf(b: BlockerItem): number | null {
  const p = b.progress
  if (!p || !(p.total > 0)) return null
  return Math.max(0, Math.min(100, Math.round((p.done / p.total) * 100)))
}
</script>

<template>
  <section class="nt-blocker">
    <header class="nt-blocker__head">
      <span class="nt-blocker__dot" :class="props.ready ? 'is-ok' : 'is-bad'" />
      <h3 class="nt-blocker__title">{{ props.title }}</h3>
      <span v-if="props.ready" class="nt-blocker__state is-ok">全部就绪</span>
      <span v-else class="nt-blocker__state is-bad">{{ props.blockers.length }} 项待处理</span>
      <span v-if="props.asOf" class="nt-blocker__asof">{{ props.asOf }}</span>
    </header>

    <ul v-if="!props.ready && props.blockers.length" class="nt-blocker__list">
      <li
        v-for="b in props.blockers"
        :key="b.gate"
        class="nt-blocker__row"
        :class="b.severity === 'danger' ? 'is-danger' : 'is-warn'"
        :data-state="b.state"
      >
        <div class="nt-blocker__line">
          <span class="nt-blocker__dot" :class="`is-${b.state}`" />
          <span class="nt-blocker__gate">{{ labelOf(b.gate) }}</span>
          <span class="nt-blocker__tag">{{ stateLabel(b) }}</span>
          <button
            v-if="b.deeplink"
            type="button"
            class="nt-blocker__go"
            :data-deeplink="b.deeplink"
            @click="emit('navigate', b.deeplink!)"
          >
            去处理
          </button>
        </div>
        <p v-if="b.why" class="nt-blocker__why">{{ b.why }}</p>
        <div v-if="pctOf(b) !== null" class="nt-blocker__progress">
          <div class="nt-blocker__bar"><i :style="{ width: pctOf(b) + '%' }" /></div>
          <span class="nt-blocker__count">{{ b.progress!.done }}/{{ b.progress!.total }}</span>
        </div>
      </li>
    </ul>

    <p v-else-if="!props.ready" class="nt-blocker__empty">就绪检查未返回明细（上游无响应）</p>
    <slot v-else />
  </section>
</template>

<style scoped>
.nt-blocker {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 12px;
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.nt-blocker__head {
  display: flex;
  align-items: center;
  gap: 8px;
}

.nt-blocker__title {
  margin: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.nt-blocker__state {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.nt-blocker__asof {
  margin-left: auto;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.nt-blocker__list {
  display: flex;
  flex-direction: column;
  gap: 8px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.nt-blocker__row {
  padding: 8px 8px;
  background: var(--nt-bg-2, var(--nt-bg-1));
  border: 1px solid var(--nt-border-1);
  border-left-width: 2px;
  border-radius: var(--nt-radius-s);
}

.nt-blocker__row.is-danger {
  border-left-color: var(--nt-danger);
}

.nt-blocker__row.is-warn {
  border-left-color: var(--nt-warn);
}

.nt-blocker__line {
  display: flex;
  align-items: center;
  gap: 8px;
}

.nt-blocker__dot {
  flex: none;
  width: 7px;
  height: 7px;
  border-radius: 50%;
  background: var(--nt-text-3);
}

.nt-blocker__dot.is-ok {
  background: var(--nt-accent);
}

.nt-blocker__dot.is-warn {
  background: var(--nt-warn);
}

.nt-blocker__dot.is-down {
  background: var(--nt-danger);
}

.nt-blocker__dot.is-unknown {
  background: var(--nt-text-3);
}

.nt-blocker__gate {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.nt-blocker__tag {
  font-size: var(--nt-fs-micro);
  padding: 0 4px;
  border: 1px solid var(--nt-border-2, var(--nt-border-1));
  border-radius: var(--nt-radius-s);
  color: var(--nt-text-2);
}

/* 次操作：颜色走按钮令牌（Aether 冰青柔底 / 曜石中性底），见 theme/skin-obsidian.css */
.nt-blocker__go {
  margin-left: auto;
  padding: 2px 8px;
  font-size: var(--nt-fs-micro);
  font-weight: var(--nt-btn-weight, 600);
  color: var(--nt-btn-fg);
  background: var(--nt-btn-bg);
  border: 1px solid var(--nt-btn-border);
  border-radius: var(--nt-ctl-radius, var(--nt-radius-s));
  white-space: nowrap;
  cursor: pointer;
}

.nt-blocker__go:hover {
  background: var(--nt-btn-bg-hover);
  border-color: var(--nt-btn-border-hover);
}

.nt-blocker__why {
  margin: 4px 0 0 16px;
  font-size: var(--nt-fs-micro);
  line-height: 1.5;
  color: var(--nt-text-2);
}

.nt-blocker__progress {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 8px 0 0 16px;
}

.nt-blocker__bar {
  flex: 1;
  height: 4px;
  background: var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
}

.nt-blocker__bar > i {
  display: block;
  height: 100%;
  background: var(--nt-warn);
}

.nt-blocker__count {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.nt-blocker__empty {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.is-ok {
  color: var(--nt-accent);
}

.is-bad {
  color: var(--nt-danger);
}
</style>
