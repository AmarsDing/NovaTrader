<script setup lang="ts">
/**
 * 叙事线程冲击雷达（曜石 Obsidian 左栏主卡）：
 * - 默认按衰减后有效冲击分 I(t) 降序排列，支持一键切换按时间倒序；
 * - 展示严重度徽章、实锤 GPRA vs 威胁 GPRT、T1–T4 信源分层、半衰期衰减微折线（NtSparkline）、
 *   Priced-in % 进度条、Pre-Event Leakage (>60%) 泄密预警章；
 * - 支持卡片按钮与右键菜单（NtContextMenu）一键人工校准（标为已定价 / 小作文 / 升级红警）；
 * - 低新颖度重复叙事自动折叠至底部紧凑计数器，按需展开。
 */
import { computed, ref, watch } from 'vue'
import NtBadge from '@/ui/NtBadge.vue'
import EvidenceTag from './EvidenceTag.vue'
import { fmtRange } from './impact-text'
import NtButton from '@/ui/NtButton.vue'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSegmented, { type SegmentOption } from '@/ui/NtSegmented.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import NtSparkline from '@/viz/NtSparkline.vue'
import { clock } from '@/utils/format'
import {
  CALIBRATION_PRESETS,
  credibilityTierBadge,
  filterRadarItems,
  formatHalfLife,
  formatViralVelocity,
  gprBadgeOf,
  NARRATIVE_STAGE_FILTERS,
  narrativeStageLabel,
  narrativeStageTone,
  severityOf,
  sortAndPartitionRadar,
  type CalibrationPresetKey,
  type NarrativeRadarItem,
  type NarrativeStageFilter,
  type RadarFilterMode,
  type RadarSortMode,
} from './narrative-metrics'

const SORT_OPTIONS: SegmentOption[] = [
  { value: 'impact', label: '按 I(t)' },
  { value: 'time', label: '按时间' },
]

const FILTER_PILLS: Array<{ value: RadarFilterMode; label: string }> = [
  { value: 'all', label: '全部' },
  { value: 'gpra', label: 'GPRA实锤' },
  { value: 'leakage', label: '泄密>60%' },
  { value: 'no_t4', label: '禁T4' },
]

const props = withDefaults(
  defineProps<{
    items: NarrativeRadarItem[]
    selectedKey?: string
    sortMode?: RadarSortMode
    loading?: boolean
    offline?: boolean
    /** 接口报错（非离线）。没有缓存时写「没取到」，不能写成「暂无」。 */
    failed?: boolean
    offlineReason?: string
    calibratingKey?: string
    generatingKey?: string
    readonly?: boolean
  }>(),
  {
    selectedKey: '',
    sortMode: 'impact',
    loading: false,
    offline: false,
    failed: false,
    offlineReason: '',
    calibratingKey: '',
    generatingKey: '',
    readonly: false,
  },
)

const emit = defineEmits<{
  (e: 'select', item: NarrativeRadarItem): void
  (e: 'clear-selection'): void
  (e: 'update:sortMode', mode: RadarSortMode): void
  (e: 'calibrate', payload: { item: NarrativeRadarItem; preset: CalibrationPresetKey }): void
  (e: 'generate-profile', item: NarrativeRadarItem): void
  (e: 'ask-ai', item: NarrativeRadarItem): void
  (e: 'explain', item: NarrativeRadarItem): void
  (e: 'refresh'): void
  (e: 'retry'): void
}>()

const showFolded = ref(false)
const activeFilter = ref<RadarFilterMode>('all')
const activeStage = ref<NarrativeStageFilter>('all')

const filteredItems = computed(() => filterRadarItems(props.items, activeFilter.value, activeStage.value))
const partitioned = computed(() => sortAndPartitionRadar(filteredItems.value, props.sortMode))
const visiblePrimary = computed(() => partitioned.value.primary)
const foldedItems = computed(() => partitioned.value.folded)

watch([filteredItems, () => props.selectedKey, () => props.loading], () => {
  if (props.loading || !props.items.length) return
  if (filteredItems.value.some((item) => item.key === props.selectedKey)) return
  const next = visiblePrimary.value[0] ?? foldedItems.value[0]
  if (next) {
    if (!visiblePrimary.value.length) showFolded.value = true
    emit('select', next)
  } else if (props.selectedKey) emit('clear-selection')
})

function resetAllFilters() {
  activeFilter.value = 'all'
  activeStage.value = 'all'
}

function onGenerateBtnClick(item: NarrativeRadarItem, event: MouseEvent) {
  event.stopPropagation()
  if (props.readonly || props.offline || props.generatingKey === item.key) return
  emit('generate-profile', item)
}

function decayTooltip(item: NarrativeRadarItem): string {
  const parts: string[] = []
  const hl = formatHalfLife(item.halfLifeHours)
  parts.push(hl ? `半衰期 ${hl} (${item.decayModel || '默认'})` : '半衰期未返回')
  if (item.elapsedHours !== null && Number.isFinite(item.elapsedHours)) {
    parts.push(`已过 ${item.elapsedHours.toFixed(1)}h`)
  }
  if (item.rawDecayed !== null && Number.isFinite(item.rawDecayed)) {
    parts.push(`原始衰减 ${item.rawDecayed.toFixed(1)}`)
  }
  return parts.join(' · ')
}

function onSortChange(val: string | number) {
  emit('update:sortMode', val === 'time' ? 'time' : 'impact')
}

function sparkStrokeFor(item: NarrativeRadarItem): string {
  const sev = severityOf(item.effectiveImpact)
  if (sev.level === 'red') return 'var(--nt-danger)'
  if (sev.level === 'high') return 'var(--nt-warn)'
  if (sev.level === 'medium') return 'var(--nt-accent)'
  return 'var(--nt-text-3)'
}

function pricedInBarTone(item: NarrativeRadarItem): string {
  if (item.leakageHigh) return 'is-danger'
  if (item.pricedInPct !== null && item.pricedInPct >= 45) return 'is-warn'
  return 'is-accent'
}

function posteriorBarTone(pct: number | null): string {
  if (pct === null) return 'is-ai'
  if (pct >= 75) return 'is-up'
  if (pct >= 45) return 'is-ai'
  return 'is-muted'
}

/* ---------- 1-click 人工校准菜单（右键卡片或点校准按钮均复用同一 NtContextMenu） ---------- */

const menuOpen = ref(false)
const menuX = ref(0)
const menuY = ref(0)
const menuItem = ref<NarrativeRadarItem | null>(null)

function openCalibrationMenu(item: NarrativeRadarItem, x: number, y: number) {
  menuItem.value = item
  menuX.value = x
  menuY.value = y
  menuOpen.value = true
}

function onCardContextMenu(item: NarrativeRadarItem, event: MouseEvent) {
  event.preventDefault()
  openCalibrationMenu(item, event.clientX, event.clientY)
}

function onCalibrateBtnClick(item: NarrativeRadarItem, event: MouseEvent) {
  event.stopPropagation()
  const rect = (event.currentTarget as HTMLElement | null)?.getBoundingClientRect()
  openCalibrationMenu(
    item,
    rect ? rect.right : event.clientX,
    rect ? rect.bottom + 4 : event.clientY,
  )
}

function canCalibrate(item: NarrativeRadarItem): boolean {
  return (item.profileId !== null && item.profileId > 0) || (item.clusterId !== null && item.clusterId > 0)
}

const menuItems = computed<NtContextMenuItem[]>(() => {
  const target = menuItem.value
  if (!target) return []
  const disabled = props.readonly || props.calibratingKey === target.key || !canCalibrate(target)
  return [
    {
      id: 'header',
      label: target.title,
      shortcut: target.effectiveImpact != null ? `I=${target.effectiveImpact.toFixed(0)}` : 'I=—',
      disabled: true,
    },
    { id: 'div-top', divider: true },
    {
      id: 'cal-priced-in',
      label: CALIBRATION_PRESETS.priced_in.label,
      icon: 'check',
      disabled,
      action: () => emit('calibrate', { item: target, preset: 'priced_in' }),
    },
    {
      id: 'cal-rumor',
      label: CALIBRATION_PRESETS.rumor.label,
      icon: 'warning',
      danger: true,
      disabled,
      action: () => emit('calibrate', { item: target, preset: 'rumor' }),
    },
    {
      id: 'cal-red-alert',
      label: CALIBRATION_PRESETS.red_alert.label,
      icon: 'signal',
      danger: true,
      disabled,
      action: () => emit('calibrate', { item: target, preset: 'red_alert' }),
    },
    { id: 'div-ai', divider: true },
    {
      id: 'ask-ai',
      label: '交给智脑事件推演',
      icon: 'brain',
      action: () => emit('ask-ai', target),
    },
  ]
})

function formatImpact(val: number | null): string | null {
  if (val === null || !Number.isFinite(val)) return null
  return val.toFixed(1)
}
</script>

<template>
  <section class="radar" aria-label="叙事线程冲击雷达" @contextmenu.prevent>
    <header class="radar__head nt-card-head">
      <div class="radar__title-wrap">
        <h2 class="radar__title">叙事冲击雷达</h2>
        <NtHint
          text="按最新可见事件的衰减分 I(t) 绝对值降序排列。缺分项排在有分项之后，同分或均缺分时依次按后验概率、更新时间降序。"
        />
        <NtBadge v-if="offline && items.length" tone="warn" dot>离线缓存</NtBadge>
        <NtBadge v-else-if="offline" tone="warn" dot>离线</NtBadge>
        <span v-else class="radar__count mono">{{ visiblePrimary.length }}</span>
      </div>

      <div class="radar__tools">
        <NtSegmented
          :model-value="sortMode"
          :options="SORT_OPTIONS"
          size="sm"
          @update:model-value="onSortChange"
        />
        <NtButton
          size="sm"
          variant="quiet"
          aria-label="刷新叙事雷达"
          title="刷新叙事雷达"
          :loading="loading && !offline"
          @click="emit('refresh')"
        >
          <NtIcon name="refresh" :size="14" />
        </NtButton>
      </div>
    </header>

    <div v-if="items.length" class="radar__filters nt-card-subbar" role="group" aria-label="叙事快捷筛选">
      <button
        v-for="pill in FILTER_PILLS"
        :key="pill.value"
        type="button"
        class="radar__filter-pill"
        :class="{ 'is-active': activeFilter === pill.value }"
        :aria-pressed="activeFilter === pill.value"
        @click="activeFilter = pill.value"
      >
        {{ pill.label }}
      </button>
    </div>
    <div v-if="items.length" class="radar__stages" role="group" aria-label="生命周期阶段筛选">
        <button
          v-for="st in NARRATIVE_STAGE_FILTERS"
          :key="st.value"
          type="button"
          class="radar__stage-pill"
          :class="{ 'is-active': activeStage === st.value }"
          :aria-pressed="activeStage === st.value"
          @click="activeStage = st.value"
        >
          {{ st.label }}
        </button>
    </div>

    <div v-if="offline && !items.length" class="radar__offline-slot" role="status">
      <span class="radar__offline-title">暂无数据 · 离线</span>
      <span class="radar__offline-meta">{{ offlineReason || '后端情报引擎离线 · 活跃叙事 I(t) —' }}</span>
    </div>

    <div v-else-if="loading && !items.length" class="radar__loading">
      <NtSkeleton :rows="6" />
    </div>

    <NtEmpty
      v-else-if="failed && !items.length"
      state="missing"
      title="叙事线程没取到"
      hint="接口返回错误，不代表当前没有活跃叙事。"
      action="重试"
      @action="emit('refresh')"
    />

    <NtEmpty
      v-else-if="!items.length"
      state="empty"
      title="暂无活跃叙事线程"
      hint="当前周期内未检测到已归并的叙事线程，可刷新或切换「事件与价格」查看个股时间线。"
    />

    <div v-else-if="!visiblePrimary.length && !foldedItems.length" class="radar__offline-slot" role="status">
      <span class="radar__offline-title">当前筛选条件下无匹配叙事</span>
      <button type="button" class="radar__reset-filter" @click="resetAllFilters">重置筛选</button>
    </div>

    <div v-else class="radar__body">
      <div v-if="visiblePrimary.length" class="radar__list" role="listbox" aria-label="高新颖度活跃叙事">
        <article
          v-for="item in visiblePrimary"
          :key="item.key"
          class="ncard"
          :class="{
            'is-selected': item.key === selectedKey,
            'is-busy': item.key === calibratingKey,
          }"
          role="option"
          :aria-selected="item.key === selectedKey"
          tabindex="0"
          @click="emit('select', item)"
          @keydown.enter.prevent="emit('select', item)"
          @keydown.space.prevent="emit('select', item)"
          @contextmenu="onCardContextMenu(item, $event)"
        >
          <!-- Row 1: Badges + Effective Impact Score -->
          <div class="ncard__top">
            <div class="ncard__pills">
              <NtBadge :tone="severityOf(item.effectiveImpact).tone">
                {{ severityOf(item.effectiveImpact).label }}
              </NtBadge>
              <NtBadge v-if="gprBadgeOf(item.actOrThreat)" :tone="gprBadgeOf(item.actOrThreat)!.tone">
                {{ gprBadgeOf(item.actOrThreat)!.label }}
              </NtBadge>
              <NtBadge
                v-if="credibilityTierBadge(item.credibilityTier, item.autoBuyAllowed)"
                :tone="credibilityTierBadge(item.credibilityTier, item.autoBuyAllowed)!.tone"
              >
                {{ credibilityTierBadge(item.credibilityTier, item.autoBuyAllowed)!.label }}
              </NtBadge>
              <NtBadge v-if="item.lifecycleStage" :tone="narrativeStageTone(item.lifecycleStage)">
                {{ narrativeStageLabel(item.lifecycleStage) }}
              </NtBadge>
              <NtBadge v-if="item.humanVerified" tone="ai">已校准</NtBadge>
              <EvidenceTag
                v-if="item.profile?.impact"
                :bp="item.profile.impact.remaining?.meanBp ?? null"
                :grade="item.profile.impact.grade"
                :range="fmtRange(item.profile.impact.remaining?.predLo80, item.profile.impact.remaining?.predHi80)"
              />
            </div>

            <div class="ncard__score mono" title="衰减后的展示分 ±100，由文本估计，只用于排序，不是涨跌幅">
              <span class="ncard__score-k">I(t)</span>
              <strong v-if="formatImpact(item.effectiveImpact) !== null" class="ncard__score-v">
                {{ formatImpact(item.effectiveImpact) }}
              </strong>
              <NtMissing v-else label="—" reason="衰减分未返回" />
            </div>
          </div>

          <!-- Row 2: Title + telemetry chips + time -->
          <div class="ncard__mid">
            <h3 class="ncard__title">{{ item.title }}</h3>
            <div class="ncard__meta-chips mono">
              <span
                v-if="formatViralVelocity(item.viralVelocity) !== null"
                class="ncard__chip ncard__chip--vel"
                title="叙事扩散速度 (viralVelocity)"
              >
                {{ formatViralVelocity(item.viralVelocity) }}
              </span>
              <span
                v-if="item.eventCount !== null && Number.isFinite(item.eventCount)"
                class="ncard__chip"
                title="关联多源事件数 (eventCount)"
              >
                {{ item.eventCount }}源
              </span>
              <span class="ncard__time">{{ clock(item.updatedAt) || '—' }}</span>
            </div>
          </div>

          <!-- Row 3: Bayesian Posterior P(H|E) bar + Priced-in bar -->
          <div class="ncard__bars">
            <div class="ncard__meter" title="贝叶斯后验落地概率 P(H|E)">
              <div class="ncard__priced-top mono">
                <span>后验 P(H|E)</span>
                <span v-if="item.posteriorPct !== null">{{ item.posteriorPct }}%</span>
                <NtMissing v-else label="—" />
              </div>
              <div
                class="ncard__bar"
                role="progressbar"
                aria-label="贝叶斯后验概率"
                :aria-valuenow="item.posteriorPct ?? undefined"
                aria-valuemin="0"
                aria-valuemax="100"
              >
                <i
                  v-if="item.posteriorPct !== null"
                  :class="posteriorBarTone(item.posteriorPct)"
                  :style="{ width: `${item.posteriorPct}%` }"
                />
              </div>
            </div>

            <div class="ncard__meter" title="事件前提前定价比例 (Priced-in)">
              <div class="ncard__priced-top mono">
                <span>Priced-in</span>
                <span v-if="item.pricedInPct !== null">{{ item.pricedInPct }}%</span>
                <NtMissing v-else label="—" />
              </div>
              <div
                class="ncard__bar"
                role="progressbar"
                aria-label="提前定价比例"
                :aria-valuenow="item.pricedInPct ?? undefined"
                aria-valuemin="0"
                aria-valuemax="100"
              >
                <i
                  v-if="item.pricedInPct !== null"
                  :class="pricedInBarTone(item)"
                  :style="{ width: `${item.pricedInPct}%` }"
                />
              </div>
            </div>
          </div>

          <!-- Row 4: Half-life sparkline + Leakage warning + Calibration button -->
          <div class="ncard__foot">
            <div class="ncard__decay" :title="decayTooltip(item)">
              <span class="ncard__spark-wrap">
                <NtSparkline
                  :values="item.decaySeries"
                  :width="56"
                  :height="18"
                  :stroke="sparkStrokeFor(item)"
                  fill
                />
                <span
                  v-if="item.decaySeries.length >= 2 && item.elapsedProgressPct !== null"
                  class="ncard__now-pin"
                  :style="{ left: `${item.elapsedProgressPct}%` }"
                  aria-hidden="true"
                />
              </span>
              <span class="ncard__tau mono">
                τ½
                <template v-if="formatHalfLife(item.halfLifeHours)">{{ formatHalfLife(item.halfLifeHours) }}</template>
                <NtMissing v-else label="—" />
              </span>
            </div>

            <div class="ncard__foot-right">
              <NtBadge v-if="item.leakageHigh" tone="danger" :title="item.leakageWarning || '事件前已提前定价超 60%，警惕见光死'">
                泄密 &gt;60%
              </NtBadge>

              <button
                v-if="item.profile?.id != null"
                type="button"
                class="ncard__exp-btn"
                title="影响谁、多大、多久、证据多强、建议做什么"
                :aria-label="`查看 ${item.title} 的影响说明`"
                @click.stop="emit('explain', item)"
              >
                说明
              </button>

              <button
                v-if="!item.profile && item.profileId == null && !readonly"
                type="button"
                class="ncard__gen-btn"
                :disabled="offline || generatingKey === item.key"
                :title="offline ? '离线状态不可生成事件画像' : '按需懒生成 9 维事件画像与因果传导'"
                @click="onGenerateBtnClick(item, $event)"
              >
                {{ generatingKey === item.key ? '生成中' : '生成画像' }}
              </button>

              <button
                type="button"
                class="ncard__cal-btn"
                :disabled="readonly || calibratingKey === item.key || !canCalibrate(item)"
                :title="canCalibrate(item) ? '一键人工校准事件画像' : '该叙事尚无事件画像编号，请先点击「生成画像」或等待入库'"
                :aria-label="`校准 ${item.title}`"
                @click="onCalibrateBtnClick(item, $event)"
              >
                <NtIcon name="edit" :size="12" />
                <span>{{ calibratingKey === item.key ? '提交中' : '校准' }}</span>
              </button>
            </div>
          </div>
        </article>
      </div>

      <!-- Low-novelty repeat narratives folded under a compact counter toggle -->
      <div v-if="foldedItems.length" class="radar__folded">
        <button
          type="button"
          class="radar__fold-toggle"
          :aria-expanded="showFolded"
          @click="showFolded = !showFolded"
        >
          <span class="radar__fold-label">
            已折叠低新颖度重复叙事
            <span class="mono radar__fold-num">{{ foldedItems.length }}</span>
          </span>
          <span class="radar__fold-act">{{ showFolded ? '收起' : '展开' }}</span>
        </button>

        <div v-if="showFolded" class="radar__list radar__list--folded" role="listbox" aria-label="低新颖度折叠叙事">
          <article
            v-for="item in foldedItems"
            :key="item.key"
            class="ncard ncard--muted"
            :class="{ 'is-selected': item.key === selectedKey }"
            role="option"
            :aria-selected="item.key === selectedKey"
            tabindex="0"
            @click="emit('select', item)"
            @keydown.enter.prevent="emit('select', item)"
            @keydown.space.prevent="emit('select', item)"
            @contextmenu="onCardContextMenu(item, $event)"
          >
            <div class="ncard__top">
              <div class="ncard__pills">
                <NtBadge tone="neutral">低新颖</NtBadge>
                <NtBadge v-if="gprBadgeOf(item.actOrThreat)" :tone="gprBadgeOf(item.actOrThreat)!.tone">
                  {{ gprBadgeOf(item.actOrThreat)!.label }}
                </NtBadge>
                <NtBadge
                  v-if="credibilityTierBadge(item.credibilityTier, item.autoBuyAllowed)"
                  :tone="credibilityTierBadge(item.credibilityTier, item.autoBuyAllowed)!.tone"
                >
                  {{ credibilityTierBadge(item.credibilityTier, item.autoBuyAllowed)!.label }}
                </NtBadge>
              </div>
              <div class="ncard__score mono">
                <strong v-if="formatImpact(item.effectiveImpact) !== null" class="ncard__score-v">
                  {{ formatImpact(item.effectiveImpact) }}
                </strong>
                <NtMissing v-else label="—" />
              </div>
            </div>
            <div class="ncard__mid">
              <h3 class="ncard__title">{{ item.title }}</h3>
              <button
                type="button"
                class="ncard__cal-btn"
                :disabled="readonly || calibratingKey === item.key || !canCalibrate(item)"
                :title="canCalibrate(item) ? '一键人工校准事件画像' : '该叙事尚无事件画像编号，暂不可校准'"
                @click="onCalibrateBtnClick(item, $event)"
              >
                校准
              </button>
            </div>
          </article>
        </div>
      </div>
    </div>

    <NtContextMenu
      v-model:open="menuOpen"
      :x="menuX"
      :y="menuY"
      :items="menuItems"
      aria-label="叙事人工校准菜单"
      @close="menuItem = null"
    />
  </section>
</template>

<style scoped>
.radar {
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

.radar__head {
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

.radar__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.radar__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.radar__count {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 20px;
  height: 18px;
  padding: 0 8px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.radar__tools {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.radar__tools :deep(.nt-btn) {
  white-space: nowrap;
  flex-shrink: 0;
}

.radar__filters,
.radar__stages {
  display: flex;
  align-items: center;
  gap: 4px;
  min-height: 28px;
  height: 28px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.radar__filters .radar__filter-pill,
.radar__stages .radar__stage-pill {
  flex: 1 1 auto;
  padding-inline: 4px;
}

.radar__filter-pill,
.radar__stage-pill {
  height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
  flex-shrink: 0;
}

.radar__filter-pill:hover,
.radar__stage-pill:hover {
  color: var(--nt-text-1);
  border-color: var(--nt-border-2);
}

.radar__filter-pill.is-active {
  color: var(--nt-accent);
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.radar__stage-pill.is-active {
  color: var(--nt-ai);
  border-color: var(--nt-ai-border);
  background: var(--nt-ai-soft);
}

.radar__filter-pill:focus-visible,
.radar__stage-pill:focus-visible,
.radar__reset-filter:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.radar__offline-slot {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  flex: 1 1 auto;
  min-height: 0;
  padding: 16px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  text-align: center;
}

.radar__offline-title {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-2);
}

.radar__offline-meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  max-width: 38ch;
}

.radar__reset-filter {
  height: 24px;
  padding: 0 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.radar__loading {
  padding: 8px 0;
}

.radar__body {
  display: flex;
  flex-direction: column;
  gap: 8px;
  flex: 1 1 0;
  min-height: 0;
  overflow-y: auto;
  padding-right: 2px;
}

.radar__list {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ncard {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  cursor: pointer;
  transition:
    background-color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.ncard:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.ncard:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.ncard.is-selected {
  background: var(--nt-bg-3);
  border-color: var(--nt-accent-border);
  box-shadow: inset 2px 0 0 var(--nt-accent);
}

.ncard.is-busy {
  opacity: 0.72;
}

.ncard--muted {
  padding: 8px 12px;
  opacity: 0.82;
}

.ncard__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.ncard__pills {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-wrap: wrap;
  min-width: 0;
}

.ncard__score {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  flex-shrink: 0;
}

.ncard__score-k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ncard__score-v {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-0);
}

.ncard__mid {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
}

.ncard__title {
  margin: 0;
  flex: 1;
  min-width: 0;
  font-size: var(--nt-fs-body);
  font-weight: 500;
  line-height: 1.4;
  color: var(--nt-text-1);
  display: -webkit-box;
  -webkit-line-clamp: 2;
  -webkit-box-orient: vertical;
  overflow: hidden;
}

.ncard__meta-chips {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.ncard__chip {
  display: inline-flex;
  align-items: center;
  height: 16px;
  padding: 0 5px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
}

.ncard__chip--vel {
  color: var(--nt-accent);
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.ncard__time {
  flex-shrink: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ncard__bars {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 10px;
}

.ncard__meter {
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 3px;
}

.ncard__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: nowrap;
}

.ncard__foot-right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
}

.ncard__decay {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.ncard__spark-wrap {
  position: relative;
  display: inline-flex;
  align-items: center;
}

.ncard__now-pin {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 1.5px;
  background: var(--nt-accent);
  pointer-events: none;
}

.ncard__tau {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.ncard__priced-top {
  display: flex;
  justify-content: space-between;
  gap: 4px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  line-height: 1.1;
}

.ncard__bar {
  height: 4px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-2);
  overflow: hidden;
}

.ncard__bar > i {
  display: block;
  height: 100%;
  border-radius: inherit;
  transition: width var(--nt-dur-2, 200ms) var(--nt-ease, ease);
}

.ncard__bar > i.is-accent {
  background: var(--nt-accent);
}

.ncard__bar > i.is-ai {
  background: var(--nt-ai);
}

.ncard__bar > i.is-up {
  background: var(--nt-up);
}

.ncard__bar > i.is-muted {
  background: var(--nt-text-3);
}

.ncard__bar > i.is-warn {
  background: var(--nt-warn);
}

.ncard__bar > i.is-danger {
  background: var(--nt-danger);
}

.ncard__gen-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  flex-shrink: 0;
  white-space: nowrap;
  border: 1px solid var(--nt-ai-border);
  border-radius: var(--nt-radius-s);
  background: var(--nt-ai-soft);
  color: var(--nt-ai);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  cursor: pointer;
}

.ncard__gen-btn:hover:not(:disabled) {
  border-color: var(--nt-ai);
  color: var(--nt-text-0);
}

.ncard__gen-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.ncard__gen-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.ncard__exp-btn,
.ncard__cal-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  flex-shrink: 0;
  white-space: nowrap;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  cursor: pointer;
  transition:
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    background-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.ncard__exp-btn:hover,
.ncard__cal-btn:hover:not(:disabled) {
  color: var(--nt-text-0);
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.ncard__exp-btn:focus-visible,
.ncard__cal-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.ncard__cal-btn:disabled {
  opacity: 0.45;
  cursor: not-allowed;
}

.radar__folded {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
}

.radar__fold-toggle {
  display: flex;
  align-items: center;
  justify-content: space-between;
  width: 100%;
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  cursor: pointer;
  transition:
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    background-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.radar__fold-toggle:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.radar__fold-toggle:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.radar__fold-label {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.radar__fold-num {
  padding: 0 8px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.radar__fold-act {
  color: var(--nt-accent);
  font-size: var(--nt-fs-micro);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

:global(:root[data-motion='reduced']) .ncard,
:global(:root[data-motion='reduced']) .ncard__bar > i,
:global(:root[data-visual-quality='eco']) .ncard,
:global(:root[data-visual-quality='eco']) .ncard__bar > i {
  transition: none;
}
</style>
