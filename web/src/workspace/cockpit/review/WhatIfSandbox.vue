<script setup lang="ts">
/**
 * 交互式 What-If 压力测试沙盘（W4-E）：
 * - 紧凑滑块 + 快捷情景开关（原油 +8%、USDCNH +1.5%、VIX +25%、科技出口管制）；
 * - 优先调用 POST /api/backtest/what-if，后端离线时自动降级本地确定性预演（显式标注「本地预演」）；
 * - 展示预估组合回撤、预估盈亏、跌停锁死数、R17 建议降仓档位与 Top 风险暴露持仓表。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  runWhatIf,
  type WhatIfPositionImpact,
  type WhatIfPositionInput,
  type WhatIfRequest,
  type WhatIfResult,
} from '@/api/arena'
import { ApiError } from '@/api/http'
import { getAccount, listPositions } from '@/api/trade'
import { useAccountStore } from '@/stores/account'
import { useSecurityStore } from '@/stores/security'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSwitch from '@/ui/NtSwitch.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { amount, pnlClass, price, ratioPct } from '@/utils/format'
import { computeLocalWhatIf, DEMO_STRESS_POSITIONS } from './review-metrics'

const emit = defineEmits<{
  (e: 'inspect-symbol', code: string): void
  (e: 'computed', result: WhatIfResult): void
}>()

const account = useAccountStore()
const security = useSecurityStore()
const activeBook = computed<'SIM' | 'LIVE'>(() => (account.book === 'LIVE' ? 'LIVE' : 'SIM'))

const indexPct = ref(-3.0) // 百分点，传后端时 / 100
const crudeOilPct = ref(8.0) // 百分点
const usdcnhPct = ref(1.5) // 百分点
const vixJumpPct = ref(25) // 相对跳升 %，折算 VIX 点数（基准 20 点 → +25% = +5.0）
const techExportControl = ref(false)
const liquidityHaircutPct = ref(1.0) // 百分点
const useDemoPortfolio = ref(false)

const loading = ref(false)
const fallbackUsed = ref(false)
const result = ref<WhatIfResult | null>(null)
const rawPositions = ref<WhatIfPositionInput[]>([])
/** 行业从证券资料补：缺行业时后端与本地都按「综合」算，出口管制等行业冲击会对真实持仓完全不起作用。 */
const livePositions = computed<WhatIfPositionInput[]>(() =>
  rawPositions.value.map((p) => {
    const info = security.get(p.symbol)
    return {
      ...p,
      ...(info?.name ? { name: info.name } : {}),
      ...(info?.industry ? { sector: info.industry } : {}),
    }
  }),
)
const positionsError = ref('')
const liveEquity = ref<number | null>(null)
let runSeq = 0
let disposed = false

function sliderPct(val: number, min: number, max: number): string {
  if (!Number.isFinite(val) || max <= min) return '0%'
  const p = ((val - min) / (max - min)) * 100
  return `${Math.max(0, Math.min(100, p)).toFixed(1)}%`
}

type ImpactRow = WhatIfPositionImpact & { topFactor: string } & Record<string, unknown>

const impactColumns: NtTableColumn<ImpactRow>[] = [
  { key: 'symbol', title: '标的', kind: 'symbol', sortable: true },
  { key: 'sector', title: '行业', sortable: true },
  { key: 'marketValue', title: '市值', align: 'right', sortable: true },
  { key: 'stressedPrice', title: '压力价', align: 'right', sortable: true },
  { key: 'estimatedReturnPct', title: '预估涨跌', align: 'right', sortable: true },
  { key: 'estimatedPnl', title: '预估盈亏', align: 'right', sortable: true },
  { key: 'topFactor', title: '主导因子' },
]

const FACTOR_LABELS: Record<string, string> = {
  index: '大盘',
  oil: '原油',
  fx: '汇率',
  vix: 'VIX',
  rate: '利率',
  sector: '出口管制/行业',
  liquidity: '流动性',
}

function dominantFactor(breakdown: Record<string, number | null>): string {
  let bestKey = ''
  let bestAbs = 0
  let bestVal = 0
  for (const [k, v] of Object.entries(breakdown)) {
    if (v == null || !Number.isFinite(v)) continue
    if (Math.abs(v) > bestAbs) {
      bestAbs = Math.abs(v)
      bestKey = k
      bestVal = v
    }
  }
  if (!bestKey || bestAbs < 1e-4) return '—'
  const sign = bestVal > 0 ? '+' : ''
  return `${FACTOR_LABELS[bestKey] || bestKey} ${sign}${(bestVal * 100).toFixed(1)}%`
}

const demoEquity = 250000
const demoMarketValue = DEMO_STRESS_POSITIONS.reduce((sum, p) => sum + p.quantity * p.price, 0)
const impactRows = computed<ImpactRow[]>(() =>
  [...(result.value?.positions ?? [])]
    .sort((a, b) => (a.estimatedPnl ?? 0) - (b.estimatedPnl ?? 0))
    .slice(0, 8)
    .map((p) => ({
      ...p,
      topFactor: dominantFactor(p.factorBreakdown),
    })),
)

const r17Meta = computed(() => {
  const tier = result.value?.suggestedR17Tier || ''
  if (tier === 'lv3_20pct_defensive') return { label: 'R17 Lv3 · ≤20% 防御', tone: 'danger' as const }
  if (tier === 'lv2_40pct') return { label: 'R17 Lv2 · ≤40% 降仓', tone: 'warn' as const }
  if (tier === 'lv1_60pct') return { label: 'R17 Lv1 · ≤60% 观察', tone: 'accent' as const }
  if (tier === 'normal') return { label: '常规护栏', tone: 'success' as const }
  return { label: '—', tone: 'neutral' as const }
})

function buildRequest(): WhatIfRequest {
  const tags: string[] = []
  if (crudeOilPct.value >= 5) tags.push(`原油+${crudeOilPct.value}%`)
  if (usdcnhPct.value >= 1) tags.push(`USDCNH+${usdcnhPct.value}%`)
  if (vixJumpPct.value >= 20) tags.push(`VIX+${vixJumpPct.value}%`)
  if (techExportControl.value) tags.push('科技出口管制')
  const scenarioName = tags.length ? tags.join(' · ') : `大盘${indexPct.value}%压力测试`

  const sectorShocks: Record<string, number> = {}
  if (techExportControl.value) {
    sectorShocks['半导体'] = -0.08
    sectorShocks['科技'] = -0.06
    sectorShocks['AI算力'] = -0.07
    sectorShocks['算力'] = -0.07
  }

  const req: WhatIfRequest = {
    scenario_name: scenarioName,
    book: activeBook.value === 'LIVE' ? 'live' : 'paper',
    shocks: {
      index_pct: Number((indexPct.value / 100).toFixed(4)),
      crude_oil_pct: Number((crudeOilPct.value / 100).toFixed(4)),
      usdcnh_pct: Number((usdcnhPct.value / 100).toFixed(4)),
      vix_delta: Number(((vixJumpPct.value / 100) * 20).toFixed(2)),
      liquidity_haircut: Number(((liquidityHaircutPct.value + (techExportControl.value ? 1.0 : 0)) / 100).toFixed(4)),
      ...(Object.keys(sectorShocks).length ? { sector_shocks: sectorShocks } : {}),
    },
  }

  if (useDemoPortfolio.value) {
    req.positions = DEMO_STRESS_POSITIONS.map((p) => ({ ...p }))
    req.total_equity = demoEquity
  } else if (livePositions.value.length > 0) {
    req.positions = livePositions.value
    if (liveEquity.value != null) req.total_equity = liveEquity.value
  }
  return req
}

function togglePreset(key: 'oil' | 'fx' | 'vix' | 'tech') {
  if (key === 'oil') crudeOilPct.value = crudeOilPct.value === 8 ? 0 : 8
  else if (key === 'fx') usdcnhPct.value = usdcnhPct.value === 1.5 ? 0 : 1.5
  else if (key === 'vix') vixJumpPct.value = vixJumpPct.value === 25 ? 0 : 25
  else if (key === 'tech') techExportControl.value = !techExportControl.value
  void runScenario()
}

function resetShocks() {
  indexPct.value = 0
  crudeOilPct.value = 0
  usdcnhPct.value = 0
  vixJumpPct.value = 0
  techExportControl.value = false
  liquidityHaircutPct.value = 0
  void runScenario()
}

async function runScenario(force = false) {
  const seq = ++runSeq
  loading.value = true
  const req = buildRequest()
  const settled = await withOfflineSettlement(
    () => runWhatIf(req),
    { timeoutMs: 1200, fastFailIfOffline: !force },
  )
  if (disposed || seq !== runSeq) return
  if (settled.ok) {
    const res = settled.data
    // 若后端无持仓且未勾选演练组合，但本地拿到实时持仓，用本地持仓重算一次
    if (res.degraded && !res.positions.length && livePositions.value.length > 0 && !req.positions?.length) {
      result.value = computeLocalWhatIf(req, livePositions.value, liveEquity.value, '服务端未返回持仓，已用当前持仓在本地预演。')
      fallbackUsed.value = true
    } else {
      result.value = res
      fallbackUsed.value = false
    }
  } else {
    const fallbackList = useDemoPortfolio.value
      ? DEMO_STRESS_POSITIONS.map((p) => ({ ...p }))
      : livePositions.value
    const reason = settled.error instanceof ApiError && settled.error.status === 403
      ? `服务端拒绝演算（HTTP 403）。${settled.reason}`
      : `服务端演算未完成。${settled.reason}`
    const local = computeLocalWhatIf(req, fallbackList, useDemoPortfolio.value ? demoEquity : liveEquity.value, reason)
    // 空仓时计算器会覆盖 note，保留空仓引导和服务端回执。
    if (!local.positions.length) local.note = `${reason}。${local.note}`
    result.value = local
    fallbackUsed.value = true
  }
  loading.value = false
  if (result.value) emit('computed', result.value)
}

async function loadPortfolioAndRun() {
  const b = activeBook.value
  const [posRes, accRes] = await Promise.all([
    withOfflineSettlement(() => listPositions(b), { timeoutMs: 1200 }),
    withOfflineSettlement(() => getAccount(b), { timeoutMs: 1200 }),
  ])
  if (disposed || b !== activeBook.value) return
  positionsError.value = posRes.ok ? '' : posRes.reason
  rawPositions.value = posRes.ok
    ? posRes.data
        .filter((p) => (p.quantity ?? 0) > 0 && ((p.lastPrice ?? p.avgCost) ?? 0) > 0)
        .map((p) => ({
          symbol: p.symbol,
          quantity: p.quantity ?? 0,
          price: (p.lastPrice ?? p.avgCost) ?? 0,
        }))
    : []
  security.ensure(rawPositions.value.map((p) => p.symbol))
  liveEquity.value = accRes.ok && accRes.data.equity != null ? accRes.data.equity : null
  await runScenario(false)
}

// 行业资料后到时重算一次，否则首屏结果停在「综合」口径。
watch(
  () => livePositions.value.map((p) => `${p.symbol}:${p.sector ?? ''}`).join('|'),
  () => {
    if (!useDemoPortfolio.value && livePositions.value.length) void runScenario(false)
  },
)

watch(activeBook, () => {
  void loadPortfolioAndRun()
})

function signedPct(v: number | null | undefined, digits = 2): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return `${v > 0 ? '+' : ''}${ratioPct(v, digits)}`
}

onMounted(() => {
  void loadPortfolioAndRun()
})

onBeforeUnmount(() => {
  disposed = true
  runSeq += 1
})
</script>

<template>
  <section class="wi" aria-label="What-If 交互式压力沙盘">
    <header class="nt-card-head wi__head">
      <div class="nt-card-head__left">
        <h2 class="nt-card-head__title">What-If 压力沙盘</h2>
        <NtHint
          text="勾选外围/地缘/行业冲击或拖动滑块，通过 POST /api/backtest/what-if 演算组合压力回撤、跌停流动性锁死数与 R17 降仓档位；后端离线时自动切至同源本地确定性预演并标注降级。"
        />
        <NtBadge v-if="fallbackUsed" tone="warn">本地预演</NtBadge>
        <NtBadge v-else-if="result?.degraded" tone="warn">样本缺省/降级</NtBadge>
        <NtBadge v-else-if="result" :tone="r17Meta.tone">{{ r17Meta.label }}</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtButton size="sm" variant="quiet" @click="resetShocks">清零</NtButton>
        <NtButton size="sm" variant="primary" :loading="loading" @click="runScenario(true)">演算压力</NtButton>
      </div>
    </header>

    <div class="nt-card-subbar wi__subbar">
      <div class="presets" role="group" aria-label="快捷压力情景">
        <button type="button" class="preset-btn" :aria-pressed="crudeOilPct >= 8" @click="togglePreset('oil')">原油 +8%</button>
        <button type="button" class="preset-btn" :aria-pressed="usdcnhPct >= 1.5" @click="togglePreset('fx')">USDCNH +1.5%</button>
        <button type="button" class="preset-btn" :aria-pressed="vixJumpPct >= 25" @click="togglePreset('vix')">VIX +25%</button>
        <button type="button" class="preset-btn" :aria-pressed="techExportControl" @click="togglePreset('tech')">科技出口管制</button>
      </div>
      <div class="preset-demo">
        <NtSwitch v-model="useDemoPortfolio" label="演练组合" @update:model-value="runScenario(false)" />
      </div>
    </div>

    <div class="wi__body">

      <!-- 曜石定制滑块组（零原生 range 外观，右对齐等宽数值徽标） -->
      <div class="sliders">
        <label class="slider-row">
          <span class="slider-row__label">大盘指数</span>
          <input
            v-model.number="indexPct"
            type="range"
            class="nt-slider"
            :class="indexPct <= -5 ? 'nt-slider--danger' : indexPct < 0 ? 'nt-slider--warn' : ''"
            :style="{ '--nt-slider-pct': sliderPct(indexPct, -10, 5) }"
            min="-10"
            max="5"
            step="0.5"
            aria-label="大盘指数冲击百分比"
            @change="runScenario(false)"
          />
          <span class="slider-badge mono" :class="pnlClass(indexPct)">{{ indexPct > 0 ? '+' : '' }}{{ indexPct.toFixed(1) }}%</span>
        </label>

        <label class="slider-row">
          <span class="slider-row__label">原油冲击</span>
          <input
            v-model.number="crudeOilPct"
            type="range"
            class="nt-slider"
            :class="Math.abs(crudeOilPct) >= 12 ? 'nt-slider--danger' : Math.abs(crudeOilPct) >= 5 ? 'nt-slider--warn' : ''"
            :style="{ '--nt-slider-pct': sliderPct(crudeOilPct, -15, 25) }"
            min="-15"
            max="25"
            step="1"
            aria-label="原油冲击百分比"
            @change="runScenario(false)"
          />
          <span class="slider-badge mono">{{ crudeOilPct > 0 ? '+' : '' }}{{ crudeOilPct.toFixed(1) }}%</span>
        </label>

        <label class="slider-row">
          <span class="slider-row__label">USDCNH 汇率</span>
          <input
            v-model.number="usdcnhPct"
            type="range"
            class="nt-slider"
            :class="usdcnhPct >= 2.5 ? 'nt-slider--danger' : usdcnhPct >= 1 ? 'nt-slider--warn' : ''"
            :style="{ '--nt-slider-pct': sliderPct(usdcnhPct, -3, 5) }"
            min="-3"
            max="5"
            step="0.25"
            aria-label="USDCNH 汇率冲击百分比"
            @change="runScenario(false)"
          />
          <span class="slider-badge mono">{{ usdcnhPct > 0 ? '+' : '' }}{{ usdcnhPct.toFixed(1) }}%</span>
        </label>

        <label class="slider-row">
          <span class="slider-row__label">VIX 波动跳升</span>
          <input
            v-model.number="vixJumpPct"
            type="range"
            class="nt-slider"
            :class="vixJumpPct >= 40 ? 'nt-slider--danger' : vixJumpPct >= 20 ? 'nt-slider--warn' : ''"
            :style="{ '--nt-slider-pct': sliderPct(vixJumpPct, 0, 60) }"
            min="0"
            max="60"
            step="5"
            aria-label="VIX 波动跳升百分比"
            @change="runScenario(false)"
          />
          <span class="slider-badge mono">+{{ vixJumpPct }}%</span>
        </label>

        <label class="slider-row">
          <span class="slider-row__label">流动性折价</span>
          <input
            v-model.number="liquidityHaircutPct"
            type="range"
            class="nt-slider"
            :class="liquidityHaircutPct >= 4 ? 'nt-slider--danger' : liquidityHaircutPct >= 1.5 ? 'nt-slider--warn' : ''"
            :style="{ '--nt-slider-pct': sliderPct(liquidityHaircutPct, 0, 10) }"
            min="0"
            max="10"
            step="0.5"
            aria-label="流动性折价百分比"
            @change="runScenario(false)"
          />
          <span class="slider-badge mono">{{ liquidityHaircutPct.toFixed(1) }}%</span>
        </label>
      </div>

      <!-- 结果 KPI 条 -->
      <div v-if="useDemoPortfolio" class="wi__note mono" aria-live="polite">
        演练权益 {{ demoEquity.toLocaleString('zh-CN') }} 元 · 持仓市值 {{ demoMarketValue.toLocaleString('zh-CN') }} 元
      </div>
      <div class="wi__kpis">
        <div class="wi__kpi">
          <span class="wi__k">预估组合回撤</span>
          <span class="wi__v mono down">
            <template v-if="result?.portfolioDrawdownPct != null">{{ ratioPct(-Math.abs(result.portfolioDrawdownPct), 2) }}</template>
            <NtMissing v-else label="—" reason="无持仓样本" />
          </span>
        </div>
        <div class="wi__kpi">
          <span class="wi__k">预估盈亏</span>
          <span class="wi__v mono" :class="pnlClass(result?.estimatedPnl ?? null)">
            <template v-if="result?.estimatedPnl != null">{{ amount(result.estimatedPnl) }}</template>
            <NtMissing v-else label="—" reason="无持仓样本" />
          </span>
        </div>
        <div class="wi__kpi">
          <span class="wi__k">跌停锁死风险</span>
          <span class="wi__v mono" :class="(result?.limitDownLockedCount ?? 0) > 0 ? 'danger-txt' : ''">
            <template v-if="result?.limitDownLockedCount != null">{{ result.limitDownLockedCount }} 只</template>
            <NtMissing v-else label="—" reason="无持仓样本" />
          </span>
        </div>
        <div class="wi__kpi">
          <span class="wi__k">R17 防御档位</span>
          <span class="wi__v">
            <NtBadge :tone="r17Meta.tone">{{ r17Meta.label }}</NtBadge>
          </span>
        </div>
      </div>

      <p v-if="positionsError && !useDemoPortfolio" class="wi__note" role="alert">持仓没读到：{{ positionsError }}，下面的结果不含你的真实持仓。</p>
      <p v-if="result?.note" class="wi__note" :role="fallbackUsed ? 'alert' : undefined">{{ result.note }}</p>

      <!-- Top 风险暴露持仓表 -->
      <NtTable
        :columns="impactColumns"
        :rows="impactRows"
        row-key="symbol"
        clickable
        dense
        empty="当前账本无持仓——开启上方「演练组合」开关可立即压力试算"
        @row-click="(row) => emit('inspect-symbol', row.symbol)"
      >
        <template #cell-marketValue="{ row }">{{ amount(row.marketValue) }}</template>
        <template #cell-stressedPrice="{ row }">{{ price(row.stressedPrice) }}</template>
        <template #cell-estimatedReturnPct="{ row }">
          <span :class="pnlClass(row.estimatedReturnPct)">{{ signedPct(row.estimatedReturnPct, 2) }}</span>
          <NtBadge v-if="row.limitDownLocked" tone="danger" class="lock-badge">跌停</NtBadge>
        </template>
        <template #cell-estimatedPnl="{ row }">
          <span :class="pnlClass(row.estimatedPnl)">{{ amount(row.estimatedPnl) }}</span>
        </template>
      </NtTable>

      <ul v-if="result?.recommendations.length" class="wi__recs">
        <li v-for="(rec, idx) in result.recommendations" :key="idx">{{ rec }}</li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.wi {
  min-width: 0;
  border-top: 1px solid var(--nt-border-1);
}

.wi__head {
  flex-wrap: nowrap;
}

.wi__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  height: 28px;
  padding: 0 12px;
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-bg-0);
  overflow-x: auto;
  scrollbar-width: none;
}

.wi__subbar::-webkit-scrollbar {
  display: none;
}

.wi__body {
  display: grid;
  gap: 10px;
  padding: 12px;
}

.presets {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.preset-btn {
  height: 22px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
  transition:
    background var(--nt-transition),
    border-color var(--nt-transition),
    color var(--nt-transition);
}

.preset-btn:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-3);
}

.preset-btn[aria-pressed='true'] {
  color: var(--nt-warn);
  border-color: color-mix(in srgb, var(--nt-warn) 55%, transparent);
  background: var(--nt-warn-soft);
}

.preset-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.preset-demo {
  margin-left: auto;
}

.sliders {
  display: grid;
  grid-template-columns: minmax(0, 1fr);
  gap: 8px;
  padding: 10px 12px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.slider-row {
  display: grid;
  grid-template-columns: 88px minmax(0, 1fr) 68px;
  align-items: center;
  gap: 10px;
  min-height: 24px;
}

.slider-row__label {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
  white-space: nowrap;
}

.slider-badge {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  height: 22px;
  padding: 0 7px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-inset, var(--nt-bg-0));
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.wi__kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 720px) {
  .wi__kpis {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
}

.wi__kpi {
  display: grid;
  gap: 4px;
  padding: 8px 10px;
  background: var(--nt-data-bg);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-m);
}

.wi__k {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.wi__v {
  font-size: var(--nt-fs-title);
  font-weight: 500;
  color: var(--nt-text-1);
}

.wi__note {
  margin: 0;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.wi__note[role='alert'] {
  color: var(--nt-warn);
  overflow-wrap: anywhere;
}

.lock-badge {
  margin-left: 6px;
}

.wi__recs {
  margin: 0;
  padding-left: 16px;
  display: grid;
  gap: 4px;
  font-size: var(--nt-fs-caption);
  line-height: 1.5;
  color: var(--nt-text-2);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.danger-txt {
  color: var(--nt-danger);
}
</style>
