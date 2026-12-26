<script setup lang="ts">
/**
 * 简洁视图「今日」：面向没有盘面经验的用户，一屏只回答四件事——
 * 今天该看什么 / 我手里有什么 / 系统发了什么信号、为什么 / 风险离上限还有多远。
 * - 数据全部来自既有 store 与只读接口，口径与作战中枢同源（buildTickets / buildHoldingRows / buildBudgetRows），这里不另算一套；
 * - 下单不在这里做：按钮只负责把人带到作战中枢的同一张执行单，预填但绝不自动提交；
 * - 没取到一律写「没取到」，不画 0，不冒充空仓或无风险。
 */
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { getBriefing, type Briefing } from '@/api/brain'
import { getRiskLimits, type RiskLimitItem } from '@/api/risk'
import NtTerm from '@/display/NtTerm.vue'
import SymbolName from '@/display/SymbolName.vue'
import { useAccountStore } from '@/stores/account'
import { useMarketStore } from '@/stores/market'
import { useRegimeStore } from '@/stores/regime'
import { useRiskStore } from '@/stores/risk'
import { useSecurityStore } from '@/stores/security'
import { useSignalsStore } from '@/stores/signals'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import { amount, clock, compactAmount, isValidExpired, phaseName, pnlClass, price, ratioPct, sideLabel, signed, strategyLabel, validRemainText } from '@/utils/format'
import { useBackendReachability, withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { buildTickets, effectiveTicketScore, riskRewardValue, type DeskTicket } from '@/view/decision-desk'
import { buildBudgetRows, buildHoldingRows } from '@/view/deck-pulse'
import { buildTodayFocus, stageAdvice, type FocusItem } from '@/view/today-focus'
import { isLive, restartLink } from '@/ws/hub'
import type { WorkspaceIntent } from '@/workspace/shortcuts'

const emit = defineEmits<{
  (e: 'intent', intent: WorkspaceIntent): void
  (e: 'pro'): void
}>()

const REFRESH_MS = 30_000
const MAX_FOCUS = 4
const MAX_SIGNALS = 3
const MAX_HOLDINGS = 6

const account = useAccountStore()
const market = useMarketStore()
const regime = useRegimeStore()
const risk = useRiskStore()
const security = useSecurityStore()
const signals = useSignalsStore()
const reachability = useBackendReachability()

const loading = ref(true)
const briefing = ref<Briefing | null>(null)
const briefingFailed = ref(false)
const limits = ref<RiskLimitItem[]>([])
const limitsReady = ref(false)
const now = ref(serverNow())
const showAllSignals = ref(false)
const signalsSection = ref<HTMLElement | null>(null)
let disposed = false
let refreshTimer: ReturnType<typeof setInterval> | null = null
let clockTimer: ReturnType<typeof setInterval> | null = null

const offline = computed(() => reachability.isOffline.value)

async function load(force = false) {
  loading.value = true
  const online = await reachability.probe(force)
  if (disposed) return
  if (!online) {
    loading.value = false
    return
  }
  const opts = { timeoutMs: 3500, fastFailIfOffline: !force }
  const book = account.book === 'LIVE' ? 'LIVE' : 'SIM'
  const [, , , , limitRes, briefRes] = await Promise.all([
    withOfflineSettlement(() => signals.refresh(), opts),
    withOfflineSettlement(() => account.refresh(), opts),
    withOfflineSettlement(() => market.refresh(), opts),
    withOfflineSettlement(() => risk.refresh(), opts),
    withOfflineSettlement(() => getRiskLimits(book), opts),
    withOfflineSettlement(() => getBriefing(''), opts),
  ])
  if (disposed) return
  if (limitRes.ok) limits.value = limitRes.data
  limitsReady.value = limitRes.ok
  if (briefRes.ok) briefing.value = briefRes.data
  briefingFailed.value = !briefRes.ok
  loading.value = false
}

function retry() {
  restartLink()
  void load(true)
}

const tickets = computed(() => buildTickets(signals.ready ? signals.items : []))
/** 过了有效期的不再给人看；分高的排前面，没分的排最后。 */
const pending = computed<DeskTicket[]>(() =>
  tickets.value.pending.filter((t) => !isValidExpired(t.validUntil, now.value)).sort((a, b) => (effectiveTicketScore(b) ?? -1) - (effectiveTicketScore(a) ?? -1)),
)
const shownSignals = computed(() => (showAllSignals.value ? pending.value : pending.value.slice(0, MAX_SIGNALS)))

const holdings = computed(() =>
  buildHoldingRows(
    account.positions,
    [...tickets.value.pending, ...tickets.value.executed].map((t) => ({ symbol: t.symbol, side: t.side, stop: t.stop, take: t.take, time: t.time })),
  ),
)
const budgets = computed(() => (limitsReady.value ? buildBudgetRows(limits.value) : []))

function nameOf(symbol: string): string {
  const hit = security.resolve(symbol)
  return hit.hasName ? hit.name : symbol
}

/** 只认账户真的读到过的时刻；推送通道的心跳时间不是数据时间，离线冷启动时拿它会谎称「更新于刚刚」。 */
const asOfText = computed(() => (account.checkedAt ? clock(account.checkedAt) : ''))

const focus = computed(() =>
  buildTodayFocus({
    offline: offline.value,
    live: isLive(),
    asOfText: asOfText.value,
    killActive: risk.killActive,
    killReason: risk.killReason,
    openHalted: account.openHalted,
    haltReason: account.haltReason,
    positionsReady: account.positionsOk || loading.value,
    holdings: account.positionsOk ? holdings.value : [],
    nameOf,
    signalsReady: signals.ready || loading.value,
    pendingCount: signals.ready ? pending.value.length : 0,
    hitlCount: regime.pendingCount,
    // 接口通了但一条额度都没给，同样是「没取到」，不能说「额度够用」
    budgetReady: budgets.value.length > 0 || loading.value,
    budgets: budgets.value,
  }),
)

const stage = computed(() => regime.stage || (market.ready ? market.phase : ''))
const stageText = computed(() => (stage.value ? phaseName(stage.value) : ''))
const maxPos = computed(() => regime.suggestedMaxPos ?? (market.ready ? market.positionScale : null))
const kpis = computed(() => {
  const ok = account.accountOk
  const day = account.dayPnl
  return [
    { key: 'equity', label: '总资产', value: ok ? amount(account.equity) : '—', cls: '' },
    { key: 'pnl', label: day != null ? '今日盈亏' : '浮动盈亏', value: ok ? signed(day ?? account.unrealized) : '—', cls: ok ? pnlClass(day ?? account.unrealized) : '' },
    { key: 'cash', label: '可用资金', value: ok ? compactAmount(account.cash) : '—', cls: '' },
  ]
})

function rrText(t: DeskTicket): string {
  const rr = riskRewardValue(t)
  return rr == null ? '' : `愿亏 1 元，目标赚 ${rr.toFixed(1)} 元`
}

function runFocus(item: FocusItem) {
  if (item.action === 'reconnect') retry()
  else if (item.action === 'signals') signalsSection.value?.focus()
  else if (item.action === 'risk') emit('intent', { kind: 'panel', panelId: 'risk-chain' })
  else if (item.action === 'desk') emit('intent', { kind: 'mission', tab: 'command' })
  else if (item.action === 'intel') emit('intent', { kind: 'mission', tab: 'intel' })
  else if (item.action === 'sell' && item.symbol) emit('intent', { kind: 'order', side: 'sell', symbol: item.symbol, autoExecute: false })
  else if (item.symbol) emit('intent', { kind: 'symbol', code: item.symbol, source: 'simple-view' })
}

function openSymbol(code: string) {
  emit('intent', { kind: 'symbol', code, source: 'simple-view' })
}

onMounted(() => {
  void load()
  refreshTimer = setInterval(() => {
    if (document.visibilityState !== 'hidden') void load()
  }, REFRESH_MS)
  clockTimer = setInterval(() => {
    now.value = serverNow()
  }, 15_000)
})

onBeforeUnmount(() => {
  disposed = true
  if (refreshTimer !== null) clearInterval(refreshTimer)
  if (clockTimer !== null) clearInterval(clockTimer)
})
</script>

<template>
  <div class="today" :aria-busy="loading">
    <section class="today__top nt-terminal-card" aria-label="今天该看什么">
      <div class="focus">
        <header class="focus__head">
          <h2 class="focus__title">今天该看什么</h2>
          <span class="focus__meta">
            <span class="mono">{{ account.book === 'LIVE' ? '实盘' : '模拟盘' }}</span>
            <template v-if="asOfText"> · 更新于 <span class="mono">{{ asOfText }}</span></template>
          </span>
          <NtButton size="sm" variant="quiet" icon="refresh" :loading="loading" @click="load(true)">刷新</NtButton>
        </header>
        <ul v-if="focus.length" class="focus__list">
          <li v-for="item in focus.slice(0, MAX_FOCUS)" :key="item.id" class="focus__item" :class="`is-${item.level}`">
            <span class="focus__tag">{{ item.level === 'now' ? '马上看' : item.level === 'soon' ? '留意' : '可以看' }}</span>
            <div class="focus__body">
              <strong>{{ item.text }}</strong>
              <span v-if="item.why" class="focus__why">{{ item.why }}</span>
            </div>
            <NtButton size="sm" :variant="item.level === 'now' ? 'primary' : 'ghost'" @click="runFocus(item)">{{ item.actionLabel }}</NtButton>
          </li>
        </ul>
        <NtEmpty v-else-if="loading" state="loading" title="正在核对账户、信号与风险" />
        <NtEmpty v-else title="现在没有需要你马上处理的事" hint="没有跌破止损的持仓，风险额度够用，也没有等你确认的委托。" />
        <p v-if="focus.length > MAX_FOCUS" class="focus__more">还有 {{ focus.length - MAX_FOCUS }} 条，处理完上面的会自动补上来。</p>
      </div>

      <div class="mood">
        <dl class="kpis">
          <div v-for="k in kpis" :key="k.key" class="kpis__cell">
            <dt>{{ k.label }}</dt>
            <dd class="mono" :class="k.cls">{{ k.value }}</dd>
          </div>
        </dl>
        <div class="mood__stage">
          <p class="mood__line">
            <NtTerm term="情绪阶段">市场冷热</NtTerm>
            <strong>{{ stageText || '没取到' }}</strong>
          </p>
          <p v-if="stageAdvice(stage)" class="mood__say">{{ stageAdvice(stage) }}</p>
          <p class="mood__line">
            <NtTerm term="建议总仓位">股票最多占总资产</NtTerm>
            <strong class="mono">{{ maxPos != null ? ratioPct(maxPos, 0) : '没取到' }}</strong>
          </p>
          <p v-if="briefing?.headline && !briefing.stale" class="mood__brief" :title="briefing.headline">晨报{{ briefing.degraded ? '' : '（AI 生成）' }}：{{ briefing.headline }}</p>
          <p v-else-if="!loading" class="mood__brief mood__brief--none">{{ briefingFailed || offline ? '晨报没取到' : '今天的晨报还没生成' }}</p>
        </div>
      </div>
    </section>

    <section class="today__card nt-terminal-card" aria-label="我的持仓">
      <header class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 class="nt-card-head__title">我的持仓</h2>
          <span v-if="account.positionsOk" class="nt-card-head__meta">{{ holdings.length }} 只</span>
        </div>
      </header>
      <div class="today__scroll">
        <table v-if="account.positionsOk && holdings.length" class="hold">
          <thead>
            <tr>
              <th scope="col">股票</th>
              <th scope="col" class="r">现价 / 成本</th>
              <th scope="col" class="r"><NtTerm term="浮动盈亏">盈亏</NtTerm></th>
              <th scope="col" class="r"><NtTerm term="可卖">可卖</NtTerm></th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="h in holdings.slice(0, MAX_HOLDINGS)" :key="h.symbol" :class="{ 'is-stop': h.stopHit }">
              <th scope="row"><SymbolName :code="h.symbol" mode="stacked" /></th>
              <td class="r mono">{{ price(h.lastPrice, h.symbol) }}<small>{{ price(h.avgCost, h.symbol) }}</small></td>
              <td class="r mono" :class="pnlClass(h.pnl)">{{ signed(h.pnl) }}<small>{{ h.pnlPct != null && h.pnlPct > 0 ? '+' : '' }}{{ ratioPct(h.pnlPct, 1) }}</small></td>
              <td class="r mono">{{ h.available ?? '—' }}<small>共 {{ h.quantity ?? '—' }}</small></td>
            </tr>
          </tbody>
        </table>
        <NtEmpty v-else-if="account.positionsOk" title="现在空仓" hint="没有持有任何股票。看到合适的信号再动手，不用急着买。" />
        <NtEmpty v-else-if="loading" state="loading" title="正在读取持仓" />
        <NtEmpty v-else state="missing" title="持仓没取到" hint="不代表空仓。恢复连接后会自动更新。" action="重试" @action="retry" />
        <button v-if="account.positionsOk && holdings.length > MAX_HOLDINGS" type="button" class="nd-link today__more" @click="emit('intent', { kind: 'panel', panelId: 'trade' })">
          还有 {{ holdings.length - MAX_HOLDINGS }} 只，看全部
        </button>
      </div>
    </section>

    <section ref="signalsSection" class="today__card nt-terminal-card" aria-label="信号与理由" tabindex="-1">
      <header class="nt-card-head">
        <div class="nt-card-head__left">
          <h2 class="nt-card-head__title">信号与理由</h2>
          <span v-if="signals.ready" class="nt-card-head__meta">{{ pending.length }} 条待看</span>
        </div>
        <NtHint text="信号由固定规则选出，再由模型复核打分。分数不是上涨概率，历史表现也不保证以后；要不要买卖由你决定。" />
      </header>
      <div class="today__scroll">
        <template v-if="signals.ready && pending.length">
          <article v-for="t in shownSignals" :key="t.id" class="sig">
            <header class="sig__head">
              <span class="sig__side" :class="t.side === 'sell' ? 'is-sell' : 'is-buy'">{{ sideLabel(t.side) }}</span>
              <SymbolName :code="t.symbol" :name="t.name" mode="inline" />
              <span class="sig__score mono">
                <NtTerm :term="t.degraded ? '规则分' : '综合分'" /> {{ effectiveTicketScore(t) ?? '—' }}
              </span>
            </header>
            <dl class="sig__px mono">
              <div><dt>{{ t.side === 'sell' ? '卖出价' : '买入价' }}</dt><dd>{{ price(t.entry ?? t.entryLow, t.symbol) }}</dd></div>
              <div><dt><NtTerm term="止损" /></dt><dd>{{ price(t.stop, t.symbol) }}</dd></div>
              <div><dt><NtTerm term="止盈" /></dt><dd>{{ price(t.take, t.symbol) }}</dd></div>
            </dl>
            <p class="sig__sub">
              {{ strategyLabel(t.strategy) }}<template v-if="rrText(t)"> · <NtTerm term="盈亏比">{{ rrText(t) }}</NtTerm></template><template v-if="validRemainText(t.validUntil, now)"> · {{ validRemainText(t.validUntil, now) }}</template>
            </p>
            <ul v-if="t.reasons.length" class="sig__why" aria-label="理由">
              <li v-for="r in t.reasons.slice(0, 2)" :key="r">{{ r }}</li>
            </ul>
            <p v-else class="sig__none">这条信号没有附理由，建议先不跟。</p>
            <p v-if="t.objections.length" class="sig__against"><b>反对：</b>{{ t.objections.slice(0, 2).join('；') }}</p>
            <div class="sig__acts">
              <NtButton size="sm" @click="openSymbol(t.symbol)">看走势和下单</NtButton>
              <NtButton size="sm" variant="quiet" @click="emit('intent', { kind: 'ai', code: t.symbol })">问智脑为什么</NtButton>
            </div>
          </article>
          <button v-if="pending.length > MAX_SIGNALS" type="button" class="nd-link today__more" :aria-expanded="showAllSignals" @click="showAllSignals = !showAllSignals">
            {{ showAllSignals ? '收起' : `再看 ${pending.length - MAX_SIGNALS} 条` }}
          </button>
        </template>
        <NtEmpty v-else-if="signals.ready" title="今天还没有信号" hint="没有股票同时满足规则。没信号也是一种结果，不用找事做。" />
        <NtEmpty v-else-if="loading" state="loading" title="正在读取信号" />
        <NtEmpty v-else state="missing" title="信号没取到" hint="恢复连接后会自动更新。" action="重试" @action="retry" />
      </div>
    </section>

    <section class="today__card nt-terminal-card" aria-label="风险">
      <header class="nt-card-head">
        <div class="nt-card-head__left"><h2 class="nt-card-head__title">风险</h2></div>
        <NtHint text="每一条是「已经用了多少 / 最多能用多少」。快满时系统会自动缩小或拦下新的买入。" />
      </header>
      <div class="today__scroll">
        <p class="gate" :class="risk.killActive ? 'is-bad' : risk.ready && !offline ? 'is-ok' : 'is-unknown'">
          <NtTerm term="急停" />
          <strong>{{ risk.killActive ? '已触发，停止买入' : risk.ready && !offline ? '未触发，正常' : '状态没取到' }}</strong>
        </p>
        <ul v-if="budgets.length" class="bud">
          <li v-for="b in budgets" :key="b.key" class="bud__row" :class="`is-${b.tone}`">
            <div class="bud__top">
              <NtTerm :term="b.name">{{ b.name }}</NtTerm>
              <span class="mono">{{ b.usedText }} / {{ b.limitText }}</span>
            </div>
            <div class="bud__bar" role="meter" :aria-label="b.name" aria-valuemin="0" aria-valuemax="100" :aria-valuenow="b.ratio == null ? undefined : Math.round(Math.min(1, b.ratio) * 100)" :aria-valuetext="b.ratio == null ? '没取到' : `${b.usedText}，上限 ${b.limitText}`">
              <i :style="{ width: `${Math.min(100, Math.max(0, (b.ratio ?? 0) * 100))}%` }" />
            </div>
            <span class="bud__left">{{ b.ratio == null ? '用了多少没取到' : b.leftText }}</span>
          </li>
        </ul>
        <NtEmpty v-else-if="loading" state="loading" title="正在读取风险额度" />
        <NtEmpty v-else state="missing" title="风险额度没取到" hint="不代表没有风险，先别加仓。" action="重试" @action="retry" />
      </div>
    </section>

    <p class="today__foot">
      信号和评分由规则与模型生成，仅供参考，不构成投资建议。
      <button type="button" class="nd-link" @click="emit('pro')">想看完整盘面？切到专业视图</button>
    </p>
  </div>
</template>

<style scoped>
/* 1366×768 下主区约 1282×650：顶部卡随内容长，下面三栏吃掉剩余高度并各自滚动，整页不出滚动条。
   更高的屏只放大三栏；宽屏限宽 1680，避免一行字拉得太长。 */
.today {
  box-sizing: border-box;
  display: grid;
  grid-template-columns: minmax(300px, 1.1fr) minmax(340px, 1.35fr) minmax(260px, 0.85fr);
  grid-template-rows: auto minmax(0, 1fr) auto;
  gap: 8px;
  max-width: 1680px;
  min-height: calc(100dvh - var(--nt-topbar-h, 44px) - var(--nt-footer-h, 26px) - 18px);
  height: calc(100dvh - var(--nt-topbar-h, 44px) - var(--nt-footer-h, 26px) - 18px);
  margin: 0 auto;
}

.today__top {
  grid-column: 1 / -1;
  flex-direction: row;
}

.focus {
  flex: 1 1 auto;
  min-width: 0;
  padding: 12px var(--nt-gutter);
}

.focus__head {
  display: flex;
  align-items: center;
  gap: 12px;
  margin-bottom: 8px;
}

.focus__title {
  font-size: var(--nt-fs-title);
  font-weight: 600;
  color: var(--nt-text-0);
}

.focus__meta {
  margin-right: auto;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.focus__list,
.bud,
.sig__why {
  margin: 0;
  padding: 0;
  list-style: none;
}

.focus__list {
  display: grid;
  gap: 4px;
}

.focus__item {
  display: grid;
  grid-template-columns: 52px minmax(0, 1fr) auto;
  align-items: center;
  gap: 12px;
  min-height: 36px;
  padding: 2px 8px 2px 0;
  border-left: 2px solid var(--nt-border-2);
  background: var(--nt-data-bg);
  border-radius: 0 var(--nt-radius-s) var(--nt-radius-s) 0;
}

.focus__item.is-now {
  border-left-color: var(--nt-danger);
}

.focus__item.is-soon {
  border-left-color: var(--nt-warn);
}

.focus__tag {
  padding-left: 8px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.is-now .focus__tag {
  color: var(--nt-danger);
  font-weight: 600;
}

.is-soon .focus__tag {
  color: var(--nt-warn);
}

.focus__body {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: 0 12px;
  font-size: var(--nt-fs-body);
  line-height: 20px;
}

.focus__body strong {
  font-weight: 600;
  color: var(--nt-text-1);
}

.focus__why,
.focus__more {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.focus__more {
  margin: 8px 0 0;
}

.mood {
  flex: 0 0 clamp(320px, 34%, 480px);
  display: grid;
  align-content: center;
  gap: 12px;
  padding: 12px var(--nt-gutter);
  border-left: 1px solid var(--nt-border-1);
}

.kpis {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, auto));
  justify-content: space-between;
  gap: 12px;
  margin: 0;
}

.kpis dt {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.kpis dd {
  margin: 0;
  font-size: var(--nt-fs-title);
  font-weight: 600;
  line-height: 24px;
  color: var(--nt-text-0);
  white-space: nowrap;
}

.kpis dd.up {
  color: var(--nt-up);
}

.kpis dd.down {
  color: var(--nt-down);
}

.mood__stage {
  display: grid;
  gap: 4px;
  font-size: var(--nt-fs-body);
}

.mood__stage p {
  margin: 0;
}

.mood__line {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 12px;
  color: var(--nt-text-2);
}

.mood__line strong {
  color: var(--nt-text-0);
}

.mood__say {
  color: var(--nt-text-2);
}

.mood__brief {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.mood__brief--none {
  color: var(--nt-text-3);
}

.today__card:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.today__scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 8px 12px 12px;
}

.today__more {
  margin-top: 8px;
}

.hold {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-body);
}

.hold th,
.hold td {
  padding: 6px 4px;
  border-bottom: 1px solid var(--nt-border-0);
  text-align: left;
  font-weight: 400;
  line-height: 18px;
  white-space: nowrap;
}

.hold thead th {
  position: sticky;
  top: -8px;
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.hold .r {
  text-align: right;
}

.hold small {
  display: block;
  font-size: var(--nt-fs-caption);
  line-height: 16px;
  color: var(--nt-text-3);
}

.hold .up,
.hold .up small {
  color: var(--nt-up);
}

.hold .down,
.hold .down small {
  color: var(--nt-down);
}

.hold .is-stop {
  box-shadow: inset 2px 0 0 var(--nt-danger);
}

.sig {
  display: grid;
  gap: 6px;
  padding: 8px 0 12px;
}

.sig + .sig {
  border-top: 1px solid var(--nt-border-1);
}

.sig__head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
}

.sig__side {
  flex: none;
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-caption);
  font-weight: 600;
}

.sig__side.is-buy {
  background: var(--nt-up-soft);
  color: var(--nt-up);
}

.sig__side.is-sell {
  background: var(--nt-down-soft);
  color: var(--nt-down);
}

.sig__score {
  margin-left: auto;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
  white-space: nowrap;
}

.sig__px {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
  margin: 0;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
}

.sig__px dt {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.sig__px dd {
  margin: 0;
  font-size: var(--nt-fs-panel);
  color: var(--nt-text-1);
}

.sig__sub,
.sig__none,
.sig__against {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 18px;
  color: var(--nt-text-2);
}

.sig__why {
  display: grid;
  gap: 2px;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-1);
}

.sig__why li {
  padding-left: 12px;
  text-indent: -12px;
}

.sig__why li::before {
  content: '· ';
  color: var(--nt-text-3);
}

.sig__none,
.sig__against b {
  color: var(--nt-warn);
}

.sig__acts {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.gate {
  display: flex;
  justify-content: space-between;
  gap: 12px;
  margin: 0 0 8px;
  padding: 6px 8px;
  border-left: 2px solid var(--nt-border-2);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-body);
  color: var(--nt-text-2);
}

.gate.is-ok {
  border-left-color: var(--nt-success);
}

.gate.is-bad {
  border-left-color: var(--nt-danger);
}

.gate.is-bad strong {
  color: var(--nt-danger);
}

.gate.is-unknown {
  border-left-color: var(--nt-warn);
}

.bud {
  display: grid;
  gap: 12px;
}

.bud__top {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.bud__bar {
  height: 6px;
  margin: 4px 0 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
  overflow: hidden;
}

.bud__bar i {
  display: block;
  height: 100%;
  background: var(--nt-accent);
}

.is-warn .bud__bar i {
  background: var(--nt-warn);
}

.is-danger .bud__bar i {
  background: var(--nt-danger);
}

.bud__left {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.today__foot {
  grid-column: 1 / -1;
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  text-align: center;
}

/* 智脑抽屉打开（1366 屏剩约 900px）或窗口变窄：改两栏、放开高度，整页滚动 */
@container (max-width: 1000px) {
  .today {
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
    grid-template-rows: none;
    height: auto;
    min-height: 0;
  }

  .today__scroll {
    overflow: visible;
  }

  .mood {
    flex-basis: 300px;
  }
}

@container (max-width: 700px) {
  .today {
    grid-template-columns: minmax(0, 1fr);
  }

  .today__top {
    flex-direction: column;
  }

  .mood {
    flex-basis: auto;
    border-left: 0;
    border-top: 1px solid var(--nt-border-1);
  }

  .focus__item {
    grid-template-columns: 52px minmax(0, 1fr);
  }

  .focus__item .nt-btn {
    grid-column: 2;
    justify-self: start;
  }
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
