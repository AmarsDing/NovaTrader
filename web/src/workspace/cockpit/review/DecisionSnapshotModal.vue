<script setup lang="ts">
/**
 * 历史 AI 决策快照钻取弹窗（W4-E + Wave 2 结构化 4D 评分 / M08 R01–R19 / HITL / Regime 决策上下文）：
 * 支持 Live Arena 二级钻取、BacktestView 逐笔明细、ReviewJournal / ReviewReplay 交易行直跳，
 * 严格区分 signal_id 与 decision_id 查询口径（后端 Reasoning(ctx, signalID, decisionID) 优先查 signal_id），
 * 并带请求序号守卫与卸载守卫防止迟到响应覆盖；缺席项诚实展示 NtMissing（—）。
 */
import { computed, getCurrentInstance, onBeforeUnmount, ref, watch } from 'vue'
import { brainReasoning, type BrainReasoning } from '@/api/brain'
import { request } from '@/api/http'
import { getSignal } from '@/api/strategy'
import SymbolName from '@/display/SymbolName.vue'
import NtAiLabel from '@/ui/NtAiLabel.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { clock, messageOf, num, pick, pnlClass, price, ratioPct, type RawRecord } from '@/utils/format'

export interface DecisionDimensionScore {
  name: string
  score: number | null
  comment?: string
}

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
  /** 可选结构化上下文（若宿主已有直接透传，否则从关联信号载荷提取，缺失显 —） */
  dimensions?: DecisionDimensionScore[]
  riskRules?: string[]
  hitlAction?: string
  hitlReasonCode?: string
  autonomyLevel?: string
  regimeStage?: string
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
let disposed = false

const eventOnly = computed(() => props.seed?.status === 'intraday_event' && !props.seed.signalId && !props.seed.decisionId)
const modalTitle = computed(() => {
  if (eventOnly.value) return '盘中事件快照'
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

const CANONICAL_4D = ['技术面', '资金面', '情绪面', '逻辑面'] as const

const fourDimScores = computed<DecisionDimensionScore[]>(() => {
  if (props.seed?.dimensions?.length) {
    return props.seed.dimensions.slice(0, 4)
  }
  const sig = (signalDetail.value ?? {}) as RawRecord
  const rawDims = sig.dimensions ?? sig.dims ?? sig.ai_dimensions ?? sig.aiDimensions
  if (Array.isArray(rawDims) && rawDims.length) {
    return (rawDims as RawRecord[]).slice(0, 4).map((d) => ({
      name: String(pick(d, 'name', 'dimension', 'dim') || '维度'),
      score: num(pick(d, 'score')),
      comment: String(pick(d, 'comment', 'reason') || ''),
    }))
  }
  if (rawDims && typeof rawDims === 'object' && !Array.isArray(rawDims)) {
    const entries = Object.entries(rawDims as RawRecord).slice(0, 4)
    if (entries.length) {
      return entries.map(([name, val]) => {
        const direct = num(val)
        const obj = val && typeof val === 'object' ? (val as RawRecord) : null
        return {
          name,
          score: direct ?? (obj ? num(pick(obj, 'score')) : null),
          comment: obj ? String(pick(obj, 'comment', 'reason') || '') : '',
        }
      })
    }
  }
  // 缺席时保留 4 维骨架并全部以 null（—）占位，严守「没取到 ≠ 0」
  return CANONICAL_4D.map((name) => ({ name, score: null, comment: '' }))
})

interface DecisionContextSummary {
  m08Rules: string[]
  m08Status: string
  hitlLevel: string
  hitlAction: string
  hitlReason: string
  regimeStage: string
  stopLoss: number | null
  takeProfit: number | null
}

const decisionContext = computed<DecisionContextSummary>(() => {
  const sig = (signalDetail.value ?? {}) as RawRecord
  const riskObj = (sig.risk ?? sig.m08 ?? sig.risk_check ?? sig.riskCheck ?? {}) as RawRecord
  const hitlObj = (sig.hitl ?? sig.override ?? {}) as RawRecord

  // 提取 M08 R01–R19 规则标签
  const rulesSet = new Set<string>()
  for (const r of props.seed?.riskRules ?? []) if (r) rulesSet.add(r)
  const rawRules = riskObj.rules ?? riskObj.triggered_rules ?? riskObj.triggeredRules ?? sig.risk_rules ?? sig.riskRules
  if (Array.isArray(rawRules)) {
    for (const r of rawRules) {
      if (typeof r === 'string' && r.trim()) rulesSet.add(r.trim())
      else if (r && typeof r === 'object') {
        const code = String(pick(r as RawRecord, 'code', 'rule', 'id') || '').trim()
        if (code) rulesSet.add(code)
      }
    }
  }
  const textScan = `${props.seed?.reason || ''} ${reasoning.value?.excerpt || ''}`
  const rMatches = textScan.match(/\bR(?:0[1-9]|1[0-9])\b/g)
  if (rMatches) {
    for (const m of rMatches) rulesSet.add(m)
  }

  const m08StatusRaw = pick<string>(riskObj, 'status', 'verdict') || pick<string>(sig, 'risk_status', 'riskStatus') || ''
  const hitlLevel =
    props.seed?.autonomyLevel ||
    pick<string>(hitlObj, 'autonomy_level', 'autonomyLevel', 'level') ||
    pick<string>(sig, 'autonomy_level', 'autonomyLevel') ||
    ''
  const hitlAction =
    props.seed?.hitlAction ||
    pick<string>(hitlObj, 'action', 'decision_action', 'decisionAction') ||
    pick<string>(sig, 'hitl_action', 'hitlAction') ||
    ''
  const hitlReason =
    props.seed?.hitlReasonCode ||
    pick<string>(hitlObj, 'reason_code', 'reasonCode') ||
    pick<string>(sig, 'hitl_reason_code', 'hitlReasonCode') ||
    ''
  const regimeStage =
    props.seed?.regimeStage ||
    pick<string>(sig, 'regime_stage', 'regimeStage', 'regime', 'market_regime', 'marketRegime') ||
    ''

  return {
    m08Rules: [...rulesSet],
    m08Status: m08StatusRaw,
    hitlLevel,
    hitlAction,
    hitlReason,
    regimeStage,
    stopLoss: num(pick(sig, 'stop_loss', 'stopLoss', 'sl')),
    takeProfit: num(pick(sig, 'take_profit', 'takeProfit', 'tp')),
  }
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

    if (hasDecisionId) {
      tasks.push(
        withOfflineSettlement(() => fetchReasoningByDecisionId(s.decisionId!), { timeoutMs: 1800 }).then(async (settled) => {
          if (disposed || seq !== loadSeq) return
          if (settled.ok && settled.data.found) {
            reasoning.value = settled.data
            return
          }
          if (hasSignalId) {
            const fb = await withOfflineSettlement(() => brainReasoning(s.signalId!), { timeoutMs: 1800 })
            if (!disposed && seq === loadSeq && fb.ok && fb.data.found) reasoning.value = fb.data
          }
        }),
      )
    } else if (hasSignalId) {
      tasks.push(
        withOfflineSettlement(() => brainReasoning(s.signalId!), { timeoutMs: 1800 }).then((settled) => {
          if (!disposed && seq === loadSeq && settled.ok && settled.data.found) reasoning.value = settled.data
        }),
      )
    }

    if (hasSignalId) {
      tasks.push(
        withOfflineSettlement(() => getSignal(String(s.signalId!)), { timeoutMs: 1800 }).then((settled) => {
          if (!disposed && seq === loadSeq && settled.ok) signalDetail.value = settled.data
        }),
      )
    }
    await Promise.allSettled(tasks)
  } catch (err) {
    if (!disposed && seq === loadSeq) loadError.value = messageOf(err)
  } finally {
    if (!disposed && seq === loadSeq) loading.value = false
  }
}

watch(
  () => [props.open, props.seed?.decisionId, props.seed?.signalId, props.seed?.symbol],
  () => {
    void loadDetail()
  },
  { immediate: true },
)

onBeforeUnmount(() => {
  disposed = true
  loadSeq += 1
})

function signedPct(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, 2)}`
}
</script>

<template>
  <NtModal :open="open" :title="modalTitle" width="780px" @update:open="emit('update:open', $event)">
    <div v-if="seed" class="snap">
      <header class="snap__bar">
        <div class="snap__id">
          <SymbolName v-if="seed.symbol" :code="seed.symbol" mode="inline" :clickable="false" />
          <NtBadge :tone="sideMeta.tone">{{ sideMeta.label }}</NtBadge>
          <NtBadge v-if="seed.decisionId != null" tone="ai">decision_id #{{ seed.decisionId }}</NtBadge>
          <NtBadge v-if="seed.signalId != null" tone="neutral">signal #{{ seed.signalId }}</NtBadge>
          <NtBadge v-if="seed.status" tone="neutral">{{ eventOnly ? '盘中异动' : seed.status }}</NtBadge>
        </div>
        <div v-if="showInspectBtn" class="snap__actions">
          <NtButton size="sm" variant="primary" @click="emit('inspect-symbol', seed.symbol)">查看盘口与风控</NtButton>
        </div>
      </header>

      <div v-if="eventOnly" class="snap__block">
        <span class="mono">{{ seed.decidedAt ? clock(seed.decidedAt) : '—' }} · {{ seed.reason }}</span>
        <span>该行情事件没有关联的交易信号或决策记录，无法提供 AI 维度评分。</span>
      </div>
      <template v-else>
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

      <!-- 结构化 4D AI 维度评分矩阵 -->
      <section class="snap__block" aria-label="4D AI 维度评分">
        <header class="snap__subhead">
          <span class="ai-accent">✦ 4D AI 维度评分</span>
          <span class="snap__meta">缺失维度严格以 — 占位</span>
        </header>
        <div class="snap__4d" data-testid="snapshot-4d-grid">
          <div v-for="dim in fourDimScores" :key="dim.name" class="snap__4d-cell">
            <span class="snap__k">{{ dim.name }}</span>
            <strong class="snap__4d-val mono">
              <template v-if="dim.score != null">{{ dim.score.toFixed(1) }}</template>
              <NtMissing v-else label="—" reason="未返回该维度分值" />
            </strong>
            <span v-if="dim.comment" class="snap__4d-note" :title="dim.comment">{{ dim.comment }}</span>
          </div>
        </div>
      </section>

      <!-- M08 R01–R19 / HITL / Regime 决策上下文 -->
      <section class="snap__block" aria-label="M08风控与HITL体制上下文">
        <header class="snap__subhead">
          <span>M08 R01–R19 / HITL / Regime 决策上下文</span>
        </header>
        <div class="snap__ctx" data-testid="snapshot-context-grid">
          <div class="snap__ctx-cell">
            <span class="snap__k">M08 风控门禁 (R01–R19)</span>
            <div class="snap__ctx-val">
              <template v-if="decisionContext.m08Rules.length">
                <NtBadge v-for="r in decisionContext.m08Rules" :key="r" tone="warn">{{ r }}</NtBadge>
              </template>
              <span v-else-if="decisionContext.m08Status" class="mono">{{ decisionContext.m08Status }}</span>
              <NtMissing v-else label="—" reason="未记录 M08 规则命中" />
            </div>
          </div>
          <div class="snap__ctx-cell">
            <span class="snap__k">HITL 人机协同</span>
            <div class="snap__ctx-val mono">
              <template v-if="decisionContext.hitlLevel || decisionContext.hitlAction || decisionContext.hitlReason">
                {{ [decisionContext.hitlLevel, decisionContext.hitlAction, decisionContext.hitlReason].filter(Boolean).join(' · ') }}
              </template>
              <NtMissing v-else label="—" reason="未记录 HITL 裁决上下文" />
            </div>
          </div>
          <div class="snap__ctx-cell">
            <span class="snap__k">市场情绪 Regime</span>
            <div class="snap__ctx-val mono">
              <template v-if="decisionContext.regimeStage">{{ decisionContext.regimeStage }}</template>
              <NtMissing v-else label="—" reason="未记录决策时情绪周期" />
            </div>
          </div>
          <div class="snap__ctx-cell">
            <span class="snap__k">计划止损 / 止盈</span>
            <div class="snap__ctx-val mono">
              <template v-if="decisionContext.stopLoss != null || decisionContext.takeProfit != null">
                {{ decisionContext.stopLoss != null ? price(decisionContext.stopLoss) : '—' }}
                /
                {{ decisionContext.takeProfit != null ? price(decisionContext.takeProfit) : '—' }}
              </template>
              <NtMissing v-else label="—" reason="未记录计划 SL/TP" />
            </div>
          </div>
        </div>
      </section>

      <section class="snap__block">
        <header class="snap__subhead">
          <span>规则与触发理由</span>
          <NtAiLabel v-if="reasoning?.excerpt" :model="reasoning.model" />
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
        <p v-if="loading" class="snap__muted" aria-live="polite">正在读取历史推理留痕…</p>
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
      </template>
    </div>
  </NtModal>
</template>

<style scoped>
.snap {
  display: grid;
  gap: 10px;
}

.snap__bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 34px;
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
  gap: 1px;
  background: var(--nt-border-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
  overflow: hidden;
}

.snap__kpi {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  background: var(--nt-data-bg);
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
  gap: 8px;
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

.snap__4d,
.snap__ctx {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 1px;
  background: var(--nt-border-1);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
}

@media (max-width: 680px) {
  .snap__4d,
  .snap__ctx {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.snap__4d-cell,
.snap__ctx-cell {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  background: var(--nt-data-inset, var(--nt-bg-0));
  min-width: 0;
}

.snap__4d-val {
  font-size: var(--nt-fs-title);
  font-weight: 600;
  color: var(--nt-text-1);
}

.snap__4d-note {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.snap__ctx-val {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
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
  max-height: 220px;
  overflow: auto;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-1);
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
