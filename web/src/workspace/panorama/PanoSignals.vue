<script setup lang="ts">
/**
 * 个股全景 · 信号：今天这只票的信号（评分、三价、状态），近 60 日系统对这只票发过的信号与后验收益
 * （业务深度方案 E-03 区间查询），以及知识库里这只票的历史案例与结果。
 */
import { computed, ref, watch } from 'vue'
import { similarCases } from '@/api/kb'
import { listSignalHistory } from '@/api/signals'
import type { KbCaseHit } from '@/api/types/kb'
import type { SignalItem } from '@/api/types/strategy'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { useSignalsStore } from '@/stores/signals'
import { caseSummary, OUTCOME_LABEL } from '@/view/signal-evidence'
import { rangeStart, summarizeSignalHistory } from '@/view/panorama'
import { clock, pnlClass, price, ratioPct, sideLabel, signalStatusLabel, strategyLabel } from '@/utils/format'
import { serverNow } from '@/utils/server-clock'
import { formatDate } from '@/utils/time'

const props = defineProps<{ code: string }>()
const signals = useSignalsStore()

const today = computed(() => signals.items.filter((s) => s.symbol === props.code))
const hits = ref<KbCaseHit[]>([])
const state = ref<'loading' | 'ok' | 'error'>('loading')
let seq = 0

watch(
  () => props.code,
  async (code) => {
    if (!code) return
    const my = ++seq
    state.value = 'loading'
    try {
      const r = await similarCases({ stockCode: code, topK: 8 })
      if (my !== seq) return
      hits.value = r.hits
      state.value = 'ok'
    } catch {
      if (my === seq) state.value = 'error'
    }
  },
  { immediate: true },
)

const cases = computed(() => caseSummary(hits.value, 8))
function signedPct(v: number | null): string {
  return v == null ? '—' : `${v > 0 ? '+' : ''}${ratioPct(v, 1)}`
}

const HISTORY_DAYS = 60
const PAGE = 20
const past = ref<SignalItem[]>([])
const pastMore = ref(false)
const pastState = ref<'loading' | 'ok' | 'error'>('loading')
const pastBusy = ref(false)
let pastSeq = 0
let pastRange = { start: '', end: '' }

async function loadPast(code: string, reset: boolean): Promise<void> {
  if (reset) {
    pastSeq++
    const end = formatDate(serverNow())
    pastRange = { start: rangeStart(end, HISTORY_DAYS), end }
    past.value = []
    pastMore.value = false
    pastState.value = 'loading'
  }
  const my = pastSeq
  pastBusy.value = true
  try {
    const page = await listSignalHistory({ ...pastRange, symbol: code, limit: PAGE, offset: reset ? 0 : past.value.length })
    if (my !== pastSeq) return
    past.value = reset ? page.items : [...past.value, ...page.items]
    pastMore.value = page.hasMore
    pastState.value = 'ok'
  } catch {
    if (my === pastSeq && reset) pastState.value = 'error'
  } finally {
    if (my === pastSeq) pastBusy.value = false
  }
}

watch(
  () => props.code,
  (code) => {
    if (code) void loadPast(code, true)
  },
  { immediate: true },
)

const pastSum = computed(() => summarizeSignalHistory(past.value))
/** 信号收益是百分点（3.2 表示 +3.2%）。 */
function pts(v: number | null): string {
  return v == null ? '—' : `${v > 0 ? '+' : ''}${v.toFixed(2)}%`
}
</script>

<template>
  <div class="pano-root">
    <section class="pano-sec">
      <h3 class="pano-sec__t">今日信号</h3>
      <p v-if="!signals.ready" class="pano-muted">信号还没同步</p>
      <p v-else-if="!today.length" class="pano-muted">今天这只票没有信号</p>
      <table v-else class="pano-tbl">
        <thead>
          <tr><th>时间</th><th>模板</th><th>方向</th><th class="r">综合分</th><th class="r">入场</th><th class="r">止损</th><th class="r">目标</th><th>状态</th></tr>
        </thead>
        <tbody>
          <tr v-for="s in today" :key="s.id">
            <td class="pano-mono">{{ clock(s.time) || '—' }}</td>
            <td>{{ strategyLabel(s.strategy) }}</td>
            <td>{{ sideLabel(s.side) }}</td>
            <td class="r pano-mono">{{ s.score ?? s.ruleScore ?? '—' }}</td>
            <td class="r pano-mono">{{ price(s.entry) }}</td>
            <td class="r pano-mono">{{ price(s.stop) }}</td>
            <td class="r pano-mono">{{ price(s.take) }}</td>
            <td>{{ signalStatusLabel(s.status) }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">
        近 {{ HISTORY_DAYS }} 日信号
        <NtHint text="系统近 60 个日历日对这只票发出的全部信号，含被风控拒绝和过期的。收益只统计已平仓的信号；平仓不足 5 笔时不报胜率。" />
        <span v-if="pastSum.total" class="pano-meta">
          {{ pastSum.total }}{{ pastMore ? '+' : '' }} 条 · 平仓 {{ pastSum.closed }} 笔<template v-if="pastSum.winRate != null"> · 胜率 {{ ratioPct(pastSum.winRate, 0) }}</template><template v-if="pastSum.avgPnl != null"> · 均 {{ pts(pastSum.avgPnl) }}</template>
        </span>
      </h3>
      <p v-if="pastState === 'loading'" class="pano-muted">读取中</p>
      <p v-else-if="pastState === 'error'" class="pano-muted">信号记录没有返回</p>
      <p v-else-if="!past.length" class="pano-muted">近 {{ HISTORY_DAYS }} 日没有对这只票发过信号</p>
      <template v-else>
        <table class="pano-tbl">
          <thead>
            <tr><th>日期</th><th>模板</th><th>方向</th><th class="r">综合分</th><th class="r">入场</th><th>状态</th><th class="r">收益</th><th class="r">持有</th></tr>
          </thead>
          <tbody>
            <tr v-for="s in past" :key="s.id">
              <td class="pano-mono">{{ s.tradeDate || '—' }}</td>
              <td>{{ strategyLabel(s.strategy) }}</td>
              <td>{{ sideLabel(s.side) }}</td>
              <td class="r pano-mono">{{ s.score ?? s.ruleScore ?? '—' }}</td>
              <td class="r pano-mono">{{ price(s.entry) }}</td>
              <td>{{ signalStatusLabel(s.status) }}</td>
              <td class="r pano-mono" :class="pnlClass(s.hasPnl ? s.pnlPct : null)">{{ s.hasPnl ? pts(s.pnlPct) : '—' }}</td>
              <td class="r pano-mono">{{ s.holdingDays != null ? `${s.holdingDays} 日` : '—' }}</td>
            </tr>
          </tbody>
        </table>
        <NtButton v-if="pastMore" class="pano-more" size="sm" :loading="pastBusy" @click="loadPast(code, false)">再看 {{ PAGE }} 条</NtButton>
      </template>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">
        历史案例
        <NtHint text="知识库里这只票过去的信号与结果（盈利、亏损、未成交），用来判断系统在这只票上的历史准头。" />
        <span v-if="cases.rows.length" class="pano-meta">{{ cases.wins }} 胜 {{ cases.losses }} 负 · 均 {{ signedPct(cases.avgReturn) }}</span>
      </h3>
      <p v-if="state === 'loading'" class="pano-muted">读取中</p>
      <p v-else-if="state === 'error'" class="pano-muted">案例库没有返回</p>
      <p v-else-if="!cases.rows.length" class="pano-muted">这只票还没有历史案例</p>
      <table v-else class="pano-tbl">
        <thead>
          <tr><th>日期</th><th>情绪阶段</th><th>结果</th><th class="r">收益</th><th class="r">持有</th></tr>
        </thead>
        <tbody>
          <tr v-for="c in cases.rows" :key="c.id">
            <td class="pano-mono">{{ c.date || '—' }}</td>
            <td>{{ c.emotionPhase || '—' }}</td>
            <td>{{ OUTCOME_LABEL[c.outcome] || c.outcome || '—' }}</td>
            <td class="r pano-mono" :class="pnlClass(c.ret)">{{ signedPct(c.ret) }}</td>
            <td class="r pano-mono">{{ c.holdingDays != null ? `${c.holdingDays} 日` : '—' }}</td>
          </tr>
        </tbody>
      </table>
    </section>
  </div>
</template>

<style scoped>
.pano-more {
  margin-top: 8px;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}
</style>
