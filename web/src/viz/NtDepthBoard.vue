<script setup lang="ts">
/**
 * 五档盘口（买卖各五档，带挂单量柱）。
 * 红涨绿跌：卖盘红、买盘绿。
 * 兜底（P2-3）：双边都无档且给了最近价时，用「最近价 ± tick、封顶涨/跌停」
 * 生成占位阶梯并标「合成·待数据」；只画价格不伪造挂单量，量柱此时不渲染。
 */
import { computed } from 'vue'
import { price } from '@/utils/format'
import { buildSyntheticDepth, type SynthDepth } from './depth-synth'

export interface DepthLevel {
  price: number | null
  volume: number | null
}

const props = withDefaults(
  defineProps<{
    asks?: DepthLevel[]
    bids?: DepthLevel[]
    /** 无档兜底锚点：最近价。缺失/非正 → 不合成，走纯空态。 */
    lastPrice?: number | null
    /** 推断涨跌幅档（板块规则）；空串按主板 10% 档。 */
    symbol?: string
    /** 昨收；缺失时合成档不做涨/跌停封顶。 */
    preClose?: number | null
    /** 最小报价，默认 0.01 元。 */
    tick?: number
    /** B3：卖5..卖1/买1..买5 档位侧标（真实盘面阅读锚）。默认 off——走查页 fixture 不携带，
     *  定格帧 DOM 零变化（golden 纪律）；业务接入点（行情侧栏）显式开启。 */
    sideLabels?: boolean
    /** 点击五档盘口行快速取价（盘口点价下单）；默认 off 保 golden 定格零变化。 */
    pickable?: boolean
  }>(),
  { asks: () => [], bids: () => [], lastPrice: null, symbol: '', preClose: null, tick: 0.01, sideLabels: false, pickable: false },
)

const emit = defineEmits<{
  (e: 'pick-price', price: number, side: 'buy' | 'sell'): void
}>()

function onRowClick(level: DepthLevel, bookSide: 'ask' | 'bid') {
  if (!props.pickable || synthetic.value || level.price == null || level.price <= 0) return
  // 点卖盘通常为扫单买入，点买盘通常为砸盘卖出
  emit('pick-price', level.price, bookSide === 'ask' ? 'buy' : 'sell')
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

/** 价一律走展示层格式（两位小数）；空值显示 '—'。 */
function priceOf(level: DepthLevel): string {
  return level.price == null ? '—' : price(level.price)
}

function widthOf(levels: DepthLevel[], index: number): number {
  const max = Math.max(1, ...levels.map((l) => l.volume ?? 0))
  const v = levels[index]?.volume ?? 0
  return Math.round((v / max) * 100)
}
</script>

<template>
  <div class="nt-depth">
    <div class="nt-depth__side nt-depth__side--ask">
      <div
        v-for="(level, index) in [...viewAsks].reverse()"
        :key="`a${index}`"
        class="nt-depth__row"
        :class="{ 'nt-depth__row--syn': synthetic, 'nt-depth__row--pick': pickable && !synthetic && level.price != null }"
        :role="pickable && !synthetic && level.price != null ? 'button' : undefined"
        :tabindex="pickable && !synthetic && level.price != null ? 0 : undefined"
        :title="pickable && !synthetic && level.price != null ? `点击以卖价 ${priceOf(level)} 预填买单` : undefined"
        @click="onRowClick(level, 'ask')"
        @keydown.enter.prevent="onRowClick(level, 'ask')"
        @keydown.space.prevent="onRowClick(level, 'ask')"
      >
        <span v-if="sideLabels" class="nt-depth__side-tag">卖{{ viewAsks.length - index }}</span>
        <span
          v-if="!synthetic"
          class="nt-depth__bar"
          :style="{ width: `${widthOf(viewAsks, viewAsks.length - 1 - index)}%` }"
        />
        <span class="nt-depth__price up">{{ priceOf(level) }}</span>
        <span class="nt-depth__vol">{{ level.volume ?? '—' }}</span>
      </div>
    </div>
    <div class="nt-depth__mid">
      <template v-if="synthetic">
        <b class="nt-depth__last">{{ price(lastPrice) }}</b>
        <!-- 文案/tone 唯一出处=状态册 depth.synth（B3 走查收编；viz 层零 @/ui 依赖不引 statusOf，一字对齐双测试锁防漂移）。 -->
        <span class="nt-depth__tag" title="行情源未供五档：按最近价±最小报价占位，不代实档">合成·待数据</span>
      </template>
      <template v-else>—</template>
    </div>
    <div class="nt-depth__side">
      <div
        v-for="(level, index) in viewBids"
        :key="`b${index}`"
        class="nt-depth__row"
        :class="{ 'nt-depth__row--syn': synthetic, 'nt-depth__row--pick': pickable && !synthetic && level.price != null }"
        :role="pickable && !synthetic && level.price != null ? 'button' : undefined"
        :tabindex="pickable && !synthetic && level.price != null ? 0 : undefined"
        :title="pickable && !synthetic && level.price != null ? `点击以买价 ${priceOf(level)} 预填卖单` : undefined"
        @click="onRowClick(level, 'bid')"
        @keydown.enter.prevent="onRowClick(level, 'bid')"
        @keydown.space.prevent="onRowClick(level, 'bid')"
      >
        <span v-if="sideLabels" class="nt-depth__side-tag">买{{ index + 1 }}</span>
        <span
          v-if="!synthetic"
          class="nt-depth__bar nt-depth__bar--bid"
          :style="{ width: `${widthOf(viewBids, index)}%` }"
        />
        <span class="nt-depth__price down">{{ priceOf(level) }}</span>
        <span class="nt-depth__vol">{{ level.volume ?? '—' }}</span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.nt-depth {
  display: flex;
  flex-direction: column;
  gap: 2px;
  font-size: var(--nt-fs-caption);
  font-family: var(--nt-font-mono);
  /* R-UI-41 成对纪律（B3 走查销号）：等宽字体声明必配等宽数字，价量列纵向对齐不因字体回退漂移。 */
  font-variant-numeric: tabular-nums;
}

.nt-depth__row {
  position: relative;
  display: flex;
  justify-content: space-between;
  padding: 1px 8px;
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

.nt-depth__bar {
  position: absolute;
  inset: 0 auto 0 0;
  background: color-mix(in srgb, var(--nt-up) 8%, transparent);
  border-right: 1px solid color-mix(in srgb, var(--nt-up) 20%, transparent);
}

.nt-depth__bar--bid {
  background: color-mix(in srgb, var(--nt-down) 8%, transparent);
  border-right: 1px solid color-mix(in srgb, var(--nt-down) 20%, transparent);
}

.nt-depth__price {
  font-weight: 600;
}

/* 合成档降价不降准：保留卖红/买绿的方向语义，用透明度标明是占位。 */
.nt-depth__row--syn .nt-depth__price {
  opacity: 0.55;
}

.nt-depth__vol {
  color: var(--nt-text-2);
}

/* B3 档位侧标：固定宽 3em 对齐（同手绘 ladder .level .side 口径）。 */
.nt-depth__row .nt-depth__side-tag {
  width: 3em;
  flex: none;
  position: relative;
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.nt-depth__mid {
  text-align: center;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  line-height: 8px;
}

.nt-depth__last {
  color: var(--nt-text-1);
  font-weight: 600;
  margin-right: 8px;
}

/* 占位口径用警示色标注，一眼可辨非真实五档；与册 depth.synth tone=warn 对齐。 */
.nt-depth__tag {
  color: var(--nt-warn);
}
</style>
