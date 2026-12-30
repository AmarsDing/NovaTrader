<script setup lang="ts">
/**
 * 实时进度圆点条 + 4 枚等宽遥测微芯片（曜石 Obsidian）：
 * - 空闲待命态同样常驻展示多智能体管线轨道（7路分析师 → 多空辩论 → Dexter验真 → 综合裁决）与 4 枚遥测芯片；
 * - 0px 位移预留阶段胶囊（固定边宽、高度与字重，切换状态零抖动）；
 * - 支持 is-paused（已暂停）与 is-aborted（已中止）语义色阶；
 * - 耗时与 Tokens 芯片悬停展示 prompt/completion 拆解与分阶段 stageLatencyMs 明细；
 * - 严守「没取到 ≠ 0」：null 值显示 NtMissing（—），绝不伪造 0。
 */
import { computed } from 'vue'
import type { SseTokenTelemetry } from '@/api/sse-client'
import NtMissing from '@/ui/NtMissing.vue'
import NtTooltip from '@/ui/NtTooltip.vue'
import { formatElapsedMs, formatTokenCount, stageLabelCn, type PipelineStageItem } from './types'

const props = withDefaults(
  defineProps<{
    stages: PipelineStageItem[]
    telemetry: SseTokenTelemetry
    streaming?: boolean
    idle?: boolean
    runStatus?: 'idle' | 'running' | 'paused' | 'done' | 'aborted' | 'failed'
  }>(),
  {
    streaming: false,
    idle: false,
    runStatus: undefined,
  },
)

const isPaused = computed(() => props.runStatus === 'paused')
const isAborted = computed(() => props.runStatus === 'aborted')

const elapsedText = computed(() => formatElapsedMs(props.telemetry.elapsedMs))
const tokenText = computed(() => formatTokenCount(props.telemetry.totalTokens))

const statusTagText = computed<string | null>(() => {
  if (isPaused.value) return '已暂停'
  if (isAborted.value) return '本地已中止'
  if (props.idle) return '待命'
  return null
})

const tokenDetailTooltip = computed(() => {
  const prompt = formatTokenCount(props.telemetry.promptTokens) ?? '—'
  const completion = formatTokenCount(props.telemetry.completionTokens) ?? '—'
  const total = tokenText.value ?? '—'
  return `输入 ${prompt} · 输出 ${completion} · 合计 ${total}`
})

const latencyDetailTooltip = computed(() => {
  const entries = Object.entries(props.telemetry.stageLatencyMs ?? {})
    .map(([k, v]) => {
      const fmt = formatElapsedMs(v)
      return fmt ? `${stageLabelCn(k)} ${fmt}` : null
    })
    .filter((v): v is string => v !== null)
  if (!entries.length) {
    return elapsedText.value ? `总耗时 ${elapsedText.value}` : '暂无分阶段耗时'
  }
  return entries.join(' · ')
})

function stageTooltip(stage: PipelineStageItem): string {
  const parts = [stage.label]
  const map: Record<string, string> = {
    pending: props.idle ? '待命就绪' : '待执行',
    running: isAborted.value ? '停止前执行中' : '执行中',
    done: '已完成',
    degraded: '降级完成',
    failed: '失败',
    skipped: '已复用检查点',
  }
  parts.push(map[stage.status] || stage.status)
  if (stage.elapsedMs !== null) {
    const t = formatElapsedMs(stage.elapsedMs)
    if (t) parts.push(t)
  }
  if (stage.tool) parts.push(stage.tool)
  if (stage.detail) parts.push(stage.detail)
  return parts.join(' · ')
}
</script>

<template>
  <section
    class="telemetry-strip"
    :class="{
      'is-idle': idle,
      'is-streaming': streaming,
      'is-paused': isPaused,
      'is-aborted': isAborted,
    }"
    aria-label="研判实时进度与遥测"
    aria-live="polite"
  >
    <div v-if="stages.length" class="stage-row">
      <ol class="stage-track" aria-label="管线阶段进度">
        <li v-for="(stage, idx) in stages" :key="stage.id" class="stage-node">
          <NtTooltip :text="stageTooltip(stage)" placement="bottom">
            <span
              class="stage-pill"
              :class="[`stage-pill--${stage.status}`, { 'is-ready': idle && stage.status === 'pending' }]"
            >
              <span
                class="stage-dot"
                :class="[`stage-dot--${stage.status}`, { 'is-ready': idle && stage.status === 'pending' }]"
                aria-hidden="true"
              />
              <span class="stage-label">{{ stage.label }}</span>
            </span>
          </NtTooltip>
          <span
            v-if="idx < stages.length - 1"
            class="stage-connector"
            :class="{ 'is-done': stage.status === 'done' || stage.status === 'skipped' }"
            aria-hidden="true"
          />
        </li>
      </ol>
      <span
        v-if="statusTagText"
        class="ready-tag mono"
        :class="{ 'is-paused': isPaused, 'is-aborted': isAborted }"
        title="多智能体 SSE 通道状态"
      >
        {{ statusTagText }}
      </span>
    </div>

    <div class="telemetry-chips" aria-label="调用遥测">
      <div class="t-chip">
        <span class="t-chip__label">LLM调用</span>
        <span v-if="telemetry.llmCalls !== null" class="t-chip__val mono">{{ telemetry.llmCalls }}</span>
        <NtMissing v-else label="—" />
      </div>
      <div class="t-chip">
        <span class="t-chip__label">工具调用</span>
        <span v-if="telemetry.toolCalls !== null" class="t-chip__val mono">{{ telemetry.toolCalls }}</span>
        <NtMissing v-else label="—" />
      </div>
      <NtTooltip :text="latencyDetailTooltip" placement="bottom">
        <div class="t-chip" :title="latencyDetailTooltip">
          <span class="t-chip__label">耗时</span>
          <span v-if="elapsedText !== null" class="t-chip__val mono" :class="{ 'is-live': streaming }">{{ elapsedText }}</span>
          <NtMissing v-else label="—" />
        </div>
      </NtTooltip>
      <NtTooltip :text="tokenDetailTooltip" placement="bottom">
        <div class="t-chip" :title="tokenDetailTooltip">
          <span class="t-chip__label">Tokens</span>
          <span v-if="tokenText !== null" class="t-chip__val mono">{{ tokenText }}</span>
          <NtMissing v-else label="—" />
        </div>
      </NtTooltip>
    </div>
  </section>
</template>

<style scoped>
.telemetry-strip {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.telemetry-strip.is-streaming {
  border-color: var(--nt-ai-border);
}

.telemetry-strip.is-paused {
  border-color: color-mix(in srgb, var(--nt-warn) 55%, var(--nt-border-1));
  background: color-mix(in srgb, var(--nt-warn) 4%, var(--nt-data-bg));
}

.telemetry-strip.is-aborted {
  border-color: color-mix(in srgb, var(--nt-danger) 42%, var(--nt-border-1));
  background: color-mix(in srgb, var(--nt-danger) 3%, var(--nt-data-bg));
}

.stage-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
  min-height: 24px;
}

.stage-track {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px;
  margin: 0;
  padding: 0;
  list-style: none;
  min-width: 0;
  flex: 1 1 auto;
}

.stage-node {
  display: inline-flex;
  align-items: center;
  flex-shrink: 0;
  gap: 2px;
}

/* 0px 位移预留：固定高度、透明 1px 边框与恒定字重，状态变化零重排 */
.stage-pill {
  box-sizing: border-box;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 22px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid transparent;
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  line-height: 1;
  color: var(--nt-text-3);
  background: transparent;
  white-space: nowrap;
}

.stage-pill.is-ready {
  color: var(--nt-text-2);
}

.stage-pill--running {
  color: var(--nt-ai);
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
}

.stage-pill--done,
.stage-pill--skipped {
  color: var(--nt-text-2);
}

.stage-pill--degraded {
  color: var(--nt-warn);
  border-color: color-mix(in srgb, var(--nt-warn) 38%, transparent);
  background: var(--nt-warn-soft);
}

.stage-pill--failed {
  color: var(--nt-danger);
  border-color: color-mix(in srgb, var(--nt-danger) 42%, transparent);
  background: var(--nt-danger-soft);
}

.stage-dot {
  box-sizing: border-box;
  width: 7px;
  height: 7px;
  border-radius: var(--nt-radius-pill);
  flex-shrink: 0;
  background: var(--nt-border-2);
}

.stage-dot.is-ready {
  background: color-mix(in srgb, var(--nt-ai) 38%, var(--nt-bg-3));
  box-shadow: 0 0 0 1px color-mix(in srgb, var(--nt-ai) 32%, transparent);
}

.stage-dot--done,
.stage-dot--skipped {
  background: var(--nt-success);
}

.stage-dot--running {
  background: var(--nt-ai);
  animation: nt-ai-pulse 1.3s ease-in-out infinite;
}

.stage-dot--degraded {
  background: var(--nt-warn);
}

.stage-dot--failed {
  background: var(--nt-danger);
}

.stage-connector {
  width: 10px;
  height: 1px;
  background: var(--nt-border-1);
  flex-shrink: 0;
}

.stage-connector.is-done {
  background: color-mix(in srgb, var(--nt-success) 55%, var(--nt-border-1));
}

.stage-label {
  white-space: nowrap;
}

@container (max-width: 375px) {
  .stage-track {
    display: grid;
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .stage-node { justify-content: space-between; }
  .stage-node:nth-child(even) .stage-connector { display: none; }
}

.is-aborted .stage-dot--running,
.is-paused .stage-dot--running {
  animation: none;
  background: var(--nt-border-2);
}

.ready-tag {
  flex-shrink: 0;
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  line-height: 1.4;
  white-space: nowrap;
}

.ready-tag.is-paused {
  border-color: color-mix(in srgb, var(--nt-warn) 48%, transparent);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.ready-tag.is-aborted {
  border-color: color-mix(in srgb, var(--nt-danger) 42%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.telemetry-chips {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 6px;
}

@container (max-width: 359px) {
  .telemetry-chips {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.t-chip {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 4px;
  padding: 4px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  min-width: 0;
}

.t-chip__label {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.t-chip__val {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.t-chip__val.is-live {
  color: var(--nt-ai);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@keyframes nt-ai-pulse {
  0%,
  100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: 0.42;
    transform: scale(0.84);
  }
}

:global(:root[data-motion='reduced']) .stage-dot--running,
:global(:root[data-visual-quality='eco']) .stage-dot--running {
  animation: none;
}
</style>
