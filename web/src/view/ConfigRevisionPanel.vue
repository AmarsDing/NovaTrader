<script setup lang="ts">
import { computed, type PropType } from 'vue'
import type { ConfigChange, ConfigPreview, ConfigSnapshot } from '@/api/config'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'

// 运行式 props：dirty 必须保住 undefined 哨兵（type-only 的 Boolean 缺省会被 Vue 铸成 false，
// MonitorView 等不传 dirty 的挂点会误亮条带）；其余 prop 行为与原 type-only 声明一致。
const props = defineProps({
  snapshot: { type: Object as PropType<ConfigSnapshot | null>, default: null },
  preview: { type: Object as PropType<ConfigPreview | null>, default: null },
  compact: { type: Boolean, default: false },
  dirty: { type: Boolean as PropType<boolean | undefined>, default: undefined },
})

defineEmits<{
  refresh: []
  rollback: [revision: number]
  cancelPreview: []
  discardDraft: []
}>()

function status(st: string): string {
  return ({ applied: '已安装到运行态', cache_loaded: '配置缓存已加载', failed: '加载失败' } as Record<string, string>)[st] || '状态未登记'
}

/** 严守密文不回显红线：c.secret === true 时前后值严格掩码为 '•••'，绝不渲染原始密文。 */
function diffBefore(c: ConfigChange): string {
  if (c.secret === true) return '•••'
  return c.before || '默认/未设置'
}

function diffAfter(c: ConfigChange): string {
  if (c.secret === true) return '•••'
  return c.after || '恢复默认'
}

// 生效三态（§9.2）：dirty 未传入（MonitorView 挂点不传）整条带不渲染。
type TripleStage = 'editing' | 'pending' | 'running'

const hasPending = computed(() => {
  const s = props.snapshot
  if (!s) return false
  if (!s.targetServices || s.targetServices.length === 0) return s.receipts.length === 0
  return s.targetServices.some(
    (svc) => !s.receipts.some((r) => r.service === svc && r.revision === s.revision && r.status !== 'failed'),
  )
})

const currentStage = computed<TripleStage | ''>(() => {
  if (props.dirty === undefined) return ''
  if (props.dirty) return 'editing'
  return hasPending.value ? 'pending' : 'running'
})

const savedVersionText = computed(() => (props.snapshot != null ? ` v${props.snapshot.revision}` : ''))
const runningVersionText = computed(() => (!hasPending.value && props.snapshot != null ? ` v${props.snapshot.revision}` : ''))

const receiptSummaryText = computed(() => {
  const s = props.snapshot
  if (!s) return '—'
  if (s.targetServices?.length) {
    const ok = s.targetServices.filter((svc) =>
      s.receipts.some((r) => r.service === svc && r.revision === s.revision && r.status !== 'failed'),
    ).length
    return `${ok}/${s.targetServices.length}`
  }
  return String(s.receipts.length)
})

const stageClass = (stage: TripleStage) => ({
  [`stage--${stage}`]: true,
  'stage--current': currentStage.value === stage,
})
</script>

<template>
  <section class="revision-panel" aria-label="配置版本和服务加载回执">
    <header class="rev-head">
      <div class="rev-head__left">
        <strong>保存版本 {{ snapshot ? `#${snapshot.revision}` : '未知' }}</strong>
        <NtHint text="保存后需等待目标服务回执。缓存加载不代表外部接口已连通；时间为最后观测，离线实例不会伪报成功。" />
      </div>
      <div class="rev-head__actions">
        <NtButton v-if="preview" size="sm" variant="ghost" @click="$emit('cancelPreview')">取消预览</NtButton>
        <NtButton v-if="dirty === true" size="sm" variant="quiet" @click="$emit('discardDraft')">放弃草稿</NtButton>
        <NtButton size="sm" variant="quiet" @click="$emit('refresh')">刷新回执</NtButton>
      </div>
    </header>

    <!-- 生效三态条带（§9.2）：dirty 未传入（MonitorView 挂点）整条不渲染；当前档高亮，其余淡化。 -->
    <div v-if="dirty !== undefined" class="triple" aria-label="生效三态">
      <span class="stage" :class="stageClass('editing')">编辑中</span>
      <span class="triple__sep" aria-hidden="true">→</span>
      <span class="stage" :class="stageClass('pending')">已保存待生效{{ savedVersionText }}</span>
      <span class="triple__sep" aria-hidden="true">→</span>
      <span class="stage" :class="stageClass('running')">运行生效{{ runningVersionText }}</span>
    </div>

    <p v-if="snapshot?.receiptError" class="warn">{{ snapshot.receiptError }}</p>
    <p v-if="!snapshot?.receipts.length" class="rev-empty">尚未观测到服务加载回执。</p>

    <details v-if="snapshot?.targetServices?.length || snapshot?.receipts.length" class="receipt-fold">
      <summary>服务加载回执明细（{{ receiptSummaryText }} 已达当前版）</summary>
      <p v-for="service in snapshot?.targetServices || []" :key="service">
        {{ service }}：{{
          snapshot?.receipts.some((r) => r.service === service && r.revision === snapshot?.revision && r.status !== 'failed')
            ? '已有当前版本回执，详见实例和观测时间'
            : '当前版本尚无成功加载回执'
        }}
      </p>
      <div v-for="r in snapshot?.receipts || []" :key="`${r.service}:${r.instance}:${r.scope}`" class="receipt">
        <strong>{{ r.service }} · {{ r.scope }}</strong>
        <span>#{{ r.revision }} · {{ status(r.status) }}{{ r.revision !== snapshot?.revision ? ' · 落后于保存版本' : '' }}</span>
        <small>{{ r.observedAt }} · 实例 {{ r.instance.slice(0, 8) }} · {{ r.detail }}</small>
      </div>
    </details>

    <details v-if="snapshot?.history.length && !compact" class="history-fold">
      <summary>
        历史版本与回滚（{{ snapshot.history.length }} 版）
        <NtHint text="恢复会创建新版本，不改写历史版本。" />
      </summary>
      <div
        v-for="v in snapshot.history"
        :key="v.revision"
        class="history"
        :class="{ 'history--active': v.active }"
        :data-active="v.active ? 'true' : 'false'"
      >
        <div class="history__meta">
          <span class="nd-mono">#{{ v.revision }}</span>
          <span class="t2">{{ v.createdAt || '—' }}</span>
          <NtBadge v-if="v.active" tone="accent" dot>当前生效</NtBadge>
        </div>
        <NtButton
          v-if="!v.active && v.revision !== snapshot.revision"
          size="sm"
          variant="ghost"
          @click="$emit('rollback', v.revision)"
        >
          预览恢复
        </NtButton>
      </div>
    </details>

    <div v-if="preview" class="preview" aria-label="配置影响预览">
      <div class="preview__head">
        <strong>变更对比 · 基于 #{{ preview.baseRevision }} · {{ preview.changes.length }} 项变更</strong>
        <NtButton size="sm" variant="quiet" @click="$emit('cancelPreview')">取消预览</NtButton>
      </div>
      <div v-for="c in preview.changes" :key="c.key" class="change" :data-secret="c.secret ? 'true' : 'false'">
        <div class="change__top">
          <code>{{ c.key }}</code>
          <NtBadge v-if="c.secret" tone="warn">密文</NtBadge>
          <NtBadge v-if="c.service" tone="neutral">{{ c.service }}</NtBadge>
          <NtBadge v-if="c.effective" tone="neutral">{{ c.effective }}</NtBadge>
        </div>
        <div class="change__diff" aria-label="行内变更对比">
          <span class="diff-before">− {{ diffBefore(c) }}</span>
          <span class="diff-arrow" aria-hidden="true">→</span>
          <span class="diff-after">+ {{ diffAfter(c) }}</span>
        </div>
      </div>
      <p v-for="s in preview.knownEffects" :key="s" class="preview__effect">{{ s }}</p>
      <p v-for="s in preview.unknownEffects" :key="s" class="warn">未测影响：{{ s }}</p>
    </div>
  </section>
</template>

<style scoped>
.revision-panel {
  margin: 12px 0;
  padding: 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-caption);
  display: grid;
  gap: 8px;
}

.rev-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}

.rev-head__left {
  display: flex;
  align-items: center;
  gap: 6px;
}

.rev-head__actions {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

p,
small {
  margin: 0;
  color: var(--nt-text-2);
  line-height: 1.5;
}

.rev-empty {
  color: var(--nt-text-3);
}

.receipt {
  display: grid;
  gap: 4px;
  padding: 8px 0;
  border-bottom: 1px solid var(--nt-border-0);
  overflow-wrap: anywhere;
}

.history {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 8px;
  border-bottom: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
}

.history--active {
  background: var(--nt-accent-soft);
  box-shadow: inset 2px 0 0 var(--nt-accent);
}

.history__meta {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
}

.preview {
  display: grid;
  gap: 8px;
  margin-top: 4px;
  border-top: 1px solid var(--nt-accent);
  padding-top: 10px;
}

.preview__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.change {
  display: grid;
  gap: 4px;
  padding: 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  overflow-wrap: anywhere;
}

.change__top {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.change__top code {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.change__diff {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
}

.diff-before {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.diff-arrow {
  color: var(--nt-text-3);
}

.diff-after {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
}

.preview__effect {
  color: var(--nt-text-2);
}

.warn {
  color: var(--nt-warn);
}

.t2 {
  color: var(--nt-text-2);
}

summary {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  cursor: pointer;
  padding: 4px 0;
  color: var(--nt-text-1);
}

/* 生效三态（§9.2）：当前档按其 tone 高亮（编辑中 accent / 待生效 warn / 生效 success），其余淡化。 */
.triple {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  font-size: var(--nt-fs-caption);
}

.triple__sep {
  color: var(--nt-text-3);
}

.stage {
  color: var(--nt-text-3);
}

.stage--current {
  font-weight: 600;
}

.stage--current.stage--editing {
  color: var(--nt-accent);
}

.stage--current.stage--pending {
  color: var(--nt-warn);
}

.stage--current.stage--running {
  color: var(--nt-success);
}
</style>
