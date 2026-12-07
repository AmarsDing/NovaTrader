<script setup lang="ts">
/**
 * ⑤ 复盘与绩效（曜石 B4，2026-12-07 重排为一张舱面）：
 * 顶带选复盘日 → 左：收盘定稿（情绪、封板、连板晋级率、题材）+ 复盘报告（程序版 / AI 日复盘 / AI 周报）
 * → 右：昨日涨停今日溢价 + 明日验证对账 + 策略绩效。严格遵循「没取到 ≠ 0」。
 */
import { computed, onMounted, ref } from 'vue'
import {
  generateAIReview,
  getFrozenEmotion,
  getProgramReview,
  listPredictionChecks,
  type FrozenEmotion,
  type PredictionCheck,
  type ProgramReview,
  type ReviewKind,
} from '@/api/brain'
import { getLadder, getLimitPremium, type LadderSummary, type PremiumSummary } from '@/api/market'
import { getStrategyPerformance, type StrategyPerformance } from '@/api/strategy'
import SymbolName from '@/display/SymbolName.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
import { useToast } from '@/ui/useToast'
import { useAuthStore } from '@/stores/auth'
import { messageOf, pnlClass, ppText, ratioPct } from '@/utils/format'
import { formatDate } from '@/utils/time'

const emit = defineEmits<{
  (e: 'inspect-symbol', code: string): void
  (e: 'open-panel', panelId: string): void
}>()

const auth = useAuthStore()
const toast = useToast()

const loading = ref(false)
const genBusy = ref(false)
const error = ref('')
const reviewDate = ref(formatDate(new Date()))
const reviewKind = ref<ReviewKind>('program')

const frozen = ref<FrozenEmotion | null>(null)
const review = ref<ProgramReview | null>(null)
const ladder = ref<LadderSummary | null>(null)
const premium = ref<PremiumSummary | null>(null)
const checks = ref<PredictionCheck[]>([])
const perf = ref<StrategyPerformance | null>(null)

interface ThemeTag {
  name: string
  count: number
}

interface SealQuality {
  oneSeal: number | null
  reSeal: number | null
  morningSeal: number | null
}

function parseJsonSafe<T>(raw: string): T | null {
  if (!raw) return null
  try {
    return JSON.parse(raw) as T
  } catch {
    return null
  }
}

const topThemes = computed<ThemeTag[]>(() => {
  if (!frozen.value?.themeTreeJson) return []
  const parsed = parseJsonSafe<unknown>(frozen.value.themeTreeJson)
  if (!parsed) return []
  if (Array.isArray(parsed)) {
    return parsed
      .map((item) => {
        const r = item as Record<string, unknown>
        const name = String(r.reason ?? r.theme ?? r.name ?? r.sector ?? '').trim()
        const count = Number(r.count ?? r.size ?? (Array.isArray(r.stocks) ? r.stocks.length : Array.isArray(r.symbols) ? r.symbols.length : 0))
        return { name, count: Number.isFinite(count) ? count : 0 }
      })
      .filter((t) => t.name && t.count > 0)
      .slice(0, 8)
  }
  if (typeof parsed === 'object') {
    return Object.entries(parsed as Record<string, unknown>)
      .map(([name, val]) => ({ name, count: Array.isArray(val) ? val.length : Number(val) || 0 }))
      .filter((t) => t.count > 0)
      .sort((a, b) => b.count - a.count)
      .slice(0, 8)
  }
  return []
})

const sealQuality = computed<SealQuality>(() => {
  const parsed = parseJsonSafe<Record<string, unknown>>(frozen.value?.sealQualityJson ?? '')
  if (!parsed) return { oneSeal: null, reSeal: null, morningSeal: null }
  const pickInt = (...keys: string[]): number | null => {
    for (const k of keys) {
      const n = Number(parsed[k])
      if (parsed[k] != null && Number.isFinite(n)) return n
    }
    return null
  }
  return {
    oneSeal: pickInt('never_broken', 'one_seal', 'oneSeal', 'solid', 'never_opened'),
    reSeal: pickInt('resealed', 're_seal', 'reSeal', 'rebound'),
    morningSeal: pickInt('early_seal', 'morning_seal', 'morningSeal', 'am_seal', 'early'),
  }
})

const availableDates = computed<string[]>(() => {
  const set = new Set<string>()
  if (premium.value?.tradeDate) set.add(premium.value.tradeDate)
  for (const d of premium.value?.days ?? []) if (d.tradeDate) set.add(d.tradeDate)
  for (const d of ladder.value?.days ?? []) if (d.tradeDate) set.add(d.tradeDate)
  for (const c of checks.value) if (c.checkDate) set.add(c.checkDate)
  return [...set].sort().reverse().slice(0, 7)
})

function sealRateFmt(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return '—'
  return v > 1 ? ppText(v, 1) : ratioPct(v, 1)
}

function pctFmt(ratio: number | null | undefined): string {
  if (ratio == null || !Number.isFinite(ratio)) return '—'
  const val = ratio * 100
  return `${val > 0 ? '+' : ''}${val.toFixed(2)}%`
}

async function loadDateSlices(day: string) {
  const [frozRes, revRes] = await Promise.allSettled([
    getFrozenEmotion(day),
    getProgramReview(day, reviewKind.value),
  ])
  frozen.value = frozRes.status === 'fulfilled' ? frozRes.value : null
  review.value = revRes.status === 'fulfilled' ? revRes.value : null
}

async function loadAll(explicitDate?: string) {
  loading.value = true
  error.value = ''
  const [ladRes, premRes, chkRes, perfRes] = await Promise.allSettled([
    getLadder(5),
    getLimitPremium(5, 16),
    listPredictionChecks(10),
    getStrategyPerformance(20),
  ])
  if (ladRes.status === 'fulfilled') ladder.value = ladRes.value
  if (premRes.status === 'fulfilled') premium.value = premRes.value
  if (chkRes.status === 'fulfilled') checks.value = chkRes.value
  if (perfRes.status === 'fulfilled') perf.value = perfRes.value

  // 非交易日（如周末）自动定位到最近一个有行情/复盘定稿的交易日，避免首屏落空 404。
  const targetDay =
    explicitDate ||
    (availableDates.value.includes(reviewDate.value) ? reviewDate.value : availableDates.value[0] || reviewDate.value)
  reviewDate.value = targetDay
  await loadDateSlices(targetDay)
  loading.value = false
}

async function switchDate(day: string) {
  if (!day || day === reviewDate.value) return
  reviewDate.value = day
  loading.value = true
  await loadDateSlices(day)
  loading.value = false
}

async function switchKind(kind: ReviewKind) {
  if (reviewKind.value === kind) return
  reviewKind.value = kind
  loading.value = true
  try {
    review.value = await getProgramReview(reviewDate.value, kind)
  } catch {
    review.value = null
  } finally {
    loading.value = false
  }
}

async function triggerAIReview() {
  if (auth.isViewer() || genBusy.value) return
  genBusy.value = true
  error.value = ''
  try {
    const kind = reviewKind.value === 'ai_week' ? 'ai_week' : 'ai'
    review.value = await generateAIReview(reviewDate.value, kind)
    reviewKind.value = kind
    toast.success('AI 复盘已生成', `日期：${reviewDate.value}`)
  } catch (err) {
    error.value = messageOf(err)
  } finally {
    genBusy.value = false
  }
}

onMounted(() => void loadAll())
</script>

<template>
  <div class="nd-deck nd-deck--halves">
    <div v-if="error" class="nd-error">
      <NtErrorGuide :error="error" retry="重新加载" :retry-loading="loading" @retry="loadAll(reviewDate)" />
    </div>

    <!-- 顶带：复盘日 -->
    <div class="nd-band nd-sec__head band">
      <h2 class="nd-sec__title">复盘日</h2>
      <div v-if="availableDates.length" class="nd-seg" role="group" aria-label="选择复盘日">
        <button
          v-for="d in availableDates"
          :key="d"
          type="button"
          class="nd-seg__btn nd-mono"
          :aria-pressed="reviewDate === d"
          @click="switchDate(d)"
        >{{ d.slice(5) }}</button>
      </div>
      <span v-else class="nd-sec__hint nd-mono">{{ reviewDate }}</span>
      <span class="nd-sec__hint">非交易日自动定位到最近一个有数据的交易日</span>
      <div class="nd-sec__meta">
        <button type="button" class="nd-link" @click="emit('open-panel', 'emotion-review')">完整复盘面板</button>
        <NtButton size="sm" :loading="loading" @click="loadAll(reviewDate)">刷新</NtButton>
      </div>
    </div>

    <!-- 左：收盘定稿 + 复盘报告 -->
    <div class="nd-pane">
      <section class="nd-sec" aria-label="收盘定稿">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">收盘定稿</h2>
          <span class="nd-sec__hint nd-mono">{{ reviewDate }}</span>
          <div class="nd-sec__meta">
            <span v-if="frozen?.partial" class="nd-tag nd-tag--warn">部分字段缺失</span>
          </div>
        </header>

        <div v-if="frozen" class="nd-kpis line">
          <div class="nd-kpi">
            <div class="nd-kpi__k">涨停 / 跌停</div>
            <div class="nd-kpi__v"><span :class="{ up: frozen.upCount != null }">{{ frozen.upCount ?? '—' }}</span><small>/</small><span :class="{ down: frozen.downCount != null }">{{ frozen.downCount ?? '—' }}</span></div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">封板率</div>
            <div class="nd-kpi__v">{{ sealRateFmt(frozen.sealRate) }}</div>
            <div class="nd-kpi__s">炸板 {{ frozen.brokenCount ?? '—' }} 家</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">空间最高板</div>
            <div class="nd-kpi__v accent">{{ frozen.maxHeight ?? '—' }}<small v-if="frozen.maxHeight != null">板</small></div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">一封 / 回封 / 早盘封</div>
            <div class="nd-kpi__v">{{ sealQuality.oneSeal ?? '—' }}<small> / </small>{{ sealQuality.reSeal ?? '—' }}<small> / </small>{{ sealQuality.morningSeal ?? '—' }}</div>
          </div>
        </div>
        <p v-else class="nd-blank">{{ reviewDate }} 没有收盘情绪定稿存档。</p>

        <div v-if="ladder?.total.length" class="promo">
          <div class="promo__head">
            <span class="promo__title">连板晋级率</span>
            <span class="nd-sec__hint">近 5 个交易日</span>
          </div>
          <div class="promo__grid">
            <div v-for="step in ladder.total" :key="step.fromHeight" class="promo__cell">
              <span class="promo__k">{{ step.fromHeight }} → {{ step.fromHeight + 1 }} 板</span>
              <strong class="nd-mono">{{ step.sample > 0 ? ratioPct(step.rate, 1) : '—' }}</strong>
              <span class="nd-bar"><i :style="{ width: `${step.sample > 0 ? Math.max(2, Math.round(step.rate * 100)) : 0}%` }" /></span>
              <span class="nd-mono promo__s">{{ step.succeeded }} / {{ step.sample }}</span>
            </div>
          </div>
        </div>

        <div v-if="topThemes.length" class="themes">
          <span class="themes__k">涨停题材</span>
          <span v-for="t in topThemes" :key="t.name" class="theme">{{ t.name }} <span class="nd-mono">{{ t.count }}</span></span>
        </div>
      </section>

      <section class="nd-sec" aria-label="复盘报告">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title" :class="{ 'nd-sec__title--ai': reviewKind !== 'program' }">
            <span v-if="reviewKind !== 'program'" aria-hidden="true">✦</span>复盘报告
          </h2>
          <div class="nd-seg" role="tablist" aria-label="复盘版本">
            <button type="button" role="tab" class="nd-seg__btn" :aria-selected="reviewKind === 'program'" @click="switchKind('program')">程序版</button>
            <button type="button" role="tab" class="nd-seg__btn" :aria-selected="reviewKind === 'ai'" @click="switchKind('ai')">AI 日复盘</button>
            <button type="button" role="tab" class="nd-seg__btn" :aria-selected="reviewKind === 'ai_week'" @click="switchKind('ai_week')">AI 周报</button>
          </div>
          <div class="nd-sec__meta">
            <NtButton v-if="!auth.isViewer()" size="sm" :loading="genBusy" @click="triggerAIReview">生成 AI 复盘</NtButton>
          </div>
        </header>

        <div v-if="review?.content" class="nd-sec__body">
          <pre class="review-pre">{{ review.content }}</pre>
          <div v-if="review.lessons.length" class="lessons">
            <span class="lessons__title">明日纪律</span>
            <ol class="lessons__list">
              <li v-for="(l, i) in review.lessons" :key="i"><span class="nd-mono">{{ String(i + 1).padStart(2, '0') }}</span><span>{{ l }}</span></li>
            </ol>
          </div>
        </div>
        <p v-else class="nd-blank">
          {{ reviewDate }} 还没有「{{ reviewKind === 'program' ? '程序版' : reviewKind === 'ai' ? 'AI 日复盘' : 'AI 周报' }}」。
        </p>
      </section>
    </div>

    <!-- 右：昨涨停溢价 + 对账 + 绩效 -->
    <div class="nd-pane">
      <section class="nd-sec" aria-label="昨日涨停今日溢价">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">昨日涨停，今天怎么走</h2>
          <span class="nd-sec__hint nd-mono">{{ premium?.tradeDate || '—' }}</span>
          <div class="nd-sec__meta">
            <span v-if="premium?.summary" class="nd-sec__hint">样本 <span class="nd-mono">{{ premium.summary.sample }}</span> · 再板 <span class="nd-mono up">{{ premium.summary.limitAgain }}</span></span>
          </div>
        </header>

        <div v-if="premium?.summary" class="nd-kpis line">
          <div class="nd-kpi">
            <div class="nd-kpi__k">开盘溢价</div>
            <div class="nd-kpi__v" :class="pnlClass(premium.summary.openAvg)">{{ pctFmt(premium.summary.openAvg) }}</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">最高溢价</div>
            <div class="nd-kpi__v" :class="pnlClass(premium.summary.highAvg)">{{ pctFmt(premium.summary.highAvg) }}</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">收盘溢价</div>
            <div class="nd-kpi__v" :class="pnlClass(premium.summary.hasClose ? premium.summary.closeAvg : null)">
              {{ premium.summary.hasClose ? pctFmt(premium.summary.closeAvg) : '—' }}
            </div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">收盘红盘率</div>
            <div class="nd-kpi__v">{{ premium.summary.hasClose ? ratioPct(premium.summary.closeWin, 1) : '—' }}</div>
          </div>
        </div>

        <table v-if="premium?.rows.length" class="nd-tbl">
          <thead>
            <tr>
              <th scope="col">标的</th>
              <th scope="col" class="r">连板</th>
              <th scope="col" class="r">开盘</th>
              <th scope="col" class="r">最高</th>
              <th scope="col" class="r">收盘</th>
              <th scope="col">次日</th>
            </tr>
          </thead>
          <tbody>
            <tr
              v-for="r in premium.rows.slice(0, 10)"
              :key="r.symbol"
              class="click-row"
              tabindex="0"
              title="到作战中枢快查盘口与风控试算"
              @click="emit('inspect-symbol', r.symbol)"
              @keydown.enter.prevent="emit('inspect-symbol', r.symbol)"
            >
              <td><SymbolName :code="r.symbol" mode="inline" :clickable="false" /></td>
              <td class="r nd-mono">{{ r.consecutive }} 板</td>
              <td class="r nd-mono" :class="pnlClass(r.openPremium)">{{ pctFmt(r.openPremium) }}</td>
              <td class="r nd-mono" :class="pnlClass(r.highPremium)">{{ pctFmt(r.highPremium) }}</td>
              <td class="r nd-mono" :class="pnlClass(r.hasClose ? r.closePremium : null)">{{ r.hasClose ? pctFmt(r.closePremium) : '—' }}</td>
              <td><span class="nd-state" :class="r.limitAgain ? 'nd-state--accent' : ''">{{ r.limitAgain ? '再涨停' : '非板' }}</span></td>
            </tr>
          </tbody>
        </table>
        <p v-else class="nd-blank">暂无昨日涨停溢价明细。</p>
      </section>

      <section class="nd-sec" aria-label="明日验证对账">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">候选池对账</h2>
          <span class="nd-sec__hint">前一天选的票，第二天真实表现 · 近 <span class="nd-mono">{{ checks.length }}</span> 期</span>
        </header>
        <table v-if="checks.length" class="nd-tbl">
          <thead>
            <tr>
              <th scope="col">信号日 → 验证日</th>
              <th scope="col" class="r">候选</th>
              <th scope="col" class="r">命中率</th>
              <th scope="col" class="r">平均涨幅</th>
              <th scope="col" class="r">再涨停</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="c in checks.slice(0, 6)" :key="`${c.signalDate}-${c.checkDate}`">
              <td class="nd-mono">{{ c.signalDate }} → {{ c.checkDate }}</td>
              <td class="r nd-mono">{{ c.candidateCount != null ? c.candidateCount : (c.missing.length ? `缺${c.missing.join('/')}` : '—') }}</td>
              <td class="r nd-mono">{{ ratioPct(c.hitRate, 1) }}</td>
              <td class="r nd-mono" :class="pnlClass(c.avgPct)">{{ pctFmt(c.avgPct) }}</td>
              <td class="r nd-mono">{{ c.relimitCount ?? '—' }}</td>
            </tr>
          </tbody>
        </table>
        <p v-else class="nd-blank">暂无对账记录。</p>
      </section>

      <section class="nd-sec" aria-label="策略绩效">
        <header class="nd-sec__head">
          <h2 class="nd-sec__title">策略绩效</h2>
          <span class="nd-sec__hint">近 20 笔已闭环成交</span>
          <div class="nd-sec__meta">
            <span v-if="perf && perf.sample > 0 && perf.sample < 20" class="nd-tag nd-tag--warn">样本 {{ perf.sample }} 笔，不足 20</span>
            <button type="button" class="nd-link" @click="emit('open-panel', 'backtest')">回测与进化</button>
          </div>
        </header>
        <div v-if="perf && perf.sample > 0" class="nd-kpis line">
          <div class="nd-kpi">
            <div class="nd-kpi__k">样本</div>
            <div class="nd-kpi__v">{{ perf.sample }}<small>笔</small></div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">胜率</div>
            <div class="nd-kpi__v">{{ ratioPct(perf.winRate, 1) }}</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">盈亏比</div>
            <div class="nd-kpi__v">{{ perf.plRatio.toFixed(2) }}</div>
          </div>
          <div class="nd-kpi">
            <div class="nd-kpi__k">最大回撤</div>
            <div class="nd-kpi__v down">{{ ratioPct(perf.maxDrawdown, 2) }}</div>
          </div>
        </div>
        <p v-else class="nd-blank">已闭环交易样本不足（0 笔）。模拟盘有平仓成交后会自动算胜率和盈亏比，不拿 0 顶替。</p>
      </section>
    </div>
  </div>
</template>

<style scoped>
.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.accent {
  color: var(--nt-accent);
}

.band {
  flex-wrap: wrap;
}

.line {
  border-top: 1px solid var(--nt-border-0);
}

.promo {
  padding: 12px var(--nt-gutter, 20px) 16px;
  border-top: 1px solid var(--nt-border-0);
}

.promo__head {
  display: flex;
  align-items: baseline;
  gap: 12px;
}

.promo__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.promo__grid {
  margin-top: 12px;
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(112px, 1fr));
  gap: 16px;
}

.promo__cell {
  display: grid;
  gap: 4px;
  min-width: 0;
}

.promo__k {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.promo__cell strong {
  font-size: var(--nt-fs-num-lg);
  line-height: 24px;
  font-weight: 500;
  color: var(--nt-text-1);
}

.promo__cell .nd-bar > i {
  background: var(--nt-up);
}

.promo__s {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.themes {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
  padding: 12px var(--nt-gutter, 20px) 16px;
  border-top: 1px solid var(--nt-border-0);
}

.themes__k {
  margin-right: 4px;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.theme {
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
  height: 24px;
  padding: 0 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-caption);
  line-height: 24px;
  color: var(--nt-text-1);
}

.theme .nd-mono {
  color: var(--nt-text-3);
}

.review-pre {
  margin: 0;
  max-height: 480px;
  overflow: auto;
  padding: 12px 16px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-bg-0);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-caption);
  line-height: 20px;
  color: var(--nt-text-1);
  white-space: pre-wrap;
  word-break: break-word;
}

.lessons {
  margin-top: 16px;
}

.lessons__title {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.lessons__list {
  margin: 8px 0 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: 8px;
}

.lessons__list li {
  display: grid;
  grid-template-columns: 24px minmax(0, 1fr);
  gap: 8px;
  font-size: var(--nt-fs-body);
  line-height: 20px;
  color: var(--nt-text-1);
  text-wrap: pretty;
}

.lessons__list .nd-mono {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}
</style>
