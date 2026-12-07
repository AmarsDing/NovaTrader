<script setup lang="ts">
/**
 * 风控链面板（M08）：R01–R16 规则链可视化 + 手动预检。
 * 对一笔假设订单跑 /api/risk/check，逐条显示规则通过/拦截情况。
 */
import { computed, onMounted, ref } from 'vue'
import { checkOrder, getRejectTrend, type RejectTrend, type RuleHit } from '@/api/risk'
import { useAuthStore } from '@/stores/auth'
import { useRiskStore } from '@/stores/risk'
import NtBadge from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import NtInput from '@/ui/NtInput.vue'
import NtSelect from '@/ui/NtSelect.vue'
import { statusOf } from '@/ui/status-map'
import { clock, messageOf } from '@/utils/format'

const auth = useAuthStore()
const risk = useRiskStore()

const book = ref('SIM')
const symbol = ref('')
const side = ref('BUY')
const price = ref('')
const qty = ref('')
const checking = ref(false)
const error = ref('')
const result = ref<{
  pass: boolean
  rule: string
  detail: string
  hits: RuleHit[]
  traceId: string
  at: string
} | null>(null)

/** 当前风控阈值（R 系列参数），「风控夹了多少」直接读这里。 */
const paramRows = computed(() =>
  Object.entries(risk.params)
    .map(([key, value]) => ({ key, value: String(value ?? '—') }))
    .sort((a, b) => a.key.localeCompare(b.key)),
)

/** 今日买入上限读参数册（原来 /5 硬编码，参数改了文案就撒谎）；
 *  键=配置目录 risk.max_daily_buys；键不存在即缺失显「未设」，不猜一个数冒充。 */
const buyLimit = computed(() => {
  const v = risk.params['max_daily_buys']
  return v == null ? null : String(v)
})

const canCheck = computed(() => /^\d{6}\.(SZ|SH|BJ)$/i.test(symbol.value.trim()) && Number(price.value) > 0 && Number(qty.value) >= 100)

async function runCheck() {
  if (!canCheck.value) return
  checking.value = true
  error.value = ''
  try {
    const reply = await checkOrder({
      client_order_id: `preview-${Date.now()}`,
      account_type: book.value,
      symbol: symbol.value.trim().toUpperCase(),
      side: side.value.toLowerCase(),
      price: Number(price.value),
      volume: Number(qty.value),
      source: 'manual',
      operator: auth.operatorName || 'admin',
    })
    result.value = { ...reply, at: new Date().toISOString() }
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    checking.value = false
  }
}

const hits = computed(() => result.value?.hits ?? [])
const passedCount = computed(() => hits.value.filter((h) => h.pass).length)

/** FE-R1：今日规则拦截徽标（BE-11，end 空=今天、days=1）；接口失败静默降级，不挡预检主流程。 */
const todayReject = ref<RejectTrend | null>(null)
const todaySummary = computed(() => {
  const day = todayReject.value?.trend[0]
  if (!day || !day.checks) return null
  return { checks: day.checks, rejected: day.rejected, pct: +(day.rejectRate * 100).toFixed(1) }
})
/** rule code → 今日拦截次数，预检结果链节点上叠加徽标用。 */
const ruleRejectMap = computed(() => {
  const m = new Map<string, number>()
  for (const r of todayReject.value?.topRules ?? []) {
    if (r.rule && r.count !== null && r.count > 0) m.set(r.rule, r.count)
  }
  return m
})

onMounted(() => {
  void risk.refresh()
  getRejectTrend('', 1)
    .then((res) => { todayReject.value = res })
    .catch(() => { todayReject.value = null })
})
</script>

<template>
  <div class="nt-page">
    <header class="nt-head">
      <div>
        <h1 class="nt-title">风控链 R01–R16</h1>
        <p class="nt-note">
          当前模式 <b>{{ risk.mode || '—' }}</b>
          <!-- Kill Switch/熔断章词与 tone 取自 risk 册（§7.1，一字锁定）：killswitch 已触发 danger（L4 等级不降）、
               breaker 行情熔断 warn；「Kill Switch」固定标识与熔断器名动态后缀按原样拼接，原信息不丢。 -->
          <NtBadge v-if="risk.killActive" :tone="statusOf('risk.killswitch').tone" dot>Kill Switch {{ statusOf('risk.killswitch').text }}</NtBadge>
          <NtBadge v-if="risk.marketBreaker" :tone="statusOf('risk.breaker').tone">{{ statusOf('risk.breaker').text }} {{ risk.marketBreaker }}</NtBadge>
          <span v-if="risk.buysToday != null" class="meta">今日已买入 {{ risk.buysToday }}/{{ buyLimit ?? '上限未设' }}</span>
          <!-- FE-R1 今日校验/拦截汇总（BE-11 单日窗口） -->
          <span v-if="todaySummary" class="meta">
            今日校验 {{ todaySummary.checks }} · 拦截 {{ todaySummary.rejected }}（{{ todaySummary.pct }}%）
          </span>
        </p>
      </div>
    </header>

    <section class="nt-panel">
      <h2 class="nt-panel__title">当前阈值</h2>
      <p v-if="!paramRows.length" class="nt-empty">阈值未返回——风控参数服务无应答，点命令面板「刷新账户 / 行情 / 风控 / 模型」重试</p>
      <ul v-else class="params">
        <li v-for="row in paramRows" :key="row.key">
          <span class="params__k">{{ row.key }}</span>
          <b>{{ row.value }}</b>
        </li>
      </ul>
    </section>

    <section class="nt-panel">
      <h2 class="nt-panel__title">订单预检</h2>
      <div class="form">
        <NtSelect
          v-model="book"
          :options="[
            { value: 'SIM', label: 'SIM 模拟' },
            { value: 'LIVE', label: 'LIVE 实盘' },
          ]"
        />
        <NtInput v-model="symbol" placeholder="000001.SZ" class="form__symbol" />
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

    <section v-if="result" class="nt-panel">
      <h2 class="nt-panel__title">
        结果
        <!-- 预检结果章词/tone 取自 risk.precheck 册二态（§7.1，一字锁定）：通过 success / 拦截 danger。 -->
        <NtBadge :tone="result.pass ? statusOf('risk.precheck.pass').tone : statusOf('risk.precheck.blocked').tone">
          {{ result.pass ? statusOf('risk.precheck.pass').text : statusOf('risk.precheck.blocked').text }}
        </NtBadge>
      </h2>
      <p class="nt-note">
        {{ passedCount }}/{{ hits.length }} 条规则通过 · {{ clock(result.at) || '时点未返回' }}
        <span v-if="result.rule"> · 拦截规则 {{ result.rule }}</span>
      </p>
      <p v-if="result.detail" class="detail">{{ result.detail }}</p>
      <ol class="chain">
        <li v-for="hit in hits" :key="hit.code" class="chain__step" :class="{ blocked: !hit.pass }">
          <span class="chain__code">{{ hit.code }}</span>
          <span class="chain__name">{{ hit.name }}</span>
          <span v-if="ruleRejectMap.get(hit.code)" class="chain__today">今日拦截 {{ ruleRejectMap.get(hit.code) }}</span>
          <span class="chain__verdict">{{ hit.pass ? '✓' : '✗' }}</span>
          <span v-if="hit.detail" class="chain__detail">{{ hit.detail }}</span>
        </li>
      </ol>
      <p v-if="!hits.length" class="nt-note">后端未返回逐条明细（pass={{ result.pass }}）。</p>
    </section>
  </div>
</template>

<style scoped>
.meta {
  margin-left: 8px;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  color: var(--nt-text-2);
}

.params {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(200px, 1fr));
  gap: 8px;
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
  width: 150px;
}

.form__num {
  width: 110px;
}

.detail {
  margin: 0 0 8px;
  font-size: var(--nt-fs-body);
  color: var(--nt-text-1);
}

.chain {
  list-style: none;
  margin: 0;
  padding: 0;
  display: grid;
  gap: 4px;
}

.chain__step {
  display: flex;
  align-items: baseline;
  gap: 8px;
  padding: 8px 12px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-body);
}

.chain__step.blocked {
  border-color: color-mix(in srgb, var(--nt-danger) 50%, transparent);
  background: color-mix(in srgb, var(--nt-danger) 6%, transparent);
}

.chain__code {
  font-family: var(--nt-font-mono);
  color: var(--nt-text-3);
  min-width: 3em;
}

.chain__name {
  color: var(--nt-text-1);
  flex: 1;
}

.chain__verdict {
  font-family: var(--nt-font-mono);
  color: var(--nt-success);
}

.chain__today {
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  padding: 0 4px;
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.chain__step.blocked .chain__verdict {
  color: var(--nt-danger);
}

.chain__detail {
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}
</style>
