<script setup lang="ts">
/**
 * 风控链面板（M08）：全量 R01–R19 规则链可视化 + 实时限额水位 + 当日拒绝明细 + 手动预检。
 * - 自动从 SymbolStore 填充当前标的，并支持 consumePanelParams / onPanelParams 外部预填（autoExecute: false）；
 * - 所有网络请求包裹 withOfflineSettlement()，严守「没取到 ≠ 0」。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import * as httpApi from '@/api/http'
import {
  getRejectRecords,
  getRejectTrend,
  getRiskLimits,
  previewOrder,
  RISK_RULE_CATALOG,
  RULE_UNCHECKED,
  type PreviewReply,
  type RejectRecordItem,
  type RejectTrend,
  type RiskLimitItem,
  type RuleHit,
} from '@/api/risk'
import { useAccountStore } from '@/stores/account'
import { useAuthStore } from '@/stores/auth'
import { useRiskStore } from '@/stores/risk'
import { useSymbolStore } from '@/stores/symbol'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtHint from '@/ui/NtHint.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSelect from '@/ui/NtSelect.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { statusOf } from '@/ui/status-map'
import { clock, messageOf, price as formatPrice } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { normalizeCode } from '@/utils/symbol'
import { consumePanelParams, onPanelParams } from '@/workspace/panel-bus'

const auth = useAuthStore()
const accountStore = useAccountStore()
const risk = useRiskStore()
const symbolStore = useSymbolStore()

const hasHttpApiError = typeof (httpApi as Record<string, unknown>).ApiError === 'function'
async function safeSettle<T>(task: () => Promise<T>, force = false) {
  if (hasHttpApiError) {
    return withOfflineSettlement(task, { timeoutMs: 3500, fastFailIfOffline: !force })
  }
  try {
    const data = await task()
    return { ok: true as const, data, offline: false as const, reason: '' }
  } catch (err) {
    return { ok: false as const, offline: false as const, error: err, reason: messageOf(err) }
  }
}

const book = ref<'SIM' | 'LIVE'>(accountStore.book === 'LIVE' ? 'LIVE' : 'SIM')
const symbol = ref(symbolStore.code || '')
const side = ref('BUY')
const price = ref('')
const qty = ref('')
const checking = ref(false)
const loadingMeta = ref(false)
const error = ref('')
const offlineReason = ref('')
const result = ref<(PreviewReply & { at: string }) | null>(null)
let formRevision = 0
watch([book, symbol, side, price, qty], () => {
  formRevision++
  result.value = null
  error.value = ''
})

const userEditedSymbol = ref(false)
let disposed = false

watch(
  () => symbolStore.code,
  (next) => {
    if (next && (!symbol.value.trim() || !userEditedSymbol.value)) {
      symbol.value = next
    }
  },
)

function applyPanelParams(params: Record<string, unknown>) {
  const pSym = params.symbol
  if (typeof pSym === 'string' && pSym.trim()) {
    const norm = normalizeCode(pSym)
    if (norm) {
      symbol.value = norm
      userEditedSymbol.value = true
    }
  }
  const pSide = typeof params.side === 'string' ? params.side.toUpperCase() : ''
  if (pSide === 'BUY' || pSide === 'SELL') side.value = pSide
  if (params.price != null && Number.isFinite(Number(params.price)) && Number(params.price) > 0) {
    price.value = String(params.price)
  }
  const rawQty = params.qty ?? params.volume
  if (rawQty != null && Number.isFinite(Number(rawQty)) && Number(rawQty) > 0) {
    qty.value = String(rawQty)
  }
  const rawBook = typeof (params.book ?? params.account_type) === 'string'
    ? String(params.book ?? params.account_type).toUpperCase()
    : ''
  if (rawBook === 'SIM' || rawBook === 'LIVE') book.value = rawBook
  /* 严格 autoExecute: false：仅预填预检表单，绝不自动提交 */
}

const offPanelParams = onPanelParams('risk-chain', applyPanelParams)

/** R01–R19 完整规则目录（排除 R00 仅作输入守卫，同时如预检命中 R00 也会自动呈现）。 */
const catalogRules = computed(() => RISK_RULE_CATALOG.filter((r) => r.code !== 'R00'))

/** 当前风控阈值（R 系列参数）。 */
const paramRows = computed(() =>
  Object.entries(risk.params)
    .map(([key, value]) => ({ key, value: String(value ?? '—') }))
    .sort((a, b) => a.key.localeCompare(b.key)),
)

const buyLimit = computed(() => {
  const v = risk.params['max_daily_buys']
  return v == null ? null : String(v)
})

const canCheck = computed(() => /^\d{6}\.(SZ|SH|BJ)$/i.test(symbol.value.trim()) && Number(price.value) > 0 && Number(qty.value) >= 100)

async function runCheck() {
  if (!canCheck.value || checking.value) return
  const revision = formRevision
  checking.value = true
  result.value = null
  error.value = ''
  // 正式 check 会写入审计，放行后还会预留额度。此处只允许干跑试算。
  const res = await safeSettle(
    () =>
      previewOrder({
        client_order_id: `preview-${Date.now()}`,
        account_type: book.value,
        symbol: symbol.value.trim().toUpperCase(),
        side: side.value.toLowerCase(),
        price: Number(price.value),
        volume: Number(qty.value),
        source: 'manual',
        operator: auth.operatorName || 'admin',
      }),
    true,
  )
  checking.value = false
  if (disposed || revision !== formRevision) return
  if (res.ok) {
    result.value = { ...res.data, at: new Date().toISOString() }
    offlineReason.value = ''
  } else if (res.offline) {
    offlineReason.value = res.reason
  } else {
    error.value = res.reason
  }
}

const hits = computed(() => result.value?.hits ?? [])
const hitMap = computed(() => {
  const m = new Map<string, RuleHit>()
  for (const h of hits.value) {
    if (h.code) m.set(h.code.toUpperCase(), h)
  }
  return m
})
const passedCount = computed(() => hits.value.filter((h) => h.pass && !h.unchecked).length)
const uncheckedCount = computed(() => hits.value.filter((h) => h.unchecked).length)

/** 今日规则拦截统计（BE-11）。 */
const todayReject = ref<RejectTrend | null>(null)
const todaySummary = computed(() => {
  const day = todayReject.value?.trend[0]
  if (!day || !day.checks) return null
  return { checks: day.checks, rejected: day.rejected, pct: +(day.rejectRate * 100).toFixed(1) }
})
const ruleRejectMap = computed(() => {
  const m = new Map<string, number>()
  for (const r of todayReject.value?.topRules ?? []) {
    if (r.rule && r.count !== null && r.count > 0) m.set(r.rule.toUpperCase(), r.count)
  }
  return m
})

/** 实时限额水位（getRiskLimits，含 R18 HHI / R19 CVaR）。 */
const limits = ref<RiskLimitItem[]>([])
interface LimitRow extends Record<string, unknown> {
  key: string
  name: string
  usedText: string
  limitText: string
  ratioPct: number | null
  note: string
}
const limitColumns: NtTableColumn<LimitRow>[] = [
  { key: 'name', title: '限额项', width: '160px' },
  { key: 'usedText', title: '当前用量', align: 'right', mono: true, width: '96px' },
  { key: 'limitText', title: '上限', align: 'right', mono: true, width: '96px' },
  { key: 'ratioPct', title: '水位', kind: 'progress', progressMax: 100, width: '112px' },
  { key: 'note', title: '备注' },
]

function formatLimitVal(v: number | null, unit: string): string {
  if (v == null) return '—'
  if (unit === '%' || unit === 'pct') return `${(v * 100).toFixed(2)}%`
  return Number.isInteger(v) ? String(v) : v.toFixed(3)
}

const limitRows = computed<LimitRow[]>(() =>
  limits.value.map((item) => ({
    key: item.key,
    name: item.name || item.key,
    usedText: formatLimitVal(item.used, item.unit),
    limitText: formatLimitVal(item.limit, item.unit),
    ratioPct: item.ratio != null ? Math.max(0, Math.min(100, item.ratio * 100)) : null,
    note: item.note || '—',
  })),
)

/** 今日拒绝明细（getRejectRecords）。 */
const rejectItems = ref<RejectRecordItem[]>([])
interface RejectRow extends Record<string, unknown> {
  rowKey: string
  at: string
  symbol: string
  side: string
  price: string
  rule: string
  reason: string
}
const rejectColumns: NtTableColumn<RejectRow>[] = [
  { key: 'at', title: '时间', mono: true, width: '76px' },
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', width: '140px' },
  { key: 'side', title: '方向', width: '56px' },
  { key: 'price', title: '价', align: 'right', mono: true, width: '74px' },
  { key: 'rule', title: '规则', mono: true, width: '110px' },
  { key: 'reason', title: '原因' },
]
const rejectRows = computed<RejectRow[]>(() =>
  rejectItems.value.map((it, idx) => ({
    rowKey: it.clientOrderId || `${it.createdAt}-${idx}`,
    at: it.createdAt ? clock(it.createdAt) : '—',
    symbol: it.symbol || '—',
    side: it.side === 'buy' ? '买入' : it.side === 'sell' ? '卖出' : (it.side || '—'),
    price: formatPrice(it.price, it.symbol),
    rule: it.rule ? `${it.rule} ${it.ruleName}`.trim() : '—',
    reason: it.reason || '—',
  })),
)

/** 完整 R01–R19 合并视图：预检未跑时显示全目录与今日拦截次数，预检后叠加通过/阻断状态。 */
const cvarUnchecked = computed(() => {
  const item = limits.value.find((it) => it.key === 'risk.max_portfolio_cvar')
  return Boolean(item && item.used == null)
})
const chainRows = computed(() => {
  const base = catalogRules.value.map((meta) => {
    const hit = hitMap.value.get(meta.code)
    // R19 目前不参与逐笔检查，结果里没有它；没有收益数据时直说没核对，不留空让人当成通过。
    const r19Missing = meta.code === 'R19' && !hit && cvarUnchecked.value
    return {
      code: meta.code,
      name: hit?.name || meta.name,
      effect: meta.effect,
      summary: meta.summary,
      highlight: Boolean(meta.highlight),
      checked: Boolean(hit),
      pass: hit ? hit.pass : null,
      unchecked: Boolean(hit?.unchecked) || r19Missing,
      detail: hit?.detail || (r19Missing ? `${RULE_UNCHECKED}：持仓历史收益与波动率` : ''),
      todayCount: ruleRejectMap.value.get(meta.code) ?? 0,
    }
  })
  const r00Hit = hitMap.value.get('R00')
  if (r00Hit) {
    base.unshift({
      code: 'R00',
      name: r00Hit.name || '输入无效',
      effect: '阻断',
      summary: '委托参数缺失、格式非法或审计链不可用（Fail-Closed）',
      highlight: true,
      checked: true,
      pass: r00Hit.pass,
      unchecked: false,
      detail: r00Hit.detail,
      todayCount: ruleRejectMap.value.get('R00') ?? 0,
    })
  }
  return base
})

/** 至少成功读到过一次。没读到就不许写「0 条 / 没有拒绝」：接口挂了和今天真没拦截是两回事。 */
const rejectsLoaded = ref(false)
const limitsLoaded = ref(false)

async function refreshAll(force = false) {
  loadingMeta.value = true
  const [riskRes, trendRes, limitsRes, rejectsRes] = await Promise.all([
    safeSettle(() => risk.refresh(), force),
    safeSettle(() => getRejectTrend('', 1), force),
    safeSettle(() => getRiskLimits(book.value), force),
    safeSettle(() => getRejectRecords({ days: 1, limit: 20, accountType: book.value }), force),
  ])
  loadingMeta.value = false
  if (disposed) return
  if (trendRes.ok) todayReject.value = trendRes.data
  if (limitsRes.ok) {
    limits.value = limitsRes.data
    limitsLoaded.value = true
  }
  if (rejectsRes.ok) {
    rejectItems.value = rejectsRes.data.items
    rejectsLoaded.value = true
  }
  if (riskRes.ok || trendRes.ok || limitsRes.ok || rejectsRes.ok) {
    offlineReason.value = ''
  } else if (riskRes.offline || trendRes.offline || limitsRes.offline || rejectsRes.offline) {
    offlineReason.value = riskRes.reason || trendRes.reason || limitsRes.reason || rejectsRes.reason
  }
}

watch(book, () => {
  // 换账本后旧账本的明细不能冒充新账本的
  rejectsLoaded.value = false
  limitsLoaded.value = false
  void refreshAll()
})

onMounted(() => {
  const staged = consumePanelParams('risk-chain')
  if (staged) applyPanelParams(staged)
  if (!symbol.value.trim() && symbolStore.code) symbol.value = symbolStore.code
  void refreshAll()
})

onBeforeUnmount(() => {
  disposed = true
  offPanelParams()
})
</script>

<template>
  <div class="nt-page rc">
    <header class="nt-card-head rc-head">
      <div class="rc-head__left">
        <h1 class="nt-title">风控链 R01–R19</h1>
        <NtHint text="覆盖 R01–R19 完整风控规则链（含 R14 程序化交易自设保守线、R17 危机流动性降仓、R18 HHI 集中度、R19 组合 CVaR）、实时限额水位与当日拒绝明细。" />
        <NtBadge tone="neutral" class="mono">{{ risk.mode || '—' }}</NtBadge>
        <NtBadge v-if="risk.killActive" :tone="statusOf('risk.killswitch').tone" dot>Kill Switch {{ statusOf('risk.killswitch').text }}</NtBadge>
        <NtBadge v-if="risk.marketBreaker" :tone="statusOf('risk.breaker').tone">{{ statusOf('risk.breaker').text }} {{ risk.marketBreaker }}</NtBadge>
        <span v-if="risk.buysToday != null" class="meta">买入 {{ risk.buysToday }}/{{ buyLimit ?? '未设' }}</span>
        <span v-if="todaySummary" class="meta">
          校验 {{ todaySummary.checks }} · 拦截 {{ todaySummary.rejected }}（{{ todaySummary.pct }}%）
        </span>
      </div>
      <div class="rc-head__right">
        <NtButton size="sm" variant="ghost" :loading="loadingMeta" @click="refreshAll(true)">刷新</NtButton>
      </div>
    </header>

    <div v-if="offlineReason" class="rc-offline" role="status">
      <span>风控服务离线收敛：{{ offlineReason }}</span>
      <NtButton size="sm" variant="ghost" @click="refreshAll(true)">重试</NtButton>
    </div>

    <section class="nt-terminal-card rc-card">
      <div class="nt-card-head">
        <h2 class="nt-panel__title">订单预检</h2>
        <span class="nt-note">仅预检试算，不提交真实委托</span>
      </div>
      <div class="form">
        <NtSelect
          v-model="book"
          :options="[
            { value: 'SIM', label: 'SIM 模拟' },
            { value: 'LIVE', label: 'LIVE 实盘' },
          ]"
        />
        <NtInput
          v-model="symbol"
          placeholder="000001.SZ"
          mono
          class="form__symbol"
          @update:model-value="userEditedSymbol = true"
        />
        <NtSelect
          v-model="side"
          :options="[
            { value: 'BUY', label: '买入' },
            { value: 'SELL', label: '卖出' },
          ]"
        />
        <NtInput v-model="price" placeholder="价格" type="number" class="form__num" />
        <NtInput v-model="qty" placeholder="数量" type="number" class="form__num" />
        <NtButton size="sm" variant="primary" :loading="checking" :disabled="!canCheck" @click="runCheck">预检</NtButton>
      </div>
      <NtErrorGuide :error="error" />
    </section>

    <section class="nt-terminal-card rc-card">
      <div class="nt-card-head">
        <div class="rc-head__left">
          <h2 class="nt-panel__title">R01–R19 规则链</h2>
          <template v-if="result">
            <NtBadge :tone="result.approved ? statusOf('risk.precheck.pass').tone : statusOf('risk.precheck.blocked').tone">
              {{ result.approved ? statusOf('risk.precheck.pass').text : statusOf('risk.precheck.blocked').text }}
            </NtBadge>
            <span class="meta">
              {{ passedCount }}/{{ hits.length }} 通过<template v-if="uncheckedCount"> · {{ uncheckedCount }} 条缺数据未核对</template> · {{ clock(result.at) || '时点未返回' }}
              <template v-if="result.blockRule"> · 拦截 {{ result.blockRule }}</template>
              <template v-if="result.adjusted && result.volume != null"> · 缩量至 {{ result.volume }} 股</template>
            </span>
          </template>
        </div>
      </div>
      <p v-if="result?.reason" class="detail">{{ result.reason }}</p>
      <ol class="chain">
        <li
          v-for="row in chainRows"
          :key="row.code"
          class="chain__step"
          :class="{
            blocked: row.checked && row.pass === false,
            passed: row.checked && row.pass === true && !row.unchecked,
            unchecked: row.unchecked,
            highlight: row.highlight,
          }"
        >
          <span class="chain__code">{{ row.code }}</span>
          <span class="chain__name">{{ row.name }}</span>
          <span class="chain__effect">{{ row.effect }}</span>
          <span class="chain__summary">{{ row.detail || row.summary }}</span>
          <span v-if="row.todayCount > 0" class="chain__today">今日拦截 {{ row.todayCount }}</span>
          <span class="chain__verdict" :title="row.unchecked ? RULE_UNCHECKED : undefined">
            {{ row.unchecked ? '未核对' : row.pass === true ? '✓' : row.pass === false ? '✗' : '·' }}
          </span>
        </li>
      </ol>
    </section>

    <div class="rc-grid">
      <section class="nt-terminal-card rc-card">
        <div class="nt-card-head">
          <h2 class="nt-panel__title">实时限额水位（{{ book }}）</h2>
          <span class="meta">{{ limitsLoaded ? `${limitRows.length} 项` : '没取到' }}</span>
        </div>
        <NtTable
          :columns="limitColumns"
          :rows="limitRows"
          row-key="key"
          dense
          :empty="loadingMeta ? '读取中…' : '限额水位未返回'"
        />
      </section>

      <section class="nt-terminal-card rc-card">
        <div class="nt-card-head">
          <h2 class="nt-panel__title">当前阈值参数</h2>
          <span class="meta">{{ paramRows.length }} 项</span>
        </div>
        <p v-if="!paramRows.length" class="nt-empty">阈值未返回——点右上角刷新重试</p>
        <ul v-else class="params">
          <li v-for="row in paramRows" :key="row.key">
            <span class="params__k">{{ row.key }}</span>
            <b>{{ row.value }}</b>
          </li>
        </ul>
      </section>
    </div>

    <section class="nt-terminal-card rc-card">
      <div class="nt-card-head">
        <h2 class="nt-panel__title">当日拒绝明细（{{ book }}）</h2>
        <span class="meta">{{ rejectsLoaded ? `${rejectRows.length} 条` : '没取到' }}</span>
      </div>
      <NtTable
        :columns="rejectColumns"
        :rows="rejectRows"
        row-key="rowKey"
        dense
        :empty="loadingMeta ? '读取中…' : rejectsLoaded ? '今天没有委托被风控拦下' : '拦截记录没取到，不代表今天没有被拦的委托；点右上角刷新重试'"
      />
    </section>
  </div>
</template>

<style scoped>
.rc {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.rc-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 34px;
  flex-wrap: nowrap;
}

.rc-head__left {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
  overflow: hidden;
}

.rc-head__right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.rc-offline {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 45%, var(--nt-border-1));
  background: var(--nt-warn-soft);
  font-size: var(--nt-fs-caption);
  color: var(--nt-warn);
}

.rc-card {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px;
}

.rc-grid {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 8px;
}

@media (max-width: 960px) {
  .rc-grid {
    grid-template-columns: 1fr;
  }
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.meta {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.params {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(180px, 1fr));
  gap: 6px;
}

.params li {
  display: flex;
  gap: 8px;
  align-items: baseline;
  font-size: var(--nt-fs-caption);
  padding: 4px 8px;
  background: var(--nt-bg-2);
  border-radius: var(--nt-radius-s);
}

.params__k {
  color: var(--nt-text-3);
  font-family: var(--nt-font-mono);
}

.params b {
  margin-left: auto;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-weight: 500;
  color: var(--nt-text-1);
}

.form {
  display: flex;
  gap: 8px;
  flex-wrap: wrap;
  align-items: center;
}

.form__symbol {
  width: 140px;
}

.form__num {
  width: 108px;
}

.detail {
  margin: 0;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.chain {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(300px, 1fr));
  gap: 4px;
}

.chain__step {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-caption);
  min-width: 0;
}

.chain__step.highlight {
  border-color: color-mix(in srgb, var(--nt-accent) 35%, var(--nt-border-1));
}

.chain__step.passed {
  border-color: color-mix(in srgb, var(--nt-success) 40%, var(--nt-border-1));
}

.chain__step.blocked {
  border-color: color-mix(in srgb, var(--nt-danger) 55%, transparent);
  background: color-mix(in srgb, var(--nt-danger) 8%, transparent);
}

.chain__code {
  font-family: var(--nt-font-mono);
  font-weight: 600;
  color: var(--nt-text-2);
  min-width: 2.6em;
  flex-shrink: 0;
}

.chain__name {
  color: var(--nt-text-1);
  font-weight: 500;
  white-space: nowrap;
  flex-shrink: 0;
}

.chain__effect {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  padding: 0 4px;
  white-space: nowrap;
  flex-shrink: 0;
}

.chain__summary {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.chain__verdict {
  font-family: var(--nt-font-mono);
  color: var(--nt-text-3);
  flex-shrink: 0;
}

.chain__step.passed .chain__verdict {
  color: var(--nt-success);
}

.chain__step.unchecked .chain__verdict {
  color: var(--nt-warn);
}
.chain__step.blocked .chain__verdict {
  color: var(--nt-danger);
}

.chain__today {
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
  border: 1px solid color-mix(in srgb, var(--nt-warn) 45%, var(--nt-border-1));
  border-radius: var(--nt-radius-s);
  padding: 0 4px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
  flex-shrink: 0;
}
</style>
