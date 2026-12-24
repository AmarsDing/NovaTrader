<script setup lang="ts">
/**
 * 三大指数快照条（BE-10，W1-T3 零 API 直连解耦）：
 * - 优先使用外部传入的 indices/asOf/error props（纯展示模式）；
 * - 未传 props 时通过 shell-bridge.fetchIndexSnapshot() 获取并按 refreshMs 轮询（隐藏页签自动暂停）；
 * - 零运行时 @/api/* 导入。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import type { IndexQuoteView, IndexSnapshot } from '@/api/indexSnapshot'
import { getShellBridge } from '@/ui/shell-bridge'

const props = withDefaults(
  defineProps<{
    /** 可选外部注入指数列表（受控展示模式）。 */
    indices?: IndexQuoteView[] | null
    /** 可选外部快照时间。 */
    asOf?: string
    /** 可选外部错误信息。 */
    error?: string
    /** 未传入 props.indices 时的轮询间隔（ms），<=0 关闭轮询。 */
    refreshMs?: number
  }>(),
  {
    indices: null,
    asOf: '',
    error: '',
    refreshMs: 60000,
  },
)

const fetchedIndices = ref<IndexQuoteView[]>([])
const fetchedAsOf = ref('')
const fetchedError = ref('')
let timer: ReturnType<typeof setInterval> | null = null
let disposed = false

const displayIndices = computed<IndexQuoteView[]>(() => props.indices ?? fetchedIndices.value)
const displayAsOf = computed(() => props.asOf || fetchedAsOf.value)
const displayError = computed(() => props.error || fetchedError.value)

function fmt(n: number): string {
  return Number.isFinite(n) ? n.toFixed(2) : '—'
}

function fmtPct(n: number): string {
  if (!Number.isFinite(n)) return '—'
  return `${n > 0 ? '+' : ''}${n.toFixed(2)}%`
}

function cls(n: number): string {
  if (!Number.isFinite(n) || n === 0) return ''
  return n > 0 ? 'up' : 'down'
}

async function load() {
  if (props.indices !== null) return
  if (typeof document !== 'undefined' && document.hidden) return
  const fetcher = getShellBridge().fetchIndexSnapshot
  if (!fetcher) return
  try {
    const raw = (await fetcher()) as IndexSnapshot | IndexQuoteView[] | null | undefined
    if (disposed) return
    if (Array.isArray(raw)) {
      fetchedIndices.value = raw
      fetchedAsOf.value = ''
    } else if (raw && Array.isArray(raw.indices)) {
      fetchedIndices.value = raw.indices
      fetchedAsOf.value = raw.asOf ?? ''
    }
    fetchedError.value = ''
  } catch (e) {
    if (disposed) return
    fetchedError.value = e instanceof Error ? e.message : String(e)
  }
}

onMounted(() => {
  if (props.indices !== null) return
  void load()
  if (props.refreshMs > 0) timer = setInterval(() => void load(), props.refreshMs)
})

onBeforeUnmount(() => {
  disposed = true
  if (timer) clearInterval(timer)
})
</script>

<template>
  <div class="index-strip" :title="displayAsOf ? `快照时间 ${displayAsOf}` : ''">
    <span v-if="displayError" class="hint">指数快照暂不可用</span>
    <template v-else>
      <div v-for="ix in displayIndices" :key="ix.code" class="ix" :class="{ stale: ix.stale || !ix.found }">
        <span class="name">{{ ix.name || ix.code }}</span>
        <template v-if="ix.found">
          <span class="last">{{ fmt(ix.last) }}</span>
          <span class="chg" :class="cls(ix.pctChg)">{{ fmtPct(ix.pctChg) }}</span>
          <span v-if="ix.stale" class="stale-tag">{{ ix.source === '1d' ? '昨收' : '旧' }}</span>
        </template>
        <span v-else class="last">—</span>
      </div>
      <span v-if="!displayIndices.length" class="hint">指数快照加载中…</span>
    </template>
  </div>
</template>

<style scoped>
.index-strip {
  display: flex;
  gap: 16px;
  align-items: baseline;
  flex-wrap: wrap;
  padding: 8px 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-bg);
}

.ix {
  display: flex;
  gap: 8px;
  align-items: baseline;
  font-size: var(--nt-fs-panel);
}

.ix .name {
  color: var(--nt-text-2);
}

.ix .last {
  font-family: var(--nt-font-mono);
  color: var(--nt-text-1);
  font-weight: 600;
  font-variant-numeric: tabular-nums;
}

.chg {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.chg.up {
  color: var(--nt-up);
}

.chg.down {
  color: var(--nt-down);
}

.ix.stale .last,
.ix.stale .chg {
  color: var(--nt-text-3);
}

.stale-tag {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  border: 1px solid var(--nt-border-2);
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
}

.hint {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}
</style>
