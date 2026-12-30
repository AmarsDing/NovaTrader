<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef } from 'vue'
import { getBrainCheckpoint, listBrainCheckpoints, type RunCheckpoint } from '@/api/sse-client'
import NtDebatePanel, { type DebateCitation } from '@/display/NtDebatePanel.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSelect from '@/ui/NtSelect.vue'
import { asList, messageOf, pick } from '@/utils/format'
import { formatDateTime } from '@/utils/time'
import { restoreCheckpointSnapshot } from '../copilot/types'

// 独立的研究快照，只读。它没有作战票据上下文，引用也不跳到当前选股。
const browsing = ref(false)
const loading = ref(false)
const error = ref('')
const items = shallowRef<RunCheckpoint[]>([])
const selected = ref('')
const record = shallowRef<RunCheckpoint | null>(null)
const citation = shallowRef<DebateCitation | null>(null)
let sequence = 0
onBeforeUnmount(() => { sequence++ })

const options = computed(() => items.value.map(cp => ({
  value: cp.threadId,
  label: `${cp.symbol} · ${formatDateTime(cp.updatedAt) || '时间未返回'}`,
})))
const snapshot = computed(() => record.value ? restoreCheckpointSnapshot(record.value) : null)
const debate = computed(() => snapshot.value?.debate)
const quote = computed(() => {
  const stage = record.value?.completedStages.find(st => st.stage === 'debate')
  const row = asList(stage?.output?.debate, 'citations').find(
    item => pick(item, 'evidence_id', 'evidenceId') === citation.value?.id,
  )
  return pick<string>(row, 'quote_span', 'quoteSpan')
})

function isRecord(cp: RunCheckpoint) {
  return cp.kind === 'analyze' && cp.mode === 'deep' && cp.status === 'done'
    && cp.threadId && cp.symbol && cp.completedStages.some(st => st.stage === 'debate')
}

async function load(id?: string | number) {
  const token = ++sequence
  error.value = ''
  loading.value = true
  record.value = null
  citation.value = null
  selected.value = String(id ?? '')
  try {
    if (!selected.value) {
      const recent = await listBrainCheckpoints(5, 'recent')
      if (token !== sequence) return
      items.value = recent.filter(isRecord)
      selected.value = items.value[0]?.threadId ?? ''
    }
    const chosen = items.value.find(cp => cp.threadId === selected.value)
    if (!chosen) return
    const detail = await getBrainCheckpoint(chosen.threadId)
    if (token !== sequence) return
    if (!isRecord(detail) || detail.threadId !== chosen.threadId || detail.symbol !== chosen.symbol) {
      throw new Error('研判记录已变更，请刷新后重选')
    }
    record.value = detail
  } catch (e) {
    if (token === sequence) error.value = messageOf(e) || '研判读取失败'
  } finally {
    if (token === sequence) loading.value = false
  }
}

function toggle() {
  browsing.value = !browsing.value
  if (browsing.value) {
    void load()
    return
  }
  sequence++
  items.value = []
  record.value = null
  citation.value = null
}
</script>

<template>
  <div class="debate-bar" :class="{ 'is-history': browsing }">
    <slot v-if="!browsing" name="actions" />
    <NtSelect
      v-else-if="items.length"
      class="debate-picker"
      label="历史研判记录（只读，上海时间）"
      :options="options"
      :model-value="selected"
      @update:model-value="load"
    />
    <NtButton size="sm" variant="ghost" data-testid="debate-history" @click="toggle">
      {{ browsing ? '返回' : '历史研判' }}
    </NtButton>
  </div>
  <slot v-if="!browsing" />
  <template v-else>
    <div v-if="loading" role="status"><NtEmpty state="loading" title="正在读取历史研判" /></div>
    <div v-else-if="error" role="alert">
      <NtEmpty state="missing" :title="error" action="重试" @action="load()" />
    </div>
    <div v-else-if="!record" role="status">
      <NtEmpty title="最近五次会话没有已完成的深度辩论" action="刷新" @action="load()" />
    </div>
    <div v-else-if="!debate" role="status">
      <NtEmpty state="missing" title="该研判未保存辩论正文" action="重试" @action="load(selected)" />
    </div>
    <template v-else>
      <NtDebatePanel
        :key="record.threadId"
        title="历史研判 · 只读"
        :bull="debate.bull"
        :bear="debate.bear"
        :judge="debate.judge"
        :degraded="snapshot?.debateDegraded"
        embedded
        @select-citation="citation = $event"
      />
      <NtModal :open="!!citation" title="历史研判引用" @update:open="citation = null">
        <div v-if="citation" class="debate-source">
          {{ record.symbol }} · {{ formatDateTime(record.updatedAt) }} · {{ citation.id }}
        </div>
        <p>{{ quote || '这条引用未保留原文' }}</p>
      </NtModal>
    </template>
  </template>
</template>

<style scoped>
.debate-bar {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: 8px;
  min-height: 32px;
}
.debate-bar.is-history {
  /* 右栏独立滚动时，保留研判标的和时间，避免误读为中间图表的结论。 */
  position: sticky;
  top: 0;
  z-index: 2;
  padding-block: 4px;
  background: var(--nt-bg-1);
  border-bottom: 1px solid var(--nt-border-1);
}
.debate-bar :deep(.nt-btn) {
  flex-shrink: 0;
  white-space: nowrap;
}
.debate-picker {
  flex: 1;
}
.debate-picker :deep(.nt-select__label) {
  position: absolute;
  clip-path: inset(50%);
  width: 1px;
  height: 1px;
  overflow: hidden;
}
.debate-picker :deep(select),
.debate-source {
  font: var(--nt-fs-caption) var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}
</style>
