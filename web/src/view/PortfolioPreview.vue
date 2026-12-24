<script setup lang="ts">
/**
 * 组合离散整手 / T+1 影子预览（Wave 2 Track D）：
 * - 模式 A（runId）：兼容 ResearchJobs，按需调用 previewPortfolio(runId) 核算原研究任务与最新 SIM 账本；
 * - 模式 B（matrixBridge）：承接 PortfolioMatrixCard 周度重配 / ETF 轮动目标权重，使用 ashare-lot.ts
 *   执行离散 A 股整手、T+1 冻结（「今买次日可卖」）与 ¥5 最低佣金摩擦影子模拟；
 * - 统一收口 Obsidian .nt-terminal-card + 单行 34px .nt-card-head，始终保持 autoExecute: false（绝不直接下单）。
 */
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { previewPortfolio, type AllocationPreview } from '@/api/allocation'
import { useAccountStore } from '@/stores/account'
import { amount, clock, messageOf, price, ratioPct } from '@/utils/format'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import SymbolName from '@/display/SymbolName.vue'
import { simulateDiscreteRebalance, type MatrixRebalanceBridge } from '@/view/risk-scenario'

const props = withDefaults(
  defineProps<{
    runId?: string
    matrixBridge?: MatrixRebalanceBridge | null
  }>(),
  {
    runId: '',
    matrixBridge: null,
  },
)

const account = useAccountStore()

const preview = ref<AllocationPreview | null>(null)
const busy = ref(false)
const error = ref('')
let generation = 0
let disposed = false

watch(
  () => props.runId,
  () => {
    generation++
    preview.value = null
    error.value = ''
    busy.value = false
  },
  { flush: 'sync' },
)

async function load() {
  if (busy.value || !props.runId) return
  const run = ++generation
  const id = props.runId
  busy.value = true
  error.value = ''
  preview.value = null
  try {
    const r = await previewPortfolio(id)
    if (!disposed && run === generation) preview.value = r
  } catch (e) {
    if (!disposed && run === generation) error.value = messageOf(e)
  } finally {
    if (!disposed && run === generation) busy.value = false
  }
}

const matrixSim = computed(() => {
  if (!props.matrixBridge) return null
  return simulateDiscreteRebalance(
    props.matrixBridge,
    account.positions,
    account.cash,
    account.equity,
  )
})

onBeforeUnmount(() => {
  disposed = true
  generation++
})
</script>

<template>
  <section class="portfolio-preview nt-terminal-card" aria-label="组合股数影子预览">
    <header class="nt-card-head">
      <div class="nt-card-head__left">
        <h4 class="nt-card-head__title">
          {{ matrixBridge && !runId ? '矩阵重配 · 离散整手 / T+1 模拟' : '影子权重 → 股数与现金' }}
        </h4>
        <NtBadge tone="neutral">影子模拟 · 不下单</NtBadge>
      </div>
      <div class="nt-card-head__actions">
        <NtButton v-if="runId" size="sm" :loading="busy" @click="load">按最新 SIM 账本核算</NtButton>
        <NtHint
          text="按 A 股板块手数（主板/创业 100 股、科创 ≥200 股、北交 ≥100 股）、T+1 可卖冻结与 ¥5 最低佣金摩擦核算影子仓位；仅生成待审模拟结果（autoExecute: false），绝不自动下单。"
        />
      </div>
    </header>

    <div class="pp__body">
      <!-- 模式 B：PortfolioMatrixCard 桥接的离散整手 / T+1 模拟 -->
      <template v-if="matrixBridge && matrixSim && !runId">
        <p class="conclusion" :class="{ blocked: matrixSim.t1BlockedCount > 0 || matrixSim.unpricedCount > 0 }">
          <template v-if="matrixSim.rows.length === 0">
            当前账本无持仓且未选定标的权重，暂无需调整离散整手。
          </template>
          <template v-else-if="matrixSim.t1BlockedCount > 0 || matrixSim.unpricedCount > 0">
            存在 {{ matrixSim.t1BlockedCount }} 项 T+1 锁仓约束 / {{ matrixSim.unpricedCount }} 项缺价未计（仅影子模拟，不自动下单）
          </template>
          <template v-else>
            离散整手与 T+1 约束已核验（仅影子模拟，实际执行须经信号、计划授权与 R01–R19 风控链）
          </template>
        </p>

        <div class="metrics nt-tabular">
          <div>
            <span>参考权益（{{ matrixBridge.book || 'SIM' }}）</span>
            <b>{{ matrixSim.equity != null ? amount(matrixSim.equity) : '—' }}</b>
          </div>
          <div>
            <span>可用现金 / 买入资金缺口</span>
            <b>
              {{ matrixSim.availableCash != null ? amount(matrixSim.availableCash) : '—' }} /
              {{ matrixSim.fundingGap != null ? amount(matrixSim.fundingGap) : '—' }}
            </b>
          </div>
          <div>
            <span>模拟买入 / 卖出名义</span>
            <b>{{ amount(matrixSim.buyNotional) }} / {{ amount(matrixSim.sellNotional) }}</b>
          </div>
          <div>
            <span>¥5 最低佣金触发笔数</span>
            <b :class="matrixSim.minCommHits > 0 ? 'warn' : ''">{{ matrixSim.minCommHits }}</b>
          </div>
        </div>

        <div v-if="matrixSim.rows.length" class="table-wrap">
          <table class="nd-tbl pp__tbl">
            <thead>
              <tr>
                <th scope="col">证券 / 板块</th>
                <th scope="col" class="r">目标权 / 预测权</th>
                <th scope="col" class="r">现持 / 目标股数</th>
                <th scope="col" class="r">可卖 / T+1 冻结</th>
                <th scope="col" class="r">模拟买 / 卖（股）</th>
                <th scope="col">约束与摩擦说明</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in matrixSim.rows" :key="r.symbol">
                <td>
                  <SymbolName :code="r.symbol" mode="inline" />
                  <small>{{ r.boardLabel }} · 起买 {{ r.minLot }}</small>
                </td>
                <td class="r nt-tabular">
                  {{ ratioPct(r.targetWeight, 1) }} / {{ r.projectedWeight != null ? ratioPct(r.projectedWeight, 1) : '—' }}
                </td>
                <td class="r nt-tabular">{{ r.currentQty }} / {{ r.targetQty ?? '—' }}</td>
                <td class="r nt-tabular">
                  {{ r.availableToSell }} /
                  <span :class="r.t1Locked > 0 ? 'warn' : ''">{{ r.t1Locked }}</span>
                </td>
                <td class="r nt-tabular">{{ r.buyQty }} / {{ r.sellQty }}</td>
                <td>
                  <b :class="r.status === 'ready' ? '' : 'warn'">{{ r.note }}</b>
                  <small v-if="r.minCommWarning" class="warn">{{ r.minCommWarning }}</small>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>

      <!-- 模式 A：研究任务 runId 驱动的后端影子预览（完全向后兼容） -->
      <template v-else>
        <p class="nt-note">
          读取原研究任务与当前行情，核算整手、T+1、费用、冻结和集中度。这里只生成待审建议，实际执行须有独立信号、计划授权与最终风控。
        </p>
        <NtErrorGuide :error="error" />
        <template v-if="preview">
          <p class="conclusion" :class="{ blocked: !preview.allocation_ready }">
            {{
              preview.allocation_ready ? '离散约束已核验，仍需审阅和最终风控' : '当前组合存在阻断或未知，暂不能按目标调整'
            }}
          </p>
          <p v-if="preview.research.fixture_type" class="warn">
            研究输入标记 {{ preview.research.fixture_type }}；此结果不作为真实市场推荐。
          </p>
          <div class="metrics">
            <div>
              <span>按当前报价计算的权益</span><b>{{ amount(preview.summary.fresh_equity) }}</b>
            </div>
            <div>
              <span>可用 / 冻结现金</span>
              <b>{{ amount(preview.summary.available_cash) }} / {{ amount(preview.summary.frozen_cash) }}</b>
            </div>
            <div>
              <span>规则保留现金 / 预估费用</span>
              <b>{{ amount(preview.summary.required_cash) }} / {{ amount(preview.summary.estimated_fees) }}</b>
            </div>
            <div>
              <span>买入资金缺口</span><b>{{ amount(preview.summary.buy_funding_gap) }}</b>
            </div>
          </div>
          <p
            v-for="c in preview.summary.constraints"
            :key="c.code + c.message"
            class="constraint"
            :class="{ warn: c.status !== 'passed' }"
          >
            {{ c.status === 'passed' ? '已核验' : c.status === 'unknown' ? '待核验' : '阻断' }} · {{ c.message }}
          </p>
          <div class="table-wrap">
            <table>
              <thead>
                <tr>
                  <th>证券 / 目标权重</th>
                  <th>当前 / 目标股数</th>
                  <th>当前可卖 / T+1 / 冻结</th>
                  <th>买 / 卖差额（待审）</th>
                  <th>参考价 / 源时间</th>
                  <th>状态与原因</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="r in preview.rows" :key="r.symbol">
                  <td>
                    <SymbolName :code="r.symbol" /><small>{{ ratioPct(r.target_weight) }}</small>
                  </td>
                  <td>{{ r.current_quantity }} / {{ r.target_quantity ?? '—' }}</td>
                  <td>{{ r.available_to_sell }} / {{ r.t1_locked }} / {{ r.frozen_sell }}</td>
                  <td>{{ r.buy_quantity }} / {{ r.sell_quantity }}</td>
                  <td>
                    {{ price(r.reference_price) }}<small>{{ clock(r.source_time) || '源时间未知' }}</small>
                  </td>
                  <td>
                    <b>{{ r.status === 'ready' ? '基础约束已核' : r.status === 'unknown' ? '待核验' : '阻断' }}</b>
                    <small v-for="reason in r.reasons" :key="reason">{{ reason }}</small>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <p class="nt-note">
            股数取整后的权重偏差 {{ ratioPct(preview.summary.residual_weight) }} · 换手
            {{ ratioPct(preview.summary.turnover) }}。未成交卖出款不会提前作为买入资金。
          </p>
          <details>
            <summary>当前事实与执行边界</summary>
            <p>
              核算 {{ clock(preview.formed_at) }} · SIM 快照 {{ preview.account_generation }} · 配置 v{{
                preview.config_revision
              }}
            </p>
            <p v-for="u in preview.unknowns" :key="u">{{ u }}</p>
            <p>后续必需：{{ preview.execution_requirements.join('、') }}。</p>
            <code>{{ preview.research.result_hash }}</code>
          </details>
        </template>
      </template>
    </div>
  </section>
</template>

<style scoped>
.portfolio-preview {
  margin-top: var(--nt-sp-3);
}

.pp__body {
  display: flex;
  flex-direction: column;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-3);
  min-width: 0;
}

.nt-note {
  margin: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.conclusion {
  margin: 0;
  color: var(--nt-accent);
  font-weight: 600;
  font-size: var(--nt-fs-caption);
}

.conclusion.blocked {
  color: var(--nt-warn);
}

.metrics {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: var(--nt-sp-2);
}

.metrics > div {
  padding: 6px 8px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.metrics span {
  display: block;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.metrics b {
  display: block;
  font: var(--nt-fs-body) var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  margin-top: 2px;
  color: var(--nt-text-1);
}

.constraint,
details {
  margin: 0;
  font-size: var(--nt-fs-micro);
  line-height: 1.6;
  color: var(--nt-text-2);
}

.warn {
  color: var(--nt-warn);
}

.table-wrap {
  overflow-x: auto;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-bg);
}

table {
  width: 100%;
  white-space: nowrap;
  border-collapse: collapse;
  font: var(--nt-fs-caption) var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

th,
td {
  text-align: left;
  padding: 6px 8px;
  border-bottom: 1px solid var(--nt-border-0);
  vertical-align: top;
}

th,
small {
  color: var(--nt-text-2);
}

small {
  display: block;
  margin-top: 2px;
  font-size: var(--nt-fs-micro);
}

summary {
  cursor: pointer;
  color: var(--nt-text-1);
}

code {
  overflow-wrap: anywhere;
}
</style>
