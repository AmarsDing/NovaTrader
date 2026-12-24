<script setup lang="ts">
/**
 * 今日链路（曜石 B3 + W1-T3）：数据 → 研判 → 信号 → 风控 → 执行 → 复盘 六个节点一条线，
 * 首屏回答「今天能不能做、卡在哪一环」。纯展示组件（禁引 store/router），节点取值由调用方按真状态给出，
 * 取不到写「—」并在 note 里说原因，不拿 0 顶替。
 * 同时支持 deck-main 与 nd-pane 容器查询断点，窄面板自动切两行三列。
 */
import NtTooltip from '@/ui/NtTooltip.vue'

export type ChainStatus = 'ok' | 'warn' | 'block' | 'idle'

export interface ChainNode {
  id: string
  /** 英文代号（小号大写，仪器感） */
  en: string
  /** 中文环节名 */
  cn: string
  /** 主读数；没有就是「—」 */
  metric: string
  /** 读数单位或口径，紧跟在读数后面 */
  unit?: string
  /** 一句话现状；提醒或阻断时写原因 */
  note: string
  status: ChainStatus
}

defineProps<{
  nodes: ChainNode[]
  /** 结论：阻断优先，没有阻断就是「可以交易」 */
  verdict: { tone: 'ok' | 'block'; label: string }
  /** 提醒条目（不阻断交易），悬停看全文 */
  warnings: string[]
  /** 阻断条目，悬停看全文 */
  blockers: string[]
  asOf: string
}>()

const emit = defineEmits<{ (e: 'select', id: string): void }>()

const STATUS_TEXT: Record<ChainStatus, string> = { ok: '正常', warn: '提醒', block: '阻断', idle: '未开始' }
</script>

<template>
  <section class="spine" aria-label="今日链路">
    <header class="spine__head">
      <h2 class="spine__title">今日链路</h2>
      <NtTooltip :text="blockers.length ? blockers.join('；') : '链路检查没有阻断项'" placement="bottom">
        <span class="tag" :class="verdict.tone === 'block' ? 'tag--block' : 'tag--ok'" tabindex="0">
          <i class="dot" aria-hidden="true" />{{ verdict.label }}
        </span>
      </NtTooltip>
      <NtTooltip v-if="warnings.length" :text="warnings.join('；')" placement="bottom">
        <span class="tag tag--warn" tabindex="0">{{ warnings.length }} 项提醒</span>
      </NtTooltip>
      <span class="spine__asof">截至 <span class="mono">{{ asOf || '—' }}</span></span>
    </header>

    <ol class="spine__nodes">
      <li v-for="(node, index) in nodes" :key="node.id" class="node" :class="`is-${node.status}`" :style="{ '--i': index }">
        <button
          type="button"
          class="node__btn"
          :aria-label="`${node.cn}：${node.metric}${node.unit ? ' ' + node.unit : ''}，${STATUS_TEXT[node.status]}，${node.note}`"
          @click="emit('select', node.id)"
        >
          <span class="node__rail" aria-hidden="true">
            <i class="node__dot" />
            <i v-if="index < nodes.length - 1" class="node__line" />
          </span>
          <span class="node__en">{{ node.en }}</span>
          <span class="node__cn">{{ node.cn }}</span>
          <span class="node__metric">
            <span class="mono">{{ node.metric }}</span>
            <small v-if="node.unit">{{ node.unit }}</small>
          </span>
          <span class="node__note">{{ node.note }}</span>
        </button>
      </li>
    </ol>
  </section>
</template>

<style scoped>
.spine {
  min-width: 0;
}

.spine__head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 24px;
}

.spine__title {
  margin: 0 4px 0 0;
  font-size: var(--nt-fs-panel);
  line-height: 20px;
  font-weight: 600;
  color: var(--nt-text-1);
}

.spine__asof {
  margin-left: auto;
  font-size: var(--nt-fs-caption);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.tag {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  gap: 4px;
  height: 20px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  cursor: default;
}

.tag:focus-visible {
  outline: none;
  box-shadow: 0 0 0 2px var(--nt-focus-ring);
}

.tag .dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: currentColor;
}

.tag--ok {
  color: var(--nt-success);
  background: var(--nt-success-soft);
}

.tag--block {
  color: var(--nt-danger);
  background: var(--nt-danger-soft);
}

.tag--warn {
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
}

.spine__nodes {
  margin: 12px 0 0;
  padding: 0;
  list-style: none;
  display: grid;
  grid-template-columns: repeat(6, minmax(0, 1fr));
}

.node {
  min-width: 0;
}

.node__btn {
  width: 100%;
  min-height: 0;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 0;
  padding: 4px 8px 6px 2px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: none;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background-color var(--nt-transition);
}

.node__btn:hover {
  background: var(--nt-bg-2);
}

.node__btn:focus-visible {
  outline: none;
  box-shadow: inset 0 0 0 2px var(--nt-focus-ring);
}

.node__rail {
  width: 100%;
  height: 12px;
  display: flex;
  align-items: center;
}

.node__dot {
  flex: none;
  width: 12px;
  height: 12px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-1);
  box-shadow: inset 0 0 0 2px var(--nt-success);
}

.node__line {
  position: relative;
  flex: 1;
  height: 1px;
  margin: 0 -12px 0 4px;
  overflow: hidden;
  background: var(--nt-border-2);
}

/* 正常与提醒的环节之间有一束流光，表示数据在往下走；减少动态 / 节能档由全局规则停掉 */
.is-ok .node__line::after,
.is-warn .node__line::after {
  content: '';
  position: absolute;
  inset: 0;
  background: linear-gradient(90deg, transparent, var(--nt-accent), transparent) no-repeat;
  background-size: 48px 1px;
  animation: spine-flow 3.2s linear infinite;
  animation-delay: calc(var(--i) * 0.4s);
}

@keyframes spine-flow {
  from {
    background-position: -48px 0;
  }
  to {
    background-position: 320px 0;
  }
}

:global(:root[data-motion='reduced']) .is-ok .node__line::after,
:global(:root[data-motion='reduced']) .is-warn .node__line::after,
:global(:root[data-visual-quality='eco']) .is-ok .node__line::after,
:global(:root[data-visual-quality='eco']) .is-warn .node__line::after {
  animation: none;
}

.is-warn .node__dot {
  box-shadow: inset 0 0 0 2px var(--nt-warn);
}

.is-block .node__dot {
  background: var(--nt-danger);
  box-shadow: inset 0 0 0 2px var(--nt-danger);
}

.is-idle .node__dot {
  box-shadow: inset 0 0 0 2px var(--nt-border-2);
}

.is-idle .node__line {
  background: repeating-linear-gradient(90deg, var(--nt-border-2) 0 4px, transparent 4px 8px);
}

.node__en {
  margin-top: 8px;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  line-height: 15px;
  letter-spacing: 0.06em;
  text-transform: uppercase;
  color: var(--nt-text-3);
}

.node__cn {
  font-size: var(--nt-fs-panel);
  line-height: 19px;
  font-weight: 500;
  color: var(--nt-text-1);
  transition: color var(--nt-transition);
}

.node__btn:hover .node__cn {
  color: var(--nt-accent);
}

.node__metric {
  margin-top: 4px;
  display: flex;
  align-items: baseline;
  gap: 4px;
  min-width: 0;
  white-space: nowrap;
}

.node__metric .mono {
  font-size: var(--nt-fs-num-lg);
  line-height: 24px;
  font-weight: 600;
  letter-spacing: -0.02em;
  color: var(--nt-text-1);
}

.node__metric small {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.node__note {
  margin-top: 4px;
  max-width: 100%;
  font-size: var(--nt-fs-caption);
  line-height: 16px;
  color: var(--nt-text-3);
  text-wrap: balance;
}

.is-warn .node__note {
  color: var(--nt-warn);
}

.is-block .node__note,
.is-block .node__metric .mono {
  color: var(--nt-danger);
}

.is-idle .node__cn,
.is-idle .node__metric .mono {
  color: var(--nt-text-3);
}

/* 窄容器（同时覆盖 deck-main 与 nd-pane）：两行三列 */
@container deck-main (max-width: 640px) {
  .spine__nodes {
    grid-template-columns: repeat(3, minmax(0, 1fr));
    row-gap: 20px;
  }

  .node:nth-child(3n) .node__line {
    visibility: hidden;
  }
}

@container nd-pane (max-width: 640px) {
  .spine__nodes {
    grid-template-columns: repeat(3, minmax(0, 1fr));
    row-gap: 20px;
  }

  .node:nth-child(3n) .node__line {
    visibility: hidden;
  }
}

@media (max-width: 879px) {
  .spine__nodes {
    grid-template-columns: repeat(3, minmax(0, 1fr));
    row-gap: 20px;
  }

  .node:nth-child(3n) .node__line {
    visibility: hidden;
  }
}
</style>
