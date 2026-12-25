<script setup lang="ts">
/** 预测成绩单：发出时封存、到期对账。样本不够就写不够，不拿少量命中当成绩。 */
import { computed, ref } from 'vue'
import type { CalibrationReport, ForecastRecord } from '@/api/impact'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtModal from '@/ui/NtModal.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import { calibrationVerdict, dirClass, fmtBp, fmtRange, pct } from './impact-text'

const props = withDefaults(defineProps<{ report: CalibrationReport | null; loading?: boolean; error?: string }>(), { loading: false, error: '' })
const emit = defineEmits<{ (e: 'retry'): void }>()

const open = ref(false)
const verdict = computed(() => calibrationVerdict(props.report?.overall ?? null))

const VOID_LABEL: Record<string, string> = {
  limit_up: '涨停买不进',
  limit_down: '跌停卖不出',
  suspended: '停牌',
  no_bars: '没有行情',
  not_mature: '行情未走完',
  tampered: '内容与封存时不一致',
}

function result(f: ForecastRecord): { text: string; ok: boolean | null } {
  if (f.status !== 'ok' || f.realizedBp === null) return { text: `作废：${VOID_LABEL[f.status] ?? f.status}`, ok: null }
  const inside = f.lo80 !== null && f.hi80 !== null && f.realizedBp >= f.lo80 && f.realizedBp <= f.hi80
  return { text: inside ? '落在区间内' : '超出区间', ok: inside }
}
</script>

<template>
  <section class="isc" aria-label="预测成绩单">
    <header class="isc__head">
      <h3 class="isc__title">预测成绩单</h3>
      <NtHint text="每条有幅度的预测在发出时封存，到期后按同一口径自动对账，不能事后修改。80% 区间理想上应覆盖约 80% 的实际结果；太低说明过于自信，太高说明区间给宽了。" />
      <NtBadge v-if="report" :tone="verdict.tone">{{ verdict.text }}</NtBadge>
    </header>

    <NtSkeleton v-if="loading && !report" :rows="3" />
    <NtEmpty v-else-if="!report" state="missing" title="成绩单没取到" :hint="error" action="重试" :action-loading="loading" @action="emit('retry')" />
    <template v-else>
      <dl class="isc__kpis">
        <div>
          <dt>区间覆盖率</dt>
          <dd class="mono">{{ pct(report.overall?.coverage80) }}</dd>
          <dd class="isc__sub">目标 80%<template v-if="report.overall?.coverageLo != null">，误差范围 {{ pct(report.overall.coverageLo) }}–{{ pct(report.overall.coverageHi) }}</template></dd>
        </div>
        <div>
          <dt>方向命中</dt>
          <dd class="mono">{{ pct(report.overall?.hitRate) }}</dd>
          <dd class="isc__sub">乱猜约 50%</dd>
        </div>
        <div>
          <dt>已对账</dt>
          <dd class="mono">{{ report.overall?.n ?? 0 }}</dd>
          <dd class="isc__sub">{{ report.overall?.nDates ?? 0 }} 个独立日期</dd>
        </div>
      </dl>
      <p class="isc__line">
        <template v-if="report.note">{{ report.note }}。</template>
        <template v-else>{{ report.overall?.reasons.join('；') }}</template>
        等待到期 {{ report.overall?.pending ?? 0 }} 条，作废 {{ report.overall?.voided ?? 0 }} 条<template v-if="report.tampered">，<strong class="isc__warn">{{ report.tampered }} 条与封存内容不一致</strong></template>。
      </p>
      <NtButton v-if="report.groups.length" size="sm" variant="quiet" @click="open = true">看分类与最近对账</NtButton>
    </template>

    <NtModal v-model:open="open" title="预测成绩单" width="820px">
      <div v-if="report" class="isc__modal">
        <table class="isc__table">
          <thead>
            <tr><th scope="col">类别</th><th scope="col">已对账</th><th scope="col">独立日期</th><th scope="col">覆盖率</th><th scope="col">方向命中</th><th scope="col">结论</th></tr>
          </thead>
          <tbody>
            <tr v-for="g in report.groups" :key="g.key">
              <th scope="row">{{ g.label }}</th>
              <td class="mono">{{ g.n }}</td>
              <td class="mono">{{ g.nDates }}</td>
              <td class="mono">{{ pct(g.coverage80) }}</td>
              <td class="mono">{{ pct(g.hitRate) }}</td>
              <td><NtBadge :tone="calibrationVerdict(g).tone" :title="g.reasons.join('；')">{{ calibrationVerdict(g).text }}</NtBadge></td>
            </tr>
          </tbody>
        </table>
        <h4 class="isc__h4">最近对账</h4>
        <p v-if="!report.recent.length" class="isc__line">还没有到期的预测。</p>
        <table v-else class="isc__table">
          <thead>
            <tr><th scope="col">标的</th><th scope="col">事件</th><th scope="col">预计</th><th scope="col">80% 区间</th><th scope="col">实际</th><th scope="col">结果</th></tr>
          </thead>
          <tbody>
            <tr v-for="f in report.recent" :key="f.id">
              <th scope="row">{{ f.name }}</th>
              <td class="isc__ev" :title="f.title">{{ f.title }}</td>
              <td class="mono" :class="dirClass(f.pointBp)">{{ fmtBp(f.pointBp) ?? '—' }}</td>
              <td class="mono">{{ fmtRange(f.lo80, f.hi80) ?? '—' }}</td>
              <td class="mono" :class="dirClass(f.realizedBp)">{{ fmtBp(f.realizedBp) ?? '—' }}</td>
              <td>{{ result(f).text }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </NtModal>
  </section>
</template>

<style scoped>
.isc {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 8px;
  padding: 8px 12px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  min-width: 0;
}

.isc__head {
  display: flex;
  align-items: center;
  gap: 8px;
  width: 100%;
  min-height: 26px;
  border-bottom: 1px solid var(--nt-border-0);
}

.isc__title,
.isc__h4 {
  margin: 0;
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-1);
}

.isc__kpis {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
  width: 100%;
  margin: 0;
}

.isc__kpis dt {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.isc__kpis dd {
  margin: 0;
}

.isc__kpis dd.mono {
  font-size: var(--nt-fs-title);
  font-weight: 600;
  line-height: 1.3;
  color: var(--nt-text-1);
}

.isc__sub {
  font-size: var(--nt-fs-micro);
  line-height: 1.4;
  color: var(--nt-text-3);
}

.isc__line {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-2);
}

.isc__warn {
  color: var(--nt-danger);
}

.isc__modal {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.isc__table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.isc__table th,
.isc__table td {
  padding: 6px 8px;
  border-bottom: 1px solid var(--nt-row-border);
  font-weight: 400;
  text-align: left;
  white-space: nowrap;
}

.isc__table thead th {
  color: var(--nt-text-2);
}

.isc__ev {
  max-width: 220px;
  overflow: hidden;
  text-overflow: ellipsis;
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
</style>
