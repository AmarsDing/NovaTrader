<script setup lang="ts">
/**
 * 复盘与绩效 ·「交易日志」带（N-01/N-02/N-03 + 2C-Hub-Review 账本主权与窗口响应式联动）：
 * - 响应 `account.book`（SIM / LIVE）与 `windowDays`（20D / 60D / 90D）自动重拉并向上发射 `loaded` 供 Brinson 归因消费；
 * - 严守「没取到 ≠ 0」与单顶栏离线收敛（suppressOfflineBanner 时仅显卡片头状态徽标与结构化 — 槽位）。
 */
import { computed, onMounted, ref, watch } from 'vue'
import { getJournal, saveTradeTags, TRADE_LABELS, type Journal, type JournalTrip } from '@/api/journal'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtModal from '@/ui/NtModal.vue'
import { useToast } from '@/ui/useToast'
import { useAuthStore } from '@/stores/auth'
import { useAccountStore } from '@/stores/account'
import { useF10Store } from '@/stores/f10'
import { attributePnl, DIM_LABEL, groupKeyLabel, HOLD_LABEL, journalKpis, SESSION_LABEL } from '@/view/journal-view'
import type { ReviewWindowDays } from '@/view/review-depth'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { amount, messageOf, pnlClass, ratioPct, signed, strategyLabel } from '@/utils/format'
import { serverNow } from '@/utils/server-clock'
import { formatDate } from '@/utils/time'

const props = withDefaults(
  defineProps<{
    windowDays?: ReviewWindowDays
    suppressOfflineBanner?: boolean
  }>(),
  {
    windowDays: 60,
    suppressOfflineBanner: false,
  },
)

const emit = defineEmits<{
  (e: 'loaded', journal: Journal): void
}>()

const account = useAccountStore()
const f10 = useF10Store()
const activeBook = computed<'SIM' | 'LIVE'>(() => (account.book === 'LIVE' ? 'LIVE' : 'SIM'))

const data = ref<Journal | null>(null)
const state = ref<'loading' | 'ok' | 'offline' | 'error'>('loading')
const err = ref('')
const dim = ref<'strategy' | 'session' | 'hold' | 'board' | 'label'>('strategy')
const auth = useAuthStore()
const toast = useToast()
let loadSeq = 0

const tagTrip = ref<JournalTrip | null>(null)
const tagPick = ref<string[]>([])
const tagBusy = ref(false)
function openTags(t: JournalTrip): void {
  if (auth.isViewer() || !t.key) return
  tagTrip.value = t
  tagPick.value = [...t.labels]
}
function toggleTag(l: string): void {
  tagPick.value = tagPick.value.includes(l) ? tagPick.value.filter((x) => x !== l) : [...tagPick.value, l]
}
async function saveTags(): Promise<void> {
  const t = tagTrip.value
  if (!t || tagBusy.value) return
  tagBusy.value = true
  try {
    await saveTradeTags(activeBook.value, t.key, tagPick.value, auth.operatorName)
    tagTrip.value = null
    await load(true)
  } catch (e) {
    toast.error('标签没有保存', messageOf(e))
  } finally {
    tagBusy.value = false
  }
}
const onlyClosed = ref(false)

async function load(force = false) {
  const seq = ++loadSeq
  const book = activeBook.value
  const end = formatDate(serverNow())
  const start = formatDate(new Date(serverNow() - props.windowDays * 86_400_000))
  state.value = 'loading'
  err.value = ''
  const settled = await withOfflineSettlement(() => getJournal(book, start, end), {
    timeoutMs: 1200,
    fastFailIfOffline: !force,
  })
  if (seq !== loadSeq) return
  if (settled.ok) {
    data.value = settled.data
    state.value = 'ok'
    emit('loaded', settled.data)
  } else if (settled.offline) {
    err.value = settled.reason
    state.value = 'offline'
  } else {
    err.value = settled.reason
    state.value = 'error'
  }
}

onMounted(() => void load(false))
watch([activeBook, () => props.windowDays], () => void load(false))

const trips = computed(() => data.value?.trips ?? [])
const kpis = computed(() => journalKpis(trips.value))
const groups = computed(() => (data.value?.groups ?? []).filter((g) => g.dim === dim.value).sort((a, b) => b.trades - a.trades))
const attr = computed(() => attributePnl(trips.value))
const ex = computed(() => data.value?.execution ?? null)
const shown = computed(() => trips.value.filter((t) => !onlyClosed.value || t.status === 'closed').slice(0, 30))

function pct(v: number | null, d = 1): string {
  return v == null ? '—' : `${v > 0 ? '+' : ''}${ratioPct(v, d)}`
}
function day(s: string): string {
  return s ? formatDate(s).slice(5) : '—'
}
function delayText(sec: number | null): string {
  if (sec == null) return '—'
  if (Math.abs(sec) < 120) return `${Math.round(sec)} 秒`
  return `${(sec / 60).toFixed(1)} 分`
}
</script>

<template>
  <section class="nd-sec journal" aria-label="交易日志">
    <header class="nd-sec__head">
      <h2 class="nd-sec__title">交易日志</h2>
      <NtHint text="把成交配对成「一笔交易」（从空仓到清仓）。最大浮盈 / 浮亏：持有期间最高 / 最低价相对买入均价，有分钟线用分钟线，否则用日线（标「≈」）。风险倍数 R = 盈亏 ÷（买入价 − 信号止损）× 股数。退出效率 = 实际盈亏 ÷ 持有期内最高价卖出的盈亏，A 股当天买入不能卖，从次日算起。" />
      <span class="nd-sec__hint nd-mono">
        <template v-if="data">{{ data.start }} ~ {{ data.end }} · </template>
        {{ activeBook === 'LIVE' ? '实盘' : '模拟' }} · 近 {{ windowDays }} 日
      </span>
      <div class="nd-sec__meta">
        <NtBadge v-if="state === 'offline'" tone="warn">离线待同步</NtBadge>
        <button type="button" class="nd-link" @click="load(true)">刷新</button>
      </div>
    </header>

    <div v-if="state === 'loading'" class="nd-sec__body">
      <p class="muted">交易日志同步中…</p>
    </div>
    <div v-else-if="state === 'offline'" class="nd-sec__body">
      <div v-if="!suppressOfflineBanner" class="nt-offline-state journal-offline">
        <div class="journal-offline__info">
          <span class="nt-offline-state__badge">离线待同步</span>
          <span class="nt-offline-state__meta">交易日志 —（{{ err || '后端 admin 未连接' }}）</span>
        </div>
        <NtButton size="sm" variant="quiet" @click="load(true)">手动重试</NtButton>
      </div>
      <div v-else class="journal-empty">
        <NtMissing label="—" reason="离线待同步" />
        <span class="t3">交易日志与收益拆分待后端同步</span>
      </div>
    </div>
    <div v-else-if="state === 'error'" class="nd-sec__body">
      <p class="muted">交易日志没有返回：{{ err }}</p>
    </div>
    <div v-else-if="!trips.length" class="nd-sec__body">
      <div class="journal-empty">
        <NtMissing label="—" :reason="`近 ${windowDays} 日无闭环或持仓成交`" />
        <span class="t3">{{ activeBook === 'LIVE' ? '实盘' : '模拟' }}账本近 {{ windowDays }} 日暂无成交记录</span>
      </div>
    </div>
    <template v-else>
      <div class="nd-kpis">
        <div class="nd-kpi"><div class="nd-kpi__k">已平仓 / 持仓中</div><div class="nd-kpi__v">{{ kpis.closed }} / {{ kpis.open }}</div></div>
        <div class="nd-kpi"><div class="nd-kpi__k">胜率</div><div class="nd-kpi__v">{{ ratioPct(kpis.winRate, 0) }}</div><div class="nd-kpi__s">{{ kpis.closed < 30 ? '样本不足' : `${kpis.closed} 笔` }}</div></div>
        <div class="nd-kpi"><div class="nd-kpi__k">期望值（每笔）</div><div class="nd-kpi__v" :class="pnlClass(kpis.expectancy)">{{ pct(kpis.expectancy, 2) }}</div><div class="nd-kpi__s">合计 {{ signed(kpis.totalPnl) }}</div></div>
        <div class="nd-kpi"><div class="nd-kpi__k">平均风险倍数</div><div class="nd-kpi__v">{{ kpis.avgR != null ? `${kpis.avgR.toFixed(2)}R` : '—' }}</div><div class="nd-kpi__s">{{ kpis.rCount }} 笔有止损</div></div>
        <div class="nd-kpi"><div class="nd-kpi__k">平均退出效率</div><div class="nd-kpi__v">{{ ratioPct(kpis.avgExitEff, 0) }}</div><div class="nd-kpi__s">拿不住 {{ kpis.gaveBack }} · 过山车 {{ kpis.roundTrip }}</div></div>
      </div>

      <div class="journal__grid">
        <div class="journal__col">
          <div class="sub-head">
            <span class="sub-head__t">维度报表</span>
            <div class="nd-seg" role="group" aria-label="维度">
              <button v-for="(label, k) in DIM_LABEL" :key="k" type="button" class="nd-seg__btn" :aria-pressed="dim === k" @click="dim = k as typeof dim">{{ label }}</button>
            </div>
          </div>
          <table v-if="groups.length" class="nd-tbl">
            <thead><tr><th scope="col">{{ DIM_LABEL[dim] }}</th><th scope="col" class="r">笔数</th><th scope="col" class="r">胜率</th><th scope="col" class="r">期望值</th><th scope="col" class="r">平均 R</th><th scope="col" class="r">合计盈亏</th></tr></thead>
            <tbody>
              <tr v-for="g in groups" :key="g.key">
                <td>{{ groupKeyLabel(g.dim, g.key) }}</td>
                <td class="r nd-mono">{{ g.trades }}<span v-if="g.trades < 30" class="t3">*</span></td>
                <td class="r nd-mono">{{ ratioPct(g.winRate, 0) }}</td>
                <td class="r nd-mono" :class="pnlClass(g.expectancy)">{{ pct(g.expectancy, 2) }}</td>
                <td class="r nd-mono">{{ g.avgR != null ? g.avgR.toFixed(2) : '—' }}</td>
                <td class="r nd-mono" :class="pnlClass(g.totalPnl)">{{ signed(g.totalPnl) }}</td>
              </tr>
            </tbody>
          </table>
          <p v-else class="nd-blank">还没有已平仓的交易。</p>
          <p v-if="groups.some((g) => g.trades < 30)" class="nd-blank foot">* 样本不足 30 笔，只作参考</p>
        </div>

        <div class="journal__col">
          <div class="sub-head">
            <span class="sub-head__t">收益拆分</span>
            <NtHint text="已平仓交易的净盈亏拆成四块：按信号入场价买入、实际价卖出的盈亏（选股与择时）；实际买入价相对信号价的偏差（执行滑点）；费用；没有关联信号的手动交易。四块相加等于净盈亏。" />
          </div>
          <dl class="attr">
            <div><dt>选股与择时</dt><dd class="nd-mono" :class="pnlClass(attr.signal)">{{ signed(attr.signal) }}</dd></div>
            <div><dt>执行滑点</dt><dd class="nd-mono" :class="pnlClass(attr.slippage)">{{ signed(attr.slippage) }}</dd></div>
            <div><dt>费用</dt><dd class="nd-mono">{{ signed(attr.fees) }}</dd></div>
            <div><dt>手动交易</dt><dd class="nd-mono" :class="pnlClass(attr.manual)">{{ signed(attr.manual) }}</dd></div>
            <div class="attr__total"><dt>净盈亏（{{ attr.trades }} 笔）</dt><dd class="nd-mono" :class="pnlClass(attr.net)">{{ signed(attr.net) }}</dd></div>
          </dl>

          <div class="sub-head sub-head--gap">
            <span class="sub-head__t">执行质量</span>
            <NtHint text="只统计关联到信号的交易：买入均价相对信号入场价的偏离（正数是买贵了），以及从信号生成到首笔成交的时间。" />
          </div>
          <dl v-if="ex && ex.trades" class="attr">
            <div><dt>平均滑点</dt><dd class="nd-mono" :class="ex.avgSlippage != null && ex.avgSlippage > 0 ? 'warn' : ''">{{ pct(ex.avgSlippage, 2) }}</dd></div>
            <div><dt>最大滑点</dt><dd class="nd-mono">{{ pct(ex.maxSlippage, 2) }}</dd></div>
            <div><dt>买贵了的笔数</dt><dd class="nd-mono">{{ ex.worseThanSignal }} / {{ ex.trades }}</dd></div>
            <div><dt>信号到成交</dt><dd class="nd-mono">{{ delayText(ex.avgDelaySec) }}</dd></div>
          </dl>
          <p v-else class="nd-blank">没有关联到信号的交易。</p>
        </div>
      </div>

      <div class="sub-head sub-head--pad">
        <span class="sub-head__t">逐笔</span>
        <label class="only"><input v-model="onlyClosed" type="checkbox" /> 只看已平仓</label>
      </div>
      <div class="scroll">
        <table class="nd-tbl nd-tbl--2">
          <thead>
            <tr>
              <th scope="col">标的 / 模板</th>
              <th scope="col">开 / 平</th>
              <th scope="col" class="r">持有</th>
              <th scope="col" class="r">盈亏</th>
              <th scope="col" class="r">最大浮盈</th>
              <th scope="col" class="r">最大浮亏</th>
              <th scope="col" class="r">R</th>
              <th scope="col" class="r">退出效率</th>
              <th scope="col" class="r">滑点</th>
              <th scope="col">标签</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="(t, i) in shown" :key="t.symbol + t.openAt + i" tabindex="0" @click="f10.openFor(t.symbol, 'mine')" @keydown.enter.prevent="f10.openFor(t.symbol, 'mine')">
              <td>
                <div class="sym">
                  <SymbolName :code="t.symbol" mode="inline" :clickable="false" />
                  <span class="sym__sub">{{ t.strategy ? strategyLabel(t.strategy) : '手动' }}</span>
                </div>
              </td>
              <td class="nd-mono t2">{{ day(t.openAt) }} → {{ t.status === 'open' ? '持仓中' : day(t.closeAt) }}</td>
              <td class="r nd-mono">{{ t.holdDays != null ? `${t.holdDays} 日` : '—' }}</td>
              <td class="r nd-mono" :class="pnlClass(t.pnl)">{{ t.pnl != null ? `${pct(t.pnlPct)}` : '—' }}<small v-if="t.pnl != null" class="t3 amt">{{ amount(t.pnl) }}</small></td>
              <td class="r nd-mono up">{{ pct(t.mfe) }}<span v-if="t.approx && t.mfe != null" class="t3">≈</span></td>
              <td class="r nd-mono down">{{ pct(t.mae) }}</td>
              <td class="r nd-mono">{{ t.r != null ? t.r.toFixed(2) : '—' }}</td>
              <td class="r nd-mono">{{ ratioPct(t.exitEff, 0) }}</td>
              <td class="r nd-mono" :class="t.slippage != null && t.slippage > 0 ? 'warn' : ''">{{ pct(t.slippage, 2) }}</td>
              <td class="t3 tags">
                {{ SESSION_LABEL[t.session] || t.session }} · {{ HOLD_LABEL[t.holdBand] || t.holdBand }}
                <span v-for="l in t.labels" :key="l" class="nd-tag nd-tag--warn">{{ l }}</span>
                <button v-if="!auth.isViewer() && t.key" type="button" class="nd-link tag-btn" :aria-label="`给 ${t.symbol} 这笔交易打标签`" @click.stop="openTags(t)" @keydown.enter.stop>标签</button>
              </td>
            </tr>
          </tbody>
        </table>
      </div>
    </template>
    <NtModal :open="tagTrip != null" title="交易标签" @update:open="(v) => { if (!v) tagTrip = null }">
      <p v-if="tagTrip" class="tag-modal__sub nd-mono">{{ tagTrip.symbol }} · {{ day(tagTrip.openAt) }} → {{ tagTrip.status === 'open' ? '持仓中' : day(tagTrip.closeAt) }}</p>
      <div class="nd-seg tag-modal__chips" role="group" aria-label="人工标签">
        <button v-for="l in TRADE_LABELS" :key="l" type="button" class="nd-seg__btn" :aria-pressed="tagPick.includes(l)" @click="toggleTag(l)">{{ l }}</button>
      </div>
      <template #footer>
        <NtButton size="sm" variant="quiet" @click="tagTrip = null">取消</NtButton>
        <NtButton size="sm" variant="primary" :loading="tagBusy" @click="saveTags">保存</NtButton>
      </template>
    </NtModal>
  </section>
</template>

<style scoped>
.journal {
  border-top: 1px solid var(--nt-border-1);
}

.journal-offline {
  flex-direction: row;
  justify-content: space-between;
  padding: 8px 12px;
  text-align: left;
}

.journal-offline__info {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.journal-empty {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 10px 12px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset, var(--nt-bg-0));
  border: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
}

.muted {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.tag-btn {
  margin-left: 4px;
}

.tag-modal__sub {
  margin: 0 0 12px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.tag-modal__chips {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  height: auto;
}

.journal__grid {
  display: grid;
  grid-template-columns: minmax(0, 1.4fr) minmax(0, 1fr);
  border-top: 1px solid var(--nt-border-0);
}

.journal__col {
  min-width: 0;
}

.journal__col + .journal__col {
  border-left: 1px solid var(--nt-border-0);
}

.sub-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 40px;
  padding: 4px var(--nt-gutter, 20px);
}

.sub-head--gap {
  margin-top: 8px;
}

.sub-head--pad {
  border-top: 1px solid var(--nt-border-0);
}

.sub-head__t {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.sub-head .nd-seg {
  margin-left: auto;
}

.attr {
  display: grid;
  gap: 4px;
  margin: 0;
  padding: 0 var(--nt-gutter, 20px);
}

.attr > div {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  font-size: var(--nt-fs-caption);
}

.attr dt {
  color: var(--nt-text-3);
}

.attr dd {
  margin: 0;
}

.attr__total {
  margin-top: 4px;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
}

.only {
  margin-left: auto;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.scroll {
  overflow-x: auto;
}

.sym {
  display: grid;
  gap: 2px;
}

.sym__sub {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tags {
  font-size: var(--nt-fs-micro);
}

.amt {
  margin-left: 6px;
}

.foot {
  padding-top: 4px;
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

.warn {
  color: var(--nt-warn);
}

@media (max-width: 1279px) {
  .journal__grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .journal__col + .journal__col {
    border-left: 0;
    border-top: 1px solid var(--nt-border-0);
  }
}
</style>
