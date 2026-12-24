<script lang="ts">
export type OpsDrawerTab = 'holdings' | 'closeout' | 'plan'
</script>

<script setup lang="ts">
/**
 * 作战中枢 · 中栏底部操作抽屉（DeckOpsDrawer · 3-Tab 机构级运营抽屉）：
 * - Tab 1：持仓与 30s 急跌诊断（实时持仓/委托/成交 + 一键 30s 急跌三路定性 diagnoseIntradayDrop：大盘误杀 / 龙头炸板传导 / 个股独立派发）
 * - Tab 2：收盘清点（彻底修复数据诚实 Bug：离线或未核对时严格显示 — / — 与 买 — · 卖 —，绝不显示 0 / 0 或 0.00！）
 * - Tab 3：计划对账 & 异动变点（BOCPD P_cp 变点概率、EWMA-CUSUM、OFI/VPIN 假突破告警 + 离线守卫日计划对账 + 盘中异动流）
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import {
  diagnoseIntradayDrop,
  type DropDiagnoseResponse,
  type SymbolMicrostructureReport,
} from '@/api/deep'
import { getDayPlan, type DayPlan } from '@/api/journal'
import type { IntradayAlert } from '@/api/market'
import type { Fill, Order } from '@/api/trade'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import {
  amount,
  canCancelOrder,
  clock,
  orderStatusLabel,
  pnlClass,
  price,
  ratioPct,
  sideLabel,
  signed,
} from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { formatDate } from '@/utils/time'
import type { HoldingRow } from '@/view/deck-pulse'

const props = withDefaults(
  defineProps<{
    activeTab: OpsDrawerTab
    book: 'SIM' | 'LIVE'
    activeSymbol: string
    /* 账户与持仓/委托/成交 */
    accountOk: boolean
    positionsOk: boolean
    tradeReady: boolean
    signalReady: boolean
    candidatesReady?: boolean
    realized: number | null
    unrealized: number | null
    cash: number | null
    holdingRows: HoldingRow[]
    todayQtyOf: Map<string, number>
    orders: Order[]
    fills: Fill[]
    signalsTotal: number
    signalsExecuted: number
    signalsExpired: number
    missedCount: number
    isViewer: boolean
    cancelBusyId: string
    /* 微结构与异动 */
    microstructure: SymbolMicrostructureReport | null
    microstructureOffline?: boolean
    alerts: IntradayAlert[]
    alertsReady: boolean
    offline?: boolean
  }>(),
  {
    candidatesReady: false,
    microstructureOffline: false,
    offline: false,
  },
)

const emit = defineEmits<{
  (e: 'update:activeTab', tab: OpsDrawerTab): void
  (e: 'pick-holding', symbol: string): void
  (e: 'prefill-sell', payload: { symbol: string; shares: number | null }): void
  (e: 'cancel-order', orderId: string): void
  (e: 'open-f10', symbol: string): void
  (e: 'open-review'): void
  (e: 'open-trade'): void
}>()

const ledgerSub = ref<'positions' | 'orders' | 'fills'>('positions')

/* ── Tab 1: 30s 急跌三路定性诊断（diagnoseIntradayDrop） ──────────────── */
const diagBusySymbol = ref('')
const diagResult = ref<DropDiagnoseResponse | null>(null)
const diagOffline = ref(false)
const diagError = ref('')
let diagCtrl: AbortController | null = null
let disposed = false

const DROP_CLASS_META: Record<string, { label: string; tone: BadgeTone; summary: string }> = {
  MarketMispricing: {
    label: '大盘误杀',
    tone: 'success',
    summary: '龙头封死、指数拖累所致，避免在恐慌地板盲目割肉',
  },
  LeaderBrokenContagion: {
    label: '龙头炸板传导',
    tone: 'warn',
    summary: '板块核心龙头炸板且传递熵扩散，建议按纪律减仓撤退',
  },
  IdiosyncraticDump: {
    label: '个股独立派发',
    tone: 'danger',
    summary: 'OFI 翻负 + VPIN/BOCPD 变点共振，建议立即执行止损退出',
  },
  none: {
    label: '未触发急跌阈值',
    tone: 'neutral',
    summary: '当前 30 秒跌幅与微结构未构成极端急跌形态，维持常规监控',
  },
}

const diagMeta = computed(() => {
  const cls = diagResult.value?.dropClass || 'none'
  return DROP_CLASS_META[cls] ?? { label: cls, tone: 'neutral' as BadgeTone, summary: '' }
})

async function runDropDiagnose(symbol: string) {
  const clean = symbol.trim()
  if (!clean || diagBusySymbol.value) return
  diagCtrl?.abort()
  diagCtrl = new AbortController()
  diagBusySymbol.value = clean
  diagError.value = ''
  diagOffline.value = false

  const ms = props.microstructure && props.microstructure.symbol.toUpperCase() === clean.toUpperCase()
    ? props.microstructure
    : null

  const res = await withOfflineSettlement(
    (sig) =>
      diagnoseIntradayDrop(
        {
          symbol: clean,
          book: props.book,
          ofi_z: ms?.ofiWobi.available ? ms.ofiWobi.ofi : null,
          vpin_pct: ms?.vpin.available ? ms.vpin.percentileRank : null,
          bocpd_prob: ms?.bocpd.available ? ms.bocpd.changePointProb : null,
        },
        { signal: sig },
      ),
    { timeoutMs: 3500, fastFailIfOffline: false, signal: diagCtrl.signal },
  )

  if (disposed) return
  diagBusySymbol.value = ''
  if (res.ok) {
    diagResult.value = res.data
    diagOffline.value = false
  } else {
    diagResult.value = null
    diagOffline.value = res.offline
    diagError.value = res.reason
  }
}

/* ── Tab 2: 收盘清点（严格数据诚实口径：离线/未核对一律 —，绝不 0 / 0） ── */
const tradeVerified = computed(() => !props.offline && props.tradeReady)
const signalsVerified = computed(() => !props.offline && props.signalReady)
const candidatesVerified = computed(() => !props.offline && props.candidatesReady)
const accountVerified = computed(() => !props.offline && props.accountOk)

const closeout = computed(() => {
  if (!tradeVerified.value) {
    return {
      verified: false,
      buys: null as number | null,
      sells: null as number | null,
      buyAmt: null as number | null,
      sellAmt: null as number | null,
      orders: null as number | null,
      rejected: null as number | null,
    }
  }
  const buys = props.fills.filter((f) => f.side === 'buy')
  const sells = props.fills.filter((f) => f.side === 'sell')
  const sum = (xs: Fill[]) => xs.reduce((acc, f) => acc + (f.amount ?? (f.price ?? 0) * (f.qty ?? 0)), 0)
  const rejected = props.orders.filter((o) => /reject|拒/i.test(o.status)).length
  return {
    verified: true,
    buys: buys.length,
    sells: sells.length,
    buyAmt: sum(buys),
    sellAmt: sum(sells),
    orders: props.orders.length,
    rejected,
  }
})

const signalExecRateText = computed(() => {
  if (!signalsVerified.value || props.signalsTotal <= 0) return '—'
  return ratioPct(props.signalsExecuted / props.signalsTotal, 0)
})

/* ── Tab 3: 日计划对账（离线守卫） + BOCPD / 假突破微结构 ──────────────── */
const dayPlan = ref<DayPlan | null>(null)
const planLoading = ref(false)
const planOffline = ref(false)
const planError = ref('')
let planCtrl: AbortController | null = null

async function loadDayPlan(forceRetry = false) {
  planCtrl?.abort()
  planCtrl = new AbortController()
  planLoading.value = true
  planError.value = ''
  const today = formatDate(serverNow())
  const res = await withOfflineSettlement(
    () => getDayPlan(props.book, today),
    { timeoutMs: 3000, fastFailIfOffline: !forceRetry, signal: planCtrl.signal },
  )
  if (disposed) return
  planLoading.value = false
  if (res.ok) {
    dayPlan.value = res.data
    planOffline.value = false
  } else {
    dayPlan.value = null
    planOffline.value = res.offline
    planError.value = res.reason
  }
}

watch(
  () => [props.activeTab, props.book] as const,
  ([tab]) => {
    if (tab === 'plan') void loadDayPlan(false)
  },
  { immediate: true },
)

const planCheckMap = computed(() => new Map((dayPlan.value?.check.items ?? []).map((c) => [c.symbol, c])))

function fmtProb(val: number | null | undefined): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return `${(Math.max(0, Math.min(1, val)) * 100).toFixed(1)}%`
}

function fmtNum(val: number | null | undefined, digits = 2): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return val.toFixed(digits)
}

const ALERT_LABEL: Record<string, { text: string; tone: BadgeTone }> = {
  limit_up: { text: '封板', tone: 'up' },
  break: { text: '炸板', tone: 'danger' },
  surge: { text: '急拉', tone: 'warn' },
}

onBeforeUnmount(() => {
  disposed = true
  diagCtrl?.abort()
  planCtrl?.abort()
})
</script>

<template>
  <section class="nt-terminal-card ops-drawer" aria-label="盘中运营与诊断抽屉">
    <!-- 34px 紧凑三页签标题栏 -->
    <header class="nt-card-head ops-drawer__head">
      <div class="ops-drawer__tabs" role="tablist" aria-label="运营子视图">
        <button
          type="button"
          role="tab"
          class="ops-tab"
          :class="{ 'is-active': activeTab === 'holdings' }"
          :aria-selected="activeTab === 'holdings'"
          @click="emit('update:activeTab', 'holdings')"
        >
          <span>持仓与 30s 急跌诊断</span>
          <span class="ops-tab__cnt mono">{{ positionsOk && !offline ? holdingRows.length : '—' }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ops-tab"
          :class="{ 'is-active': activeTab === 'closeout' }"
          :aria-selected="activeTab === 'closeout'"
          @click="emit('update:activeTab', 'closeout')"
        >
          <span>收盘清点</span>
        </button>
        <button
          type="button"
          role="tab"
          class="ops-tab"
          :class="{ 'is-active': activeTab === 'plan' }"
          :aria-selected="activeTab === 'plan'"
          @click="emit('update:activeTab', 'plan')"
        >
          <span>计划对账 & 异动变点</span>
          <span
            v-if="microstructure?.fakeBreakout.detected || (microstructure?.bocpd.changePointProb ?? 0) >= 0.7"
            class="ops-tab__alert"
            aria-label="存在异动变点警报"
          />
        </button>
      </div>

      <div class="nt-card-head__actions">
        <NtButton
          v-if="activeTab === 'holdings' && activeSymbol"
          size="sm"
          variant="ghost"
          :loading="diagBusySymbol === activeSymbol"
          title="对当前主图标的执行 30 秒急跌三路定性诊断"
          @click="runDropDiagnose(activeSymbol)"
        >
          诊断 {{ activeSymbol.split('.')[0] }}
        </NtButton>
        <NtButton v-if="activeTab === 'closeout'" size="sm" variant="ghost" @click="emit('open-review')">
          完整复盘 →
        </NtButton>
        <NtHint text="持仓与 30s 急跌：一键调用确定性三路定性（大盘误杀/龙头炸板传导/个股独立派发）；收盘清点：严守没取到 ≠ 0；计划对账 & 异动变点：BOCPD 变点概率与假突破雷达。" />
      </div>
    </header>

    <!-- ══ Tab 1: 持仓与 30s 急跌诊断 ══ -->
    <div v-if="activeTab === 'holdings'" class="ops-drawer__body" role="tabpanel" aria-label="持仓与 30s 急跌诊断">
      <!-- 子栏：持仓 / 委托 / 成交 -->
      <div class="ledger-bar">
        <div class="ledger-seg" role="group" aria-label="账本切片">
          <button
            type="button"
            class="seg-btn"
            :class="{ 'is-on': ledgerSub === 'positions' }"
            @click="ledgerSub = 'positions'"
          >
            持仓 <em class="mono">{{ positionsOk && !offline ? holdingRows.length : '—' }}</em>
          </button>
          <button
            type="button"
            class="seg-btn"
            :class="{ 'is-on': ledgerSub === 'orders' }"
            @click="ledgerSub = 'orders'"
          >
            委托 <em class="mono">{{ tradeVerified ? orders.length : '—' }}</em>
          </button>
          <button
            type="button"
            class="seg-btn"
            :class="{ 'is-on': ledgerSub === 'fills' }"
            @click="ledgerSub = 'fills'"
          >
            成交 <em class="mono">{{ tradeVerified ? fills.length : '—' }}</em>
          </button>
        </div>
        <button type="button" class="ops-link" @click="emit('open-trade')">完整账本 →</button>
      </div>

      <!-- 30s 急跌三路定性诊断结果卡 -->
      <div v-if="diagResult || diagOffline || diagError" class="diag-card" role="region" aria-label="30s 急跌三路定性结果">
        <template v-if="diagOffline">
          <div class="diag-card__head">
            <NtBadge tone="warn">OFFLINE</NtBadge>
            <span class="diag-card__title">30s 急跌诊断服务离线 · 读数 —</span>
            <button type="button" class="diag-close" aria-label="关闭诊断卡" @click="diagOffline = false; diagError = ''">✕</button>
          </div>
          <p class="diag-card__reason">{{ diagError || '后端 admin(:2001) 暂不可达' }}</p>
        </template>

        <template v-else-if="diagError">
          <div class="diag-card__head">
            <NtBadge tone="danger">诊断失败</NtBadge>
            <span class="diag-card__title">{{ diagError }}</span>
            <button type="button" class="diag-close" aria-label="关闭诊断卡" @click="diagError = ''">✕</button>
          </div>
        </template>

        <template v-else-if="diagResult">
          <div class="diag-card__head">
            <div class="diag-card__left">
              <SymbolName :code="diagResult.symbol" mode="inline" :clickable="false" />
              <NtBadge :tone="diagMeta.tone">{{ diagMeta.label }}</NtBadge>
              <span v-if="diagResult.triggeredExitTier" class="diag-tier mono">{{ diagResult.triggeredExitTier }}</span>
            </div>
            <div class="diag-card__right mono">
              <span>置信 {{ fmtProb(diagResult.confidence) }}</span>
              <span>建议减仓 {{ diagResult.sellRatio != null ? ratioPct(diagResult.sellRatio, 0) : '—' }}</span>
              <NtButton
                v-if="diagResult.dropClass === 'LeaderBrokenContagion' || diagResult.dropClass === 'IdiosyncraticDump'"
                size="sm"
                variant="danger"
                @click="emit('prefill-sell', { symbol: diagResult.symbol, shares: diagResult.recommendedShares })"
              >
                预填卖单试算
              </NtButton>
              <button type="button" class="diag-close" aria-label="关闭诊断卡" @click="diagResult = null">✕</button>
            </div>
          </div>
          <p class="diag-card__reason">
            {{ diagResult.reason || diagMeta.summary }}
            <span v-if="diagResult.missingInputs.length" class="diag-missing mono">
              · 缺失输入：{{ diagResult.missingInputs.join(', ') }}
            </span>
          </p>
        </template>
      </div>

      <!-- 列表滚动区 -->
      <div class="ops-drawer__scroll">
        <!-- 持仓表 -->
        <template v-if="ledgerSub === 'positions'">
          <div v-if="offline || !positionsOk" class="nt-offline-state ops-empty">
            <span class="nt-offline-state__badge">UNVERIFIED</span>
            <span class="nt-offline-state__title">{{ book }} 持仓未核对 · 读数 —</span>
            <span class="nt-offline-state__meta">离线时不按空仓处理，恢复连接后自动同步</span>
          </div>

          <table v-else-if="holdingRows.length" class="ops-tbl">
            <thead>
              <tr>
                <th scope="col">标的</th>
                <th scope="col" class="r">持仓 / 可卖</th>
                <th scope="col" class="r">现价 / 成本</th>
                <th scope="col" class="r">浮动盈亏</th>
                <th scope="col" class="r">30s 急跌定性</th>
              </tr>
            </thead>
            <tbody>
              <tr
                v-for="pos in holdingRows"
                :key="pos.symbol"
                :class="{ 'is-stop-hit': pos.stopHit }"
                @click="emit('pick-holding', pos.symbol)"
              >
                <td>
                  <div class="cell-sym">
                    <SymbolName :code="pos.symbol" mode="inline" :clickable="false" />
                    <span v-if="pos.stopHit" class="stop-tag">破止损</span>
                  </div>
                </td>
                <td class="r mono">
                  {{ pos.quantity ?? '—' }} / {{ pos.available ?? '—' }}
                  <span v-if="todayQtyOf.get(pos.symbol)" class="sub-dim">
                    (今{{ todayQtyOf.get(pos.symbol) }})
                  </span>
                </td>
                <td class="r mono">
                  <strong>{{ price(pos.lastPrice, pos.symbol) }}</strong>
                  <span class="sub-dim"> / {{ price(pos.avgCost, pos.symbol) }}</span>
                </td>
                <td class="r mono" :class="pnlClass(pos.pnl)">
                  {{ signed(pos.pnl) }}
                  <span class="sub-dim">
                    ({{ pos.pnlPct != null && pos.pnlPct > 0 ? '+' : '' }}{{ ratioPct(pos.pnlPct, 1) }})
                  </span>
                </td>
                <td class="r" @click.stop>
                  <NtButton
                    size="sm"
                    variant="ghost"
                    :loading="diagBusySymbol === pos.symbol"
                    @click="runDropDiagnose(pos.symbol)"
                  >
                    30s 诊断
                  </NtButton>
                </td>
              </tr>
            </tbody>
          </table>

          <div v-else class="ops-blank">
            {{ book }} 账本当前空仓（可用资金 <span class="mono">{{ cash != null ? `${(cash / 10000).toFixed(2)} 万` : '—' }}</span>）
          </div>
        </template>

        <!-- 委托表 -->
        <template v-else-if="ledgerSub === 'orders'">
          <div v-if="!tradeVerified" class="nt-offline-state ops-empty">
            <span class="nt-offline-state__badge">UNVERIFIED</span>
            <span class="nt-offline-state__title">委托流水未核对 · 读数 —</span>
          </div>
          <table v-else-if="orders.length" class="ops-tbl">
            <thead>
              <tr>
                <th scope="col">标的</th>
                <th scope="col">方向</th>
                <th scope="col" class="r">委托价 × 股数</th>
                <th scope="col">状态</th>
                <th scope="col" class="r">操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="o in orders.slice(0, 12)" :key="o.id">
                <td><SymbolName :code="o.symbol" mode="inline" :clickable="false" /></td>
                <td :class="o.side === 'buy' ? 'is-up' : 'is-down'">{{ sideLabel(o.side) }}</td>
                <td class="r mono">{{ price(o.price, o.symbol) }} × {{ o.volume ?? '—' }}</td>
                <td class="sub-dim">{{ orderStatusLabel(o.status) }}</td>
                <td class="r">
                  <NtButton
                    v-if="!isViewer && canCancelOrder(o.status)"
                    size="sm"
                    variant="ghost"
                    :loading="cancelBusyId === o.id"
                    @click="emit('cancel-order', o.id)"
                  >
                    撤单
                  </NtButton>
                  <span v-else class="mono sub-dim">{{ o.filled ?? '—' }} 成</span>
                </td>
              </tr>
            </tbody>
          </table>
          <div v-else class="ops-blank">当前 {{ book }} 账本暂无委托记录</div>
        </template>

        <!-- 成交表 -->
        <template v-else>
          <div v-if="!tradeVerified" class="nt-offline-state ops-empty">
            <span class="nt-offline-state__badge">UNVERIFIED</span>
            <span class="nt-offline-state__title">成交回报未核对 · 读数 —</span>
          </div>
          <table v-else-if="fills.length" class="ops-tbl">
            <thead>
              <tr>
                <th scope="col">时间</th>
                <th scope="col">标的</th>
                <th scope="col">方向</th>
                <th scope="col" class="r">成交价</th>
                <th scope="col" class="r">数量</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="f in fills.slice(0, 12)" :key="`${f.id}-${f.time}`">
                <td class="mono sub-dim">{{ clock(f.time) || '—' }}</td>
                <td><SymbolName :code="f.symbol" mode="inline" :clickable="false" /></td>
                <td :class="f.side === 'buy' ? 'is-up' : 'is-down'">{{ sideLabel(f.side) }}</td>
                <td class="r mono">{{ price(f.price, f.symbol) }}</td>
                <td class="r mono">{{ f.qty ?? '—' }}</td>
              </tr>
            </tbody>
          </table>
          <div v-else class="ops-blank">今日暂无成交回报</div>
        </template>
      </div>
    </div>

    <!-- ══ Tab 2: 收盘清点（DATA HONESTY FIXED: 离线/未核对一律 — / —，绝不 0 / 0） ══ -->
    <div v-else-if="activeTab === 'closeout'" class="ops-drawer__body" role="tabpanel" aria-label="收盘清点">
      <div class="ops-drawer__scroll">
        <div v-if="offline || (!tradeVerified && !signalsVerified && !accountVerified)" class="closeout-warn" role="status">
          <NtBadge tone="warn">未核对 / 离线</NtBadge>
          <span>账本与成交流水未核对，全部指标严格显示「—」，绝不用 0 冒充无成交。</span>
        </div>

        <div class="closeout-grid mono">
          <div class="co-card">
            <span class="co-card__k">今日成交（买 / 卖）</span>
            <strong class="co-card__v" data-testid="closeout-fills">
              <template v-if="closeout.verified">{{ closeout.buys }} / {{ closeout.sells }}</template>
              <template v-else>— / —</template>
            </strong>
            <span class="co-card__s" data-testid="closeout-amounts">
              <template v-if="closeout.verified">
                买 {{ amount(closeout.buyAmt) }} · 卖 {{ amount(closeout.sellAmt) }}
              </template>
              <template v-else>买 — · 卖 —</template>
            </span>
          </div>

          <div class="co-card">
            <span class="co-card__k">委托与拒单</span>
            <strong class="co-card__v" data-testid="closeout-orders">
              {{ closeout.verified ? closeout.orders : '—' }}
            </strong>
            <span class="co-card__s">
              被拒 {{ closeout.verified ? closeout.rejected : '—' }}
            </span>
          </div>

          <div class="co-card">
            <span class="co-card__k">信号执行率</span>
            <strong class="co-card__v" data-testid="closeout-signals">
              <template v-if="signalsVerified">{{ signalsExecuted }} / {{ signalsTotal }}</template>
              <template v-else>— / —</template>
            </strong>
            <span class="co-card__s" data-testid="closeout-missed">
              执行率 {{ signalExecRateText }} · 过期 {{ signalsVerified ? signalsExpired : '—' }} · 漏选 {{ candidatesVerified ? missedCount : '—' }}
            </span>
          </div>

          <div class="co-card">
            <span class="co-card__k">已实现 / 浮动盈亏</span>
            <strong class="co-card__v" :class="accountVerified ? pnlClass(realized) : ''" data-testid="closeout-pnl">
              {{ accountVerified ? signed(realized) : '—' }}
            </strong>
            <span class="co-card__s">
              浮动 {{ accountVerified ? signed(unrealized) : '—' }}
            </span>
          </div>
        </div>
      </div>
    </div>

    <!-- ══ Tab 3: 计划对账 & 异动变点（BOCPD P_cp + Fake-Breakout + DayPlan） ══ -->
    <div v-else class="ops-drawer__body" role="tabpanel" aria-label="计划对账与异动变点">
      <div class="ops-drawer__scroll plan-scroll">
        <!-- 微结构异动变点条（BOCPD P_cp & 假突破指纹） -->
        <div class="ms-panel">
          <div class="ms-panel__head">
            <span class="ms-panel__title">异动变点雷达 · {{ activeSymbol || '—' }}</span>
            <NtBadge
              v-if="microstructure?.found && microstructure.fakeBreakout.detected"
              tone="danger"
              dot
            >
              假突破警报
            </NtBadge>
            <NtBadge
              v-else-if="microstructure?.found && microstructure.degraded"
              tone="warn"
            >
              降级近似
            </NtBadge>
            <NtBadge v-else-if="offline || microstructureOffline" tone="warn">离线</NtBadge>
          </div>

          <div class="ms-grid mono">
            <div class="ms-cell">
              <span class="ms-cell__k">BOCPD P_cp</span>
              <strong
                class="ms-cell__v"
                :class="(microstructure?.bocpd.changePointProb ?? 0) >= 0.7 ? 'is-danger' : ''"
                data-testid="bocpd-prob"
              >
                {{ microstructure?.found && microstructure.bocpd.available ? fmtProb(microstructure.bocpd.changePointProb) : '—' }}
              </strong>
              <span class="ms-cell__s">
                游程 {{ microstructure?.found && microstructure.bocpd.mapRunLength != null ? `${microstructure.bocpd.mapRunLength} bar` : '—' }}
              </span>
            </div>

            <div class="ms-cell">
              <span class="ms-cell__k">EWMA-CUSUM Z</span>
              <strong
                class="ms-cell__v"
                :class="microstructure?.ewmaCusum.driftDetected ? 'is-warn' : ''"
              >
                {{ microstructure?.found && microstructure.ewmaCusum.available ? fmtNum(microstructure.ewmaCusum.zScore, 2) : '—' }}
              </strong>
              <span class="ms-cell__s">
                {{ microstructure?.found && microstructure.ewmaCusum.driftDetected ? `漂移 ${microstructure.ewmaCusum.direction}` : '稳态 / —' }}
              </span>
            </div>

            <div class="ms-cell">
              <span class="ms-cell__k">OFI / WOBI</span>
              <strong class="ms-cell__v">
                {{ microstructure?.found && microstructure.ofiWobi.available ? fmtNum(microstructure.ofiWobi.ofi, 2) : '—' }}
                /
                {{ microstructure?.found && microstructure.ofiWobi.available ? fmtNum(microstructure.ofiWobi.wobi, 2) : '—' }}
              </strong>
              <span class="ms-cell__s">
                Top5 OBI {{ microstructure?.found && microstructure.ofiWobi.top5Obi != null ? fmtNum(microstructure.ofiWobi.top5Obi, 2) : '—' }}
              </span>
            </div>

            <div class="ms-cell">
              <span class="ms-cell__k">VPIN 毒性分位</span>
              <strong
                class="ms-cell__v"
                :class="(microstructure?.vpin.percentileRank ?? 0) >= 0.9 ? 'is-danger' : ''"
              >
                {{ microstructure?.found && microstructure.vpin.available ? fmtProb(microstructure.vpin.percentileRank) : '—' }}
              </strong>
              <span class="ms-cell__s">
                撤成比 {{ microstructure?.found && microstructure.fakeBreakout.cancelToTradeRatio != null ? fmtNum(microstructure.fakeBreakout.cancelToTradeRatio, 2) : '—' }}
              </span>
            </div>
          </div>

          <div
            v-if="microstructure?.found && microstructure.fakeBreakout.detected"
            class="fb-alert"
            role="alert"
            data-testid="fake-breakout-alert"
          >
            <strong>假突破微结构指纹命中（置信 {{ fmtProb(microstructure.fakeBreakout.confidence) }}）：</strong>
            <span>{{ microstructure.fakeBreakout.reasons.join('；') || '新高伴随 Top-5 OBI 翻负与撤单飙升' }}</span>
          </div>
        </div>

        <!-- 日计划对账 + 盘中异动双栏 -->
        <div class="plan-split">
          <div class="plan-box">
            <div class="plan-box__head">
              <span>今日计划对账</span>
              <NtButton size="sm" variant="ghost" :loading="planLoading" @click="loadDayPlan(true)">刷新</NtButton>
            </div>
            <div v-if="offline || planOffline" class="plan-muted">
              计划对账离线 · 读数 <NtMissing label="—" />
            </div>
            <div v-else-if="planError" class="plan-muted">{{ planError }}</div>
            <template v-else-if="dayPlan?.found">
              <div class="plan-summary mono">
                <span>仓位上限 {{ dayPlan.positionCap > 0 ? ratioPct(dayPlan.positionCap, 0) : '—' }}</span>
                <span>计划内已买 {{ dayPlan.check.tradedPlanned }} / {{ dayPlan.check.planned }}</span>
              </div>
              <ul v-if="dayPlan.items.length" class="plan-list">
                <li v-for="it in dayPlan.items.slice(0, 5)" :key="it.symbol" class="plan-row">
                  <button type="button" class="plan-sym" @click="emit('pick-holding', it.symbol)">
                    <SymbolName :code="it.symbol" mode="inline" :clickable="false" />
                  </button>
                  <span class="plan-trig">{{ it.trigger || '—' }}</span>
                  <span v-if="planCheckMap.get(it.symbol)?.traded" class="is-accent mono">
                    已买 {{ planCheckMap.get(it.symbol)?.buyQty }}
                  </span>
                  <span v-else class="sub-dim">未买</span>
                </li>
              </ul>
              <p v-if="dayPlan.check.offPlan.length" class="plan-off mono">
                计划外买入：{{ dayPlan.check.offPlan.join('、') }}
              </p>
            </template>
            <div v-else class="plan-muted">今日尚未录入交易计划</div>
          </div>

          <div class="plan-box">
            <div class="plan-box__head">
              <span>盘中异动流</span>
              <span class="mono sub-dim">{{ alertsReady && !offline ? alerts.length : '—' }}</span>
            </div>
            <div v-if="offline || !alertsReady" class="plan-muted">
              异动流离线 · 读数 <NtMissing label="—" />
            </div>
            <ul v-else-if="alerts.length" class="plan-list">
              <li v-for="a in alerts.slice(0, 6)" :key="`${a.symbol}-${a.kind}-${a.time}`" class="plan-row">
                <span class="mono sub-dim">{{ clock(a.time) || '—' }}</span>
                <button type="button" class="plan-sym" @click="emit('pick-holding', a.symbol)">
                  <SymbolName :code="a.symbol" mode="inline" :clickable="false" />
                </button>
                <NtBadge :tone="ALERT_LABEL[a.kind]?.tone ?? 'neutral'">
                  {{ ALERT_LABEL[a.kind]?.text ?? a.kind }}
                </NtBadge>
              </li>
            </ul>
            <div v-else class="plan-muted">暂无盘中急拉/封板/炸板记录</div>
          </div>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.ops-drawer {
  min-height: 0;
  height: 100%;
  background: var(--nt-bg-1);
}

.ops-drawer__head {
  padding: 0 10px;
}

.ops-drawer__tabs {
  display: inline-flex;
  align-items: stretch;
  gap: 4px;
  height: 100%;
  min-width: 0;
}

.ops-tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 5px;
  padding: 0 8px;
  border: 0;
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
}

.ops-tab:hover {
  color: var(--nt-text-1);
}

.ops-tab.is-active {
  color: var(--nt-text-0);
  font-weight: 600;
}

.ops-tab.is-active::after {
  content: '';
  position: absolute;
  left: 6px;
  right: 6px;
  bottom: 0;
  height: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.ops-tab:focus-visible,
.seg-btn:focus-visible,
.ops-link:focus-visible,
.diag-close:focus-visible,
.plan-sym:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.ops-tab__cnt {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.ops-tab__alert {
  width: 6px;
  height: 6px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-danger);
}

.ops-drawer__body {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
  background: var(--nt-data-bg);
}

.ledger-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 5px 10px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
  flex-shrink: 0;
}

.ledger-seg {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  border: 1px solid var(--nt-border-0);
}

.seg-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 20px;
  padding: 0 7px;
  border: 0;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.seg-btn em {
  font-style: normal;
  color: var(--nt-text-2);
}

.seg-btn.is-on {
  background: var(--nt-bg-2);
  color: var(--nt-text-0);
  font-weight: 600;
}

.ops-link {
  border: 0;
  background: transparent;
  color: var(--nt-accent);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.ops-link:hover {
  text-decoration: underline;
}

/* ── 30s 急跌三路定性结果卡 ── */
.diag-card {
  margin: 6px 10px 0;
  padding: 7px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  border-left: 2px solid var(--nt-accent);
  background: var(--nt-data-inset);
  display: flex;
  flex-direction: column;
  gap: 4px;
  flex-shrink: 0;
}

.diag-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.diag-card__left,
.diag-card__right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.diag-card__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.diag-tier {
  padding: 1px 5px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
}

.diag-close {
  width: 20px;
  height: 20px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  cursor: pointer;
}

.diag-card__reason {
  margin: 0;
  font-size: var(--nt-fs-caption);
  line-height: 1.4;
  color: var(--nt-text-1);
}

.diag-missing {
  color: var(--nt-warn);
}

.ops-drawer__scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 8px 10px;
}

.ops-empty {
  margin: 0;
  border: 0;
  border-top: 1px solid var(--nt-border-0);
  border-bottom: 1px solid var(--nt-border-0);
  border-left: 2px solid var(--nt-warn);
  border-radius: 0;
  padding: 10px 12px;
}

.ops-blank {
  padding: 18px 8px;
  text-align: center;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* ── 紧凑持仓/委托/成交表 ── */
.ops-tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.ops-tbl th,
.ops-tbl td {
  padding: 5px 6px;
  border-bottom: 1px solid var(--nt-border-0);
  text-align: left;
  white-space: nowrap;
}

.ops-tbl thead th {
  position: sticky;
  top: 0;
  background: var(--nt-th-bg);
  color: var(--nt-text-3);
  font-weight: 500;
  font-size: var(--nt-fs-micro);
  z-index: 2;
}

.ops-tbl tbody tr {
  cursor: pointer;
}

.ops-tbl tbody tr:hover {
  background: var(--nt-row-hover);
}

.ops-tbl tbody tr.is-stop-hit {
  box-shadow: inset 2px 0 0 var(--nt-danger);
}

.ops-tbl .r {
  text-align: right;
}

.cell-sym {
  display: inline-flex;
  align-items: center;
  gap: 5px;
}

.stop-tag {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.sub-dim {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

/* ── Tab 2: 收盘清点 ── */
.closeout-warn {
  display: flex;
  align-items: center;
  gap: 8px;
  margin-bottom: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  border-left: 2px solid var(--nt-warn);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.closeout-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
}

.co-card {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.co-card__k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.co-card__v {
  font-size: var(--nt-fs-num-lg);
  font-weight: 600;
  color: var(--nt-text-0);
}

.co-card__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

/* ── Tab 3: 异动变点 & 计划对账 ── */
.plan-scroll {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.ms-panel {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  padding: 7px 9px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.ms-panel__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.ms-panel__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.ms-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 6px;
}

.ms-cell {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-1);
  border: 1px solid var(--nt-border-0);
}

.ms-cell__k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ms-cell__v {
  font-size: var(--nt-fs-body);
  font-weight: 700;
  color: var(--nt-text-1);
}

.ms-cell__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.fb-alert {
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border-left: 3px solid var(--nt-danger);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.plan-split {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

.plan-box {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  padding: 7px 9px;
  display: flex;
  flex-direction: column;
  gap: 6px;
  min-width: 0;
}

.plan-box__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
}

.plan-summary {
  display: flex;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.plan-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.plan-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  padding: 3px 0;
  border-top: 1px solid var(--nt-border-0);
}

.plan-row:first-child {
  border-top: 0;
}

.plan-sym {
  border: 0;
  padding: 0;
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.plan-sym:hover {
  color: var(--nt-accent);
}

.plan-trig {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-2);
}

.plan-off {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
}

.plan-muted {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.up,
.is-up {
  color: var(--nt-up);
}

.down,
.is-down {
  color: var(--nt-down);
}

.is-warn {
  color: var(--nt-warn);
}

.is-danger {
  color: var(--nt-danger);
}

.is-accent {
  color: var(--nt-accent);
}
</style>
