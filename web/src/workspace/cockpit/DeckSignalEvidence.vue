<script setup lang="ts">
/**
 * 信号证据（业务深度方案第一期 D2，2026-12-07）：信号队列里选中一行时在行下展开，一行五格，不弹窗。
 * 1 模板成绩：这套模板近 20 笔后验的胜率、盈亏比、平均收益；同分档（±5 分）历史表现；
 * 2 交易计划：入场、止损、目标、盈亏比、每股风险；
 * 3 生命周期：生成、过风控、提交、成交各在几点（后端状态变迁流水）；
 * 4 评分理由：规则分、智脑分、四维评分与评语、异议；
 * 5 相似案例：同模板、同情绪阶段的历史案例及结果。
 * 各格独立取数，失败只影响本格。
 */
import SignalCasePanel from './SignalCasePanel.vue'
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { getScoreVsPnl, getSignalEvents, getStrategyPerformance, type ScorePnlPoint, type SignalEventItem, type StrategyPerformance } from '@/api/strategy'
import { similarCases } from '@/api/kb'
import type { KbCaseHit } from '@/api/types/kb'
import SymbolName from '@/display/SymbolName.vue'
import NtHint from '@/ui/NtHint.vue'
import type { DeskTicket } from '@/view/decision-desk'
import { caseSummary, OUTCOME_LABEL, planOf, scoreBand, trustOf } from '@/view/signal-evidence'
import { clock, phaseName, pnlClass, price, ratioPct, signalStatusLabel, strategyLabel } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'

const props = withDefaults(
  defineProps<{
    ticket: DeskTicket
    phase: string
    book: string
    /** 窄列（如左栏扫描器展开）紧凑模式，默认 false 保持 5 格宽表完全兼容 */
    compact?: boolean
    /** 后端离线时立即收敛为结构化空态，零挂起请求 */
    offline?: boolean
  }>(),
  {
    compact: false,
    offline: false,
  },
)
const emit = defineEmits<{ (e: 'ask'): void; (e: 'chart', symbol: string): void }>()

type Cell<T> = { state: 'loading' | 'ok' | 'error' | 'offline'; data: T | null }

/* 模板成绩与评分后验按模板缓存一分钟：同一模板的多条信号来回切换不重复请求 */
const perfCache = new Map<string, { at: number; perf: StrategyPerformance; points: ScorePnlPoint[] }>()
const CACHE_MS = 60_000

const perf = ref<Cell<{ perf: StrategyPerformance; points: ScorePnlPoint[] }>>({ state: 'loading', data: null })
const events = ref<Cell<SignalEventItem[]>>({ state: 'loading', data: null })
const cases = ref<Cell<{ hits: KbCaseHit[]; degraded: boolean }>>({ state: 'loading', data: null })
let seq = 0
let disposed = false

async function load(t: DeskTicket) {
  const my = ++seq
  if (props.offline) {
    perf.value = { state: 'offline', data: null }
    events.value = { state: 'offline', data: null }
    cases.value = { state: 'offline', data: null }
    return
  }
  const strategy = t.strategy || ''
  const cached = perfCache.get(strategy)
  perf.value = cached && Date.now() - cached.at < CACHE_MS ? { state: 'ok', data: cached } : { state: 'loading', data: null }
  events.value = { state: 'loading', data: null }
  cases.value = { state: 'loading', data: null }
  const opts = { timeoutMs: 2800, fastFailIfOffline: true }
  const tasks: Promise<unknown>[] = []
  if (perf.value.state === 'loading') {
    tasks.push(
      withOfflineSettlement(
        async () => {
          const [p, s] = await Promise.all([getStrategyPerformance(20, strategy), getScoreVsPnl(200, strategy)])
          return { at: Date.now(), perf: p, points: s.points }
        },
        opts,
      ).then((res) => {
        if (disposed || my !== seq) return
        if (res.ok) {
          perfCache.set(strategy, res.data)
          perf.value = { state: 'ok', data: res.data }
        } else {
          perf.value = { state: res.offline ? 'offline' : 'error', data: null }
        }
      }),
    )
  }
  tasks.push(
    withOfflineSettlement(() => getSignalEvents(t.id), opts).then((res) => {
      if (disposed || my !== seq) return
      events.value = res.ok
        ? { state: 'ok', data: res.data }
        : { state: res.offline ? 'offline' : 'error', data: null }
    }),
  )
  tasks.push(
    withOfflineSettlement(
      () => similarCases({ strategy, emotionPhase: props.phase || undefined, book: props.book || undefined, topK: 5 }),
      opts,
    ).then((res) => {
      if (disposed || my !== seq) return
      cases.value = res.ok
        ? { state: 'ok', data: res.data }
        : { state: res.offline ? 'offline' : 'error', data: null }
    }),
  )
  await Promise.allSettled(tasks)
}

watch(
  () => [props.ticket.id, props.offline] as const,
  () => void load(props.ticket),
  { immediate: true },
)

onBeforeUnmount(() => {
  disposed = true
})

const trust = computed(() => trustOf(perf.value.data?.perf ?? null))
const band = computed(() => scoreBand(perf.value.data?.points ?? [], props.ticket.score ?? props.ticket.ruleScore))
const plan = computed(() => planOf(props.ticket))
const caseView = computed(() => caseSummary(cases.value.data?.hits ?? []))
const votes = computed(() => props.ticket.votes.filter((v) => v.score != null || v.comment))

function signedPct(v: number | null, digits = 1): string {
  if (v == null) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, digits)}`
}
</script>

<template>
  <!-- 扫描器选中行内嵌紧凑证据卡 -->
  <div v-if="compact" class="evi-compact" aria-label="信号紧凑证据">
    <div class="evi-compact__row mono">
      <span class="evi-compact__k">计划</span>
      <span class="evi-compact__v">
        入 {{ price(plan.entry, ticket.symbol) }} · 止 <em class="down">{{ price(plan.stop, ticket.symbol) }}</em> · 盈 <em class="up">{{ price(plan.take, ticket.symbol) }}</em>
        · R:R <em :class="plan.rr != null && plan.rr < 1.5 ? 'warn' : ''">{{ plan.rr != null ? plan.rr.toFixed(1) : '—' }}</em>
      </span>
    </div>

    <div class="evi-compact__row mono">
      <span class="evi-compact__k">模板</span>
      <span v-if="perf.state === 'ok' && trust && trust.sample" class="evi-compact__v">
        胜 {{ ratioPct(trust.winRate, 0) }} · 盈亏比 {{ trust.plRatio != null ? trust.plRatio.toFixed(2) : '—' }} · {{ trust.sample }}笔
      </span>
      <span v-else class="evi-compact__v t3">
        {{ perf.state === 'loading' ? '读取中' : perf.state === 'offline' ? '离线 —' : '无后验 —' }}
      </span>
    </div>

    <div class="evi-compact__row mono">
      <span class="evi-compact__k">评分</span>
      <span class="evi-compact__v">
        规 {{ ticket.ruleScore ?? '—' }} · 智 {{ ticket.degraded ? '降级' : (ticket.aiScore ?? '—') }} · 综 {{ ticket.score ?? '—' }}
        <template v-if="caseView.rows.length">
          · 案例 {{ caseView.wins }}胜{{ caseView.losses }}负
        </template>
      </span>
    </div>

    <div v-if="votes.length" class="evi-compact__votes mono">
      <span
        v-for="v in votes"
        :key="v.key"
        class="evi-compact__vote"
        :class="{ 'is-against': v.against }"
        :title="v.comment || v.label"
      >
        {{ v.label.slice(0, 2) }} {{ v.score ?? '—' }}
      </span>
    </div>

    <div v-if="ticket.objections.length" class="evi-compact__warn">
      异议：{{ ticket.objections[0] }}
    </div>

    <div class="evi-compact__foot">
      <span class="mono t3">
        <template v-if="events.state === 'ok' && events.data?.length">
          {{ clock(events.data[events.data.length - 1]!.at) || '—' }} · {{ signalStatusLabel(events.data[events.data.length - 1]!.toStatus) }}
        </template>
        <template v-else>
          {{ ticket.time ? clock(ticket.time) : '—' }} · {{ signalStatusLabel(ticket.status) }}
        </template>
      </span>
      <div class="evi-compact__acts">
        <button type="button" class="evi-compact__btn" @click.stop="emit('chart', ticket.symbol)">K线</button>
        <button type="button" class="evi-compact__btn evi-compact__btn--ai" @click.stop="emit('ask')">✦问智脑</button>
      </div>
    </div>
  </div>

  <template v-else>
  <SignalCasePanel v-if="!offline" :signal-id="ticket.id" />
  <div class="evi" aria-label="信号证据">
    <!-- 1 模板成绩 -->
    <section class="evi__cell">
      <h3 class="evi__t">
        模板成绩
        <NtHint text="这套策略模板最近 20 笔有后验的信号的成绩；同分档是评分与这条信号相差 5 分以内的历史信号。样本少于 30 笔时标「样本不足」，只作参考。" />
      </h3>
      <p class="evi__sub">{{ strategyLabel(ticket.strategy) }}</p>
      <p v-if="perf.state === 'loading'" class="evi__muted">读取中</p>
      <p v-else-if="perf.state === 'error' || !trust" class="evi__muted">成绩没有返回</p>
      <p v-else-if="!trust.sample" class="evi__muted">这套模板还没有后验样本</p>
      <template v-else>
        <dl class="kv">
          <div><dt>胜率</dt><dd class="mono">{{ ratioPct(trust.winRate, 0) }}</dd></div>
          <div><dt>盈亏比</dt><dd class="mono">{{ trust.plRatio != null ? trust.plRatio.toFixed(2) : '—' }}</dd></div>
          <div><dt>平均收益</dt><dd class="mono" :class="pnlClass(trust.avgReturn)">{{ signedPct(trust.avgReturn) }}</dd></div>
          <div><dt>样本</dt><dd class="mono">{{ trust.sample }}<span v-if="trust.thin" class="nd-tag nd-tag--warn tag-s">样本不足</span></dd></div>
        </dl>
        <p v-if="band && band.sample" class="evi__note">
          同分档 {{ band.low }}–{{ band.high }} 分：均 <span class="mono" :class="pnlClass(band.avgReturn)">{{ signedPct(band.avgReturn) }}</span>，
          胜率 <span class="mono">{{ ratioPct(band.winRate, 0) }}</span>（{{ band.sample }} 笔）
        </p>
        <p v-else-if="band" class="evi__note">同分档还没有后验</p>
      </template>
    </section>

    <!-- 2 交易计划 -->
    <section class="evi__cell">
      <h3 class="evi__t">
        交易计划
        <NtHint text="入场取规则给出的入场区间中值；止损、目标的百分比相对入场价；盈亏比 = 目标距离 ÷ 止损距离；每股风险 = 入场 − 止损。价格由规则计算，不由大模型给出。" />
      </h3>
      <dl class="kv">
        <div><dt>入场</dt><dd class="mono">{{ price(plan.entry) }}</dd></div>
        <div><dt>止损</dt><dd class="mono">{{ price(plan.stop) }} <small class="down">{{ signedPct(plan.stopPct) }}</small></dd></div>
        <div><dt>目标</dt><dd class="mono">{{ price(plan.take) }} <small class="up">{{ signedPct(plan.takePct) }}</small></dd></div>
        <div><dt>盈亏比</dt><dd class="mono" :class="plan.rr != null && plan.rr < 1.5 ? 'warn' : ''">{{ plan.rr != null ? plan.rr.toFixed(2) : '—' }}</dd></div>
        <div><dt>每股风险</dt><dd class="mono">{{ plan.riskPerShare != null ? `${plan.riskPerShare.toFixed(2)} 元` : '—' }}</dd></div>
      </dl>
      <p v-if="plan.rr != null && plan.rr < 1.5" class="evi__note warn">盈亏比低于 1.5，赚一次抵不住一次止损</p>
    </section>

    <!-- 3 生命周期 -->
    <section class="evi__cell">
      <h3 class="evi__t">
        生命周期
        <NtHint text="信号在系统里的每一次状态变化：生成、风控审核、通过或拦截、执行、成交、平仓。用来判断信号卡在哪一步。" />
      </h3>
      <p v-if="events.state === 'loading'" class="evi__muted">读取中</p>
      <p v-else-if="events.state === 'error'" class="evi__muted">状态流水没有返回</p>
      <ol v-else-if="events.data?.length" class="life">
        <li v-for="ev in events.data" :key="ev.id" class="life__row">
          <span class="mono t3">{{ clock(ev.at) || '—' }}</span>
          <span>{{ ev.fromStatus ? signalStatusLabel(ev.toStatus) : `生成 · ${signalStatusLabel(ev.toStatus)}` }}</span>
          <span v-if="ev.reason" class="life__reason" :title="ev.reason">{{ ev.reason }}</span>
        </li>
      </ol>
      <p v-else class="evi__muted">
        只有生成记录：{{ ticket.time ? clock(ticket.time) : '—' }} · {{ signalStatusLabel(ticket.status) }}
      </p>
    </section>

    <!-- 4 评分理由 -->
    <section class="evi__cell">
      <h3 class="evi__t">
        评分理由
        <NtHint text="综合分由规则分与智脑四维分合成。四维低于 50 分记为反对。智脑降级时只用规则分。" />
      </h3>
      <dl class="kv kv--row">
        <div><dt>规则分</dt><dd class="mono">{{ ticket.ruleScore ?? '—' }}</dd></div>
        <div><dt>智脑分</dt><dd class="mono">{{ ticket.degraded ? '降级' : (ticket.aiScore ?? '—') }}</dd></div>
        <div><dt>综合</dt><dd class="mono">{{ ticket.score ?? '—' }}</dd></div>
      </dl>
      <ul v-if="votes.length" class="votes">
        <li v-for="v in votes" :key="v.key" :class="{ 'is-against': v.against }">
          <span class="votes__k">{{ v.label }}</span>
          <span class="mono votes__s">{{ v.score ?? '—' }}</span>
          <span class="votes__c" :title="v.comment">{{ v.comment || (v.against ? '反对' : '') }}</span>
        </li>
      </ul>
      <p v-else-if="ticket.reasons.length" class="evi__note">{{ ticket.reasons.slice(0, 2).join('；') }}</p>
      <p v-else class="evi__muted">没有智脑评语</p>
      <p v-if="ticket.objections.length" class="evi__note warn">异议：{{ ticket.objections[0] }}</p>
    </section>

    <!-- 5 相似案例 -->
    <section class="evi__cell">
      <h3 class="evi__t">
        相似案例
        <NtHint text="知识库里同一套模板、同一情绪阶段的历史信号，按相似度取前 5 个，显示后来的结果。" />
      </h3>
      <p v-if="phase" class="evi__sub">{{ strategyLabel(ticket.strategy) }} · {{ phaseName(phase) }}</p>
      <p v-if="cases.state === 'loading'" class="evi__muted">读取中</p>
      <p v-else-if="cases.state === 'error'" class="evi__muted">案例库没有返回</p>
      <template v-else-if="caseView.rows.length">
        <p class="evi__note">
          {{ caseView.rows.length }} 例 · {{ caseView.wins }} 胜 {{ caseView.losses }} 负 · 均
          <span class="mono" :class="pnlClass(caseView.avgReturn)">{{ signedPct(caseView.avgReturn) }}</span>
          <span v-if="cases.data?.degraded" class="nd-tag nd-tag--warn tag-s">检索降级</span>
        </p>
        <ul class="cases">
          <li v-for="c in caseView.rows" :key="c.id">
            <span class="mono t3">{{ c.date.slice(5) || '—' }}</span>
            <SymbolName :code="c.symbol" mode="inline" :clickable="false" />
            <span class="t2">{{ OUTCOME_LABEL[c.outcome] || c.outcome || '—' }}</span>
            <span class="mono" :class="pnlClass(c.ret)">{{ signedPct(c.ret) }}</span>
          </li>
        </ul>
      </template>
      <p v-else class="evi__muted">还没有相似案例</p>
      <div class="evi__acts">
        <button type="button" class="nd-link" @click="emit('chart', ticket.symbol)">看 K 线</button>
        <button type="button" class="nd-link nd-link--ai" @click="emit('ask')">问智脑</button>
      </div>
    </section>
  </div>
  </template>
</template>

<style scoped>
.evi {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  container-type: inline-size;
  min-width: 0;
  background: var(--nt-bg-0);
  border-top: 1px solid var(--nt-border-0);
  border-bottom: 1px solid var(--nt-border-1);
  white-space: normal;
}

.evi__cell {
  min-width: 0;
  padding: 12px 16px 16px;
}

.evi__cell + .evi__cell {
  border-left: 1px solid var(--nt-border-0);
}

.evi__t {
  display: flex;
  align-items: center;
  gap: 8px;
  margin: 0 0 4px;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  line-height: 20px;
  color: var(--nt-text-2);
}

.evi__sub {
  margin: 0 0 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.evi__muted {
  margin: 4px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.evi__note {
  margin: 8px 0 0;
  font-size: var(--nt-fs-caption);
  line-height: 18px;
  color: var(--nt-text-2);
}

.evi__note.warn,
.warn {
  color: var(--nt-warn);
}

.kv {
  display: grid;
  gap: 4px;
  margin: 0;
}

.kv > div {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-caption);
}

.kv dt {
  color: var(--nt-text-3);
}

.kv dd {
  margin: 0;
  color: var(--nt-text-1);
  text-align: right;
}

.kv--row {
  grid-template-columns: repeat(3, minmax(0, 1fr));
}

.kv--row > div {
  flex-direction: column;
  align-items: flex-start;
  gap: 0;
}

.tag-s {
  margin-left: 4px;
  height: 16px;
  padding: 0 4px;
}

.life,
.votes,
.cases {
  display: grid;
  gap: 4px;
  margin: 4px 0 0;
  padding: 0;
  list-style: none;
  font-size: var(--nt-fs-caption);
}

.life__row {
  display: grid;
  grid-template-columns: auto minmax(0, auto) minmax(0, 1fr);
  gap: 8px;
  align-items: baseline;
}

.life__reason,
.votes__c {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-3);
}

.votes li {
  display: grid;
  grid-template-columns: max-content 24px minmax(0, 1fr);
  gap: 8px;
  align-items: baseline;
}

.votes__k {
  color: var(--nt-text-2);
}

.votes li.is-against .votes__s,
.votes li.is-against .votes__k {
  color: var(--nt-warn);
}

.cases li {
  display: grid;
  grid-template-columns: 36px minmax(0, 1fr) auto auto;
  gap: 8px;
  align-items: baseline;
}

.evi__acts {
  display: flex;
  gap: 16px;
  margin-top: 12px;
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

/* 主区窄于 900px 时五格改为上下排列 */
@container (max-width: 900px) {
  .evi__cell {
    grid-column: 1 / -1;
  }

  .evi__cell + .evi__cell {
    border-left: 0;
    border-top: 1px solid var(--nt-border-0);
  }
}

/* ── 扫描器内嵌紧凑模式 ── */
.evi-compact {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  background: var(--nt-bg-0);
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-micro);
  line-height: 1.4;
}

.evi-compact__row {
  display: flex;
  align-items: baseline;
  gap: 8px;
  min-width: 0;
}

.evi-compact__k {
  flex: none;
  font-family: var(--nt-font-sans);
  color: var(--nt-text-3);
}

.evi-compact__v {
  min-width: 0;
  color: var(--nt-text-1);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.evi-compact__v em {
  font-style: normal;
}

.evi-compact__votes {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.evi-compact__vote {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
}

.evi-compact__vote.is-against {
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.evi-compact__warn {
  color: var(--nt-warn);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.evi-compact__foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
}

.evi-compact__acts {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.evi-compact__btn {
  padding: 0 4px;
  border: 0;
  background: transparent;
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.evi-compact__btn:hover {
  color: var(--nt-accent);
}

.evi-compact__btn--ai {
  color: var(--nt-ai);
}

.evi-compact__btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
  border-radius: var(--nt-radius-s);
}
</style>
