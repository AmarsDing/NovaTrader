<script setup lang="ts">
/**
 * 五档盘口（买卖各五档，带右锚定挂单量柱 + 委比/委差平衡条 + 己方挂单徽标一键撤单）。
 * A 股机构色语义：
 * - 档位价格相对昨收 preClose 着色（> preClose 为 --nt-up，< preClose 为 --nt-down，== preClose 或缺昨收中性）；
 * - 横向深度柱与底部委比平衡条口径一致：买盘 --nt-up（红）、卖盘 --nt-down（绿）；
 * - 支持 marginal（单档量）/ cumulative（累计深度）与 sharedScale（双侧同尺度对比）；
 * - 精度支持：通过 pricePrecision(symbol) 自动兼容 ETF / LOF / 可转债 / REITs 三位小数（0.001 tick）。
 * 兜底（P2-3）：双边都无档且给了最近价时，用「最近价 ± tick、封顶涨/跌停」
 * 生成占位阶梯并标「合成·待数据」；只画价格不伪造挂单量，量柱不渲染，委比/委差显 NtMissing。
 */
import { computed } from 'vue'
import NtMissing from '@/ui/NtMissing.vue'
import { canCancelOrder, price, pricePrecision } from '@/utils/format'
import { buildSyntheticDepth, type SynthDepth } from './depth-synth'

export interface DepthLevel {
  price: number | null
  volume: number | null
}

export interface DepthActiveOrder {
  id: string
  side: 'buy' | 'sell'
  price: number
  /** 委托或未成数量（可选）。 */
  qty?: number | null
  /** 可选订单状态；若提供则仅保留未终态可撤单。 */
  status?: string
}

export type DepthBarMode = 'marginal' | 'cumulative'

const props = withDefaults(
  defineProps<{
    asks?: DepthLevel[]
    bids?: DepthLevel[]
    /** 无档兜底锚点：最近价。缺失/非正 → 不合成，走纯空态。 */
    lastPrice?: number | null
    /** 推断涨跌幅档与小数精度（ETF/可转债自动 3 位小数）；空串按主板 10% / 2 位。 */
    symbol?: string
    /** 昨收；决定价格涨跌着色与合成档涨/跌停封顶。 */
    preClose?: number | null
    /** 最小报价，未传时按 pricePrecision(symbol) 自动选 0.01 / 0.001。 */
    tick?: number
    /** B3：卖5..卖1/买1..买5 档位侧标（真实盘面阅读锚）。默认 off 保走查定格零变化。 */
    sideLabels?: boolean
    /** 点击五档盘口行快速取价（盘口点价下单）；默认 off 保 golden 定格零变化。 */
    pickable?: boolean
    /** 当前标的己方在途挂单：在对应价位行内渲染紧凑徽标，支持一键撤单。 */
    activeOrders?: DepthActiveOrder[]
    /** 深度柱模式：marginal（单档挂单量，默认）或 cumulative（自一档向外累计深度）。 */
    depthMode?: DepthBarMode
    /** 买卖双侧深度柱是否共用同一最大量尺度（默认 false 各自独立归一化）。 */
    sharedScale?: boolean
    /** 紧凑行高模式（适配 CommandDeck 900px 执行舱首屏零裁剪；默认 false 保 golden 定格零变化）。 */
    compact?: boolean
  }>(),
  {
    asks: () => [],
    bids: () => [],
    lastPrice: null,
    symbol: '',
    preClose: null,
    tick: undefined,
    sideLabels: false,
    pickable: false,
    activeOrders: () => [],
    depthMode: 'marginal',
    sharedScale: false,
    compact: false,
  },
)

const emit = defineEmits<{
  (e: 'pick-price', price: number, side: 'buy' | 'sell'): void
  (e: 'cancel-order', order: DepthActiveOrder): void
}>()

const LADDER_LEVELS = 5

const digits = computed(() => pricePrecision(props.symbol))

function onRowClick(level: DepthLevel, bookSide: 'ask' | 'bid') {
  if (!props.pickable || synthetic.value || level.price == null || level.price <= 0) return
  // 点卖盘通常为扫单买入，点买盘通常为砸盘卖出
  emit('pick-price', level.price, bookSide === 'ask' ? 'buy' : 'sell')
}

function onCancelOrder(order: DepthActiveOrder) {
  emit('cancel-order', order)
}

/** 任何一侧已有真实档位就不合成——不混真/合，免得半真半假误读。 */
const synth = computed<SynthDepth | null>(() => {
  if (props.asks.length || props.bids.length) return null
  return buildSyntheticDepth(props.lastPrice, {
    symbol: props.symbol,
    preClose: props.preClose,
    tick: props.tick,
  })
})
const synthetic = computed(() => synth.value !== null)
const viewAsks = computed<DepthLevel[]>(() => synth.value?.asks ?? props.asks)
const viewBids = computed<DepthLevel[]>(() => synth.value?.bids ?? props.bids)

/** 卖盘由高到低（卖5→卖1）预排，避免模板内重复拷贝翻转。 */
const displayAsks = computed<DepthLevel[]>(() => [...viewAsks.value].reverse())

/** 双边无实档且无法合成（离线/未取到）判定：保留固定十档骨架，绝不塌缩为一条缝。 */
const isEmptyOffline = computed(() => !synthetic.value && viewAsks.value.length === 0 && viewBids.value.length === 0)

/** 占位行始终在离线或开启侧标时展示 卖5..卖1 / 买1..买5，维持机构五档阶梯几何。 */
const showSlotLabels = computed(() => props.sideLabels || isEmptyOffline.value)

/** 卖侧顶部缺档占位编号（如仅有 2 档卖盘时补 卖5/卖4/卖3）。 */
const missingAskSlots = computed<number[]>(() => {
  const missing = Math.max(0, LADDER_LEVELS - displayAsks.value.length)
  return Array.from({ length: missing }, (_, idx) => LADDER_LEVELS - idx)
})

/** 买侧底部缺档占位编号（如仅有 2 档买盘时补 买3/买4/买5）。 */
const missingBidSlots = computed<number[]>(() => {
  const missing = Math.max(0, LADDER_LEVELS - viewBids.value.length)
  return Array.from({ length: missing }, (_, idx) => viewBids.value.length + idx + 1)
})

/** 实盘态中间分隔行买卖一档价差（含百分比，没取到不显示 0）。 */
const midSpreadText = computed<string | null>(() => {
  if (synthetic.value || isEmptyOffline.value) return null
  const ask1 = viewAsks.value[0]?.price
  const bid1 = viewBids.value[0]?.price
  if (
    typeof ask1 === 'number' &&
    Number.isFinite(ask1) &&
    ask1 > 0 &&
    typeof bid1 === 'number' &&
    Number.isFinite(bid1) &&
    bid1 > 0
  ) {
    const spread = Math.max(0, ask1 - bid1)
    const mid = (ask1 + bid1) / 2
    const pct = mid > 0 ? (spread / mid) * 100 : null
    const pctPart = pct != null ? ` · ${pct.toFixed(2)}%` : ''
    return `价差 ${spread.toFixed(digits.value)}${pctPart}`
  }
  return null
})

const hasLastAnchor = computed(() => typeof props.lastPrice === 'number' && Number.isFinite(props.lastPrice) && props.lastPrice > 0)

/** 按相对昨收 preClose 给价位着色（> preClose 红涨，< preClose 绿跌，== 或缺昨收中性）。 */
function priceTone(px: number | null): 'up' | 'down' | '' {
  if (px == null || !Number.isFinite(px)) return ''
  const ref = props.preClose
  if (ref == null || !Number.isFinite(ref) || ref <= 0) return ''
  const eps = 1e-9
  if (px > ref + eps) return 'up'
  if (px < ref - eps) return 'down'
  return ''
}

const lastTone = computed<'up' | 'down' | ''>(() => priceTone(props.lastPrice))

/* ---------- 深度柱量值：支持单档 marginal / 累计 cumulative 与双侧同尺度 sharedScale ---------- */

const askBarVolumes = computed<(number | null)[]>(() => {
  if (props.depthMode === 'cumulative') {
    let running = 0
    const asc = viewAsks.value.map((level) => {
      if (level.volume == null || !Number.isFinite(level.volume) || level.volume < 0) return null
      running += level.volume
      return running
    })
    return asc.reverse()
  }
  return displayAsks.value.map((level) => level.volume)
})

const bidBarVolumes = computed<(number | null)[]>(() => {
  if (props.depthMode === 'cumulative') {
    let running = 0
    return viewBids.value.map((level) => {
      if (level.volume == null || !Number.isFinite(level.volume) || level.volume < 0) return null
      running += level.volume
      return running
    })
  }
  return viewBids.value.map((level) => level.volume)
})

const maxAskVol = computed(() => {
  let max = 1
  for (const vol of askBarVolumes.value) {
    if (vol != null && vol > max) max = vol
  }
  return max
})

const maxBidVol = computed(() => {
  let max = 1
  for (const vol of bidBarVolumes.value) {
    if (vol != null && vol > max) max = vol
  }
  return max
})

const askScaleMax = computed(() => (props.sharedScale ? Math.max(maxAskVol.value, maxBidVol.value) : maxAskVol.value))
const bidScaleMax = computed(() => (props.sharedScale ? Math.max(maxAskVol.value, maxBidVol.value) : maxBidVol.value))

function barWidth(volume: number | null, maxVol: number): number {
  if (volume == null || volume <= 0 || maxVol <= 0) return 0
  return Math.min(100, Math.round((volume / maxVol) * 100))
}

/** 价位格式走 pricePrecision(symbol)（普通股 2 位，ETF/可转债 3 位）；空值显 '—'。 */
function priceOf(level: DepthLevel): string {
  return level.price == null ? '—' : price(level.price, props.symbol)
}

/** 挂单手数紧凑格式：10 万手以上缩略为万/亿，避免宽数字挤爆网格列；空值显 '—'。 */
function formatVol(value: number | null | undefined): string {
  if (value == null || !Number.isFinite(value)) return '—'
  const abs = Math.abs(value)
  if (abs >= 1e8) return `${(value / 1e8).toFixed(2)}亿`
  if (abs >= 1e5) return `${(value / 1e4).toFixed(1)}万`
  return String(Math.round(value))
}

function priceKey(value: number): string {
  return value.toFixed(digits.value)
}

/* ---------- 委比 / 委差预计算（没取到 ≠ 0） ---------- */

interface OrderBalance {
  ratio: number
  diff: number
  bidSum: number
  askSum: number
  bidPct: number
  askPct: number
}

const orderBalance = computed<OrderBalance | null>(() => {
  if (synthetic.value) return null
  let bidSum = 0
  let askSum = 0
  let hasRealVol = false
  for (const l of viewBids.value) {
    if (typeof l.volume === 'number' && Number.isFinite(l.volume) && l.volume >= 0) {
      bidSum += l.volume
      hasRealVol = true
    }
  }
  for (const l of viewAsks.value) {
    if (typeof l.volume === 'number' && Number.isFinite(l.volume) && l.volume >= 0) {
      askSum += l.volume
      hasRealVol = true
    }
  }
  const total = bidSum + askSum
  if (!hasRealVol || total <= 0) return null
  const diff = bidSum - askSum
  const ratio = diff / total
  const bidPct = Math.round((bidSum / total) * 1000) / 10
  return {
    ratio,
    diff,
    bidSum,
    askSum,
    bidPct,
    askPct: Math.max(0, Math.round((100 - bidPct) * 10) / 10),
  }
})

const ratioText = computed(() => {
  const b = orderBalance.value
  if (!b) return ''
  const pct = (b.ratio * 100).toFixed(2)
  return b.ratio > 0 ? `+${pct}%` : `${pct}%`
})

const diffText = computed(() => {
  const b = orderBalance.value
  if (!b) return ''
  const abs = Math.abs(b.diff)
  const sign = b.diff > 0 ? '+' : b.diff < 0 ? '-' : ''
  if (abs >= 1e4) return `${sign}${(abs / 1e4).toFixed(2)}万`
  return `${sign}${Math.round(abs)}`
})

const balanceTone = computed<'up' | 'down' | ''>(() => {
  const b = orderBalance.value
  if (!b || b.diff === 0) return ''
  return b.diff > 0 ? 'up' : 'down'
})

/* ---------- 己方挂单按价位索引（O(1) 行匹配） ---------- */

const activeOrderIndex = computed(() => {
  const asksMap = new Map<string, DepthActiveOrder[]>()
  const bidsMap = new Map<string, DepthActiveOrder[]>()
  if (synthetic.value || !props.activeOrders.length) return { asksMap, bidsMap }

  for (const order of props.activeOrders) {
    if (!Number.isFinite(order.price) || order.price <= 0) continue
    if (order.status && !canCancelOrder(order.status)) continue
    const key = priceKey(order.price)
    const bucket = order.side === 'sell' ? asksMap : bidsMap
    const list = bucket.get(key)
    if (list) list.push(order)
    else bucket.set(key, [order])
  }
  return { asksMap, bidsMap }
})

function ordersAt(level: DepthLevel, bookSide: 'ask' | 'bid'): DepthActiveOrder[] {
  if (synthetic.value || level.price == null || !Number.isFinite(level.price)) return []
  const map = bookSide === 'ask' ? activeOrderIndex.value.asksMap : activeOrderIndex.value.bidsMap
  return map.get(priceKey(level.price)) ?? []
}

function orderBadgeLabel(order: DepthActiveOrder): string {
  if (typeof order.qty === 'number' && Number.isFinite(order.qty) && order.qty > 0) {
    return `己 ${Math.round(order.qty)}`
  }
  return '己挂'
}
</script>

<template>
  <div class="nt-depth" :class="{ 'is-offline': isEmptyOffline, 'nt-depth--compact': compact }">
    <div class="nt-depth__side nt-depth__side--ask">
      <div
        v-for="rank in missingAskSlots"
        :key="`as${rank}`"
        class="nt-depth__slot nt-depth__slot--ask"
        :class="{ 'is-labeled': showSlotLabels }"
        aria-hidden="true"
      >
        <span v-if="showSlotLabels" class="nt-depth__side-tag">卖{{ rank }}</span>
        <span class="nt-depth__slot-price">—</span>
        <span class="nt-depth__slot-gap" />
        <span class="nt-depth__slot-vol">—</span>
      </div>
      <div
        v-for="(level, index) in displayAsks"
        :key="`a${index}`"
        class="nt-depth__row"
        :class="{
          'is-labeled': sideLabels,
          'nt-depth__row--syn': synthetic,
          'nt-depth__row--pick': pickable && !synthetic && level.price != null,
          'nt-depth__row--has-order': ordersAt(level, 'ask').length > 0,
        }"
        :role="pickable && !synthetic && level.price != null ? 'button' : undefined"
        :tabindex="pickable && !synthetic && level.price != null ? 0 : undefined"
        :title="pickable && !synthetic && level.price != null ? `点击以卖价 ${priceOf(level)} 预填买单` : undefined"
        @click="onRowClick(level, 'ask')"
        @keydown.enter.prevent="onRowClick(level, 'ask')"
        @keydown.space.prevent="onRowClick(level, 'ask')"
      >
        <span
          v-if="!synthetic"
          class="nt-depth__bar nt-depth__bar--ask"
          :style="{ width: `${barWidth(askBarVolumes[index] ?? null, askScaleMax)}%` }"
        />
        <span v-if="sideLabels" class="nt-depth__side-tag">卖{{ displayAsks.length - index }}</span>
        <span class="nt-depth__price" :class="priceTone(level.price)">{{ priceOf(level) }}</span>
        <span class="nt-depth__orders">
          <button
            v-for="ord in ordersAt(level, 'ask')"
            :key="ord.id"
            type="button"
            class="nt-depth__order-badge"
            :aria-label="`撤单 卖出 ${priceOf(level)}`"
            title="点击一键撤单"
            @click.stop="onCancelOrder(ord)"
            @keydown.enter.stop.prevent="onCancelOrder(ord)"
            @keydown.space.stop.prevent="onCancelOrder(ord)"
          >
            <span>{{ orderBadgeLabel(ord) }}</span>
            <span class="nt-depth__order-x" aria-hidden="true">×</span>
          </button>
        </span>
        <span class="nt-depth__vol" :title="level.volume != null ? `${Math.round(level.volume)} 手` : undefined">
          {{ formatVol(level.volume) }}
        </span>
      </div>
    </div>

    <div class="nt-depth__divider" :class="{ 'is-offline': isEmptyOffline }">
      <div class="nt-depth__mid">
        <template v-if="synthetic">
          <b class="nt-depth__last" :class="lastTone">{{ price(lastPrice, symbol) }}</b>
          <!-- 文案/tone 唯一出处=状态册 depth.synth（B3 走查收编；一字对齐防漂移）。 -->
          <span class="nt-depth__tag" title="行情源未供五档：按最近价±最小报价占位，不代实档">合成·待数据</span>
        </template>
        <template v-else-if="!isEmptyOffline && (midSpreadText || hasLastAnchor)">
          <b v-if="hasLastAnchor" class="nt-depth__last" :class="lastTone">{{ price(lastPrice, symbol) }}</b>
          <span v-if="midSpreadText" class="nt-depth__spread">{{ midSpreadText }}</span>
        </template>
        <template v-else>—</template>
      </div>
      <span v-if="isEmptyOffline" class="nt-depth__offline-pill" title="当前无实时 L1/L5 盘口数据">无实时盘口</span>
    </div>

    <div class="nt-depth__side nt-depth__side--bid">
      <div
        v-for="(level, index) in viewBids"
        :key="`b${index}`"
        class="nt-depth__row"
        :class="{
          'is-labeled': sideLabels,
          'nt-depth__row--syn': synthetic,
          'nt-depth__row--pick': pickable && !synthetic && level.price != null,
          'nt-depth__row--has-order': ordersAt(level, 'bid').length > 0,
        }"
        :role="pickable && !synthetic && level.price != null ? 'button' : undefined"
        :tabindex="pickable && !synthetic && level.price != null ? 0 : undefined"
        :title="pickable && !synthetic && level.price != null ? `点击以买价 ${priceOf(level)} 预填卖单` : undefined"
        @click="onRowClick(level, 'bid')"
        @keydown.enter.prevent="onRowClick(level, 'bid')"
        @keydown.space.prevent="onRowClick(level, 'bid')"
      >
        <span
          v-if="!synthetic"
          class="nt-depth__bar nt-depth__bar--bid"
          :style="{ width: `${barWidth(bidBarVolumes[index] ?? null, bidScaleMax)}%` }"
        />
        <span v-if="sideLabels" class="nt-depth__side-tag">买{{ index + 1 }}</span>
        <span class="nt-depth__price" :class="priceTone(level.price)">{{ priceOf(level) }}</span>
        <span class="nt-depth__orders">
          <button
            v-for="ord in ordersAt(level, 'bid')"
            :key="ord.id"
            type="button"
            class="nt-depth__order-badge"
            :aria-label="`撤单 买入 ${priceOf(level)}`"
            title="点击一键撤单"
            @click.stop="onCancelOrder(ord)"
            @keydown.enter.stop.prevent="onCancelOrder(ord)"
            @keydown.space.stop.prevent="onCancelOrder(ord)"
          >
            <span>{{ orderBadgeLabel(ord) }}</span>
            <span class="nt-depth__order-x" aria-hidden="true">×</span>
          </button>
        </span>
        <span class="nt-depth__vol" :title="level.volume != null ? `${Math.round(level.volume)} 手` : undefined">
          {{ formatVol(level.volume) }}
        </span>
      </div>
      <div
        v-for="rank in missingBidSlots"
        :key="`bs${rank}`"
        class="nt-depth__slot nt-depth__slot--bid"
        :class="{ 'is-labeled': showSlotLabels }"
        aria-hidden="true"
      >
        <span v-if="showSlotLabels" class="nt-depth__side-tag">买{{ rank }}</span>
        <span class="nt-depth__slot-price">—</span>
        <span class="nt-depth__slot-gap" />
        <span class="nt-depth__slot-vol">—</span>
      </div>
    </div>

    <div class="nt-depth__balance" aria-label="委比委差">
      <div class="nt-depth__balance-nums">
        <span class="nt-depth__metric">
          <span class="nt-depth__metric-label">委比</span>
          <span v-if="orderBalance" class="nt-depth__metric-val" :class="balanceTone">{{ ratioText }}</span>
          <NtMissing v-else label="—" :reason="synthetic ? '合成盘口' : ''" />
        </span>
        <span class="nt-depth__metric">
          <span class="nt-depth__metric-label">委差</span>
          <span v-if="orderBalance" class="nt-depth__metric-val" :class="balanceTone">{{ diffText }}</span>
          <NtMissing v-else label="—" />
        </span>
      </div>
      <div class="nt-depth__balance-track" aria-hidden="true">
        <template v-if="orderBalance">
          <span class="nt-depth__balance-bid" :style="{ width: `${orderBalance.bidPct}%` }" />
          <span class="nt-depth__balance-ask" :style="{ width: `${orderBalance.askPct}%` }" />
        </template>
      </div>
      <div v-if="orderBalance" class="nt-depth__totals">
        <span class="nt-depth__total-bid">买五 {{ formatVol(orderBalance.bidSum) }}</span>
        <span class="nt-depth__total-ask">卖五 {{ formatVol(orderBalance.askSum) }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.nt-depth {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: 2px;
  min-height: 196px;
  font-size: var(--nt-fs-caption);
  font-family: var(--nt-font-mono);
  /* R-UI-41 成对纪律（B3 走查销号）：等宽字体声明必配等宽数字，价量列纵向对齐不因字体回退漂移。 */
  font-variant-numeric: tabular-nums;
}

.nt-depth__side {
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.nt-depth__row,
.nt-depth__slot {
  position: relative;
  display: grid;
  grid-template-columns: minmax(52px, auto) 1fr minmax(48px, auto);
  align-items: center;
  column-gap: 6px;
  min-height: 18px;
  line-height: 18px;
  padding: 1px 8px;
}

.nt-depth__row.is-labeled,
.nt-depth__slot.is-labeled {
  grid-template-columns: 2.8em minmax(52px, auto) 1fr minmax(48px, auto);
}

.nt-depth__slot {
  color: var(--nt-text-3);
  user-select: none;
}

.nt-depth__slot-price {
  font-weight: 500;
  color: var(--nt-text-3);
  opacity: 0.48;
}

.nt-depth__slot-gap {
  min-width: 0;
}

.nt-depth__slot-vol {
  color: var(--nt-text-3);
  opacity: 0.4;
  text-align: right;
  justify-self: end;
}

.nt-depth__row--pick {
  cursor: pointer;
}

.nt-depth__row--pick:hover,
.nt-depth__row--pick:focus-visible {
  background: var(--nt-accent-soft);
  outline: 1px solid var(--nt-accent);
  outline-offset: -1px;
}

/* 右锚定横向深度柱：卖盘 --nt-down（绿），买盘 --nt-up（红），与底部委比条完全同色系 */
.nt-depth__bar {
  position: absolute;
  inset: 0 0 0 auto;
  background: color-mix(in srgb, var(--nt-down) 11%, transparent);
  border-left: 1px solid color-mix(in srgb, var(--nt-down) 26%, transparent);
  pointer-events: none;
}

.nt-depth__bar--bid {
  background: color-mix(in srgb, var(--nt-up) 11%, transparent);
  border-left: 1px solid color-mix(in srgb, var(--nt-up) 26%, transparent);
}

.nt-depth__price {
  position: relative;
  z-index: 1;
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.nt-depth__price.up {
  color: var(--nt-up);
}

.nt-depth__price.down {
  color: var(--nt-down);
}

/* 合成档降价不降准：保留相对昨收涨跌语义，用透明度标明是占位。 */
.nt-depth__row--syn .nt-depth__price {
  opacity: 0.55;
}

.nt-depth__orders {
  position: relative;
  z-index: 1;
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
  min-width: 0;
  overflow: hidden;
}

.nt-depth__order-badge {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 16px;
  padding: 0 5px;
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  font-variant-numeric: tabular-nums;
  line-height: 1;
  color: var(--nt-accent);
  background: var(--nt-accent-soft);
  border: 1px solid var(--nt-accent-border);
  border-radius: var(--nt-radius-s);
  cursor: pointer;
  white-space: nowrap;
  transition:
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    background-color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-depth__order-badge:hover {
  color: var(--nt-danger);
  background: var(--nt-danger-soft);
  border-color: var(--nt-danger);
}

.nt-depth__order-badge:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.nt-depth__order-x {
  font-weight: 600;
  opacity: 0.8;
}

.nt-depth__vol {
  position: relative;
  z-index: 1;
  color: var(--nt-text-2);
  text-align: right;
  justify-self: end;
  white-space: nowrap;
}

/* B3 档位侧标：固定网格首列 2.8em 对齐 */
.nt-depth__side-tag {
  position: relative;
  z-index: 1;
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.nt-depth__slot .nt-depth__side-tag {
  opacity: 0.72;
}

.nt-depth__divider {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  min-height: 22px;
  padding: 2px 8px;
  margin: 2px 0;
  border-top: 1px solid var(--nt-border-0);
  border-bottom: 1px solid var(--nt-border-0);
  background: color-mix(in srgb, var(--nt-bg-2) 55%, transparent);
}

.nt-depth__divider.is-offline {
  justify-content: space-between;
}

.nt-depth__mid {
  display: inline-flex;
  align-items: baseline;
  justify-content: center;
  gap: 8px;
  text-align: center;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  line-height: 16px;
}

.nt-depth__last {
  color: var(--nt-text-0);
  font-size: var(--nt-fs-caption);
  font-weight: 600;
}

.nt-depth__last.up {
  color: var(--nt-up);
}

.nt-depth__last.down {
  color: var(--nt-down);
}

.nt-depth__spread {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
}

/* 占位口径用警示色标注，一眼可辨非真实五档；与册 depth.synth tone=warn 对齐。 */
.nt-depth__tag {
  color: var(--nt-warn);
  font-family: var(--nt-font-sans);
}

.nt-depth__offline-pill {
  display: inline-flex;
  align-items: center;
  height: 16px;
  padding: 0 6px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-3);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  line-height: 1;
  white-space: nowrap;
}

.nt-depth__balance {
  display: flex;
  flex-direction: column;
  gap: 4px;
  margin-top: 4px;
  padding: 4px 8px 2px;
  border-top: 1px solid var(--nt-border-0);
}

.nt-depth__balance-nums {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
}

.nt-depth__metric {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  white-space: nowrap;
}

.nt-depth__metric-label {
  font-family: var(--nt-font-sans);
  color: var(--nt-text-3);
}

.nt-depth__metric-val {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 600;
  color: var(--nt-text-1);
}

.nt-depth__metric-val.up {
  color: var(--nt-up);
}

.nt-depth__metric-val.down {
  color: var(--nt-down);
}

.nt-depth__balance-track {
  display: flex;
  width: 100%;
  height: 4px;
  overflow: hidden;
  background: var(--nt-border-1);
  border-radius: var(--nt-radius-pill);
}

.nt-depth__balance-bid {
  height: 100%;
  background: var(--nt-up);
  transition: width var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-depth__balance-ask {
  height: 100%;
  background: var(--nt-down);
  transition: width var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.nt-depth__totals {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  line-height: 14px;
}

.nt-depth__total-bid {
  color: var(--nt-up);
}

.nt-depth__total-ask {
  color: var(--nt-down);
}

/* 紧凑行高模式（CommandDeck 1440×900 执行舱首屏零裁剪）：固定 19px 档位行 + 紧致价差/委比带 */
.nt-depth--compact {
  min-height: 0;
  gap: 1px;
}

.nt-depth--compact .nt-depth__side {
  gap: 0;
}

.nt-depth--compact .nt-depth__row,
.nt-depth--compact .nt-depth__slot {
  box-sizing: border-box;
  height: 19px;
  min-height: 19px;
  line-height: 1;
  padding: 0 6px;
}

.nt-depth--compact .nt-depth__order-badge {
  height: 15px;
  padding: 0 4px;
}

.nt-depth--compact .nt-depth__divider {
  min-height: 18px;
  padding: 1px 6px;
  margin: 1px 0;
}

.nt-depth--compact .nt-depth__mid {
  line-height: 14px;
}

.nt-depth--compact .nt-depth__balance {
  margin-top: 2px;
  padding: 3px 6px 1px;
  gap: 2px;
}

.nt-depth--compact .nt-depth__totals {
  line-height: 12px;
}
</style>
