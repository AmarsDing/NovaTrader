<script setup lang="ts">
/**
 * 红蓝对抗与事前验尸 3-Tab 研判面板（曜石 Obsidian · 流式多智能体增强版）：
 * - 三页签布局：[多方逻辑 Bull | 空方事前验尸 Pre-Mortem | 裁决与证伪红线 Judge]；
 * - 支持真实 SSE `bull` / `bear` / `judge` / 4 席 `committee_*` 通道渐进流式输出与粘性自动滚动；
 * - 支持交互式四席投委会（技术微观结构 / 基本面催化 / 资金席位 / 首席风控官）钻取；
 * - 紧凑证据引用胶囊（支持点击溯源 select-citation；仅经校验的引用显式标注 verified）；
 * - 严守「没取到 ≠ 0」，缺失评分/信念/证伪价显式使用 NtMissing，绝不伪造。
 * 纯展示组件（禁引 store/router/workspace/api）。
 */
import { computed, nextTick, ref, watch } from 'vue'
import { price } from '@/utils/format'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import NtAiLabel from '@/ui/NtAiLabel.vue'
import NtTabs, { type TabItem } from '@/ui/NtTabs.vue'

export type DebateTabKey = 'bull' | 'bear' | 'judge'

export interface DebateCitation {
  id: string
  label: string
  source?: string
  kind?: 'fact' | 'rule' | 'event' | 'market' | 'filing' | string
  url?: string
  /** true=已通过校验，false=校验存疑/未命中，undefined/null=未校验（绝不硬编码 true）。 */
  verified?: boolean | null
}

export interface DebateSideReport {
  thesis: string
  points: string[]
  confidence?: number | null
  /** 空方事前验尸原始风险等级（high / medium / low），严禁伪造为 85/55/30 数字。 */
  severity?: string | null
  citations?: DebateCitation[]
}

export interface DebateCommitteeOpinion {
  role: string
  label: string
  vote: 'bullish' | 'neutral' | 'bearish' | string
  conviction: number | null
  riskVeto?: boolean
  thesis: string
  failureMode?: string
  trigger?: string
  severity?: string
  citations?: DebateCitation[]
  round?: number | null
  degraded?: boolean
}

export interface DebateJudgeReport {
  verdict: string
  summary: string
  conviction?: number | null
  disagreementScore?: number | null
  actionBias?: 'bullish' | 'cautious' | 'veto' | 'neutral' | string
  invalidationPrice?: number | null
  invalidationCondition?: string
  riskVetoTriggered?: boolean
  riskVetoReasons?: string[]
  symbol?: string
  validatorPassed?: boolean | null
  validatorNote?: string
  citations?: DebateCitation[]
}

export interface DebateStreamChannels {
  bull?: string
  bear?: string
  judge?: string
  committee?: Record<string, string>
}

export interface DebateBundle {
  bull?: DebateSideReport | null
  bear?: DebateSideReport | null
  judge?: DebateJudgeReport | null
  committee?: DebateCommitteeOpinion[]
}

const TAB_ITEMS: TabItem[] = [
  { value: 'bull', label: '多方逻辑 Bull' },
  { value: 'bear', label: '空方事前验尸 Pre-Mortem' },
  { value: 'judge', label: '裁决与证伪红线 Judge' },
]

const EMBEDDED_TABS: TabItem[] = [
  { value: 'bull', label: '多方逻辑' },
  { value: 'bear', label: '空方风险' },
  { value: 'judge', label: '裁决与证伪' },
]

const COMMITTEE_CHANNEL_META: ReadonlyArray<{
  channel: string
  role: string
  label: string
}> = [
  { channel: 'committee_technical', role: 'TechnicalMicroAnalyst', label: '技术微观结构官' },
  { channel: 'committee_fundamental', role: 'FundamentalCatalystAnalyst', label: '基本面与催化官' },
  { channel: 'committee_capital_lhb', role: 'CapitalLHBAnalyst', label: '资金与龙虎榜席位官' },
  { channel: 'committee_risk_premortem', role: 'RiskPreMortemOfficer', label: '首席风控与事前验尸官' },
]

const props = withDefaults(
  defineProps<{
    bull?: DebateSideReport | null
    bear?: DebateSideReport | null
    judge?: DebateJudgeReport | null
    committee?: DebateCommitteeOpinion[] | null
    streamingChannels?: DebateStreamChannels | null
    streaming?: boolean
    activeCommitteeRole?: string
    modelValue?: DebateTabKey
    degraded?: boolean
    loading?: boolean
    title?: string
    /** 嵌入容器模式（如 NtDebateSplitBar 展开抽屉）：去除外框与大圆角，避免盒子套盒子及同心圆角冲突。 */
    embedded?: boolean
  }>(),
  {
    bull: null,
    bear: null,
    judge: null,
    committee: null,
    streamingChannels: null,
    streaming: false,
    activeCommitteeRole: '',
    modelValue: undefined,
    degraded: false,
    loading: false,
    title: '红蓝对抗与事前验尸',
    embedded: false,
  },
)

const emit = defineEmits<{
  (e: 'update:modelValue', tab: DebateTabKey): void
  (e: 'select-citation', citation: DebateCitation): void
  (e: 'select-committee-role', role: string): void
}>()

const innerTab = ref<DebateTabKey>(props.modelValue ?? 'bull')
watch(
  () => props.modelValue,
  (val) => {
    if (val) innerTab.value = val
  },
)

const activeTab = computed<DebateTabKey>(() => props.modelValue ?? innerTab.value)

function onTabChange(val: string | number) {
  const next: DebateTabKey = val === 'bear' ? 'bear' : val === 'judge' ? 'judge' : 'bull'
  innerTab.value = next
  emit('update:modelValue', next)
}

function formatConfidence(val: number | null | undefined): string | null {
  if (val === null || val === undefined || !Number.isFinite(val)) return null
  const pct = val >= 0 && val <= 1 ? val * 100 : val
  return `${Math.round(pct)}%`
}

function severityMeta(raw: string | null | undefined): { label: string; tone: BadgeTone } | null {
  const s = (raw || '').toLowerCase()
  if (s === 'high') return { label: '高危', tone: 'danger' }
  if (s === 'medium') return { label: '中危', tone: 'warn' }
  if (s === 'low') return { label: '低危', tone: 'neutral' }
  return null
}

function voteMeta(vote: string | undefined): { label: string; tone: BadgeTone } {
  const v = (vote || '').toLowerCase()
  if (v === 'bullish') return { label: '看多', tone: 'up' }
  if (v === 'bearish') return { label: '看空', tone: 'down' }
  if (v === 'neutral') return { label: '中性', tone: 'neutral' }
  return { label: '—', tone: 'neutral' }
}

const judgeTone = computed<BadgeTone>(() => {
  const bias = (props.judge?.actionBias || '').toLowerCase()
  if (bias === 'veto' || props.judge?.riskVetoTriggered) return 'danger'
  if (bias === 'cautious') return 'warn'
  if (bias === 'bullish') return 'up'
  return 'ai'
})

const invalidationPriceText = computed<string | null>(() => {
  const p = props.judge?.invalidationPrice
  if (p === null || p === undefined || !Number.isFinite(p)) return null
  return price(p, props.judge?.symbol)
})

const hasInvalidation = computed(
  () => invalidationPriceText.value !== null || Boolean(props.judge?.invalidationCondition?.trim()),
)

const bullStreamText = computed(() => (props.streamingChannels?.bull || '').trim())
const bearStreamText = computed(() => (props.streamingChannels?.bear || '').trim())
const judgeStreamText = computed(() => (props.streamingChannels?.judge || '').trim())

interface CommitteeSeatItem {
  role: string
  channel: string
  label: string
  opinion: DebateCommitteeOpinion | null
  streamText: string
}

const committeeSeats = computed<CommitteeSeatItem[]>(() => {
  const list = props.committee ?? []
  const streams = props.streamingChannels?.committee ?? {}
  const hasAnyStructured = list.length > 0
  const hasAnyStream = Object.values(streams).some((v) => Boolean(v && v.trim()))
  if (!hasAnyStructured && !hasAnyStream) return []

  return COMMITTEE_CHANNEL_META.map((meta) => {
    const opinion = list.find((item) => item.role === meta.role) ?? null
    const streamText = (streams[meta.channel] || '').trim()
    return {
      role: meta.role,
      channel: meta.channel,
      label: opinion?.label || meta.label,
      opinion,
      streamText,
    }
  })
})

const selectedRole = ref<string>(props.activeCommitteeRole || '')
watch(
  () => props.activeCommitteeRole,
  (val) => {
    if (val) selectedRole.value = val
  },
)

const activeSeat = computed<CommitteeSeatItem | null>(() => {
  if (!committeeSeats.value.length) return null
  if (selectedRole.value) {
    const found = committeeSeats.value.find((s) => s.role === selectedRole.value)
    if (found) return found
  }
  return committeeSeats.value.find((s) => s.opinion || s.streamText) ?? committeeSeats.value[0] ?? null
})

function selectCommitteeRole(role: string) {
  selectedRole.value = role
  emit('select-committee-role', role)
}

const hasAnyStream = computed(
  () =>
    Boolean(bullStreamText.value || bearStreamText.value || judgeStreamText.value) ||
    committeeSeats.value.some((s) => Boolean(s.streamText)),
)

const hasAnyPayload = computed(
  () => Boolean(props.bull || props.bear || props.judge || committeeSeats.value.length > 0 || hasAnyStream.value),
)

const validatorBadge = computed<{ label: string; tone: BadgeTone } | null>(() => {
  if (props.degraded) return { label: '降级·仅供参考', tone: 'warn' }
  if (props.judge?.validatorPassed === true) return { label: 'Validator 验真通过', tone: 'success' }
  if (props.judge?.validatorPassed === false) return { label: 'Validator 核验存疑', tone: 'danger' }
  return null
})

const bearSeverity = computed(() => severityMeta(props.bear?.severity))

/* ---------- 粘性自动滚动（用户上滚时暂停，滚回底部恢复） ---------- */

const streamBoxRef = ref<HTMLElement | null>(null)
const stickyAutoScroll = ref(true)

function onStreamScroll() {
  const el = streamBoxRef.value
  if (!el) return
  const distToBottom = el.scrollHeight - el.scrollTop - el.clientHeight
  stickyAutoScroll.value = distToBottom <= 24
}

function jumpStreamBottom() {
  const el = streamBoxRef.value
  stickyAutoScroll.value = true
  if (el) el.scrollTop = el.scrollHeight
}

watch(
  () => [bullStreamText.value, bearStreamText.value, judgeStreamText.value, activeSeat.value?.streamText, activeTab.value],
  async () => {
    if (!stickyAutoScroll.value) return
    await nextTick()
    const el = streamBoxRef.value
    if (el) el.scrollTop = el.scrollHeight
  },
)

const activeStreamText = computed(() => {
  if (activeTab.value === 'bull') return bullStreamText.value
  if (activeTab.value === 'bear') return bearStreamText.value
  return judgeStreamText.value
})
</script>

<template>
  <section class="nt-debate" :class="{ 'is-embedded': embedded }" aria-label="红蓝对抗与事前验尸">
    <header class="nt-debate__head">
      <div class="nt-debate__title-wrap">
        <span class="nt-debate__spark" aria-hidden="true">✦</span>
        <h3 class="nt-debate__title">{{ title }}</h3>
        <NtHint
          text="多空红蓝对抗防确认偏误：先看多方催化逻辑，再强制审视空方事前验尸假设，最后由裁决官给出确定性证伪价与退出红线。大模型仅产出研判，不直接下单。"
        />
      </div>

      <div class="nt-debate__badges">
        <NtAiLabel v-if="judge || bull || bear || hasAnyStream" />
        <NtBadge v-if="streaming && hasAnyStream" tone="ai">流式对抗中</NtBadge>
        <NtBadge v-if="validatorBadge" :tone="validatorBadge.tone">{{ validatorBadge.label }}</NtBadge>
      </div>
    </header>

    <NtTabs :model-value="activeTab" :items="embedded ? EMBEDDED_TABS : TAB_ITEMS" @update:model-value="onTabChange" />

    <div v-if="loading && !hasAnyPayload" class="nt-debate__loading">
      <NtSkeleton :rows="4" />
    </div>

    <!-- 无辩论负载时渲染双列机构脚手架（多方核心催化 | 空方事前验尸 + 逻辑证伪红线），杜绝空白方框 -->
    <div v-else-if="!embedded && !hasAnyPayload" class="nt-debate__scaffold" role="region" aria-label="红蓝对抗待触发脚手架">
      <div class="nt-debate__scaffold-grid">
        <article class="nt-debate__slot-card is-bull" :class="{ 'is-focused': activeTab === 'bull' }">
          <header class="nt-debate__slot-head">
            <span class="nt-debate__slot-title is-up">多方核心催化 Bull Thesis</span>
            <span class="nt-debate__slot-metric mono">
              置信度
              <NtMissing label="—" />
            </span>
          </header>
          <div class="nt-debate__slot-body">
            <div class="nt-debate__slot-row mono">
              <span class="nt-debate__slot-k">核心论点</span>
              <span class="nt-debate__slot-dash">—</span>
            </div>
            <div class="nt-debate__slot-row mono">
              <span class="nt-debate__slot-k">关键依据</span>
              <span class="nt-debate__slot-dash">—</span>
            </div>
            <p class="nt-debate__slot-hint">尚未产出多方逻辑</p>
          </div>
        </article>

        <article class="nt-debate__slot-card is-bear" :class="{ 'is-focused': activeTab === 'bear' }">
          <header class="nt-debate__slot-head">
            <span class="nt-debate__slot-title is-warn">空方事前验尸 Pre-Mortem</span>
            <span class="nt-debate__slot-metric mono">
              风险等级
              <NtMissing label="—" />
            </span>
          </header>
          <div class="nt-debate__slot-body">
            <div class="nt-debate__slot-row mono">
              <span class="nt-debate__slot-k">失败假设</span>
              <span class="nt-debate__slot-dash">—</span>
            </div>
            <div class="nt-debate__slot-row mono">
              <span class="nt-debate__slot-k">反证风险</span>
              <span class="nt-debate__slot-dash">—</span>
            </div>
            <p class="nt-debate__slot-hint">尚未产出空方事前验尸</p>
          </div>
        </article>
      </div>

      <div class="nt-debate__slot-redline" :class="{ 'is-focused': activeTab === 'judge' }" role="region" aria-label="逻辑证伪红线">
        <div class="nt-debate__redline-head">
          <span class="nt-debate__slot-redline-title">逻辑证伪红线 Invalidation Redline</span>
          <span class="nt-debate__slot-metric mono">
            破位价
            <NtMissing label="—" />
          </span>
        </div>
        <div class="nt-debate__slot-row mono">
          <span class="nt-debate__slot-k">证伪触发条件</span>
          <span class="nt-debate__slot-dash">—</span>
        </div>
      </div>

      <div class="nt-debate__prompt" role="status">
        <span class="nt-debate__prompt-spark" aria-hidden="true">✦</span>
        <span>选中信号或点击「深研」触发红蓝对抗</span>
      </div>
    </div>

    <div v-else class="nt-debate__panel" role="tabpanel" :aria-label="activeTab">
      <!-- 交互式四席投委会钻取条（结构化 committee 或 committee_* 实时通道就绪时呈现） -->
      <section v-if="committeeSeats.length" class="nt-committee" aria-label="四席投委会钻取">
        <div class="nt-committee__pills" role="tablist" aria-label="四席投委会成员">
          <button
            v-for="seat in committeeSeats"
            :key="seat.role"
            type="button"
            role="tab"
            class="nt-committee__pill"
            :class="{
              'is-active': activeSeat?.role === seat.role,
              'is-veto': Boolean(seat.opinion?.riskVeto),
            }"
            :aria-selected="activeSeat?.role === seat.role"
            @click="selectCommitteeRole(seat.role)"
          >
            <span class="nt-committee__name">{{ seat.label }}</span>
            <NtBadge v-if="seat.opinion?.riskVeto" tone="danger">VETO</NtBadge>
            <NtBadge v-else-if="seat.opinion" :tone="voteMeta(seat.opinion.vote).tone">
              {{ voteMeta(seat.opinion.vote).label }}
            </NtBadge>
            <span v-else-if="seat.streamText" class="nt-committee__live-dot" aria-hidden="true" />
          </button>
        </div>

        <div v-if="activeSeat && (activeSeat.opinion || activeSeat.streamText)" class="nt-committee__detail">
          <div class="nt-committee__detail-head">
            <strong class="nt-committee__detail-title">{{ activeSeat.label }}</strong>
            <div class="nt-committee__detail-meta mono">
              <template v-if="activeSeat.opinion">
                <span>
                  确信度
                  <strong v-if="formatConfidence(activeSeat.opinion.conviction) !== null">
                    {{ formatConfidence(activeSeat.opinion.conviction) }}
                  </strong>
                  <NtMissing v-else label="—" />
                </span>
                <NtBadge v-if="activeSeat.opinion.riskVeto" tone="danger">触发一票否决</NtBadge>
                <NtBadge v-else-if="activeSeat.opinion.degraded" tone="warn">降级</NtBadge>
              </template>
              <NtBadge v-else tone="ai">流式表决中</NtBadge>
            </div>
          </div>

          <p v-if="activeSeat.opinion?.thesis" class="nt-committee__thesis">{{ activeSeat.opinion.thesis }}</p>
          <p v-else-if="activeSeat.streamText" class="nt-committee__stream mono">{{ activeSeat.streamText }}</p>

          <p v-if="activeSeat.opinion?.failureMode || activeSeat.opinion?.trigger" class="nt-committee__risk">
            <span>失败模式：{{ activeSeat.opinion.failureMode || '—' }}</span>
            <span v-if="activeSeat.opinion.trigger"> · 触发：{{ activeSeat.opinion.trigger }}</span>
          </p>

          <div v-if="activeSeat.opinion?.citations?.length" class="nt-debate__cites">
            <button
              v-for="cite in activeSeat.opinion.citations"
              :key="cite.id"
              type="button"
              class="nt-cite-chip"
              :class="{ 'is-verified': cite.verified === true, 'is-failed': cite.verified === false }"
              @click="emit('select-citation', cite)"
            >
              <span class="nt-cite-chip__id mono">[{{ cite.id }}]</span>
              <span class="nt-cite-chip__label">{{ cite.label }}</span>
              <span v-if="cite.source" class="nt-cite-chip__src">{{ cite.source }}</span>
            </button>
          </div>
        </div>
      </section>

      <!-- Tab 1: 多方逻辑 Bull -->
      <template v-if="activeTab === 'bull'">
        <div v-if="bull" class="nt-debate__content">
          <div class="nt-debate__meta-row">
            <NtBadge tone="up">多方核心论点</NtBadge>
            <span class="nt-debate__conf mono">
              置信度
              <strong v-if="formatConfidence(bull.confidence) !== null" class="is-up">
                {{ formatConfidence(bull.confidence) }}
              </strong>
              <NtMissing v-else label="—" />
            </span>
          </div>

          <p class="nt-debate__thesis">{{ bull.thesis || '—' }}</p>

          <ul v-if="bull.points.length" class="nt-debate__points">
            <li v-for="(pt, idx) in bull.points" :key="idx" class="nt-debate__point nt-debate__point--bull">
              {{ pt }}
            </li>
          </ul>

          <div v-if="bull.citations?.length" class="nt-debate__cites" aria-label="多方引用证据">
            <button
              v-for="cite in bull.citations"
              :key="cite.id"
              type="button"
              class="nt-cite-chip"
              :class="{ 'is-verified': cite.verified === true, 'is-failed': cite.verified === false }"
              @click="emit('select-citation', cite)"
            >
              <span class="nt-cite-chip__id mono">[{{ cite.id }}]</span>
              <span class="nt-cite-chip__label">{{ cite.label }}</span>
              <span v-if="cite.source" class="nt-cite-chip__src">{{ cite.source }}</span>
            </button>
          </div>
        </div>
        <div v-else-if="bullStreamText" class="nt-debate__stream-wrap">
          <div ref="streamBoxRef" class="nt-debate__stream mono" aria-live="polite" @scroll="onStreamScroll">
            {{ bullStreamText }}<span v-if="streaming" class="nt-debate__caret" aria-hidden="true" />
          </div>
          <button v-if="!stickyAutoScroll" type="button" class="nt-debate__jump-btn" @click="jumpStreamBottom">
            回到底部
          </button>
        </div>
        <NtEmpty
          v-else
          state="missing"
          title="尚未产出多方逻辑"
          hint="触发深度红蓝辩论后将展示多方核心论点与引用证据。"
        />
      </template>

      <!-- Tab 2: 空方事前验尸 Pre-Mortem -->
      <template v-else-if="activeTab === 'bear'">
        <div v-if="bear" class="nt-debate__content">
          <div class="nt-debate__meta-row">
            <NtBadge tone="warn">事前验尸 · 失败假设</NtBadge>
            <span class="nt-debate__conf mono">
              <template v-if="formatConfidence(bear.confidence) !== null">
                风险权重
                <strong class="is-warn">{{ formatConfidence(bear.confidence) }}</strong>
              </template>
              <template v-else-if="bearSeverity">
                风险等级
                <NtBadge :tone="bearSeverity.tone">{{ bearSeverity.label }}</NtBadge>
              </template>
              <template v-else>
                风险权重
                <NtMissing label="—" />
              </template>
            </span>
          </div>

          <p class="nt-debate__thesis nt-debate__thesis--bear">{{ bear.thesis || '—' }}</p>

          <ul v-if="bear.points.length" class="nt-debate__points">
            <li v-for="(pt, idx) in bear.points" :key="idx" class="nt-debate__point nt-debate__point--bear">
              {{ pt }}
            </li>
          </ul>

          <div v-if="bear.citations?.length" class="nt-debate__cites" aria-label="空方风险依据">
            <button
              v-for="cite in bear.citations"
              :key="cite.id"
              type="button"
              class="nt-cite-chip"
              :class="{ 'is-verified': cite.verified === true, 'is-failed': cite.verified === false }"
              @click="emit('select-citation', cite)"
            >
              <span class="nt-cite-chip__id mono">[{{ cite.id }}]</span>
              <span class="nt-cite-chip__label">{{ cite.label }}</span>
              <span v-if="cite.source" class="nt-cite-chip__src">{{ cite.source }}</span>
            </button>
          </div>
        </div>
        <div v-else-if="bearStreamText" class="nt-debate__stream-wrap">
          <div ref="streamBoxRef" class="nt-debate__stream nt-debate__stream--bear mono" aria-live="polite" @scroll="onStreamScroll">
            {{ bearStreamText }}<span v-if="streaming" class="nt-debate__caret" aria-hidden="true" />
          </div>
          <button v-if="!stickyAutoScroll" type="button" class="nt-debate__jump-btn" @click="jumpStreamBottom">
            回到底部
          </button>
        </div>
        <NtEmpty
          v-else
          state="missing"
          title="尚未产出空方事前验尸"
          hint="触发深度红蓝辩论后将列举最可能的亏损路径与风险依据。"
        />
      </template>

      <!-- Tab 3: 裁决与证伪红线 Judge -->
      <template v-else>
        <div v-if="judge" class="nt-debate__content">
          <div class="nt-debate__meta-row">
            <NtBadge :tone="judgeTone">{{ judge.verdict || '待裁决' }}</NtBadge>
            <div class="nt-debate__judge-metrics mono">
              <span v-if="judge.disagreementScore != null && Number.isFinite(judge.disagreementScore)" class="nt-debate__conf">
                分歧度
                <strong>{{ Math.round(judge.disagreementScore) }}</strong>
              </span>
              <span class="nt-debate__conf">
                裁决信念
                <strong v-if="formatConfidence(judge.conviction) !== null">
                  {{ formatConfidence(judge.conviction) }}
                </strong>
                <NtMissing v-else label="—" />
              </span>
            </div>
          </div>

          <div v-if="judge.riskVetoTriggered" class="nt-debate__veto" role="alert">
            <NtBadge tone="danger">首席风控官 VETO 否决</NtBadge>
            <span class="nt-debate__veto-text">
              {{ judge.riskVetoReasons?.length ? judge.riskVetoReasons.join('；') : '已触发高危风控一票否决，严禁激进追高。' }}
            </span>
          </div>

          <p class="nt-debate__thesis">{{ judge.summary || '—' }}</p>

          <div class="nt-debate__redline" :class="{ 'is-missing': !hasInvalidation }" role="region" aria-label="证伪红线">
            <div class="nt-debate__redline-head">
              <span class="nt-debate__redline-tag">证伪红线</span>
              <span v-if="invalidationPriceText !== null" class="nt-debate__redline-price mono">
                破位价 {{ invalidationPriceText }}
              </span>
              <NtMissing v-else label="—" reason="未设证伪价" />
            </div>
            <p class="nt-debate__redline-cond">
              {{ judge.invalidationCondition || '未提供文字证伪条件，请以规则止损位为准。' }}
            </p>
          </div>

          <p v-if="judge.validatorNote" class="nt-debate__validator-note">
            {{ judge.validatorNote }}
          </p>

          <div v-if="judge.citations?.length" class="nt-debate__cites" aria-label="裁决引用证据">
            <button
              v-for="cite in judge.citations"
              :key="cite.id"
              type="button"
              class="nt-cite-chip"
              :class="{ 'is-verified': cite.verified === true, 'is-failed': cite.verified === false }"
              @click="emit('select-citation', cite)"
            >
              <span class="nt-cite-chip__id mono">[{{ cite.id }}]</span>
              <span class="nt-cite-chip__label">{{ cite.label }}</span>
              <span v-if="cite.source" class="nt-cite-chip__src">{{ cite.source }}</span>
            </button>
          </div>
        </div>
        <div v-else-if="judgeStreamText" class="nt-debate__stream-wrap">
          <div ref="streamBoxRef" class="nt-debate__stream mono" aria-live="polite" @scroll="onStreamScroll">
            {{ judgeStreamText }}<span v-if="streaming" class="nt-debate__caret" aria-hidden="true" />
          </div>
          <button v-if="!stickyAutoScroll" type="button" class="nt-debate__jump-btn" @click="jumpStreamBottom">
            回到底部
          </button>
        </div>
        <NtEmpty
          v-else
          state="missing"
          title="尚未产出裁决与证伪红线"
          hint="多空辩论完成后将给出综合裁决及明确的逻辑证伪价位。"
        />
      </template>

      <!-- 若已有结构化报告且仍在实时流式补充当前频道，下方显示粘性流式日志 -->
      <div
        v-if="streaming && activeStreamText && ((activeTab === 'bull' && bull) || (activeTab === 'bear' && bear) || (activeTab === 'judge' && judge))"
        class="nt-debate__stream-wrap"
      >
        <div ref="streamBoxRef" class="nt-debate__stream mono" aria-live="polite" @scroll="onStreamScroll">
          {{ activeStreamText }}<span class="nt-debate__caret" aria-hidden="true" />
        </div>
        <button v-if="!stickyAutoScroll" type="button" class="nt-debate__jump-btn" @click="jumpStreamBottom">
          回到底部
        </button>
      </div>
    </div>
  </section>
</template>

<style scoped>
.nt-debate {
  container-type: inline-size;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px 16px;
  border-radius: var(--nt-radius-l);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.nt-debate.is-embedded {
  padding: 6px 0 0;
  border: none;
  border-top: 1px solid var(--nt-border-0);
  border-radius: 0;
  background: transparent;
}

.nt-debate__scaffold {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 4px;
}

.nt-debate__scaffold-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.nt-debate__slot-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 9px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  border-top-width: 2px;
  background: var(--nt-data-inset);
}

.nt-debate__slot-card.is-bull {
  border-top-color: var(--nt-up);
}

.nt-debate__slot-card.is-bear {
  border-top-color: var(--nt-warn);
}

.nt-debate__slot-card.is-focused {
  border-color: var(--nt-border-2);
  background: var(--nt-bg-2);
}

.nt-debate__slot-card.is-bull.is-focused {
  border-top-color: var(--nt-up);
}

.nt-debate__slot-card.is-bear.is-focused {
  border-top-color: var(--nt-warn);
}

.nt-debate__slot-head {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 4px 8px;
}

.nt-debate__slot-title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
}

.nt-debate__slot-title.is-up {
  color: var(--nt-up);
}

.nt-debate__slot-title.is-warn {
  color: var(--nt-warn);
}

.nt-debate__slot-metric {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-debate__slot-body {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.nt-debate__slot-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 2px;
  border-bottom: 1px solid var(--nt-border-0);
  background: transparent;
  font-size: var(--nt-fs-micro);
}

.nt-debate__slot-k {
  font-family: var(--nt-font-sans);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-debate__slot-dash {
  color: var(--nt-text-3);
  opacity: 0.7;
}

.nt-debate__slot-hint {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  line-height: 1.4;
}

.nt-debate__slot-redline {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  border-left: 2px solid color-mix(in srgb, var(--nt-danger) 70%, var(--nt-border-2));
  background: color-mix(in srgb, var(--nt-danger) 5%, var(--nt-data-inset));
}

.nt-debate__slot-redline.is-focused {
  border-color: color-mix(in srgb, var(--nt-danger) 65%, var(--nt-border-2));
  background: var(--nt-danger-soft);
}

.nt-debate__slot-redline-title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-danger);
}

.nt-debate__prompt {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 6px;
  min-height: 28px;
  padding: 4px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-text-1);
  font-size: var(--nt-fs-caption);
  line-height: 1.35;
}

.nt-debate__prompt-spark {
  color: var(--nt-ai);
  font-size: var(--nt-fs-caption);
  line-height: 1;
}

@container (max-width: 280px) {
  .nt-debate__scaffold-grid {
    grid-template-columns: minmax(0, 1fr);
  }
}

.nt-debate__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  max-height: 40px;
  flex-wrap: nowrap;
}

.nt-debate__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.nt-debate__spark {
  color: var(--nt-ai);
  font-size: var(--nt-fs-panel);
  line-height: 1;
}

.nt-debate__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.nt-debate__badges {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.nt-debate__loading {
  padding: 8px 0;
}

.nt-debate__panel {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 4px;
}

/* 交互式四席投委会钻取 */
.nt-committee {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.nt-committee__pills {
  display: flex;
  align-items: center;
  gap: 4px;
  overflow-x: auto;
  scrollbar-width: none;
  flex-wrap: nowrap;
}

.nt-committee__pills::-webkit-scrollbar {
  display: none;
}

.nt-committee__pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.nt-committee__pill.is-active {
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
  color: var(--nt-text-1);
}

.nt-committee__pill.is-veto {
  border-color: color-mix(in srgb, var(--nt-danger) 55%, var(--nt-border-1));
}

.nt-committee__pill:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.nt-committee__live-dot {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-ai);
}

.nt-committee__detail {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
}

.nt-committee__detail-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.nt-committee__detail-title {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.nt-committee__detail-meta {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.nt-committee__thesis,
.nt-committee__stream {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.45;
  color: var(--nt-text-1);
  white-space: pre-wrap;
}

.nt-committee__risk {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
  line-height: 1.4;
}

.nt-debate__content {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.nt-debate__meta-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.nt-debate__judge-metrics {
  display: inline-flex;
  align-items: center;
  gap: 10px;
}

.nt-debate__conf {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.nt-debate__conf strong {
  color: var(--nt-text-1);
  font-weight: 600;
}

.nt-debate__conf strong.is-up {
  color: var(--nt-up);
}

.nt-debate__conf strong.is-warn {
  color: var(--nt-warn);
}

.nt-debate__veto {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 55%, transparent);
  background: var(--nt-danger-soft);
}

.nt-debate__veto-text {
  font-size: var(--nt-fs-micro);
  color: var(--nt-danger);
  line-height: 1.4;
}

.nt-debate__thesis {
  margin: 0;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border-left: 2px solid var(--nt-accent);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-body);
  line-height: 1.5;
  color: var(--nt-text-1);
  max-width: 72ch;
}

.nt-debate__thesis--bear {
  border-left-color: var(--nt-warn);
}

.nt-debate__points {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.nt-debate__point {
  position: relative;
  padding-left: 12px;
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-2);
  max-width: 72ch;
}

.nt-debate__point::before {
  content: '';
  position: absolute;
  left: 0;
  top: 7px;
  width: 5px;
  height: 5px;
  border-radius: 50%;
}

.nt-debate__point--bull::before {
  background: var(--nt-up);
}

.nt-debate__point--bear::before {
  background: var(--nt-warn);
}

.nt-debate__stream-wrap {
  position: relative;
}

.nt-debate__stream {
  max-height: 180px;
  overflow-y: auto;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border-left: 2px solid var(--nt-ai);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
  line-height: 1.5;
  color: var(--nt-text-1);
  white-space: pre-wrap;
}

.nt-debate__stream--bear {
  border-left-color: var(--nt-warn);
}

.nt-debate__caret {
  display: inline-block;
  width: 6px;
  height: 11px;
  margin-left: 3px;
  vertical-align: -1px;
  background: var(--nt-ai);
  border-radius: 1px;
}

.nt-debate__jump-btn {
  position: absolute;
  right: 8px;
  bottom: 8px;
  min-height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-ai-border);
  background: var(--nt-overlay-bg);
  color: var(--nt-ai);
  font: 500 var(--nt-fs-micro)/1 var(--nt-font-sans);
  cursor: pointer;
}

.nt-debate__redline {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid color-mix(in srgb, var(--nt-danger) 50%, transparent);
  border-left: 3px solid var(--nt-danger);
  background: var(--nt-danger-soft);
}

.nt-debate__redline.is-missing {
  border-color: var(--nt-border-1);
  border-left-color: var(--nt-border-2);
  background: var(--nt-data-inset);
}

.nt-debate__redline-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.nt-debate__redline-tag {
  font-size: var(--nt-fs-micro);
  font-weight: 700;
  color: var(--nt-danger);
  letter-spacing: 0.04em;
}

.nt-debate__redline.is-missing .nt-debate__redline-tag {
  color: var(--nt-text-3);
}

.nt-debate__redline-price {
  font-size: var(--nt-fs-panel);
  font-weight: 700;
  color: var(--nt-danger);
}

.nt-debate__redline-cond {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.45;
  color: var(--nt-text-1);
}

.nt-debate__validator-note {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.nt-debate__cites {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
  padding-top: 4px;
}

.nt-cite-chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  min-height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.nt-cite-chip:hover {
  border-color: var(--nt-accent-border);
  background: var(--nt-bg-3);
  color: var(--nt-text-1);
}

.nt-cite-chip:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.nt-cite-chip.is-verified {
  border-color: color-mix(in srgb, var(--nt-success) 40%, var(--nt-border-1));
}

.nt-cite-chip.is-failed {
  border-color: color-mix(in srgb, var(--nt-danger) 50%, var(--nt-border-1));
}

.nt-cite-chip__id {
  color: var(--nt-ai);
  font-weight: 600;
}

.nt-cite-chip__label {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.nt-cite-chip__src {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
