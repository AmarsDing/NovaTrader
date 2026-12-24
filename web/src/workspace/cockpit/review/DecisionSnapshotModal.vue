<script setup lang="ts">
/**
 * 历史 AI 决策快照钻取弹窗（W4-E）：
 * 支持 Live Arena 二级钻取与 BacktestView 逐笔明细点击 decision_id 直跳，
 * 严格区分 signal_id 与 decision_id 查询口径（后端 Reasoning(ctx, signalID, decisionID) 优先查 signal_id），
 * 并带请求序号守卫防止迟到响应覆盖新选中的快照；缺席项诚实展示 NtMissing。
 */
import { computed, getCurrentInstance, ref, watch } from 'vue'
import { brainReasoning, type BrainReasoning } from '@/api/brain'
import { request } from '@/api/http'
import { getSignal } from '@/api/strategy'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import { clock, messageOf, num, pick, pnlClass, price, ratioPct, type RawRecord } from '@/utils/format'

export interface DecisionSnapshotSeed {
  decisionId: number | null
  signalId?: number | null
  symbol: string
  side?: string
  decidedAt?: string
  score?: number | null
  refPrice?: number | null
  retT1?: number | null
  retT3?: number | null
  retT5?: number | null
  pnl?: number | null
  reason?: string
  status?: string
}

const props = withDefaults(
  defineProps<{
    open: boolean
    seed: DecisionSnapshotSeed | null
    /** 仅当宿主实际处理 inspect-symbol 时显露「查看盘口与风控」按钮，防止死按钮。 */
    canInspect?: boolean
  }>(),
  { canInspect: undefined },
)

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'inspect-symbol', code: string): void
}>()

const instance = getCurrentInstance()
const showInspectBtn = computed(() => {
  if (!props.seed?.symbol) return false
  if (props.canInspect !== undefined) return props.canInspect
  return Boolean(instance?.vnode.props?.onInspectSymbol)
})

const loading = ref(false)
const loadError = ref('')
const reasoning = ref<BrainReasoning | null>(null)
const signalDetail = ref<Record<string, unknown> | null>(null)
let loadSeq = 0

const modalTitle = computed(() => {
  if (!props.seed) return 'AI 决策快照'
  const idPart = props.seed.decisionId != null ? ` #${props.seed.decisionId}` : ''
  return `AI 决策快照${idPart}`
})

const sideMeta = computed(() => {
  const s = (props.seed?.side || '').toLowerCase()
  if (s === 'buy' || s === 'long') return { label: '买入', tone: 'up' as const }
  if (s === 'sell' || s === 'short') return { label: '卖出', tone: 'down' as const }
  return { label: props.seed?.side || '观察', tone: 'neutral' as const }
})

function normalizeReasoning(raw: unknown): BrainReasoning {
  const data = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  return {
    found: !!data.found,
    decisionId: num(pick(data, 'decisionId', 'decision_id')) ?? 0,
    traceId: pick<string>(data, 'traceId', 'trace_id') || '',
    excerpt: pick<string>(data, 'excerpt') || '',
    latencyMs: num(pick(data, 'latencyMs', 'latency_ms')) ?? 0,
    tier: pick<string>(data, 'tier') || '',
    model: pick<string>(data, 'model') || '',
    task: pick<string>(data, 'task') || '',
    createdAt: pick<string>(data, 'createdAt', 'created_at') || '',
  }
}

async function fetchReasoningByDecisionId(decisionId: number): Promise<BrainReasoning> {
  const data = await request('/api/brain/reasoning', { query: { decision_id: decisionId } })
  return normalizeReasoning(data)
}

async function loadDetail() {
  const seq = ++loadSeq
  const s = props.seed
  reasoning.value = null
  signalDetail.value = null
  loadError.value = ''
  if (!props.open || !s) {
    loading.value = false
    return
  }
  const hasSignalId = s.signalId != null && s.signalId > 0
  const hasDecisionId = s.decisionId != null && s.decisionId > 0
  if (!hasSignalId && !hasDecisionId) {
    loading.value = false
    return
  }

  loading.value = true
  try {
    const tasks: Array<Promise<unknown>> = []

    // 严格按后端 Reasoning(ctx, signalID, decisionID) 契约查询：
    // 绝不把 decisionId 冒充为 signal_id 传入 brainReasoning(signalId)！
    if (hasDecisionId) {
      tasks.push(
        fetchReasoningByDecisionId(s.decisionId!)
          .then(async (res) => {
            if (seq !== loadSeq) return
            if (res.found) {
              reasoning.value = res
              return
            }
            if (hasSignalId) {
              const fallback = await brainReasoning(s.signalId!).catch(() => null)
              if (seq === loadSeq && fallback?.found) reasoning.value = fallback
            }
          })
          .catch(async () => {
            if (seq !== loadSeq || !hasSignalId) return
            const fallback = await brainReasoning(s.signalId!).catch(() => null)
            if (seq === loadSeq && fallback?.found) reasoning.value = fallback
          }),
      )
    } else if (hasSignalId) {
      tasks.push(
        brainReasoning(s.signalId!)
          .then((res) => {
            if (seq === loadSeq && res.found) reasoning.value = res
          })
          .catch(() => null),
      )
    }

    if (hasSignalId) {
      tasks.push(
        getSignal(String(s.signalId!))
          .then((res) => {
            if (seq === loadSeq) signalDetail.value = res
          })
          .catch(() => null),
      )
    }
    await Promise.allSettled(tasks)
  } catch (err) {
    if (seq === loadSeq) loadError.value = messageOf(err)
  } finally {
    if (seq === loadSeq) loading.value = false
  }
}

watch(
  () => [props.open, props.seed?.decisionId, props.seed?.signalId, props.seed?.symbol],
  () => {
    void loadDetail()
  },
  { immediate: true },
)

function signedPct(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, 2)}`
}
</script>

<template>
  <NtModal :open="open" :title="modalTitle" width="760px" @update:open="emit('update:open', $event)">
    <div v-if="seed" class="snap">
      <header class="snap__bar">
        <div class="snap__id">
          <SymbolName v-if="seed.symbol" :code="seed.symbol" mode="inline" :clickable="false" />
          <NtBadge :tone="sideMeta.tone">{{ sideMeta.label }}</NtBadge>
          <NtBadge v-if="seed.decisionId != null" tone="ai">decision_id #{{ seed.decisionId }}</NtBadge>
          <NtBadge v-if="seed.status" tone="neutral">{{ seed.status }}</NtBadge>
        </div>
        <div v-if="showInspectBtn" class="snap__actions">
          <NtButton
            size="sm"
            variant="primary"
            @click="emit('inspect-symbol', seed.symbol)"
          >查看盘口与风控</NtButton>
        </div>
      </header>

      <div class="snap__kpis">
        <div class="snap__kpi">
          <span class="snap__k">决策时间</span>
          <span class="snap__v mono">{{ seed.decidedAt ? clock(seed.decidedAt) : '—' }}</span>
        </div>
        <div class="snap__kpi">
          <span class="snap__k">综合评分</span>
          <span class="snap__v mono">{{ seed.score != null ? seed.score.toFixed(1) : '—' }}</span>
        </div>
        <div class="snap__kpi">
          <span class="snap__k">参考价</span>
          <span class="snap__v mono">{{ price(seed.refPrice ?? null) }}</span>
        </div>
        <div class="snap__kpi">
          <span class="snap__k">T+1 / T+3 / T+5</span>
          <span class="snap__v mono">
            <em :class="pnlClass(seed.retT1 ?? null)">{{ signedPct(seed.retT1) }}</em>
            <small>/</small>
            <em :class="pnlClass(seed.retT3 ?? null)">{{ signedPct(seed.retT3) }}</em>
            <small>/</small>
            <em :class="pnlClass(seed.retT5 ?? null)">{{ signedPct(seed.retT5) }}</em>
          </span>
        </div>
        <div class="snap__kpi">
          <span class="snap__k">实现盈亏</span>
          <span class="snap__v mono" :class="pnlClass(seed.pnl ?? null)">{{ signedPct(seed.pnl) }}</span>
        </div>
      </div>

      <section class="snap__block">
        <header class="snap__subhead">
          <span>规则与触发理由</span>
          <span v-if="reasoning?.model" class="snap__meta mono">{{ reasoning.model }} · {{ reasoning.latencyMs }}ms</span>
        </header>
        <p v-if="seed.reason" class="snap__text">{{ seed.reason }}</p>
        <NtMissing v-else label="—" reason="记录未附带理由文本" />
      </section>

      <section class="snap__block">
        <header class="snap__subhead">
          <span class="ai-accent">✦ AI 思维链推理快照</span>
          <span v-if="reasoning?.traceId" class="snap__meta mono">trace {{ reasoning.traceId.slice(0, 12) }}</span>
        </header>
        <p v-if="loading" class="snap__muted">正在读取历史推理留痕…</p>
        <p v-else-if="loadError" class="snap__err" role="alert">{{ loadError }}</p>
        <pre v-else-if="reasoning?.excerpt" class="snap__pre">{{ reasoning.excerpt }}</pre>
        <div v-else class="snap__empty">
          <NtMissing label="—" reason="历史推理摘录未落库或当前离线" />
        </div>
      </section>

      <section v-if="signalDetail" class="snap__block">
        <header class="snap__subhead">
          <span>关联信号原始载荷</span>
        </header>
        <pre class="snap__pre">{{ JSON.stringify(signalDetail, null, 2) }}</pre>
      </section>
    </div>
  </NtModal>
</template>

<style scoped>
.snap {
  display: grid;
  gap: 12px;
}

.snap__bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 36px;
}

.snap__id {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  min-width: 0;
}

.snap__actions {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.snap__kpis {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(120px, 1fr));
  gap: 8px;
  padding: 8px 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.snap__kpi {
  display: grid;
  gap: 4px;
}

.snap__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.snap__v {
  font-size: var(--nt-fs-body);
  font-weight: 500;
  color: var(--nt-text-1);
}

.snap__v em {
  font-style: normal;
}

.snap__v small {
  margin: 0 2px;
  color: var(--nt-text-3);
}

.snap__block {
  display: grid;
  gap: 6px;
  padding: 10px 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.snap__subhead {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.ai-accent {
  color: var(--nt-ai);
}

.snap__meta {
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
}

.snap__text {
  margin: 0;
  font-size: var(--nt-fs-body);
  line-height: 1.5;
  color: var(--nt-text-1);
}

.snap__pre {
  margin: 0;
  max-height: 240px;
  overflow: auto;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-0);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  line-height: 1.5;
  color: var(--nt-text-1);
  white-space: pre-wrap;
  word-break: break-word;
}

.snap__muted {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.snap__err {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-danger);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}
</style>
