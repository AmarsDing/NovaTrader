<script setup lang="ts">
/**
 * 自动交易与风控 ·「多机制情景压力测试与尾部风险」交互模拟器（Wave 2 Track D）：
 * - 固定 4 卡 KPI 网格（无 4→3 布局抖动）；
 * - 结构性预设（T+1锁仓连跌停 / R17流动性踩踏）自动锁定冲击滑块并给出明确解锁入口；
 * - 新增分板块敞口拆解视图（对接证券字典真实行业字段，缺行业标示「未归类板块」）；
 * - 提供直达 AutoExitRules 卖出条件面板的联动入口（@open-exit-rules，零 Dock 弹出）；
 * - 严守「没取到 ≠ 0」与双层 34px 标题 + 28px 副栏。
 */
import { computed, ref } from 'vue'
import type { Position } from '@/api/types/trade'
import SymbolName from '@/display/SymbolName.vue'
import { useSecurityStore } from '@/stores/security'
import NtBadge from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import { amount, compactAmount, ratioPct } from '@/utils/format'
import {
  buildSectorExposure,
  buildStress,
  type PortfolioTailRisk,
  type ScenarioRow,
  type StressRegime,
  type StressView,
} from '@/view/risk-scenario'

interface PresetSpec {
  id: StressRegime
  label: string
  shock?: number
  locksSlider?: boolean
}

const PRESETS: readonly PresetSpec[] = [
  { id: 'normal_3', label: '常规回撤 -3%', shock: 3 },
  { id: 'crash_5', label: '急跌冲击 -5%', shock: 5 },
  { id: 't1_double_limit', label: 'T+1锁仓连跌停', locksSlider: true },
  { id: 'r17_stampede', label: 'R17流动性踩踏', locksSlider: true },
] as const

const props = withDefaults(
  defineProps<{
    stress: StressView
    positions?: Position[]
    equity?: number | null
    dailyLossLimit: number | null
    positionsOk: boolean
    offline?: boolean
    compactOffline?: boolean
    pendingBuyNotional?: number
    pendingBuyCount?: number
    tailRisk?: PortfolioTailRisk | null
    sectorMap?: Record<string, string | undefined>
  }>(),
  {
    positions: undefined,
    equity: null,
    offline: false,
    compactOffline: false,
    pendingBuyNotional: 0,
    pendingBuyCount: 0,
    tailRisk: null,
    sectorMap: undefined,
  },
)

const emit = defineEmits<{ (e: 'open-exit-rules'): void }>()

const security = useSecurityStore()

const regime = ref<StressRegime>('normal_3')
const shockSlider = ref<number>(3)
const includePending = ref<boolean>(false)
const breakdownTab = ref<'holdings' | 'sectors'>('holdings')

const isSliderLocked = computed(() => regime.value === 't1_double_limit' || regime.value === 'r17_stampede')

function selectPreset(p: PresetSpec) {
  regime.value = p.id
  if (p.shock != null) {
    shockSlider.value = p.shock
  }
}

function unlockCustomShock() {
  regime.value = 'custom'
}

function onSliderInput(e: Event) {
  if (isSliderLocked.value) return
  const raw = Number((e.target as HTMLInputElement).value)
  if (!Number.isFinite(raw)) return
  shockSlider.value = Math.max(1, Math.min(15, raw))
  regime.value = 'custom'
}

const sliderPct = computed(() => `${Math.round(((shockSlider.value - 1) / 14) * 100)}%`)

const activeStress = computed<StressView>(() => {
  if (props.positions) {
    return buildStress(props.positions, props.equity, props.dailyLossLimit, {
      regime: regime.value,
      shockPct: shockSlider.value / 100,
      includePending: includePending.value,
      pendingNotional: props.pendingBuyNotional,
      pendingCount: props.pendingBuyCount,
    })
  }
  return props.stress
})

/** 恒定 4 卡 KPI 槽位：杜绝 4→3 布局跳动，当前选中机制以 isActive 高亮 */
const scenarioCards = computed<Array<ScenarioRow & { isActive: boolean }>>(() => {
  const s = activeStress.value
  const shockCard =
    regime.value === 'custom'
      ? s.activeRow
      : regime.value === 'crash_5'
        ? s.rows[1]!
        : s.rows[0]!
  const fixedFour: ScenarioRow[] = [
    shockCard,
    s.t1TailRow,
    s.r17StampedeRow,
    s.rows[2]!, // 全部跌停
  ]
  return fixedFour.map((row) => ({
    ...row,
    isActive: row.key === s.activeRow.key,
  }))
})

const resolvedSectorMap = computed<Record<string, string | undefined>>(() => {
  const map: Record<string, string | undefined> = { ...(props.sectorMap ?? {}) }
  for (const e of activeStress.value.exposures) {
    if (!map[e.symbol]) {
      const ind = security.get(e.symbol)?.industry
      if (ind) map[e.symbol] = ind
    }
  }
  return map
})

const sectorBreakdown = computed(() =>
  buildSectorExposure(activeStress.value.exposures, resolvedSectorMap.value, props.equity ?? null),
)

const hasPositionsOrPending = computed(
  () => activeStress.value.exposures.length > 0 || (includePending.value && props.pendingBuyNotional > 0),
)
</script>

<template>
  <section class="st nt-terminal-card" aria-label="情景压力测试与尾部风险">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">情景压力测试 &amp; VaR</h2>
        <NtHint
          text="多机制压力测试：固定 4 卡稳定视图，覆盖自定义跌幅（-1% 至 -15%）、常规 -3%、急跌 -5%、T+1 锁仓连跌停（冻结股承受 1-(1-跌停幅)² 两日尾部损失）与 R17 流动性踩踏；结构性预设锁定跌幅滑块以防误解，可勾选计入在途买单与 L2 条件单，并对标 95%/99% VaR/CVaR 与 R15 熔断线。"
        />
        <NtBadge v-if="offline" tone="warn">离线</NtBadge>
        <NtBadge v-else-if="activeStress.activeRow.breach" tone="danger" dot>触及 R15</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <span class="nt-card-head__meta">
          R15 熔断线 {{ dailyLossLimit != null ? ratioPct(dailyLossLimit, 1) : '—' }}
        </span>
        <button type="button" class="nd-link" @click="emit('open-exit-rules')">卖出条件 →</button>
      </div>
    </header>

    <!-- 28px 副栏：个股 / 板块敞口拆解切换 + 板块 HHI 读数 -->
    <div class="nt-card-subbar st__subbar">
      <div class="nd-seg" role="tablist" aria-label="压力敞口拆解维度">
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="breakdownTab === 'holdings'"
          @click="breakdownTab = 'holdings'"
        >
          个股敞口<span class="nd-mono">{{ positionsOk ? activeStress.exposures.length : '—' }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="nd-seg__btn"
          :aria-selected="breakdownTab === 'sectors'"
          @click="breakdownTab = 'sectors'"
        >
          板块拆解<span class="nd-mono">{{ positionsOk ? sectorBreakdown.rows.length : '—' }}</span>
        </button>
      </div>
      <span class="nt-tabular t3 st__subbar-meta">
        个股 HHI {{ activeStress.hhi != null ? activeStress.hhi.toFixed(2) : '—' }} ·
        板块 HHI {{ sectorBreakdown.sectorHhi != null ? sectorBreakdown.sectorHhi.toFixed(2) : '—' }}
      </span>
    </div>

    <div class="st__body">
      <div v-if="offline && !positionsOk && compactOffline" class="st__offline-inline" role="status" aria-live="polite">
        <span class="t2">持仓与压力测试、VaR/CVaR 尾部风险未核对（均按 — 处理）</span>
        <span class="nt-tabular t3">VaR95 — · CVaR95 — · R15 —</span>
      </div>

      <div v-else-if="offline && !positionsOk" class="nt-offline-state">
        <span class="nt-offline-state__badge">离线 · 没取到 ≠ 0</span>
        <span class="nt-offline-state__title">持仓与情景压力敞口未核对（均显示 —）</span>
      </div>

      <p v-else-if="!positionsOk" class="st__blank">持仓尚未核对，暂不估算情景风险。</p>

      <template v-else>
        <!-- 交互式多机制控制条 -->
        <div class="st__controls" aria-label="压力测试参数控制">
          <div class="st__presets" role="group" aria-label="压力情景预设">
            <button
              v-for="p in PRESETS"
              :key="p.id"
              type="button"
              class="st__preset"
              :aria-pressed="regime === p.id"
              @click="selectPreset(p)"
            >
              {{ p.label }}
            </button>
          </div>

          <div class="st__slider-row">
            <label class="st__slider-label" for="nt-stress-shock-slider">
              <span class="t3">冲击幅度</span>
              <strong class="nt-tabular" :class="regime === 'custom' ? 'accent' : ''">
                {{ isSliderLocked ? '预设锁定' : `−${shockSlider.toFixed(1)}%` }}
              </strong>
            </label>
            <input
              id="nt-stress-shock-slider"
              type="range"
              class="nt-slider st__range"
              min="1"
              max="15"
              step="0.5"
              :value="shockSlider"
              :disabled="isSliderLocked"
              :style="{ '--nt-slider-pct': sliderPct }"
              aria-label="压力冲击跌幅百分比"
              @input="onSliderInput"
            />
            <button
              v-if="isSliderLocked"
              type="button"
              class="nd-link st__unlock"
              @click="unlockCustomShock"
            >
              解锁自定义
            </button>
            <label class="st__toggle">
              <input v-model="includePending" type="checkbox" />
              <span>含在途买单与L2条件单</span>
              <span v-if="pendingBuyCount > 0" class="nt-tabular st__toggle-meta">
                +{{ pendingBuyCount }}笔/{{ compactAmount(pendingBuyNotional) }}
              </span>
            </label>
          </div>
        </div>

        <!-- 95%/99% VaR & CVaR 对标 R15 护栏条 -->
        <div class="st__var-strip nt-tabular" aria-label="组合 VaR 与 CVaR 对标 R15">
          <div class="st__var-cell">
            <span class="t3">VaR 95%</span>
            <strong :class="tailRisk?.breachR15 ? 'danger' : ''">
              {{ tailRisk?.var95 != null ? ratioPct(tailRisk.var95, 2) : '—' }}
            </strong>
          </div>
          <div class="st__var-cell">
            <span class="t3">CVaR 95%</span>
            <strong :class="tailRisk?.breachR15 ? 'danger' : ''">
              {{ tailRisk?.cvar95 != null ? ratioPct(tailRisk.cvar95, 2) : '—' }}
            </strong>
          </div>
          <div class="st__var-cell">
            <span class="t3">VaR 99%</span>
            <strong>{{ tailRisk?.var99 != null ? ratioPct(tailRisk.var99, 2) : '—' }}</strong>
          </div>
          <div class="st__var-cell">
            <span class="t3">CVaR 99%</span>
            <strong>{{ tailRisk?.cvar99 != null ? ratioPct(tailRisk.cvar99, 2) : '—' }}</strong>
          </div>
          <div class="st__var-cell">
            <span class="t3">R15 占用(95%)</span>
            <strong :class="tailRisk?.r15Util95 != null && tailRisk.r15Util95 >= 1 ? 'danger' : tailRisk?.r15Util95 != null && tailRisk.r15Util95 >= 0.7 ? 'warn' : ''">
              {{ tailRisk?.r15Util95 != null ? ratioPct(tailRisk.r15Util95, 0) : '—' }}
            </strong>
          </div>
        </div>

        <p v-if="!hasPositionsOrPending" class="st__blank">当前空仓且无在途买单敞口，无持仓跌停风险。</p>

        <template v-else>
          <!-- 恒定 4 卡 KPI 网格（永不 4→3 跳动） -->
          <div class="st__kpis" aria-label="四情景压力亏损卡片">
            <div
              v-for="r in scenarioCards"
              :key="r.key"
              class="st__kpi"
              :class="{ 'is-breach': r.breach, 'is-active': r.isActive }"
            >
              <span class="st__k">{{ r.label }}</span>
              <strong class="st__v nt-tabular" :class="r.breach ? 'danger' : ''">
                {{ r.loss != null ? `−${amount(r.loss)}` : '—' }}
              </strong>
              <span class="st__s nt-tabular">
                占权益 {{ ratioPct(r.lossPct, 2) }}<template v-if="r.breach"> · 触及熔断</template>
              </span>
            </div>
          </div>

          <!-- 拆解表 1：持仓个股敞口 -->
          <div v-if="breakdownTab === 'holdings' && activeStress.exposures.length" class="st__table-wrap">
            <table class="nd-tbl st__tbl">
              <thead>
                <tr>
                  <th scope="col">持仓</th>
                  <th scope="col" class="r">市值 / 权</th>
                  <th scope="col" class="r">可卖 / T+1冻结</th>
                  <th scope="col" class="r">当前情景亏损</th>
                  <th scope="col" class="r">T+1连跌停尾部</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="e in activeStress.exposures.slice(0, 8)" :key="e.symbol">
                  <td><SymbolName :code="e.symbol" mode="inline" /></td>
                  <td class="r nt-tabular">
                    {{ amount(e.value) }}
                    <span class="t3">({{ ratioPct(e.weight, 1) }})</span>
                  </td>
                  <td class="r nt-tabular">
                    {{ e.available ?? '—' }} / <span :class="e.frozen ? 'warn' : 't3'">{{ e.frozen ?? '—' }}</span>
                  </td>
                  <td class="r nt-tabular">
                    {{ e.activeLoss != null ? `−${amount(e.activeLoss)}` : '—' }}
                    <span v-if="e.activeShare != null" class="t3">({{ ratioPct(e.activeShare, 0) }})</span>
                  </td>
                  <td class="r nt-tabular">
                    <span :class="e.frozen && e.frozen > 0 ? 'warn' : ''">
                      {{ e.frozen != null && e.frozen > 0 ? (e.frozenTailLoss != null ? `−${amount(e.frozenTailLoss)}` : '—') : (e.limitDownLoss != null ? `−${amount(e.limitDownLoss)}` : '—') }}
                    </span>
                    <span class="t3">
                      ({{ e.frozen && e.frozen > 0 ? `${Math.round(e.t1TailRate * 100)}%` : `${Math.round(e.limitPct * 100)}%` }})
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>

          <!-- 拆解表 2：板块敞口拆解 -->
          <div v-else-if="breakdownTab === 'sectors' && sectorBreakdown.rows.length" class="st__table-wrap">
            <table class="nd-tbl st__tbl">
              <thead>
                <tr>
                  <th scope="col">板块</th>
                  <th scope="col" class="r">持仓只数</th>
                  <th scope="col" class="r">市值 / 市值占比</th>
                  <th scope="col" class="r">占权益</th>
                  <th scope="col" class="r">当前情景亏损</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="sec in sectorBreakdown.rows" :key="sec.sector">
                  <td>
                    <span>{{ sec.sector }}</span>
                    <span class="t3 st__sec-syms"> · {{ sec.symbols.slice(0, 3).join('、') }}</span>
                  </td>
                  <td class="r nt-tabular">{{ sec.count }}</td>
                  <td class="r nt-tabular">
                    {{ amount(sec.value) }}
                    <span class="t3">({{ ratioPct(sec.mvShare, 1) }})</span>
                  </td>
                  <td class="r nt-tabular">{{ ratioPct(sec.equityWeight, 1) }}</td>
                  <td class="r nt-tabular">{{ sec.activeLoss != null ? `−${amount(sec.activeLoss)}` : '—' }}</td>
                </tr>
              </tbody>
            </table>
          </div>

          <p v-if="activeStress.partial" class="st__partial">
            部分持仓缺少有效现价（未计价标的亏损按 — 处理），汇总估算偏保守。
          </p>
        </template>
      </template>
    </div>
  </section>
</template>

<style scoped>
.st__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: 28px;
  min-height: 28px;
  padding: 0 var(--nt-sp-3);
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.st__subbar-meta {
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
}

.st__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.st__offline-inline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-micro);
}

.st__controls {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: 8px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.st__presets {
  display: flex;
  flex-wrap: wrap;
  gap: 6px;
}

.st__preset {
  height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.st__preset:hover {
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.st__preset[aria-pressed='true'] {
  background: var(--nt-accent-soft);
  border-color: var(--nt-accent-border);
  color: var(--nt-text-1);
  font-weight: 600;
}

.st__preset:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.st__slider-row {
  display: flex;
  align-items: center;
  gap: var(--nt-sp-2);
  flex-wrap: wrap;
}

.st__slider-label {
  display: inline-flex;
  align-items: baseline;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  flex-shrink: 0;
}

.st__slider-label strong {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.st__range {
  flex: 1 1 120px;
  min-width: 100px;
}

.st__unlock {
  font-size: var(--nt-fs-micro);
}

.st__toggle {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  cursor: pointer;
  flex-shrink: 0;
}

.st__toggle input {
  accent-color: var(--nt-accent);
  margin: 0;
}

.st__toggle-meta {
  color: var(--nt-accent);
}

.st__var-strip {
  display: grid;
  grid-template-columns: repeat(5, minmax(0, 1fr));
  gap: 6px;
  padding: 6px 8px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
}

.st__var-cell {
  display: flex;
  flex-direction: column;
  gap: 1px;
  min-width: 0;
  font-size: var(--nt-fs-micro);
}

.st__var-cell strong {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

/* 稳定 4 卡 KPI 网格，杜绝 4→3 布局跳动 */
.st__kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--nt-sp-2);
}

.st__kpi {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: var(--nt-sp-2) 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  min-width: 0;
}

.st__kpi.is-active {
  border-color: var(--nt-accent-border);
  box-shadow: inset 2px 0 0 var(--nt-accent);
}

.st__kpi.is-breach {
  border-color: color-mix(in srgb, var(--nt-danger) 44%, var(--nt-border-0));
  background: color-mix(in srgb, var(--nt-danger) 7%, var(--nt-data-bg));
}

.st__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}

.st__v {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.st__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.st__table-wrap {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-bg);
  overflow-x: auto;
}

.st__tbl th:first-child,
.st__tbl td:first-child {
  padding-left: 12px;
}

.st__tbl th:last-child,
.st__tbl td:last-child {
  padding-right: 12px;
}

.st__tbl td {
  height: 32px;
  font-size: var(--nt-fs-caption);
}

.st__sec-syms {
  font-size: var(--nt-fs-micro);
}

.st__blank,
.st__partial {
  margin: 0;
  padding: 4px 2px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.accent {
  color: var(--nt-accent);
}

.danger {
  color: var(--nt-danger);
}

.warn {
  color: var(--nt-warn);
}

.t2 {
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

@container nd-pane (max-width: 540px) {
  .st__var-strip {
    grid-template-columns: repeat(3, minmax(0, 1fr));
  }

  .st__kpis {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}
</style>
