<script setup lang="ts">
/** 影子评分：说明它是什么、历史样本外结论原话、目前影子成绩。不足 60 个已结算交易日时不给判断。 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { getFactorShadow, type FactorShadow, type ShadowVariant } from '@/api/factor-shadow'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtSparkline from '@/viz/NtSparkline.vue'
import { ratioPct } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { signedRatioPct } from '@/view/panorama'

const data = ref<FactorShadow | null>(null)
const loading = ref(false)
const failed = ref(false)
let disposed = false

async function load(): Promise<void> {
  loading.value = true
  const r = await withOfflineSettlement((signal) => getFactorShadow({ signal }), { fastFailIfOffline: false })
  if (disposed) return
  loading.value = false
  failed.value = !r.ok
  if (r.ok) data.value = r.data
}

onMounted(() => void load())
onBeforeUnmount(() => {
  disposed = true
})

const fixed = (v: number | null, digits: number): string => (v == null ? '—' : v.toFixed(digits))
const signedFixed = (v: number | null, digits: number): string => (v != null && v > 0 ? '+' : '') + fixed(v, digits)

interface Row {
  key: string
  label: string
  hint: string
  cell: (v: ShadowVariant) => string
}

const rows = computed<Row[]>(() => [
  {
    key: 'days',
    label: '已结算交易日',
    hint: `打分后要等第 ${data.value?.settleDays ?? 15} 个交易日收盘才结算：持有 5 日，卖不出的最多再顺延 10 日。`,
    cell: (v) => `${v.settledDays ?? '—'} / ${data.value?.requiredDays ?? 60}`,
  },
  { key: 'pending', label: '等待结算', hint: '已经打分锁定、还没到期的交易日数。', cell: (v) => `${v.pendingDays ?? '—'} 日` },
  {
    key: 'ic',
    label: '日均 RankIC',
    hint: '分数排名与之后收益排名的相关程度，-1 到 1，0 表示没有关系。',
    cell: (v) => signedFixed(v.icMean, 3),
  },
  { key: 't', label: 'RankIC 的 t 值', hint: '绝对值小于 2 时，和“碰巧”分不开。相邻交易日的持有期重叠，已做修正。', cell: (v) => signedFixed(v.icT, 1) },
  { key: 'pos', label: 'RankIC 为正的日子', hint: '占已结算交易日的比例。', cell: (v) => ratioPct(v.icPositive, 0) },
  {
    key: 'low',
    label: '最低一档比全池',
    hint: '分数最低的 10% 股票，5 日收益减去全部有分股票的平均，扣费前。负数表示更弱。',
    cell: (v) => signedRatioPct(v.lowExcess, 2) + (v.lowT == null ? '' : `（t ${v.lowT.toFixed(1)}）`),
  },
  { key: 'n', label: '每日样本', hint: '能按次日开盘价买到、到期能卖出的股票数。买不进、卖不出的不算。', cell: (v) => (v.avgSamples == null ? '—' : `${Math.round(v.avgSamples)} 只`) },
])

const champion = computed(() => data.value?.variants[0] ?? null)
const variantHint = (v: ShadowVariant): string => [v.desc, ...v.notes].filter(Boolean).join('；')
</script>

<template>
  <section class="fs" aria-label="影子评分" data-testid="factor-shadow">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">影子评分</h2>
        <NtBadge v-if="champion" :tone="champion.collecting ? 'warn' : 'neutral'">{{ champion.collecting ? '收集中' : '已满 60 日' }}</NtBadge>
        <span v-if="champion?.lastScored" class="nt-card-head__meta">最近打分 {{ champion.lastScored }}</span>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" :loading="loading" @click="load">刷新</NtButton>
      </div>
    </header>

    <div class="fs__body">
      <p v-if="failed" class="fs__err" role="alert">影子评分没有返回{{ data ? '，下面是上次读到的' : '' }}</p>
      <p v-else-if="!data" class="fs__muted">读取中</p>
      <template v-if="data">
        <p class="fs__what">{{ data.what }}</p>
        <p class="fs__verdict">
          <strong>{{ data.headline }}</strong>
          {{ data.verdict }}
        </p>

        <table class="fs__tbl">
          <thead>
            <tr>
              <th scope="col">近 {{ data.requiredDays ?? 60 }} 个已结算交易日</th>
              <th v-for="v in data.variants" :key="v.variant" scope="col" class="r">
                {{ v.label }}
                <NtHint :text="variantHint(v)" />
              </th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in rows" :key="r.key">
              <th scope="row">{{ r.label }} <NtHint :text="r.hint" /></th>
              <td v-for="v in data.variants" :key="v.variant" class="r nd-mono" :class="{ 'fs__tentative': v.collecting }">{{ r.cell(v) }}</td>
            </tr>
            <tr>
              <th scope="row">每日 RankIC</th>
              <td v-for="v in data.variants" :key="v.variant" class="r">
                <NtSparkline v-if="v.points.length > 1" :values="v.points.map((p) => p.ic)" :width="120" :height="22" />
                <span v-else class="fs__muted">—</span>
              </td>
            </tr>
          </tbody>
        </table>

        <ul class="fs__end">
          <li v-for="v in data.variants" :key="v.variant" :data-testid="`shadow-conclusion-${v.variant}`">
            <span class="fs__muted">{{ v.label }}</span>{{ v.conclusion }}
          </li>
        </ul>
      </template>
    </div>
  </section>
</template>

<style scoped>
.fs {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.fs__body {
  display: grid;
  gap: 8px;
  padding: 10px 12px 12px;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.fs__body p {
  margin: 0;
}

.fs__what,
.fs__verdict {
  max-width: 76em;
  line-height: 1.6;
  color: var(--nt-text-2);
}

.fs__verdict strong {
  color: var(--nt-text-1);
}

.fs__err {
  color: var(--nt-danger);
}

.fs__muted {
  color: var(--nt-text-3);
}

.fs__tbl {
  width: 100%;
  max-width: 760px;
  border-collapse: collapse;
}

.fs__tbl th,
.fs__tbl td {
  height: 28px;
  padding: 0 8px;
  font-weight: 400;
  text-align: left;
  border-bottom: 1px solid var(--nt-border-1);
}

.fs__tbl thead th {
  color: var(--nt-text-3);
}

.fs__tbl .r {
  text-align: right;
}

.fs__tentative {
  color: var(--nt-text-3);
}

.fs__end {
  display: grid;
  gap: 4px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.fs__end .fs__muted {
  display: inline-block;
  min-width: 6em;
}
</style>
