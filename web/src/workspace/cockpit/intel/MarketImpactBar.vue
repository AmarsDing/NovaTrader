<script setup lang="ts">
/**
 * 「今天什么在影响市场」：外围、政策、地缘、资金、情绪五格。
 * 每格给方向、预计幅度与区间、有效期；点开看读数、消息与缺什么。没有历史样本的只写方向。
 */
import { computed, ref } from 'vue'
import type { ImpactCell, ImpactEventRef, ImpactToday } from '@/api/impact'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import EvidenceTag from './EvidenceTag.vue'
import { cellWord, dirClass, dirMark, driverText, fmtRange, gradeTone } from './impact-text'

const props = withDefaults(
  defineProps<{ today: ImpactToday | null; loading?: boolean; error?: string }>(),
  { loading: false, error: '' },
)
const emit = defineEmits<{ (e: 'refresh'): void; (e: 'select-event', ev: ImpactEventRef): void }>()

const openKey = ref('')
const opened = computed<ImpactCell | null>(() => props.today?.cells.find((c) => c.key === openKey.value) ?? null)

function toggle(key: string) {
  openKey.value = openKey.value === key ? '' : key
}
</script>

<template>
  <section class="mib" aria-label="今天什么在影响市场">
    <header class="mib__head nt-card-head">
      <div class="mib__title-wrap">
        <h2 class="mib__title">今天什么在影响市场</h2>
        <NtHint
          text="外围、政策、地缘给出对沪深 300 的预计；资金与情绪只描述当前状态，不是预测。1 bp = 0.01%。区间是单次实际走势的 80% 范围。斜线底纹表示只有经验判断、没有历史数据支持幅度。"
        />
        <NtBadge v-if="today?.session" tone="neutral" class="mono">{{ today.session }}</NtBadge>
        <NtBadge v-if="today?.pending" tone="info" title="历史系数正在后台计算，算好后刷新即可看到幅度">系数计算中</NtBadge>
        <NtBadge v-if="error && today" tone="warn" dot :title="error">旧数据</NtBadge>
      </div>
      <NtButton size="sm" variant="quiet" aria-label="刷新今日影响" title="刷新今日影响" :loading="loading" @click="emit('refresh')">
        <NtIcon name="refresh" :size="14" />
      </NtButton>
    </header>

    <NtSkeleton v-if="loading && !today" :rows="2" />
    <NtEmpty v-else-if="!today" state="missing" title="今日影响没取到" :hint="error || '后端没有返回，稍后再试。'" action="重试" :action-loading="loading" @action="emit('refresh')" />

    <template v-else>
      <div class="mib__cells">
        <button
          v-for="c in today.cells"
          :key="c.key"
          type="button"
          class="mib__cell"
          :class="{ 'is-open': openKey === c.key }"
          :aria-expanded="openKey === c.key"
          aria-controls="mib-detail"
          :data-testid="`impact-cell-${c.key}`"
          @click="toggle(c.key)"
        >
          <span class="mib__row">
            <span class="mib__label">{{ c.label }}</span>
            <span class="mib__dir" :class="c.kind === 'state' ? '' : dirClass(c.direction)">
              <span aria-hidden="true">{{ dirMark(c.direction) }}</span> {{ cellWord(c) }}
            </span>
          </span>
          <span v-if="c.kind === 'forecast'" class="mib__row mib__row--num">
            <EvidenceTag :bp="c.meanBp" :grade="c.grade" :range="fmtRange(c.lo80, c.hi80)" />
            <span v-if="c.meanBp !== null && c.grade !== 'D'" class="mib__range mono">{{ fmtRange(c.lo80, c.hi80) }}</span>
          </span>
          <span v-else class="mib__row mib__row--num">
            <span class="mib__state mono">{{ c.drivers[0] ? driverText(c.drivers[0].value, c.drivers[0].unit) : '—' }}</span>
            <span v-if="c.dataDate" class="mib__range mono" :class="{ 'is-stale': c.stale }">{{ c.stale ? '停在 ' : '' }}{{ c.dataDate.slice(5) }}</span>
          </span>
          <span class="mib__headline" :title="c.headline">{{ c.headline }}</span>
          <span class="mib__valid">{{ c.validLabel || '—' }}</span>
        </button>
      </div>

      <div v-if="opened" id="mib-detail" class="mib__detail" role="region" :aria-label="`${opened.label}明细`">
        <div class="mib__detail-head">
          <strong>{{ opened.label }}</strong>
          <span>{{ opened.headline }}</span>
          <NtBadge v-if="opened.kind === 'forecast'" :tone="gradeTone(opened.grade)">{{ opened.gradeLabel }}</NtBadge>
          <span v-if="opened.meanBp !== null && opened.grade !== 'D'" class="mib__target">幅度指：{{ opened.target }}</span>
        </div>
        <dl v-if="opened.drivers.length" class="mib__drivers">
          <div v-for="d in opened.drivers" :key="d.name" class="mib__driver">
            <dt>{{ d.name }}</dt>
            <dd class="mono">{{ driverText(d.value, d.unit) }}</dd>
            <dd v-if="d.note" class="mib__note">{{ d.note }}</dd>
          </div>
        </dl>
        <ul v-if="opened.events.length" class="mib__events">
          <li v-for="ev in opened.events" :key="`${ev.profileId}`">
            <button type="button" class="mib__event" @click="emit('select-event', ev)">
              <span :class="dirClass(ev.direction)" aria-hidden="true">{{ dirMark(ev.direction) }}</span>
              <span class="mib__event-t">{{ ev.title || '（无标题）' }}</span>
              <span class="mib__event-k">{{ ev.taxonomy }}</span>
            </button>
          </li>
        </ul>
        <p v-if="opened.eventCount > opened.events.length && opened.events.length" class="mib__miss">共 {{ opened.eventCount }} 条，转载已合并，只列影响最大的几条。</p>
        <p v-if="opened.missing.length" class="mib__miss">还缺：{{ opened.missing.join('；') }}</p>
      </div>
    </template>
  </section>
</template>

<style scoped>
.mib {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  flex-shrink: 0;
  min-width: 0;
}

.mib__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: var(--nt-card-head-h, 34px);
  padding: 0 0 6px;
  background: transparent;
  border-bottom: 1px solid var(--nt-border-0);
}

.mib__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.mib__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.mib__cells {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 8px;
}

.mib__cell {
  display: flex;
  flex-direction: column;
  gap: 4px;
  min-width: 0;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font-family: var(--nt-font-sans);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.mib__cell:hover,
.mib__cell.is-open {
  border-color: var(--nt-accent-border);
}

.mib__cell:focus-visible,
.mib__event:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.mib__row {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  min-width: 0;
}

.mib__row--num {
  min-height: 22px;
  align-items: center;
}

.mib__row--num :deep(.ev__v),
.mib__state {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
}

.mib__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.mib__dir {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.mib__range {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
}

.mib__range.is-stale {
  color: var(--nt-warn);
}

.mib__headline {
  display: -webkit-box;
  align-self: stretch;
  max-width: 100%;
  white-space: normal;
  overflow-wrap: anywhere;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  overflow: hidden;
  min-height: 2.8em;
  font-size: var(--nt-fs-caption);
  line-height: 1.4;
  color: var(--nt-text-1);
}

.mib__valid {
  max-width: 100%;
  overflow: hidden;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mib__detail {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.mib__detail-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.mib__target,
.mib__note,
.mib__miss {
  color: var(--nt-text-2);
}

.mib__miss {
  margin: 0;
  font-size: var(--nt-fs-micro);
}

.mib__drivers {
  display: flex;
  flex-wrap: wrap;
  gap: 6px 20px;
  margin: 0;
}

.mib__driver {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
}

.mib__driver dt {
  color: var(--nt-text-2);
}

.mib__driver dd {
  margin: 0;
}

.mib__events {
  display: flex;
  flex-direction: column;
  gap: 2px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.mib__event {
  display: flex;
  align-items: baseline;
  gap: 8px;
  width: 100%;
  padding: 4px 6px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  text-align: left;
  cursor: pointer;
}

.mib__event:hover {
  background: var(--nt-row-hover);
}

.mib__event-t {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.mib__event-k {
  flex-shrink: 0;
  color: var(--nt-text-3);
}

.is-up {
  color: var(--nt-up);
}

.is-down {
  color: var(--nt-down);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 1180px) {
  .mib__cells {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }
}

@media (max-width: 720px) {
  .mib__cells {
    grid-template-columns: minmax(0, 1fr);
  }
}
</style>
