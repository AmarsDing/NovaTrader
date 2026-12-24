<script setup lang="ts">
/**
 * 个股全景 · 基本面：身份与估值、质量 KPI（ROE / 毛利率 / 净利率 / OCF÷NI / 营收同比 / 目标价空间）、
 * 未来 60 日排雷日历（解禁 / 减持 / 业绩窗）、财务排雷（业绩预告 / 快报 / 指标，修复 null 净利同比误染红）、
 * 研报预期（3 位小数目标价）、AH 溢价。
 * 各块独立取数并走 withOfflineSettlement，严守「没取到 ≠ 0」：缺失指标一律以 NtMissing（—）呈现。
 */
import { computed, ref, watch } from 'vue'
import { CALENDAR_KIND_LABEL, listCalendar, type CalendarEvent } from '@/api/intel'
import {
  getAHPremium,
  getFactors,
  getFinanceBrief,
  getQuote,
  getReportEstimates,
  type AHPremium,
  type FactorPoint,
  type FinanceBrief,
  type QuoteView,
  type ReportEstimates,
} from '@/api/market'
import NtBadge from '@/ui/NtBadge.vue'
import NtHint from '@/ui/NtHint.vue'
import NtMissing from '@/ui/NtMissing.vue'
import { useSecurityStore } from '@/stores/security'
import { FINANCE_KIND, rangeStart, sameSymbol, summarizeEstimates } from '@/view/panorama'
import { compactAmount, pnlClass, price, ratioPct } from '@/utils/format'
import { withOfflineSettlement } from '@/utils/offline-guard'
import { serverNow } from '@/utils/server-clock'
import { formatDate } from '@/utils/time'

const props = defineProps<{ code: string }>()
const security = useSecurityStore()

type Cell<T> = { state: 'loading' | 'ok' | 'error'; data: T | null }
const fin = ref<Cell<FinanceBrief>>({ state: 'loading', data: null })
const est = ref<Cell<ReportEstimates>>({ state: 'loading', data: null })
const ah = ref<Cell<AHPremium>>({ state: 'loading', data: null })
const quote = ref<Cell<QuoteView>>({ state: 'loading', data: null })
const fundFactors = ref<Cell<FactorPoint[]>>({ state: 'loading', data: null })
const calEvents = ref<Cell<CalendarEvent[]>>({ state: 'loading', data: null })
let seq = 0

function track<T>(fn: (signal: AbortSignal) => Promise<T>, target: { value: Cell<T> }, my: number) {
  return withOfflineSettlement(fn, { fastFailIfOffline: false }).then((settled) => {
    if (my !== seq) return
    if (settled.ok) target.value = { state: 'ok', data: settled.data }
    else target.value = { state: 'error', data: null }
  })
}

watch(
  () => props.code,
  (code) => {
    if (!code) return
    const my = ++seq
    const today = formatDate(serverNow())
    fin.value = { state: 'loading', data: null }
    est.value = { state: 'loading', data: null }
    ah.value = { state: 'loading', data: null }
    quote.value = { state: 'loading', data: null }
    fundFactors.value = { state: 'loading', data: null }
    calEvents.value = { state: 'loading', data: null }
    security.ensure([code])
    void track((signal) => getFinanceBrief(code, 4, { signal }), fin, my)
    void track((signal) => getReportEstimates(code, 120, { signal }), est, my)
    void track((signal) => getAHPremium(code, { signal }), ah, my)
    void track((signal) => getQuote(code, { signal }), quote, my)
    void track((signal) => getFactors(code, 'fundamental', { signal }), fundFactors, my)
    void track(
      (signal) => listCalendar({ symbol: code, start: today, end: rangeStart(today, -60), signal }),
      calEvents,
      my,
    )
  },
  { immediate: true },
)

const basic = computed(() => (props.code ? security.get(props.code) : undefined))
const estSum = computed(() => summarizeEstimates(est.value.data?.rows ?? []))
const riskyForecast = (t: string) => /预减|首亏|续亏|增亏|略减/.test(t)

const minefieldCalendar = computed(() => {
  const rows = calEvents.value.data ?? []
  return rows
    .filter((e) => sameSymbol(e.symbol, props.code) && ['unlock', 'holding_decrease', 'earnings'].includes(e.kind))
    .slice(0, 6)
})

const factorMap = computed<Record<string, number | null>>(() => {
  const rows = fundFactors.value.data ?? []
  const row = rows.find((r) => sameSymbol(r.symbol, props.code)) ?? rows[0]
  if (!row) return {}
  const out: Record<string, number | null> = {}
  for (const item of row.values) {
    out[item.name.toLowerCase()] = item.value
  }
  return out
})

function pickFactor(...keys: string[]): number | null {
  const map = factorMap.value
  for (const k of keys) {
    const val = map[k.toLowerCase()]
    if (val != null && Number.isFinite(val)) return val
  }
  return null
}

function pickFromFinanceSummary(pattern: RegExp): number | null {
  const rows = fin.value.data?.rows ?? []
  for (const row of rows) {
    if (!row.summary) continue
    const m = pattern.exec(row.summary)
    if (m && m[1]) {
      const parsed = Number(m[1])
      if (Number.isFinite(parsed)) return parsed
    }
  }
  return null
}

/** 质量 KPIs（严守 没取到 != 0，缺失一律为 null 交 NtMissing 呈现） */
const roePct = computed<number | null>(
  () => pickFactor('roe', 'roe_ttm', 'diluted_roe', 'weighted_roe') ?? pickFromFinanceSummary(/ROE[^-\d]{0,6}(-?\d+(?:\.\d+)?)\s*%?/i),
)
const grossMarginPct = computed<number | null>(
  () =>
    pickFactor('gross_margin', 'grossprofit_margin', 'gross_profit_margin') ??
    pickFromFinanceSummary(/毛利率[^-\d]{0,6}(-?\d+(?:\.\d+)?)\s*%?/),
)
const netMarginPct = computed<number | null>(
  () =>
    pickFactor('net_margin', 'netprofit_margin', 'net_profit_margin') ??
    pickFromFinanceSummary(/净利率[^-\d]{0,6}(-?\d+(?:\.\d+)?)\s*%?/),
)
const ocfToNi = computed<number | null>(
  () =>
    pickFactor('ocf_ni', 'ocf_to_ni', 'ocf_net_profit_ratio', 'cash_quality') ??
    pickFromFinanceSummary(/OCF\/NI[^-\d]{0,6}(-?\d+(?:\.\d+)?)/i),
)
const revenueYoyPct = computed<number | null>(
  () =>
    pickFactor('revenue_yoy', 'rev_yoy', 'or_yoy', 'total_revenue_yoy') ??
    pickFromFinanceSummary(/营收同比[^-\d]{0,6}([+-]?\d+(?:\.\d+)?)\s*%?/),
)

const spotPrice = computed<number | null>(() => {
  const last = quote.value.data?.last
  return last != null && Number.isFinite(last) && last > 0 ? last : null
})

const targetPriceMid = computed<number | null>(() => {
  const lo = estSum.value.aimLow
  const hi = estSum.value.aimHigh
  if (lo != null && hi != null && lo > 0 && hi > 0) return (lo + hi) / 2
  if (lo != null && lo > 0) return lo
  if (hi != null && hi > 0) return hi
  return null
})

const targetUpsidePct = computed<number | null>(() => {
  if (spotPrice.value === null || targetPriceMid.value === null) return null
  return (targetPriceMid.value / spotPrice.value - 1) * 100
})

function yoyText(v: number | null): string {
  if (v == null) return '—'
  return `${v > 0 ? '+' : ''}${v.toFixed(1)}%`
}

function pctPlain(v: number | null): string {
  if (v == null) return '—'
  return `${v.toFixed(1)}%`
}
</script>

<template>
  <div class="pano-root">
    <section class="pano-sec">
      <h3 class="pano-sec__t">
        估值与质量核心 KPI
        <NtHint text="结构化基本面质量与研报目标价空间；任一指标未采集时严格显「—」，绝不以 0 替代。" />
        <span class="pano-meta">security 字典 · 研报 · 财务</span>
      </h3>

      <div class="pano-kpi-grid" aria-label="基本面质量核心指标">
        <div class="pano-kpi">
          <span class="pano-kpi__label">ROE</span>
          <span v-if="roePct !== null" class="pano-kpi__val" :class="roePct >= 15 ? 'up' : ''">{{ pctPlain(roePct) }}</span>
          <NtMissing v-else label="—" />
        </div>
        <div class="pano-kpi">
          <span class="pano-kpi__label">毛利率 / 净利率</span>
          <span v-if="grossMarginPct !== null || netMarginPct !== null" class="pano-kpi__val">
            {{ pctPlain(grossMarginPct) }} / {{ pctPlain(netMarginPct) }}
          </span>
          <NtMissing v-else label="—" />
        </div>
        <div class="pano-kpi">
          <span class="pano-kpi__label">现金流质量 OCF/NI</span>
          <span v-if="ocfToNi !== null" class="pano-kpi__val" :class="ocfToNi >= 1 ? 'up' : ocfToNi < 0.7 ? 'warn' : ''">
            {{ ocfToNi.toFixed(2) }}x
          </span>
          <NtMissing v-else label="—" />
        </div>
        <div class="pano-kpi">
          <span class="pano-kpi__label">营收同比 YoY</span>
          <span v-if="revenueYoyPct !== null" class="pano-kpi__val" :class="pnlClass(revenueYoyPct)">
            {{ yoyText(revenueYoyPct) }}
          </span>
          <NtMissing v-else label="—" />
        </div>
        <div class="pano-kpi">
          <span class="pano-kpi__label">一致目标价空间</span>
          <span
            v-if="targetUpsidePct !== null"
            class="pano-kpi__val"
            :class="pnlClass(targetUpsidePct)"
          >
            {{ yoyText(targetUpsidePct) }}
          </span>
          <NtMissing v-else label="—" />
          <span v-if="targetPriceMid !== null" class="pano-kpi__sub pano-mono">中值 {{ price(targetPriceMid, code) }}</span>
        </div>
        <div class="pano-kpi">
          <span class="pano-kpi__label">PE(TTM) / PB</span>
          <span v-if="basic?.peTtm || basic?.pb" class="pano-kpi__val">
            {{ basic?.peTtm ? basic.peTtm.toFixed(1) : '—' }} / {{ basic?.pb ? basic.pb.toFixed(2) : '—' }}
          </span>
          <NtMissing v-else label="—" />
        </div>
      </div>

      <dl class="pano-kv">
        <div><dt>市场</dt><dd>{{ basic?.market || '—' }}</dd></div>
        <div><dt>行业</dt><dd>{{ basic?.industry || '—' }}</dd></div>
        <div><dt>流通市值</dt><dd v-if="basic?.circMv">{{ compactAmount(basic.circMv) }}</dd><dd v-else><NtMissing label="—" /></dd></div>
        <div><dt>总市值</dt><dd v-if="basic?.totalMv">{{ compactAmount(basic.totalMv) }}</dd><dd v-else><NtMissing label="—" /></dd></div>
      </dl>
    </section>

    <!-- 未来 60 日排雷窗口（解禁 / 减持 / 业绩披露，纯真实日历数据） -->
    <section class="pano-sec" aria-label="未来 60 日排雷日历">
      <h3 class="pano-sec__t">
        未来 60 日排雷窗口（解禁 / 减持 / 业绩）
        <NtHint text="来自 ListCalendar 真实事件日历，重点排查限售解禁、大股东减持与业绩披露窗口。" />
      </h3>
      <p v-if="calEvents.state === 'loading'" class="pano-muted">日历读取中…</p>
      <p v-else-if="calEvents.state === 'error'" class="pano-muted">事件日历接口未返回</p>
      <p v-else-if="!minefieldCalendar.length" class="pano-muted">未来 60 日无解禁、减持或业绩披露日程</p>
      <ul v-else class="cal-list">
        <li v-for="e in minefieldCalendar" :key="e.id" class="cal-row">
          <NtBadge :tone="e.kind === 'unlock' ? 'danger' : e.kind === 'holding_decrease' ? 'warn' : 'accent'">
            {{ CALENDAR_KIND_LABEL[e.kind] || e.kind }}
          </NtBadge>
          <span class="pano-mono t3">{{ e.date }}</span>
          <span class="cal-row__title">{{ e.title }}</span>
        </li>
      </ul>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">
        财务排雷
        <NtHint text="最近 4 个报告期的业绩预告、业绩快报与财务指标披露。预减、首亏、续亏、增亏标为风险。" />
      </h3>
      <p v-if="fin.state === 'loading'" class="pano-muted">读取中</p>
      <p v-else-if="fin.state === 'error'" class="pano-muted">财务披露没有返回</p>
      <p v-else-if="!fin.data?.rows.length" class="pano-muted">最近 4 个报告期没有披露记录</p>
      <table v-else class="pano-tbl">
        <thead>
          <tr><th>报告期</th><th>类型</th><th class="r">净利润</th><th class="r">同比</th><th>说明</th></tr>
        </thead>
        <tbody>
          <tr v-for="(r, i) in fin.data.rows" :key="`${r.endDate}-${r.kind}-${i}`">
            <td class="pano-mono">{{ r.endDate }}</td>
            <td>
              {{ FINANCE_KIND[r.kind] || r.kind }}
              <span v-if="r.forecastType" class="nd-tag" :class="riskyForecast(r.forecastType) ? 'nd-tag--danger' : 'nd-tag--ok'">{{ r.forecastType }}</span>
            </td>
            <td class="r pano-mono">{{ compactAmount(r.netProfit) }}</td>
            <td class="r pano-mono" :class="pnlClass(r.netProfitYoy)">{{ yoyText(r.netProfitYoy) }}</td>
            <td class="wrap">{{ r.summary || '—' }}</td>
          </tr>
        </tbody>
      </table>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">
        研报预期
        <NtHint text="近 120 天券商研报的盈利预测。每家机构每个年度只取最新一份；分歧度 =（最高 − 最低）÷ 中位数，越大说明机构看法越不一致。" />
        <span v-if="est.data?.found" class="pano-meta">{{ estSum.orgCount }} 家机构 · 最新 {{ estSum.latestDate }}</span>
      </h3>
      <p v-if="est.state === 'loading'" class="pano-muted">读取中</p>
      <p v-else-if="est.state === 'error'" class="pano-muted">研报预期没有返回</p>
      <p v-else-if="!est.data?.found || !est.data.rows.length" class="pano-muted">近 120 天没有券商覆盖</p>
      <template v-else>
        <table v-if="estSum.years.length" class="pano-tbl">
          <thead>
            <tr><th>年度</th><th class="r">机构</th><th class="r">EPS 中位数</th><th class="r">最低 – 最高</th><th class="r">分歧度</th></tr>
          </thead>
          <tbody>
            <tr v-for="y in estSum.years" :key="y.year">
              <td class="pano-mono">{{ y.year }}</td>
              <td class="r pano-mono">{{ y.orgs }}</td>
              <td class="r pano-mono">{{ y.epsMedian != null ? y.epsMedian.toFixed(2) : '—' }}</td>
              <td class="r pano-mono">{{ y.epsMin != null ? y.epsMin.toFixed(2) : '—' }} – {{ y.epsMax != null ? y.epsMax.toFixed(2) : '—' }}</td>
              <td class="r pano-mono" :class="y.dispersion != null && y.dispersion > 0.3 ? 'warn' : ''">{{ ratioPct(y.dispersion, 0) }}</td>
            </tr>
          </tbody>
        </table>
        <dl class="pano-kv kv-gap">
          <div><dt>目标价区间</dt><dd>{{ estSum.aimLow != null ? `${price(estSum.aimLow, code)} – ${price(estSum.aimHigh, code)}` : '—' }}</dd></div>
          <div><dt>给目标价的研报</dt><dd>{{ estSum.aimCount }}</dd></div>
          <div v-for="r in estSum.ratings.slice(0, 3)" :key="r.rating"><dt>评级「{{ r.rating }}」</dt><dd>{{ r.count }} 家</dd></div>
        </dl>
        <ul v-if="estSum.changes.length" class="changes">
          <li v-for="c in estSum.changes" :key="c.org + c.date">
            <span class="pano-mono t3">{{ c.date }}</span> {{ c.org }}：{{ c.from }} → <strong>{{ c.to }}</strong>
          </li>
        </ul>
      </template>
    </section>

    <section class="pano-sec">
      <h3 class="pano-sec__t">
        AH 溢价
        <NtHint text="A 股价格 ÷（H 股价格 × 港币汇率）− 1。正数表示 A 股比 H 股贵。三个报价各自的时刻可能不一致。" />
      </h3>
      <p v-if="ah.state === 'loading'" class="pano-muted">读取中</p>
      <p v-else-if="ah.state === 'error'" class="pano-muted">AH 溢价没有返回</p>
      <p v-else-if="ah.data?.status === 'no_pair'" class="pano-muted">没有对应的 H 股</p>
      <p v-else-if="ah.data?.status !== 'ok'" class="pano-muted">{{ ah.data?.reason || '报价不全，算不出溢价' }}</p>
      <dl v-else class="pano-kv">
        <div><dt>H 股</dt><dd>{{ ah.data.hName || ah.data.hCode }}</dd></div>
        <div><dt>溢价</dt><dd :class="pnlClass(ah.data.premiumPct)">{{ yoyText(ah.data.premiumPct) }}</dd></div>
        <div><dt>A / H 比价</dt><dd>{{ ah.data.ratio != null ? ah.data.ratio.toFixed(3) : '—' }}</dd></div>
        <div><dt>H 股价（港元）</dt><dd>{{ price(ah.data.hPrice) }}</dd></div>
      </dl>
    </section>
  </div>
</template>

<style scoped>
.kv-gap {
  margin-top: 12px;
}

.cal-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.cal-row {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 26px;
  font-size: var(--nt-fs-caption);
  border-bottom: 1px solid var(--nt-border-0);
}

.cal-row__title {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--nt-text-1);
}

.changes {
  display: grid;
  gap: 4px;
  margin: 12px 0 0;
  padding: 0;
  list-style: none;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.t3 {
  color: var(--nt-text-3);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.warn {
  color: var(--nt-warn);
}
</style>
