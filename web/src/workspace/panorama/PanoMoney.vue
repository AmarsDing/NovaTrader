<script setup lang="ts">
/**
 * 个股全景 · 资金：
 * 1) 主力资金净流入与个股龙虎榜汇总（getFactors(code, 'capital')，彻底修复 signedPct <= 1 百倍畸变！）；
 * 2) 高频微结构全量可视化（fetchMicrostructure：OFI/WOBI、VPIN/BOCPD NtSparkline 曲线、EWMA-CUSUM 阈值条、
 *    主力/散户脉冲背离 capitalDivergence、封单衰减率 sealDecayRate、撤单成交比 cancelToTradeRatio）；
 * 3) 筹码分布 CYQ（3 位小数适配 + 均/峰/现 防重叠错层标尺 + 无障碍 aria-label）。
 * 严守「没取到 ≠ 0」：所有缺失数值一律呈现 NtMissing（—）。
 */
import { computed, ref, watch } from 'vue'
import { fetchMicrostructure, type SymbolMicrostructureReport } from '@/api/deep'
import { getChipDistribution, getFactors, type ChipDistribution, type FactorPoint } from '@/api/market'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import { highVpin, vpinLabel, vpinPercentile } from '@/workspace/cockpit/deck/vpin'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { getShellBridge } from '@/ui/shell-bridge'
import NtSparkline from '@/viz/NtSparkline.vue'
import { chipScale, sameSymbol, signedPp, signedRatioPct, staggerRulerMarks } from '@/view/panorama'
import { compactAmount, pnlClass, price, ratioPct } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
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

    const [cRes, mRes, fRes] = await Promise.all([
      withOfflineSettlement((signal) => getChipDistribution(code, { signal }), { fastFailIfOffline: false }),
      withOfflineSettlement((signal) => fetchMicrostructure(code, {}, { signal }), { fastFailIfOffline: false }),
      withOfflineSettlement((signal) => getFactors(code, 'capital', { signal }), { fastFailIfOffline: false }),
    ])
    if (my !== seq) return

    if (cRes.ok) {
      chip.value = cRes.data
      state.value = 'ok'
    } else {
      chip.value = null
      state.value = 'error'
    }

    if (mRes.ok) {
      micro.value = mRes.data
      microState.value = 'ok'
    } else {
      micro.value = null
      microState.value = 'error'
    }

    if (fRes.ok) {
      capitalFactors.value = fRes.data
      capitalState.value = 'ok'
    } else {
      capitalFactors.value = []
      capitalState.value = 'error'
    }
  },
  { immediate: true },
)

const capitalRow = computed(() => capitalFactors.value.find((r) => sameSymbol(r.symbol, props.code)))
const capMap = computed<Record<string, number | null>>(() => {
  const row = capitalRow.value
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
/** 后端 capital.go:30 明确输出无量纲比率 today.MainNet / amount（0.085 = +8.50%，1.05 = +105.00%）。 */
const mainNetRatio = computed(() => capVal('main_net_ratio'))
const lhbNet = computed(() => capVal('lhb_net', 'lhb_net_buy'))
const lhbInstNet = computed(() => capVal('lhb_inst_net'))
const lhbQuantNet = computed(() => capVal('lhb_quant_net'))
const lhbNorthNet = computed(() => capVal('lhb_north_net'))
const lhbHotBuyers = computed(() => capVal('lhb_hot_buyers'))
const marginBalance = computed(() => capVal('margin_balance'))

const ofiVal = computed(() => (micro.value?.found && micro.value.ofiWobi.available ? micro.value.ofiWobi.ofi : null))
const wobiVal = computed(() => (micro.value?.found && micro.value.ofiWobi.available ? micro.value.ofiWobi.wobi : null))
const vpinRank = computed(() => vpinPercentile(micro.value))
const vpinRaw = computed(() => (micro.value?.found && micro.value.vpin.available ? micro.value.vpin.vpin : null))
const vpinSeries = computed(() => (micro.value?.found ? micro.value.vpin.series : []))
const bocpdProb = computed(() => (micro.value?.found && micro.value.bocpd.available ? micro.value.bocpd.changePointProb : null))
const bocpdSeries = computed(() => (micro.value?.found ? micro.value.bocpd.probSeries : []))

const cusum = computed(() => (micro.value?.found && micro.value.ewmaCusum.available ? micro.value.ewmaCusum : null))
const cusumFillPct = computed<number | null>(() => {
  const c = cusum.value
  if (!c || c.maxCusum == null || c.threshold == null || c.threshold <= 0) return null
  return Math.max(0, Math.min(100, (c.maxCusum / c.threshold) * 100))
})

const capDiv = computed(() => (micro.value?.found && micro.value.capitalDivergence?.available ? micro.value.capitalDivergence : null))
const sealDecayRate = computed(() => (micro.value?.found ? (micro.value.sealDecayRate ?? capDiv.value?.sealDecayRate ?? null) : null))
const cancelToTradeRatio = computed(() => (micro.value?.found ? micro.value.fakeBreakout.cancelToTradeRatio : null))

function signedAmount(val: number | null): string {
  if (val === null) return '—'
  const sign = val > 0 ? '+' : val < 0 ? '-' : ''
  return `${sign}${compactAmount(Math.abs(val))}`
}

function openSeatEcology() {
  const bridgeOpen = getShellBridge().openPanel
  if (bridgeOpen) {
    bridgeOpen('intel', { symbol: props.code, view: 'lhb' })
    return
  }
  getWorkbench()?.openPanel('intel', { symbol: props.code, view: 'lhb' })
}

const scale = computed(() => chipScale(chip.value))
function span(lo: number | null, hi: number | null): { left: string; width: string } {
  const a = scale.value?.pos(lo)
  const b = scale.value?.pos(hi)
  if (a == null || b == null) return { left: '0%', width: '0%' }
  return { left: `${a}%`, width: `${Math.max(0.5, b - a)}%` }
}

const rulerMarks = computed(() => {
  if (!scale.value || !chip.value) return []
  return staggerRulerMarks([
    { key: 'avg', label: '均', pct: scale.value.pos(chip.value.avgCost) },
    { key: 'peak', label: '峰', pct: scale.value.pos(chip.value.peakPrice) },
    { key: 'px', label: '现', pct: scale.value.pos(chip.value.price) },
  ])
})

const rulerAriaLabel = computed(() => {
  const c = chip.value
  if (!c) return '筹码成本区标尺'
  return `筹码成本标尺：90% 成本区 ${price(c.cost90Lo, props.code)} 至 ${price(c.cost90Hi, props.code)}，平均成本 ${price(c.avgCost, props.code)}，筹码峰 ${price(c.peakPrice, props.code)}，现价 ${price(c.price, props.code)}`
})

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
        <span class="pano-meta" role="status">
          {{ capitalState === 'error' ? '资金因子读取失败' : capitalState === 'loading' ? '读取中' :
            capitalRow?.stale ? '资金截面已过期' : !Object.keys(capMap).length ? '未返回该标的资金因子' : '— 表示截面未返回该项' }}
        </span>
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
            <span v-if="mainNetRatio !== null" class="pano-kpi__sub pano-mono">占比 {{ signedRatioPct(mainNetRatio) }}</span>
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

    <!-- 2. 高频微结构（OFI / WOBI / VPIN / BOCPD / EWMA-CUSUM / 主力散户背离 / 封单衰减 / 撤单成交比） -->
    <section class="pano-sec" aria-label="高频微结构遥测">
      <h3 class="pano-sec__t">
        微结构 OFI / VPIN / BOCPD
        <NtHint text="高频订单流失衡（OFI/WOBI）、毒性成交概率（VPIN 序列与分位）、BOCPD 变点概率曲线、EWMA-CUSUM 漂移与大单/散户资金背离。" />
        <NtBadge v-if="micro?.found && micro.fakeBreakout.detected" tone="danger">假突破背离</NtBadge>
        <NtBadge v-else-if="capDiv?.imminentBreakWarn" tone="danger">炸板预警</NtBadge>
        <NtBadge v-else-if="micro?.found" :tone="micro.degraded ? 'warn' : 'success'">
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
            <span v-if="wobiVal !== null" class="pano-kpi__sub pano-mono">WOBI {{ wobiVal.toFixed(2) }}</span>
          </div>

          <div class="pano-kpi">
            <span class="pano-kpi__label">VPIN 毒性分位</span>
            <span
              v-if="vpinRank !== null"
              class="pano-kpi__val"
              :class="highVpin(vpinRank) ? 'danger' : vpinRank >= 75 ? 'warn' : ''"
            >
              {{ vpinLabel(vpinRank) }}
            </span>
            <NtMissing v-else label="—" />
            <span v-if="vpinRaw !== null" class="pano-kpi__sub pano-mono">原值 {{ vpinRaw.toFixed(3) }}</span>
          </div>

          <div class="pano-kpi">
            <span class="pano-kpi__label">BOCPD 变点概率</span>
            <span
              v-if="bocpdProb !== null"
              class="pano-kpi__val"
              :class="bocpdProb >= 0.7 ? 'danger' : bocpdProb >= 0.45 ? 'warn' : ''"
            >
              {{ Math.round(bocpdProb * 100) }}%
            </span>
            <NtMissing v-else label="—" />
            <span v-if="wobiVal !== null" class="pano-kpi__sub pano-mono">WOBI {{ wobiVal.toFixed(2) }}</span>
          </div>
        </div>

        <!-- VPIN & BOCPD 实时序列曲线 -->
        <div v-if="vpinSeries.length >= 2 || bocpdSeries.length >= 2" class="micro-sparks">
          <div v-if="vpinSeries.length >= 2" class="micro-spark-card">
            <span class="micro-spark-card__k">VPIN 序列（{{ vpinSeries.length }} 桶）</span>
            <NtSparkline :values="vpinSeries" :width="140" :height="26" stroke="var(--nt-warn)" fill />
          </div>
          <div v-if="bocpdSeries.length >= 2" class="micro-spark-card">
            <span class="micro-spark-card__k">BOCPD 变点曲线（{{ bocpdSeries.length }} 点）</span>
            <NtSparkline :values="bocpdSeries" :width="140" :height="26" stroke="var(--nt-danger)" fill />
          </div>
        </div>

        <!-- EWMA-CUSUM 阈值进度条 -->
        <div v-if="cusum" class="cusum-box">
          <div class="cusum-box__head">
            <span class="cusum-box__k">EWMA-CUSUM 漂移监控</span>
            <span class="pano-mono cusum-box__v">
              max {{ cusum.maxCusum != null ? cusum.maxCusum.toFixed(2) : '—' }} / 阈值 {{ cusum.threshold != null ? cusum.threshold.toFixed(2) : '—' }}
              <template v-if="cusum.zScore != null"> · Z {{ cusum.zScore.toFixed(2) }}</template>
            </span>
            <NtBadge :tone="cusum.driftDetected ? 'danger' : 'neutral'">
              {{ cusum.driftDetected ? `漂移(${cusum.direction})` : '未破阈值' }}
            </NtBadge>
          </div>
          <div class="cusum-track">
            <span
              v-if="cusumFillPct !== null"
              class="cusum-fill"
              :class="{ 'is-drift': cusum.driftDetected }"
              :style="{ width: `${cusumFillPct}%` }"
            />
          </div>
        </div>

        <!-- 主力/散户资金背离 + 封单衰减 + 撤单成交比 -->
        <dl v-if="capDiv || sealDecayRate !== null || cancelToTradeRatio !== null" class="pano-kv micro-kv">
          <div v-if="capDiv">
            <dt>主力脉冲 vs 散户基线</dt>
            <dd class="pano-mono" :class="pnlClass(capDiv.blockRetailSpread)">
              {{ capDiv.blockImpulseFlow != null ? capDiv.blockImpulseFlow.toFixed(2) : '—' }} /
              {{ capDiv.retailBaselineFlow != null ? capDiv.retailBaselineFlow.toFixed(2) : '—' }}
            </dd>
          </div>
          <div v-if="capDiv">
            <dt>VWAP / 偏离</dt>
            <dd class="pano-mono" :class="pnlClass(capDiv.vwapSpreadPct)">
              {{ price(capDiv.vwap, code) }}（{{ signedPp(capDiv.vwapSpreadPct) }}）
            </dd>
          </div>
          <div>
            <dt>封单衰减率</dt>
            <dd v-if="sealDecayRate !== null" class="pano-mono" :class="capDiv?.imminentBreakWarn ? 'danger' : ''">
              {{ ratioPct(sealDecayRate, 1) }}
            </dd>
            <dd v-else><NtMissing label="—" /></dd>
          </div>
          <div>
            <dt>撤单成交比</dt>
            <dd v-if="cancelToTradeRatio !== null" class="pano-mono" :class="cancelToTradeRatio >= 0.4 ? 'warn' : ''">
              {{ ratioPct(cancelToTradeRatio, 1) }}
            </dd>
            <dd v-else><NtMissing label="—" /></dd>
          </div>
        </dl>

        <p v-if="capDiv?.bearishDivergence || capDiv?.bullishDivergence" class="pano-note" :class="capDiv.bearishDivergence ? 'warn' : 'up'">
          {{ capDiv.bearishDivergence ? '顶背离（拉价派发）' : '底背离（承接吸筹）' }}
          <template v-if="capDiv.reasons.length">：{{ capDiv.reasons.join('；') }}</template>
        </p>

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
          <div><dt>平均成本</dt><dd>{{ price(chip.avgCost, code) }}</dd></div>
          <div><dt>现价</dt><dd>{{ price(chip.price, code) }}</dd></div>
          <div><dt>筹码峰</dt><dd>{{ price(chip.peakPrice, code) }}</dd></div>
          <div class="pano-range"><dt>90% 成本区</dt><dd>{{ price(chip.cost90Lo, code) }} – {{ price(chip.cost90Hi, code) }}</dd></div>
          <div class="pano-range"><dt>70% 成本区</dt><dd>{{ price(chip.cost70Lo, code) }} – {{ price(chip.cost70Hi, code) }}</dd></div>
          <div><dt>90% 集中度</dt><dd>{{ ratioPct(chip.concentration90, 1) }}</dd></div>
          <div><dt>统计天数</dt><dd>{{ chip.daysUsed }} 日</dd></div>
        </dl>

        <div v-if="scale" class="ruler" role="img" :aria-label="rulerAriaLabel">
          <span class="ruler__band ruler__band--90" :style="span(chip.cost90Lo, chip.cost90Hi)" />
          <span class="ruler__band ruler__band--70" :style="span(chip.cost70Lo, chip.cost70Hi)" />
          <span
            v-for="m in rulerMarks"
            :key="m.key"
            class="ruler__mark"
            :class="[`ruler__mark--${m.key}`, `ruler__lane--${m.lane}`]"
            :style="{ left: `${m.pct}%` }"
          >
            <i>{{ m.label }}</i>
          </span>
          <span class="ruler__axis pano-mono">
            <b>{{ price(scale.min, code) }}</b>
            <b>{{ price(scale.max, code) }}</b>
          </span>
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
.pano-kv > .pano-range { grid-column: span 2; }
.pano-kv > div { flex-wrap: wrap; }
.pano-kv.micro-kv { grid-template-columns: repeat(2, minmax(0, 1fr)); }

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

.micro-sparks {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
  margin-bottom: 8px;
}

.micro-spark-card {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.micro-spark-card__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.cusum-box {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  margin-bottom: 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.cusum-box__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  font-size: var(--nt-fs-micro);
}

.cusum-box__k {
  color: var(--nt-text-3);
}

.cusum-box__v {
  color: var(--nt-text-2);
}

.cusum-track {
  height: 5px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-3);
  overflow: hidden;
}

.cusum-fill {
  display: block;
  height: 100%;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.cusum-fill.is-drift {
  background: var(--nt-danger);
}

.micro-kv {
  margin-top: 6px;
}

.seat-link-row .pano-sec__t {
  margin-bottom: 0;
}

.ruler {
  position: relative;
  height: 76px;
  margin-top: 16px;
}

.ruler::before {
  content: '';
  position: absolute;
  left: 0;
  right: 0;
  top: 38px;
  height: 1px;
  background: var(--nt-border-1);
}

.ruler__band {
  position: absolute;
  top: 32px;
  height: 12px;
  border-radius: var(--nt-radius-s);
}

.ruler__band--90 {
  background: var(--nt-accent-soft);
}

.ruler__band--70 {
  top: 34px;
  height: 8px;
  background: color-mix(in srgb, var(--nt-accent) 45%, transparent);
}

.ruler__mark {
  position: absolute;
  top: 24px;
  width: 0;
  height: 28px;
  border-left: 1px solid var(--nt-text-3);
}

.ruler__mark i {
  position: absolute;
  left: 3px;
  font-style: normal;
  font-size: var(--nt-fs-micro);
  line-height: 1;
  color: var(--nt-text-3);
  white-space: nowrap;
}

.ruler__lane--0 i {
  top: -8px;
}

.ruler__lane--1 i {
  top: -21px;
}

.ruler__lane--2 i {
  top: 29px;
}

.ruler__mark--px {
  border-left: 2px solid var(--nt-text-1);
}

.ruler__mark--px i {
  color: var(--nt-text-1);
  font-weight: 600;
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
