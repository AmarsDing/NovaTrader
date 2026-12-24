<script setup lang="ts">
/**
 * 个股全景 · 资金：
 * 1) 主力资金净流入与个股龙虎榜汇总（getFactors(code, 'capital')）；
 * 2) 高频微结构遥测（fetchMicrostructure：OFI / WOBI / VPIN / BOCPD / 假突破指纹）；
 * 3) 筹码分布 CYQ（获利比例、平均成本、70% / 90% 成本区、筹码峰）。
 * 严守「没取到 ≠ 0」：所有缺失数值一律呈现 NtMissing（—）。
 */
import { computed, ref, watch } from 'vue'
import { fetchMicrostructure, type SymbolMicrostructureReport } from '@/api/deep'
import { getChipDistribution, getFactors, type ChipDistribution, type FactorPoint } from '@/api/market'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { chipScale } from '@/view/panorama'
import { compactAmount, pnlClass, price, ratioPct } from '@/utils/format'
import { getWorkbench } from '@/workspace/inject'

const props = defineProps<{ code: string }>()

const chip = ref<ChipDistribution | null>(null)
const state = ref<'loading' | 'ok' | 'error'>('loading')

const micro = ref<SymbolMicrostructureReport | null>(null)
const microState = ref<'loading' | 'ok' | 'error'>('loading')

const capitalFactors = ref<FactorPoint[]>([])
const capitalState = ref<'loading' | 'ok' | 'error'>('loading')

let seq = 0

watch(
  () => props.code,
  async (code) => {
    if (!code) return
    const my = ++seq
    state.value = 'loading'
    microState.value = 'loading'
    capitalState.value = 'loading'

    const [cRes, mRes, fRes] = await Promise.allSettled([
      getChipDistribution(code),
      fetchMicrostructure(code),
      getFactors(code, 'capital'),
    ])
    if (my !== seq) return

    if (cRes.status === 'fulfilled') {
      chip.value = cRes.value
      state.value = 'ok'
    } else {
      chip.value = null
      state.value = 'error'
    }

    if (mRes.status === 'fulfilled') {
      micro.value = mRes.value
      microState.value = 'ok'
    } else {
      micro.value = null
      microState.value = 'error'
    }

    if (fRes.status === 'fulfilled') {
      capitalFactors.value = fRes.value
      capitalState.value = 'ok'
    } else {
      capitalFactors.value = []
      capitalState.value = 'error'
    }
  },
  { immediate: true },
)

const capMap = computed<Record<string, number | null>>(() => {
  const row =
    capitalFactors.value.find((r) => r.symbol.toUpperCase() === props.code.toUpperCase()) ??
    capitalFactors.value[0]
  if (!row) return {}
  const out: Record<string, number | null> = {}
  for (const item of row.values) out[item.name.toLowerCase()] = item.value
  return out
})

function capVal(...keys: string[]): number | null {
  for (const k of keys) {
    const v = capMap.value[k.toLowerCase()]
    if (v != null && Number.isFinite(v)) return v
  }
  return null
}

const mainNetInflow = computed(() => capVal('main_net', 'main_net_inflow'))
const mainNet5d = computed(() => capVal('main_net_5d', 'main_net_inflow_5d'))
const mainNetRatio = computed(() => capVal('main_net_ratio'))
const lhbNet = computed(() => capVal('lhb_net', 'lhb_net_buy'))
const lhbInstNet = computed(() => capVal('lhb_inst_net'))
const lhbQuantNet = computed(() => capVal('lhb_quant_net'))
const lhbNorthNet = computed(() => capVal('lhb_north_net'))
const lhbHotBuyers = computed(() => capVal('lhb_hot_buyers'))
const marginBalance = computed(() => capVal('margin_balance'))

const ofiVal = computed(() => (micro.value?.found && micro.value.ofiWobi.available ? micro.value.ofiWobi.ofi : null))
const wobiVal = computed(() => (micro.value?.found && micro.value.ofiWobi.available ? micro.value.ofiWobi.wobi : null))
const vpinRank = computed(() => (micro.value?.found && micro.value.vpin.available ? micro.value.vpin.percentileRank : null))
const vpinRaw = computed(() => (micro.value?.found && micro.value.vpin.available ? micro.value.vpin.vpin : null))
const bocpdProb = computed(() => (micro.value?.found && micro.value.bocpd.available ? micro.value.bocpd.changePointProb : null))

function signedAmount(val: number | null): string {
  if (val === null) return '—'
  const sign = val > 0 ? '+' : val < 0 ? '-' : ''
  return `${sign}${compactAmount(Math.abs(val))}`
}

function signedPct(val: number | null): string {
  if (val === null) return '—'
  const pct = Math.abs(val) <= 1 ? val * 100 : val
  return `${pct > 0 ? '+' : ''}${pct.toFixed(2)}%`
}

function openSeatEcology() {
  getWorkbench()?.openPanel('intel', { symbol: props.code, view: 'lhb' })
}

const scale = computed(() => chipScale(chip.value))
function pos(v: number | null): string {
  const p = scale.value?.pos(v)
  return p == null ? '0%' : `${Math.max(0, Math.min(100, p))}%`
}
function span(lo: number | null, hi: number | null): { left: string; width: string } {
  const a = scale.value?.pos(lo)
  const b = scale.value?.pos(hi)
  if (a == null || b == null) return { left: '0%', width: '0%' }
  return { left: `${a}%`, width: `${Math.max(0.5, b - a)}%` }
}
const profitTone = computed(() => {
  const p = chip.value?.profit
  if (p == null) return ''
  return p >= 0.9 ? 'warn' : p <= 0.1 ? 'warn' : ''
})
</script>

<template>
  <div class="pano-root">
    <!-- 1. 主力资金净流入 & 个股龙虎榜汇总 -->
    <section class="pano-sec" aria-label="主力资金与龙虎榜汇总">
      <h3 class="pano-sec__t">
        主力资金与龙虎榜
        <NtHint text="来自个股资金因子截面（主力净流入、5日累计、龙虎榜机构/量化/北向席位净额）；缺失项严格显「—」。" />
        <span class="pano-meta">capital 因子</span>
      </h3>
      <p v-if="capitalState === 'loading'" class="pano-empty-inset">资金截面读取中…</p>
      <template v-else>
        <div class="pano-kpi-grid">
          <div class="pano-kpi">
            <span class="pano-kpi__label">主力净流入</span>
            <span v-if="mainNetInflow !== null" class="pano-kpi__val" :class="pnlClass(mainNetInflow)">
              {{ signedAmount(mainNetInflow) }}
            </span>
            <NtMissing v-else label="—" />
            <span v-if="mainNetRatio !== null" class="pano-kpi__sub pano-mono">占比 {{ signedPct(mainNetRatio) }}</span>
          </div>
          <div class="pano-kpi">
            <span class="pano-kpi__label">5日主力净流入</span>
            <span v-if="mainNet5d !== null" class="pano-kpi__val" :class="pnlClass(mainNet5d)">
              {{ signedAmount(mainNet5d) }}
            </span>
            <NtMissing v-else label="—" />
          </div>
          <div class="pano-kpi">
            <span class="pano-kpi__label">龙虎榜净买额</span>
            <span v-if="lhbNet !== null" class="pano-kpi__val" :class="pnlClass(lhbNet)">
              {{ signedAmount(lhbNet) }}
            </span>
            <NtMissing v-else label="—" />
            <span v-if="lhbHotBuyers !== null" class="pano-kpi__sub pano-mono">知名游资 {{ Math.round(lhbHotBuyers) }} 家</span>
          </div>
        </div>

        <dl class="pano-kv">
          <div>
            <dt>机构席位净买</dt>
            <dd v-if="lhbInstNet !== null" :class="pnlClass(lhbInstNet)">{{ signedAmount(lhbInstNet) }}</dd>
            <dd v-else><NtMissing label="—" /></dd>
          </div>
          <div>
            <dt>量化席位净买</dt>
            <dd v-if="lhbQuantNet !== null" :class="pnlClass(lhbQuantNet)">{{ signedAmount(lhbQuantNet) }}</dd>
            <dd v-else><NtMissing label="—" /></dd>
          </div>
          <div>
            <dt>北向席位净买</dt>
            <dd v-if="lhbNorthNet !== null" :class="pnlClass(lhbNorthNet)">{{ signedAmount(lhbNorthNet) }}</dd>
            <dd v-else><NtMissing label="—" /></dd>
          </div>
          <div>
            <dt>两融余额</dt>
            <dd v-if="marginBalance !== null">{{ compactAmount(marginBalance) }}</dd>
            <dd v-else><NtMissing label="—" /></dd>
          </div>
        </dl>
      </template>
    </section>

    <!-- 2. 高频微结构（OFI / WOBI / VPIN / BOCPD / 假突破背离） -->
    <section class="pano-sec" aria-label="高频微结构遥测">
      <h3 class="pano-sec__t">
        微结构 OFI / VPIN
        <NtHint text="高频订单流失衡（OFI/WOBI）、毒性成交概率（VPIN 分位）、BOCPD 变点概率与假突破背离指纹。" />
        <NtBadge
          v-if="micro?.found && micro.fakeBreakout.detected"
          tone="danger"
        >
          假突破背离
        </NtBadge>
        <NtBadge
          v-else-if="micro?.found"
          :tone="micro.degraded ? 'warn' : 'success'"
        >
          {{ micro.degraded ? '近似口径' : '正常' }}
        </NtBadge>
        <span v-if="micro?.window?.name" class="pano-meta">{{ micro.window.name }}</span>
      </h3>

      <p v-if="microState === 'loading'" class="pano-empty-inset">微结构读取中…</p>
      <template v-else>
        <div class="pano-kpi-grid">
          <div class="pano-kpi">
            <span class="pano-kpi__label">OFI 订单流失衡</span>
            <span v-if="ofiVal !== null" class="pano-kpi__val" :class="pnlClass(ofiVal)">
              {{ ofiVal > 0 ? '+' : '' }}{{ ofiVal.toFixed(2) }}
            </span>
            <NtMissing v-else label="—" />
          </div>
          <div class="pano-kpi">
            <span class="pano-kpi__label">VPIN 毒性分位</span>
            <span
              v-if="vpinRank !== null"
              class="pano-kpi__val"
              :class="vpinRank >= 0.9 ? 'danger' : vpinRank >= 0.75 ? 'warn' : ''"
            >
              P{{ Math.round(vpinRank * 100) }}
            </span>
            <NtMissing v-else label="—" />
            <span v-if="vpinRaw !== null" class="pano-kpi__sub pano-mono">原值 {{ vpinRaw.toFixed(3) }}</span>
          </div>
          <div class="pano-kpi">
            <span class="pano-kpi__label">WOBI / BOCPD</span>
            <span v-if="wobiVal !== null || bocpdProb !== null" class="pano-kpi__val">
              {{ wobiVal !== null ? wobiVal.toFixed(2) : '—' }} / {{ bocpdProb !== null ? `${Math.round(bocpdProb * 100)}%` : '—' }}
            </span>
            <NtMissing v-else label="—" />
          </div>
        </div>
        <p v-if="micro?.fakeBreakout?.detected && micro.fakeBreakout.reasons.length" class="pano-note warn">
          假突破指纹：{{ micro.fakeBreakout.reasons.join('；') }}
        </p>
      </template>
    </section>

    <!-- 3. 筹码分布 CYQ -->
    <section class="pano-sec">
      <h3 class="pano-sec__t">
        筹码分布
        <NtHint text="按换手衰减模型由前复权日线推算，不是交易所数据。获利比例 = 成本低于现价的筹码占比；90% / 70% 成本区 = 覆盖该比例筹码的最窄价格区间，区间越窄筹码越集中。" />
        <span v-if="chip?.windowEnd" class="pano-meta pano-mono">{{ chip.windowStart }} ~ {{ chip.windowEnd }}</span>
      </h3>
      <p v-if="state === 'loading'" class="pano-empty-inset">筹码分布读取中…</p>
      <p v-else-if="state === 'error'" class="pano-empty-inset">筹码分布未返回</p>
      <p v-else-if="chip && chip.status !== 'ok'" class="pano-empty-inset">{{ chip.reason || '数据不足，无法计算筹码分布' }}</p>
      <template v-else-if="chip">
        <dl class="pano-kv">
          <div><dt>获利比例</dt><dd :class="profitTone">{{ ratioPct(chip.profit, 1) }}</dd></div>
          <div><dt>平均成本</dt><dd>{{ price(chip.avgCost) }}</dd></div>
          <div><dt>现价</dt><dd>{{ price(chip.price) }}</dd></div>
          <div><dt>筹码峰</dt><dd>{{ price(chip.peakPrice) }}</dd></div>
          <div><dt>90% 成本区</dt><dd>{{ price(chip.cost90Lo) }} – {{ price(chip.cost90Hi) }}</dd></div>
          <div><dt>70% 成本区</dt><dd>{{ price(chip.cost70Lo) }} – {{ price(chip.cost70Hi) }}</dd></div>
          <div><dt>90% 集中度</dt><dd>{{ ratioPct(chip.concentration90, 1) }}</dd></div>
          <div><dt>统计天数</dt><dd>{{ chip.daysUsed }} 日</dd></div>
        </dl>

        <div v-if="scale" class="ruler" aria-hidden="true">
          <span class="ruler__band ruler__band--90" :style="span(chip.cost90Lo, chip.cost90Hi)" />
          <span class="ruler__band ruler__band--70" :style="span(chip.cost70Lo, chip.cost70Hi)" />
          <span class="ruler__mark ruler__mark--avg" :style="{ left: pos(chip.avgCost) }"><i>均</i></span>
          <span class="ruler__mark ruler__mark--peak" :style="{ left: pos(chip.peakPrice) }"><i>峰</i></span>
          <span class="ruler__mark ruler__mark--px" :style="{ left: pos(chip.price) }"><i>现</i></span>
          <span class="ruler__axis pano-mono"><b>{{ price(scale.min) }}</b><b>{{ price(scale.max) }}</b></span>
        </div>
        <p class="pano-note">
          <template v-if="chip.price != null && chip.cost90Hi != null && chip.price > chip.cost90Hi">现价在 90% 成本区上方，上方几乎没有套牢盘。</template>
          <template v-else-if="chip.price != null && chip.cost90Lo != null && chip.price < chip.cost90Lo">现价在 90% 成本区下方，绝大部分筹码被套。</template>
          <template v-else-if="chip.price != null && chip.avgCost != null">现价{{ chip.price >= chip.avgCost ? '高于' : '低于' }}平均成本 {{ ratioPct(Math.abs(chip.price / chip.avgCost - 1), 1) }}。</template>
        </p>
      </template>
    </section>

    <section class="pano-sec seat-link-row">
      <h3 class="pano-sec__t">
        全市场四维席位生态
        <NtHint text="按机构 / 游资 / 量化 / 拉萨四维追踪近 60 日龙虎榜席位胜率与次日溢价。" />
        <NtButton class="pano-meta" size="sm" variant="ghost" @click="openSeatEcology">打开席位追踪 →</NtButton>
      </h3>
    </section>
  </div>
</template>

<style scoped>
.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.warn {
  color: var(--nt-warn);
}

.danger {
  color: var(--nt-danger);
}

.seat-link-row .pano-sec__t {
  margin-bottom: 0;
}

.ruler {
  position: relative;
  height: 56px;
  margin-top: 16px;
}

.ruler::before {
  content: '';
  position: absolute;
  left: 0;
  right: 0;
  top: 20px;
  height: 1px;
  background: var(--nt-border-1);
}

.ruler__band {
  position: absolute;
  top: 14px;
  height: 12px;
  border-radius: var(--nt-radius-s);
}

.ruler__band--90 {
  background: var(--nt-accent-soft);
}

.ruler__band--70 {
  top: 16px;
  height: 8px;
  background: color-mix(in srgb, var(--nt-accent) 45%, transparent);
}

.ruler__mark {
  position: absolute;
  top: 6px;
  width: 0;
  height: 28px;
  border-left: 1px solid var(--nt-text-3);
}

.ruler__mark i {
  position: absolute;
  top: -6px;
  left: 4px;
  font-style: normal;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ruler__mark--px {
  border-left: 2px solid var(--nt-text-1);
}

.ruler__mark--px i {
  color: var(--nt-text-1);
}

.ruler__axis {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  display: flex;
  justify-content: space-between;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.ruler__axis b {
  font-weight: 400;
}
</style>
