<script setup lang="ts">
/**
 * @deprecated V1 宽表信号队列已被左栏 `DeckScannerColumn.vue` 替代；保留文件以防历史外部引用断裂。
 *
 * 作战航道 · 信号队列（待执行 / 已执行 / 漏选 + 表格 / 雷达 / 连板溢价三视图）。
 * 紧凑单行标题栏（36px 高度），保留 DeckSignalEvidence 行内五格证据展开。
 */
import type { PremiumSummary } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import { clock, missLabel, pnlClass, price, ratioPct, sideLabel, strategyLabel } from '@/utils/format'
import { laneRemainText, riskRewardOf, type DeskTicket, type MissTicket } from '@/view/decision-desk'
import NtConvictionRadar from '@/viz/NtConvictionRadar.vue'
import DeckSignalEvidence from '@/workspace/cockpit/DeckSignalEvidence.vue'

const MISSED_LIMIT = 50

const props = defineProps<{
  deckTab: 'pending' | 'executed' | 'missed'
  centerMode: 'radar' | 'ledger' | 'ladder'
  radarFilter: 'all' | 'gold' | 'buy' | 'warn'
  signalReady: boolean
  pendingCount: number
  executedCount: number
  missed: MissTicket[]
  tabTickets: DeskTicket[]
  filteredTickets: DeskTicket[]
  selectedId: string
  manualSymbol: string
  hasSelected: boolean
  premium: PremiumSummary | null
  phase: string
  book: string
  nowTick: number
  loading: boolean
  focused?: boolean
}>()

const emit = defineEmits<{
  (e: 'pick-tab', tab: 'pending' | 'executed' | 'missed'): void
  (e: 'set-mode', mode: 'radar' | 'ledger' | 'ladder'): void
  (e: 'set-filter', filter: 'all' | 'gold' | 'buy' | 'warn'): void
  (e: 'select-ticket', id: string): void
  (e: 'pick-symbol', symbol: string): void
  (e: 'explain-ticket', ticket: DeskTicket): void
  (e: 'open-chart', symbol: string): void
  (e: 'navigate', tab: 'autopilot' | 'review'): void
  (e: 'refresh'): void
}>()

function scoreOf(t: DeskTicket): number | null {
  return t.degraded ? t.ruleScore : t.score
}

function pctFmt(ratio: number | null | undefined): string {
  if (ratio == null || !Number.isFinite(ratio)) return '—'
  const val = ratio * 100
  return `${val > 0 ? '+' : ''}${val.toFixed(2)}%`
}

function ticketState(t: DeskTicket): { tone: 'accent' | 'warn' | 'ok' | 'up' | 'down' | ''; text: string } {
  if (t.lane === 'executed') {
    if (t.hasPnl && t.pnlPct != null) {
      return {
        tone: t.pnlPct > 0 ? 'up' : t.pnlPct < 0 ? 'down' : '',
        text: `${t.pnlPct > 0 ? '+' : ''}${t.pnlPct.toFixed(2)}%`,
      }
    }
    return { tone: 'ok', text: t.closedNote || '已执行' }
  }
  if (t.objections.length > 0) return { tone: 'warn', text: '存在异议' }
  if (t.degraded) return { tone: 'warn', text: '规则分' }
  return { tone: 'accent', text: '待确认' }
}
</script>

<template>
  <section class="nd-sec sq" :class="{ 'is-session-focus': focused }" aria-label="信号队列">
    <header class="nd-sec__head sq__head">
      <h2 class="nd-sec__title">信号队列</h2>
      <div class="tabs" role="tablist" aria-label="信号状态">
        <button
          type="button"
          role="tab"
          class="tab"
          :aria-selected="deckTab === 'pending'"
          @click="emit('pick-tab', 'pending')"
        >
          待执行<span class="mono">{{ signalReady ? pendingCount : '—' }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="tab"
          :aria-selected="deckTab === 'executed'"
          @click="emit('pick-tab', 'executed')"
        >
          已执行<span class="mono">{{ signalReady ? executedCount : '—' }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="tab"
          :aria-selected="deckTab === 'missed'"
          @click="emit('pick-tab', 'missed')"
        >
          漏选<span class="mono">{{ missed.length }}</span>
        </button>
      </div>

      <div class="nd-sec__meta sq__meta">
        <div v-if="deckTab !== 'missed' && centerMode !== 'ladder'" class="nd-seg" role="group" aria-label="信号筛选">
          <button type="button" class="nd-seg__btn" :aria-pressed="radarFilter === 'all'" @click="emit('set-filter', 'all')">全部</button>
          <button
            type="button"
            class="nd-seg__btn"
            :aria-pressed="radarFilter === 'gold'"
            title="综合分 ≥ 80、模型在线、没有异议"
            @click="emit('set-filter', 'gold')"
          >黄金区</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="radarFilter === 'buy'" @click="emit('set-filter', 'buy')">买入</button>
          <button
            type="button"
            class="nd-seg__btn"
            :aria-pressed="radarFilter === 'warn'"
            title="存在异议或模型降级"
            @click="emit('set-filter', 'warn')"
          >异议</button>
        </div>
        <div class="nd-seg" role="group" aria-label="视图">
          <button type="button" class="nd-seg__btn" :aria-pressed="centerMode === 'ledger'" @click="emit('set-mode', 'ledger')">表格</button>
          <button
            type="button"
            class="nd-seg__btn"
            :aria-pressed="centerMode === 'radar'"
            :disabled="deckTab === 'missed'"
            title="催化强度 × 四维信念雷达（漏选页签不适用）"
            @click="emit('set-mode', 'radar')"
          >雷达</button>
          <button type="button" class="nd-seg__btn" :aria-pressed="centerMode === 'ladder'" @click="emit('set-mode', 'ladder')">连板溢价</button>
        </div>
        <NtButton size="sm" :loading="loading" title="重新读取信号、行情、风控与账户" @click="emit('refresh')">刷新</NtButton>
      </div>
    </header>

    <!-- 连板与昨板溢价 -->
    <div v-if="centerMode === 'ladder'" class="ladder-board">
      <div class="ladder-kpi-row">
        <div v-if="premium?.summary" class="lad-kpi">
          <span class="lad-kpi__k">昨板开盘 / 收盘溢价</span>
          <strong class="mono" :class="pnlClass(premium.summary.openAvg)">
            {{ pctFmt(premium.summary.openAvg) }} / {{ premium.summary.hasClose ? pctFmt(premium.summary.closeAvg) : '—' }}
          </strong>
          <small class="mono">
            胜率 {{ premium.summary.hasClose ? ratioPct(premium.summary.closeWin, 0) : '—' }} · 再板
            {{ premium.summary.limitAgain }}
          </small>
        </div>
        <button type="button" class="nd-link lad-more" @click="emit('navigate', 'review')">完整盘后复盘</button>
      </div>

      <table v-if="premium?.rows.length" class="nd-tbl">
        <thead>
          <tr>
            <th scope="col">昨涨停标的</th>
            <th scope="col" class="r">连板</th>
            <th scope="col" class="r">开盘溢价</th>
            <th scope="col" class="r">最高溢价</th>
            <th scope="col" class="r">收盘溢价</th>
            <th scope="col" class="r">次日态</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="r in premium.rows.slice(0, 12)"
            :key="r.symbol"
            tabindex="0"
            :aria-selected="!hasSelected && manualSymbol === r.symbol"
            title="在右侧执行舱快查并下单"
            @click="emit('pick-symbol', r.symbol)"
            @keydown.enter.prevent="emit('pick-symbol', r.symbol)"
          >
            <td><SymbolName :code="r.symbol" mode="inline" :clickable="false" /></td>
            <td class="r mono">{{ r.consecutive }} 板</td>
            <td class="r mono" :class="pnlClass(r.openPremium)">{{ pctFmt(r.openPremium) }}</td>
            <td class="r mono" :class="pnlClass(r.highPremium)">{{ pctFmt(r.highPremium) }}</td>
            <td class="r mono" :class="pnlClass(r.hasClose ? r.closePremium : null)">
              {{ r.hasClose ? pctFmt(r.closePremium) : '—' }}
            </td>
            <td class="r">
              <span class="state">
                <i class="state__dot" :class="r.limitAgain ? 'is-up' : ''" />{{ r.limitAgain ? '再涨停' : '非板' }}
              </span>
            </td>
          </tr>
        </tbody>
      </table>
      <p v-else class="nd-blank">暂无昨日涨停溢价与连板晋级数据。</p>
    </div>

    <!-- 雷达图 -->
    <div v-else-if="centerMode === 'radar'" class="radar-wrap">
      <NtConvictionRadar
        :tickets="filteredTickets"
        :selected-id="selectedId"
        :loading="loading"
        @select="(id) => emit('select-ticket', id)"
      />
      <div class="legend">
        <span><i class="legend__dot is-up" />买入信号</span>
        <span><i class="legend__dot is-down" />卖出 / 止盈</span>
        <span><i class="legend__dot is-warn" />存在异议 / 模型降级</span>
      </div>
    </div>

    <!-- 漏选表 -->
    <template v-else-if="deckTab === 'missed'">
      <table v-if="missed.length" class="nd-tbl nd-tbl--2">
        <thead>
          <tr>
            <th scope="col">标的 / 策略模板</th>
            <th scope="col" class="r">规则分</th>
            <th scope="col" class="r">综合分</th>
            <th scope="col">没选上的原因</th>
          </tr>
        </thead>
        <tbody>
          <tr
            v-for="m in missed.slice(0, MISSED_LIMIT)"
            :key="m.symbol + m.strategy"
            tabindex="0"
            :aria-selected="!hasSelected && manualSymbol === m.symbol"
            title="在右侧执行舱快查"
            @click="emit('pick-symbol', m.symbol)"
            @keydown.enter.prevent="emit('pick-symbol', m.symbol)"
          >
            <td>
              <div class="sym">
                <SymbolName :code="m.symbol" mode="inline" :clickable="false" />
                <span class="sym__sub">{{ strategyLabel(m.strategy) }}</span>
              </div>
            </td>
            <td class="r mono">{{ m.ruleScore ?? '—' }}</td>
            <td class="r mono">{{ m.finalScore ?? '—' }}</td>
            <td><span class="state"><i class="state__dot is-warn" />{{ missLabel(m.reason) }}</span></td>
          </tr>
        </tbody>
      </table>
      <p v-if="missed.length > MISSED_LIMIT" class="foot-note">
        共 {{ missed.length }} 条，按规则分显示前 {{ MISSED_LIMIT }} 条。
        <button type="button" class="nd-link" @click="emit('navigate', 'autopilot')">看漏选归因</button>
      </p>
      <p v-if="!missed.length" class="nd-blank">今天没有漏选记录。</p>
    </template>

    <!-- 信号表 -->
    <template v-else>
      <table v-if="tabTickets.length" class="nd-tbl nd-tbl--2">
        <thead>
          <tr>
            <th scope="col">时间</th>
            <th scope="col">标的 / 策略模板</th>
            <th scope="col">方向</th>
            <th scope="col">综合分</th>
            <th scope="col" class="r">入场区间</th>
            <th scope="col" class="r">止损</th>
            <th scope="col" class="r">止盈</th>
            <th scope="col" class="r">盈亏比</th>
            <th scope="col" class="r">{{ deckTab === 'executed' ? '了结' : '有效期' }}</th>
            <th scope="col">状态</th>
          </tr>
        </thead>
        <tbody>
          <template v-for="t in tabTickets" :key="t.id">
            <tr
              tabindex="0"
              :aria-selected="selectedId === t.id"
              :aria-expanded="selectedId === t.id"
              @click="emit('select-ticket', t.id)"
              @keydown.enter.prevent="emit('select-ticket', t.id)"
            >
              <td class="mono t3">{{ t.time ? clock(t.time) : '—' }}</td>
              <td>
                <div class="sym">
                  <SymbolName :code="t.symbol" mode="inline" :clickable="false" />
                  <span class="sym__sub">{{ strategyLabel(t.strategy) }}</span>
                </div>
              </td>
              <td>
                <span class="side-tag" :class="t.side === 'buy' ? 'is-up' : t.side === 'sell' ? 'is-down' : ''">
                  {{ sideLabel(t.side) }}
                </span>
              </td>
              <td>
                <span
                  class="score"
                  :class="{ 'is-high': (scoreOf(t) ?? 0) >= 85 && !t.degraded }"
                  :title="t.degraded ? '模型降级，显示规则分' : '综合分'"
                >
                  <span class="mono">{{ scoreOf(t) ?? '—' }}</span>
                  <span class="score__bar"><i :style="{ width: `${Math.max(0, Math.min(100, scoreOf(t) ?? 0))}%` }" /></span>
                  <small v-if="t.degraded">规则</small>
                </span>
              </td>
              <td class="r mono">{{ price(t.entryLow, t.symbol) }}<span class="t3"> – </span>{{ price(t.entryHigh, t.symbol) }}</td>
              <td class="r mono">{{ price(t.stop, t.symbol) }}</td>
              <td class="r mono">{{ price(t.take, t.symbol) }}</td>
              <td class="r mono">{{ riskRewardOf(t) }}</td>
              <td class="r mono t2">
                {{ t.lane === 'executed' ? (t.closedAt ? clock(t.closedAt) : '—') : laneRemainText(t.validUntil, nowTick) }}
              </td>
              <td>
                <span class="state" :class="`is-${ticketState(t).tone}`">
                  <i class="state__dot" />{{ ticketState(t).text }}
                </span>
              </td>
            </tr>
            <tr v-if="selectedId === t.id" class="evi-row">
              <td colspan="10" class="evi-row__cell">
                <DeckSignalEvidence
                  :ticket="t"
                  :phase="props.phase"
                  :book="props.book"
                  @ask="emit('explain-ticket', t)"
                  @chart="(s) => emit('open-chart', s)"
                />
              </td>
            </tr>
          </template>
        </tbody>
      </table>
      <p v-else-if="!signalReady" class="nd-blank">信号还没同步，稍等或点「刷新」。</p>
      <p v-else class="nd-blank">
        {{
          radarFilter === 'all'
            ? deckTab === 'executed'
              ? '今天还没有已执行的信号。'
              : '当前没有待执行信号。'
            : '当前筛选下没有信号。'
        }}
      </p>
    </template>
  </section>
</template>

<style scoped>
.sq.is-session-focus {
  box-shadow: inset 3px 0 0 var(--nt-accent);
}

.sq__head {
  flex-wrap: nowrap;
}

.sq__meta {
  flex-wrap: nowrap;
  flex-shrink: 0;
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

.tabs {
  display: flex;
  align-self: stretch;
  gap: 4px;
}

.tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 0 8px;
  border: 0;
  background: none;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-body);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: color var(--nt-transition);
}

.tab .mono {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.tab:hover {
  color: var(--nt-text-1);
}

.tab[aria-selected='true'] {
  color: var(--nt-text-1);
}

.tab[aria-selected='true']::after {
  content: '';
  position: absolute;
  left: 8px;
  right: 8px;
  bottom: -4px;
  height: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.tab:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}

.sym {
  display: flex;
  flex-direction: column;
  min-width: 0;
}

.sym__sub {
  font-size: var(--nt-fs-micro);
  line-height: 16px;
  color: var(--nt-text-3);
}

.side-tag {
  display: inline-flex;
  align-items: center;
  height: 20px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
}

.side-tag.is-up {
  color: var(--nt-up);
  background: var(--nt-up-soft);
}

.side-tag.is-down {
  color: var(--nt-down);
  background: var(--nt-down-soft);
}

.score {
  display: inline-flex;
  align-items: center;
  gap: 8px;
}

.score .mono {
  min-width: 20px;
  text-align: right;
}

.score__bar {
  width: 40px;
  height: 4px;
  overflow: hidden;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
}

.score__bar i {
  display: block;
  height: 100%;
  border-radius: inherit;
  background: var(--nt-text-3);
}

.score.is-high .mono {
  color: var(--nt-text-0);
}

.score.is-high .score__bar i {
  background: var(--nt-accent);
}

.score small {
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
}

.state {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  color: var(--nt-text-2);
  white-space: nowrap;
}

.state__dot {
  flex: none;
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-text-3);
}

.state.is-accent .state__dot {
  background: var(--nt-accent);
}

.state.is-warn .state__dot,
.state__dot.is-warn {
  background: var(--nt-warn);
}

.state.is-ok .state__dot {
  background: var(--nt-success);
}

.state.is-up {
  color: var(--nt-up);
}

.state.is-up .state__dot,
.state__dot.is-up {
  background: var(--nt-up);
}

.state.is-down {
  color: var(--nt-down);
}

.state.is-down .state__dot {
  background: var(--nt-down);
}

.nd-tbl .evi-row > td.evi-row__cell {
  height: auto;
  padding: 0;
  white-space: normal;
}

.foot-note {
  margin: 0;
  padding: 12px var(--nt-gutter, 20px);
  display: flex;
  align-items: center;
  gap: 12px;
  border-top: 1px solid var(--nt-border-0);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.ladder-kpi-row {
  display: flex;
  flex-wrap: wrap;
  align-items: flex-end;
  gap: 12px 32px;
  padding: 12px var(--nt-gutter, 20px) 16px;
  border-top: 1px solid var(--nt-border-0);
}

.lad-kpi {
  display: flex;
  flex-direction: column;
}

.lad-kpi__k {
  font-size: var(--nt-fs-caption);
  line-height: 16px;
  color: var(--nt-text-3);
}

.lad-kpi strong {
  margin-top: 4px;
  font-size: var(--nt-fs-num-lg);
  line-height: 24px;
  font-weight: 500;
  color: var(--nt-text-1);
}

.lad-kpi small {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.lad-more {
  margin-left: auto;
}

.radar-wrap {
  padding: 0 var(--nt-gutter, 20px) 16px;
  border-top: 1px solid var(--nt-border-0);
}

.legend {
  display: flex;
  flex-wrap: wrap;
  gap: 8px 16px;
  padding-top: 12px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.legend span {
  display: inline-flex;
  align-items: center;
  gap: 6px;
}

.legend__dot {
  width: 8px;
  height: 8px;
  border-radius: var(--nt-radius-pill);
}

.legend__dot.is-up {
  background: var(--nt-up);
}

.legend__dot.is-down {
  background: var(--nt-down);
}

.legend__dot.is-warn {
  background: none;
  box-shadow: inset 0 0 0 2px var(--nt-warn);
}
</style>
