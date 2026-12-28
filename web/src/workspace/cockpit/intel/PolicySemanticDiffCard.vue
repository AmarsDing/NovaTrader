<script setup lang="ts">
/**
 * 政策/央行通稿语义 Diff 检视卡（曜石 Obsidian）：
 * - 文本增删与多空极性解耦：新增措辞使用中性 --nt-accent 语义芯片，删去措辞使用中性 --nt-text-2 + 删除线；
 * - 仅在 Path Factor 鹰鸽立场边际变化（hawkishDovishDelta）使用偏鸽 --nt-up / 偏鹰 --nt-down 语义极性；
 * - 自动提炼机构级通稿标题，支持一键联动叙事雷达/因果图谱与「AI 解读」（autoExecute: false）；
 * - 支持弹窗手动输入当期/上期文本即时执行 /api/intel/policy-diff。
 */
import { computed, ref, watch } from 'vue'
import type { PolicyDiffRecord, PolicyDiffRequest } from '@/api/causal'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSelect, { type SelectOption } from '@/ui/NtSelect.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import { classifyPolicyDelta, derivePolicyDocTitle, policyDeltaBarPct } from './policy-diff-metrics'

const props = withDefaults(
  defineProps<{
    diffs: PolicyDiffRecord[]
    loading?: boolean
    offline?: boolean
    /** 接口报错（非离线）。没有缓存时写「没取到」，不能写成「暂无」。 */
    failed?: boolean
    offlineReason?: string
    submitting?: boolean
    readonly?: boolean
  }>(),
  {
    loading: false,
    offline: false,
    failed: false,
    offlineReason: '',
    submitting: false,
    readonly: false,
  },
)

const emit = defineEmits<{
  (e: 'run-diff', payload: PolicyDiffRequest): void
  (e: 'select-diff', diff: PolicyDiffRecord): void
  (e: 'link-causal', diff: PolicyDiffRecord): void
  (e: 'ask-ai', diff: PolicyDiffRecord): void
  (e: 'retry'): void
}>()

const activeIdx = ref<number>(0)
const showAllPairs = ref(false)
const modalOpen = ref(false)
const prevText = ref('')
const currText = ref('')
const formError = ref('')

watch(
  () => [props.diffs.length, props.diffs[0]?.id ?? null] as const,
  ([len, firstId], [prevLen, prevFirstId]) => {
    if (len > (prevLen ?? 0) || firstId !== prevFirstId || activeIdx.value >= len) {
      activeIdx.value = 0
    }
  },
)

watch(activeIdx, () => {
  showAllPairs.value = false
  if (activeDiff.value) emit('select-diff', activeDiff.value)
})

const activeDiff = computed<PolicyDiffRecord | null>(() => props.diffs[activeIdx.value] ?? null)

const activeDocTitle = computed(() =>
  activeDiff.value ? derivePolicyDocTitle(activeDiff.value, activeIdx.value) : '',
)

const visiblePairs = computed(() => {
  const pairs = activeDiff.value?.changedPairs ?? []
  return showAllPairs.value ? pairs : pairs.slice(0, 3)
})

function formatSimilarityPct(val: number | null | undefined): string | null {
  if (val === null || val === undefined || !Number.isFinite(val)) return null
  const pct = val <= 1 && val >= 0 ? val * 100 : val
  return `${Math.round(pct)}% 相似`
}

const diffOptions = computed<SelectOption[]>(() =>
  props.diffs.map((d, idx) => ({
    value: idx,
    label: derivePolicyDocTitle(d, idx),
  })),
)

const activeDeltaMeta = computed(() =>
  activeDiff.value ? classifyPolicyDelta(activeDiff.value.hawkishDovishDelta) : null,
)

function stanceText(score: number | null): string | null {
  if (score === null || !Number.isFinite(score)) return null
  return `${score > 0 ? '+' : ''}${score.toFixed(2)}`
}

function submitDiff() {
  const prev = prevText.value.trim()
  const curr = currText.value.trim()
  if (!prev || !curr) {
    formError.value = '请同时输入上期与当期政策原文后再执行语义比对。'
    return
  }
  formError.value = ''
  activeIdx.value = 0
  emit('run-diff', { prev_text: prev, curr_text: curr, persist: true })
  modalOpen.value = false
}

function openDiffModal() {
  formError.value = ''
  modalOpen.value = true
}
</script>

<template>
  <section class="pdiff" aria-label="政策语义 Diff">
    <header class="pdiff__head nt-card-head">
      <div class="pdiff__title-wrap">
        <h2 class="pdiff__title">政策语义 Diff</h2>
        <NtHint
          text="对政治局会议、中央经济工作会议、央行例会及 FOMC 通稿与上期做左右对照语义 Diff：文本增删采用中性高亮（新增青色 / 删去中性灰删除线），多空极性仅用于 Path Factor 鹰鸽立场判断；支持联动叙事雷达与因果图谱及一键 AI 解读。"
        />
        <NtBadge v-if="offline && diffs.length" tone="warn" dot>离线缓存</NtBadge>
        <NtBadge v-else-if="offline" tone="warn" dot>离线</NtBadge>
      </div>

      <div class="pdiff__tools">
        <NtSelect
          v-if="!offline && diffOptions.length > 1"
          :model-value="activeIdx"
          :options="diffOptions"
          class="pdiff__select"
          aria-label="选择政策比对记录"
          @update:model-value="activeIdx = Number($event)"
        />
        <NtButton
          v-if="activeDiff"
          size="sm"
          variant="quiet"
          class="pdiff__ai-btn"
          title="将当前通稿语义变更交给智脑深度解读（仅分析不下单）"
          @click="emit('ask-ai', activeDiff)"
        >
          AI 解读
        </NtButton>
        <NtButton
          v-if="!readonly"
          size="sm"
          :disabled="offline"
          :loading="submitting"
          title="新建政策语义比对"
          aria-label="新建政策语义比对"
          @click="openDiffModal"
        >
          比对
        </NtButton>
      </div>
    </header>

    <template v-if="offline && !diffs.length">
      <div class="pdiff__metrics mono">
        <div class="pdiff__kv">
          <span>当期立场</span>
          <strong><NtMissing label="—" /></strong>
        </div>
        <div class="pdiff__kv">
          <span>上期立场</span>
          <strong><NtMissing label="—" /></strong>
        </div>
        <div class="pdiff__kv">
          <span>鹰鸽 Δ</span>
          <strong><NtMissing label="—" /></strong>
        </div>
      </div>

      <div class="pdiff__offline-slot" role="status">
        <span class="pdiff__offline-title">暂无数据 · 离线</span>
        <span class="pdiff__offline-meta">{{ offlineReason || '后端政策语义引擎离线，无法拉取最新通稿 Diff' }}</span>
      </div>
    </template>

    <div v-else-if="loading && !diffs.length" class="pdiff__loading">
      <NtSkeleton :rows="4" />
    </div>

    <NtEmpty
      v-else-if="failed && !diffs.length"
      state="missing"
      title="政策比对没取到"
      hint="接口返回错误，不代表没有已保存的比对。"
      action="重试"
      @action="emit('retry')"
    />

    <NtEmpty
      v-else-if="!activeDiff"
      state="empty"
      title="暂无政策语义比对"
      hint="尚无已落库的会议通稿 Diff，可点击右上角「新建比对」即时粘贴两期原文。"
    />

    <div v-else class="pdiff__body">
      <div class="pdiff__docbar nt-card-subbar">
        <span class="pdiff__doc-title" :title="activeDocTitle">{{ activeDocTitle }}</span>
        <button
          type="button"
          class="pdiff__link-btn"
          title="按该政策主题联动聚焦叙事雷达与因果传导图谱"
          @click="emit('link-causal', activeDiff)"
        >
          联动图谱
        </button>
      </div>

      <div class="pdiff__metrics mono">
        <div class="pdiff__kv">
          <span>当期立场</span>
          <strong v-if="stanceText(activeDiff.currStanceScore) !== null">
            {{ stanceText(activeDiff.currStanceScore) }}
          </strong>
          <NtMissing v-else label="—" />
        </div>
        <div class="pdiff__kv">
          <span>上期立场</span>
          <strong v-if="stanceText(activeDiff.prevStanceScore) !== null">
            {{ stanceText(activeDiff.prevStanceScore) }}
          </strong>
          <NtMissing v-else label="—" />
        </div>
        <div class="pdiff__kv">
          <span>Path Factor Δ</span>
          <strong
            v-if="stanceText(activeDiff.hawkishDovishDelta) !== null"
            :class="{
              'is-dovish': activeDeltaMeta?.direction === 'dovish',
              'is-hawkish': activeDeltaMeta?.direction === 'hawkish',
            }"
          >
            {{ stanceText(activeDiff.hawkishDovishDelta) }}
          </strong>
          <NtMissing v-else label="—" />
        </div>
      </div>

      <!-- Path Factor 双向鹰鸽变化条（平滑词典标尺 tanh(|Δ|/3.5)·50%，左偏鸽 --nt-up / 右偏鹰 --nt-down） -->
      <div v-if="activeDiff.hawkishDovishDelta !== null" class="pdiff__delta-meter" aria-label="鹰鸽边际变化刻度">
        <span class="pdiff__delta-edge">偏鸽</span>
        <div class="pdiff__delta-track">
          <span class="pdiff__delta-mid" />
          <i
            v-if="activeDiff.hawkishDovishDelta < 0"
            class="pdiff__delta-fill pdiff__delta-fill--left"
            :style="{ width: `${policyDeltaBarPct(activeDiff.hawkishDovishDelta)}%` }"
          />
          <i
            v-else-if="activeDiff.hawkishDovishDelta > 0"
            class="pdiff__delta-fill pdiff__delta-fill--right"
            :style="{ width: `${policyDeltaBarPct(activeDiff.hawkishDovishDelta)}%` }"
          />
        </div>
        <span class="pdiff__delta-edge">偏鹰</span>
        <NtBadge v-if="activeDeltaMeta" :tone="activeDeltaMeta.tone" class="pdiff__delta-pill mono">
          {{ activeDeltaMeta.label }}
        </NtBadge>
      </div>

      <p v-if="activeDiff.pathSurpriseNote" class="pdiff__note">
        {{ activeDiff.pathSurpriseNote }}
      </p>

      <!-- 左右并排中性文本 Diff：左删去（中性 --nt-text-2 删除线） / 右新增（中性 --nt-accent） -->
      <div class="pdiff__side-by-side">
        <div class="pdiff__pane pdiff__pane--rem">
          <div class="pdiff__pane-head">
            <span class="pdiff__sub">删去措辞</span>
            <span class="mono pdiff__pane-cnt">−{{ activeDiff.removedPhrases.length }}</span>
          </div>
          <div v-if="activeDiff.removedPhrases.length" class="pdiff__chips" role="list" aria-label="删去措辞">
            <span
              v-for="(phrase, idx) in activeDiff.removedPhrases"
              :key="`rem-${idx}`"
              role="listitem"
              class="pdiff__chip pdiff__chip--rem"
            >
              − {{ phrase }}
            </span>
          </div>
          <NtMissing v-else label="—" reason="无删去措辞" />
        </div>

        <div class="pdiff__pane pdiff__pane--add">
          <div class="pdiff__pane-head">
            <span class="pdiff__sub">新增措辞</span>
            <span class="mono pdiff__pane-cnt">+{{ activeDiff.addedPhrases.length }}</span>
          </div>
          <div v-if="activeDiff.addedPhrases.length" class="pdiff__chips" role="list" aria-label="新增措辞">
            <span
              v-for="(phrase, idx) in activeDiff.addedPhrases"
              :key="`add-${idx}`"
              role="listitem"
              class="pdiff__chip pdiff__chip--add"
            >
              + {{ phrase }}
            </span>
          </div>
          <NtMissing v-else label="—" reason="无新增措辞" />
        </div>
      </div>

      <div v-if="activeDiff.changedPairs.length" class="pdiff__pairs">
        <div class="pdiff__pairs-head">
          <span class="pdiff__sub">逐句改写 ({{ activeDiff.changedPairs.length }})</span>
          <button
            v-if="activeDiff.changedPairs.length > 3"
            type="button"
            class="pdiff__pairs-toggle"
            :aria-expanded="showAllPairs"
            @click="showAllPairs = !showAllPairs"
          >
            {{ showAllPairs ? '收起' : `展开全部 (${activeDiff.changedPairs.length})` }}
          </button>
        </div>
        <ul class="pdiff__pair-list">
          <li v-for="(pair, idx) in visiblePairs" :key="`pair-${idx}`" class="pdiff__pair">
            <div class="pdiff__pair-top">
              <span class="pdiff__pair-idx mono">#{{ idx + 1 }}</span>
              <NtBadge v-if="formatSimilarityPct(pair.similarity) !== null" tone="neutral" class="mono">
                {{ formatSimilarityPct(pair.similarity) }}
              </NtBadge>
            </div>
            <div class="pdiff__pair-line pdiff__pair-line--rem">− {{ pair.removed || '—' }}</div>
            <div class="pdiff__pair-line pdiff__pair-line--add">+ {{ pair.added || '—' }}</div>
          </li>
        </ul>
      </div>
    </div>

    <NtModal v-model:open="modalOpen" title="新建政策语义比对" width="560px">
      <div class="pdiff-form">
        <p v-if="formError" class="pdiff-form__err" role="alert">{{ formError }}</p>
        <label class="pdiff-form__field">
          <span>上期原文</span>
          <textarea
            v-model="prevText"
            rows="4"
            class="pdiff-form__area"
            placeholder="粘贴上期会议通稿或政策文本…"
          />
        </label>
        <label class="pdiff-form__field">
          <span>当期原文</span>
          <textarea
            v-model="currText"
            rows="4"
            class="pdiff-form__area"
            placeholder="粘贴当期会议通稿或政策文本…"
          />
        </label>
      </div>
      <template #footer>
        <NtButton variant="quiet" @click="modalOpen = false">取消</NtButton>
        <NtButton variant="primary" :loading="submitting" @click="submitDiff">执行比对</NtButton>
      </template>
    </NtModal>
  </section>
</template>

<style scoped>
.pdiff {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  min-width: 0;
  min-height: 0;
  height: 100%;
  overflow: hidden;
}

.pdiff__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  height: var(--nt-card-head-h, 34px);
  max-height: 34px;
  padding: 0 0 6px;
  background: transparent;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.pdiff__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.pdiff__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.pdiff__tools {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.pdiff__tools :deep(.nt-btn) {
  white-space: nowrap;
  flex-shrink: 0;
}

.pdiff__select {
  max-width: 132px;
  min-width: 0;
}

.pdiff__select :deep(select) {
  width: 100%;
  max-width: 132px;
  height: 26px;
  min-height: 26px;
  padding: 0 22px 0 8px;
  font-size: var(--nt-fs-caption);
  overflow: hidden;
  text-overflow: ellipsis;
}

.pdiff__ai-btn {
  color: var(--nt-ai);
}

.pdiff__docbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  height: 28px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  flex-shrink: 0;
}

.pdiff__doc-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  color: var(--nt-text-1);
}

.pdiff__link-btn {
  padding: 0 6px;
  height: 20px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.pdiff__link-btn:hover {
  color: var(--nt-text-0);
  border-color: var(--nt-accent);
}

.pdiff__link-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.pdiff__offline-slot {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  flex: 1 1 auto;
  min-height: 0;
  padding: 14px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  text-align: center;
}

.pdiff__offline-title {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-2);
}

.pdiff__offline-meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  max-width: 38ch;
}

.pdiff__loading {
  padding: 8px 0;
}

.pdiff__body {
  display: flex;
  flex-direction: column;
  gap: 8px;
  flex: 1 1 0;
  min-height: 0;
  overflow-y: auto;
  padding-right: 2px;
}

.pdiff__metrics {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 6px;
  flex-shrink: 0;
}

.pdiff__kv {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.pdiff__kv span {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.pdiff__kv strong {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.pdiff__kv strong.is-dovish {
  color: var(--nt-up);
}

.pdiff__kv strong.is-hawkish {
  color: var(--nt-down);
}

.pdiff__delta-meter {
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto auto;
  align-items: center;
  gap: 6px;
}

.pdiff__delta-pill {
  flex-shrink: 0;
}

.pdiff__delta-edge {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.pdiff__delta-track {
  position: relative;
  height: 5px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-2);
  overflow: hidden;
}

.pdiff__delta-mid {
  position: absolute;
  left: 50%;
  top: 0;
  bottom: 0;
  width: 1px;
  background: var(--nt-border-2);
}

.pdiff__delta-fill {
  position: absolute;
  top: 0;
  bottom: 0;
  border-radius: var(--nt-radius-pill);
}

.pdiff__delta-fill--left {
  right: 50%;
  background: var(--nt-up);
}

.pdiff__delta-fill--right {
  left: 50%;
  background: var(--nt-down);
}

.pdiff__note {
  margin: 0;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border-left: 2px solid var(--nt-ai);
  background: var(--nt-ai-soft);
  font-size: var(--nt-fs-caption);
  line-height: 1.4;
  color: var(--nt-text-1);
}

.pdiff__side-by-side {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.pdiff__pane {
  display: flex;
  flex-direction: column;
  gap: 6px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  min-width: 0;
}

.pdiff__pane--rem {
  border-top: 2px solid var(--nt-border-2);
}

.pdiff__pane--add {
  border-top: 2px solid var(--nt-accent);
}

.pdiff__pane-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
}

.pdiff__pane-cnt {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.pdiff__sub {
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  color: var(--nt-text-3);
}

.pdiff__chips {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.pdiff__chip {
  display: inline-flex;
  align-items: center;
  padding: 2px 8px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-caption);
  line-height: 1.45;
  font-weight: 500;
  border: 1px solid transparent;
}

.pdiff__chip--add {
  color: color-mix(in srgb, var(--nt-accent) 82%, var(--nt-text-0));
  background: var(--nt-accent-soft);
  border-color: var(--nt-accent-border);
}

.pdiff__chip--rem {
  color: var(--nt-text-2);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-1);
  text-decoration: line-through;
}

.pdiff__pairs {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.pdiff__pairs-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.pdiff__pairs-toggle {
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.pdiff__pairs-toggle:hover {
  text-decoration: underline;
}

.pdiff__pairs-toggle:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}

.pdiff__pair-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.pdiff__pair {
  padding: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  line-height: 1.45;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.pdiff__pair-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
}

.pdiff__pair-idx {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.pdiff__pair-line--rem {
  color: var(--nt-text-2);
  text-decoration: line-through;
}

.pdiff__pair-line--add {
  color: var(--nt-accent);
}

.pdiff-form {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.pdiff-form__err {
  margin: 0;
  padding: 8px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-danger);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.pdiff-form__field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.pdiff-form__area {
  width: 100%;
  resize: vertical;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-field-border, var(--nt-border-1));
  background: var(--nt-field-bg, var(--nt-bg-0));
  color: var(--nt-text-1);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-body);
  line-height: 1.5;
}

.pdiff-form__area:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
