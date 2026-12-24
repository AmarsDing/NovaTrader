<script setup lang="ts">
/**
 * 红蓝对抗与事前验尸 3-Tab 研判面板（曜石 Obsidian）：
 * - 三页签布局：[多方逻辑 Bull | 空方事前验尸 Pre-Mortem | 裁决与证伪红线 Judge]；
 * - 紧凑证据引用胶囊（支持点击溯源 select-citation）；
 * - 裁决页突出高亮「证伪价 / 证伪条件」风险红线与 Dexter 确定性自验证状态；
 * - 严守「没取到 ≠ 0」，缺失评分/证伪价显式使用 NtMissing。
 * 纯展示组件（禁引 store/router）。
 */
import { computed, ref, watch } from 'vue'
import { price } from '@/utils/format'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import NtTabs, { type TabItem } from '@/ui/NtTabs.vue'

export type DebateTabKey = 'bull' | 'bear' | 'judge'

export interface DebateCitation {
  id: string
  label: string
  source?: string
  kind?: 'fact' | 'rule' | 'event' | 'market' | 'filing' | string
  verified?: boolean
}

export interface DebateSideReport {
  thesis: string
  points: string[]
  confidence?: number | null
  citations?: DebateCitation[]
}

export interface DebateJudgeReport {
  verdict: string
  summary: string
  conviction?: number | null
  actionBias?: 'bullish' | 'cautious' | 'veto' | 'neutral' | string
  invalidationPrice?: number | null
  invalidationCondition?: string
  symbol?: string
  validatorPassed?: boolean | null
  validatorNote?: string
  citations?: DebateCitation[]
}

export interface DebateBundle {
  bull?: DebateSideReport | null
  bear?: DebateSideReport | null
  judge?: DebateJudgeReport | null
}

const TAB_ITEMS: TabItem[] = [
  { value: 'bull', label: '多方逻辑 Bull' },
  { value: 'bear', label: '空方事前验尸 Pre-Mortem' },
  { value: 'judge', label: '裁决与证伪红线 Judge' },
]

const props = withDefaults(
  defineProps<{
    bull?: DebateSideReport | null
    bear?: DebateSideReport | null
    judge?: DebateJudgeReport | null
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

const judgeTone = computed<BadgeTone>(() => {
  const bias = (props.judge?.actionBias || '').toLowerCase()
  if (bias === 'veto') return 'danger'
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

const hasAnyPayload = computed(() => Boolean(props.bull || props.bear || props.judge))

const validatorBadge = computed<{ label: string; tone: BadgeTone } | null>(() => {
  if (props.degraded) return { label: '降级·仅供参考', tone: 'warn' }
  if (props.judge?.validatorPassed === true) return { label: 'Validator 验真通过', tone: 'success' }
  if (props.judge?.validatorPassed === false) return { label: 'Validator 核验存疑', tone: 'danger' }
  return null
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
        <NtBadge v-if="validatorBadge" :tone="validatorBadge.tone">{{ validatorBadge.label }}</NtBadge>
      </div>
    </header>

    <NtTabs :model-value="activeTab" :items="TAB_ITEMS" @update:model-value="onTabChange" />

    <div v-if="loading" class="nt-debate__loading">
      <NtSkeleton :rows="4" />
    </div>

    <!-- 无辩论负载时渲染双列机构脚手架（多方核心催化 | 空方事前验尸 + 逻辑证伪红线），杜绝空白方框 -->
    <div v-else-if="!hasAnyPayload" class="nt-debate__scaffold" role="region" aria-label="红蓝对抗待触发脚手架">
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
              风险权重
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
              :class="{ 'is-verified': cite.verified }"
              @click="emit('select-citation', cite)"
            >
              <span class="nt-cite-chip__id mono">[{{ cite.id }}]</span>
              <span class="nt-cite-chip__label">{{ cite.label }}</span>
              <span v-if="cite.source" class="nt-cite-chip__src">{{ cite.source }}</span>
            </button>
          </div>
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
              风险权重
              <strong v-if="formatConfidence(bear.confidence) !== null" class="is-warn">
                {{ formatConfidence(bear.confidence) }}
              </strong>
              <NtMissing v-else label="—" />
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
              :class="{ 'is-verified': cite.verified }"
              @click="emit('select-citation', cite)"
            >
              <span class="nt-cite-chip__id mono">[{{ cite.id }}]</span>
              <span class="nt-cite-chip__label">{{ cite.label }}</span>
              <span v-if="cite.source" class="nt-cite-chip__src">{{ cite.source }}</span>
            </button>
          </div>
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
            <span class="nt-debate__conf mono">
              裁决信念
              <strong v-if="formatConfidence(judge.conviction) !== null">
                {{ formatConfidence(judge.conviction) }}
              </strong>
              <NtMissing v-else label="—" />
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
              :class="{ 'is-verified': cite.verified }"
              @click="emit('select-citation', cite)"
            >
              <span class="nt-cite-chip__id mono">[{{ cite.id }}]</span>
              <span class="nt-cite-chip__label">{{ cite.label }}</span>
              <span v-if="cite.source" class="nt-cite-chip__src">{{ cite.source }}</span>
            </button>
          </div>
        </div>
        <NtEmpty
          v-else
          state="missing"
          title="尚未产出裁决与证伪红线"
          hint="多空辩论完成后将给出综合裁决及明确的逻辑证伪价位。"
        />
      </template>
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

/* 空载双列机构脚手架：多方核心催化 | 空方事前验尸 + 逻辑证伪红线 + 触发提示 */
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
  transition:
    border-color var(--nt-transition),
    background-color var(--nt-transition);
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
  transition:
    border-color var(--nt-transition),
    background-color var(--nt-transition);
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
  padding-top: 4px;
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
  transition:
    border-color var(--nt-transition),
    background var(--nt-transition),
    color var(--nt-transition);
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

.nt-cite-chip__id {
  color: var(--nt-ai);
  font-weight: 600;
}

.nt-cite-chip__label {
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: 180px;
}

.nt-cite-chip__src {
  color: var(--nt-text-3);
  white-space: nowrap;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
