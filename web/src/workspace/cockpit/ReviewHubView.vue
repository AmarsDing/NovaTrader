<script setup lang="ts">
/**
 * ⑤ 复盘与绩效（NovaTrader Next V3）：
 * 对标「开盘啦复盘 + 掘金量化绩效报告」，将盘后情绪定稿、连板天梯晋级率、
 * 昨涨停今溢价排行、程序/AI 复盘报告、明日验证对账表与策略绩效收敛为一屏闭环。
 * 严格遵循「没取到 ≠ 0」与 --nt-* 视觉令牌规范。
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
  <div class="rev-wrap">
    <NtErrorGuide :error="error" retry="重新加载" :retry-loading="loading" @retry="loadAll(reviewDate)" />

    <!-- Header Strip: Trading Day Switcher -->
    <section class="glass-card rev-bar">
      <div class="title-group">
        <span class="icon-seat" aria-hidden="true">❖</span>
        <div>
          <h2>盘后复盘定稿与策略绩效闭环</h2>
          <p>对标短线实战复盘：收盘情绪定稿 · 连板晋级率 · 昨板溢价 · 程序/AI 复盘 · 明日验证对账</p>
        </div>
      </div>

      <div class="date-strip">
        <button
          v-for="d in availableDates"
          :key="d"
          type="button"
          class="date-chip mono"
          :class="{ active: reviewDate === d }"
          @click="switchDate(d)"
        >
          {{ d }}
        </button>
        <NtButton size="sm" :loading="loading" @click="loadAll(reviewDate)">刷新</NtButton>
        <NtButton size="sm" variant="quiet" @click="emit('open-panel', 'emotion-review')">完整复盘面板 →</NtButton>
      </div>
    </section>

    <div class="rev-grid">
      <!-- LEFT: Frozen Emotion + Ladder Progression + Program/AI Review -->
      <div class="rev-col">
        <section class="glass-card">
          <header class="card-head">
            <div>
              <h3>情绪定稿与连板结构（{{ reviewDate }}）</h3>
              <p class="sub">收盘冻结口径 + 近 5 交易日连板晋级率</p>
            </div>
            <span v-if="frozen?.partial" class="warn-pill">部分字段缺失</span>
          </header>

          <div v-if="frozen" class="kpi-grid">
            <div class="kpi-box">
              <span>涨停 / 跌停</span>
              <strong class="mono">
                <em class="up">{{ frozen.upCount ?? '—' }}</em> / <em class="down">{{ frozen.downCount ?? '—' }}</em>
              </strong>
            </div>
            <div class="kpi-box">
              <span>封板率 / 炸板</span>
              <strong class="mono">{{ sealRateFmt(frozen.sealRate) }} · {{ frozen.brokenCount ?? '—' }}</strong>
            </div>
            <div class="kpi-box">
              <span>空间最高板</span>
              <strong class="mono accent">{{ frozen.maxHeight != null ? `${frozen.maxHeight} 板` : '—' }}</strong>
            </div>
            <div class="kpi-box">
              <span>封单质量（一封 / 回封 / 早盘）</span>
              <strong class="mono">
                {{ sealQuality.oneSeal ?? '—' }} / {{ sealQuality.reSeal ?? '—' }} / {{ sealQuality.morningSeal ?? '—' }}
              </strong>
            </div>
          </div>
          <p v-else class="empty-note">{{ reviewDate }} 暂无收盘情绪定稿存档。</p>

          <div v-if="ladder?.total.length" class="ladder-strip">
            <div v-for="step in ladder.total" :key="step.fromHeight" class="ladder-card">
              <div class="ladder-card__top">
                <strong>{{ step.fromHeight }}→{{ step.fromHeight + 1 }} 板晋级</strong>
                <span class="mono rate">{{ step.sample > 0 ? ratioPct(step.rate, 1) : '无样本' }}</span>
              </div>
              <div class="ladder-bar">
                <span :style="{ width: `${step.sample > 0 ? Math.max(4, Math.round(step.rate * 100)) : 0}%` }" />
              </div>
              <span class="mono ladder-sub">{{ step.succeeded }} / {{ step.sample }} 只成功晋级</span>
            </div>
          </div>

          <div v-if="topThemes.length" class="theme-row">
            <span class="sub">涨停题材归并 Top</span>
            <div class="theme-chips">
              <span v-for="t in topThemes" :key="t.name" class="theme-pill">
                {{ t.name }} <strong class="mono">{{ t.count }}</strong>
              </span>
            </div>
          </div>
        </section>

        <section class="glass-card ai-card">
          <header class="card-head">
            <div>
              <h3>复盘报告（{{ reviewDate }}）</h3>
              <p class="sub">程序版八格硬读数与分段式 AI 复盘同屏切换</p>
            </div>
            <div class="kind-bar">
              <button
                type="button"
                class="kind-chip"
                :class="{ active: reviewKind === 'program' }"
                @click="switchKind('program')"
              >
                程序版
              </button>
              <button
                type="button"
                class="kind-chip"
                :class="{ active: reviewKind === 'ai' }"
                @click="switchKind('ai')"
              >
                AI 日复盘
              </button>
              <button
                type="button"
                class="kind-chip"
                :class="{ active: reviewKind === 'ai_week' }"
                @click="switchKind('ai_week')"
              >
                AI 周报
              </button>
              <NtButton v-if="!auth.isViewer()" size="sm" :loading="genBusy" @click="triggerAIReview">
                生成 AI 复盘
              </NtButton>
            </div>
          </header>

          <div v-if="review?.content" class="review-body">
            <pre class="review-pre">{{ review.content }}</pre>
            <div v-if="review.lessons.length" class="lessons-box">
              <strong>明日纪律与教训要点</strong>
              <ul>
                <li v-for="(l, i) in review.lessons" :key="i">{{ l }}</li>
              </ul>
            </div>
          </div>
          <p v-else class="empty-note">
            {{ reviewDate }} 尚未生成「{{ reviewKind === 'program' ? '程序版' : reviewKind === 'ai' ? 'AI 日复盘' : 'AI 周报' }}」记录。
          </p>
        </section>
      </div>

      <!-- RIGHT: Limit-Up Premium Board + Prediction Checks + Strategy Performance -->
      <div class="rev-col">
        <section class="glass-card">
          <header class="card-head">
            <div>
              <h3>昨日涨停今日溢价（{{ premium?.tradeDate || '—' }}）</h3>
              <p class="sub">点击标的直达作战中枢快查盘口与风控试算</p>
            </div>
            <span v-if="premium?.summary" class="mono prem-meta">
              样本 {{ premium.summary.sample }} · 再板 <strong class="up">{{ premium.summary.limitAgain }}</strong>
            </span>
          </header>

          <div v-if="premium?.summary" class="kpi-grid">
            <div class="kpi-box">
              <span>开盘溢价均值</span>
              <strong class="mono" :class="pnlClass(premium.summary.openAvg)">
                {{ pctFmt(premium.summary.openAvg) }}
              </strong>
            </div>
            <div class="kpi-box">
              <span>最高溢价均值</span>
              <strong class="mono" :class="pnlClass(premium.summary.highAvg)">
                {{ pctFmt(premium.summary.highAvg) }}
              </strong>
            </div>
            <div class="kpi-box">
              <span>收盘溢价均值</span>
              <strong class="mono" :class="pnlClass(premium.summary.hasClose ? premium.summary.closeAvg : null)">
                {{ premium.summary.hasClose ? pctFmt(premium.summary.closeAvg) : '—' }}
              </strong>
            </div>
            <div class="kpi-box">
              <span>收盘红盘胜率</span>
              <strong class="mono">
                {{ premium.summary.hasClose ? ratioPct(premium.summary.closeWin, 1) : '—' }}
              </strong>
            </div>
          </div>

          <div v-if="premium?.rows.length" class="tbl-wrap">
            <table class="data-tbl">
              <thead>
                <tr>
                  <th>标的</th>
                  <th class="r">连板</th>
                  <th class="r">开盘溢价</th>
                  <th class="r">最高溢价</th>
                  <th class="r">收盘溢价</th>
                  <th class="r">次日态</th>
                </tr>
              </thead>
              <tbody>
                <tr
                  v-for="r in premium.rows.slice(0, 10)"
                  :key="r.symbol"
                  class="click-row"
                  @click="emit('inspect-symbol', r.symbol)"
                >
                  <td><SymbolName :code="r.symbol" mode="inline" :clickable="false" /></td>
                  <td class="r mono">{{ r.consecutive }}板</td>
                  <td class="r mono" :class="pnlClass(r.openPremium)">{{ pctFmt(r.openPremium) }}</td>
                  <td class="r mono" :class="pnlClass(r.highPremium)">{{ pctFmt(r.highPremium) }}</td>
                  <td class="r mono" :class="pnlClass(r.hasClose ? r.closePremium : null)">
                    {{ r.hasClose ? pctFmt(r.closePremium) : '—' }}
                  </td>
                  <td class="r">
                    <span class="tag-pill" :class="r.limitAgain ? 'up' : ''">
                      {{ r.limitAgain ? '再涨停' : '非板' }}
                    </span>
                  </td>
                </tr>
              </tbody>
            </table>
          </div>
          <p v-else class="empty-note">暂无昨日涨停溢价明细。</p>
        </section>

        <section class="glass-card">
          <header class="card-head">
            <div>
              <h3>明日验证对账（近 {{ checks.length }} 期）</h3>
              <p class="sub">核验前日候选池次日真实收益与再板命中率</p>
            </div>
          </header>

          <div v-if="checks.length" class="tbl-wrap">
            <table class="data-tbl">
              <thead>
                <tr>
                  <th>信号日 → 验证日</th>
                  <th class="r">候选</th>
                  <th class="r">命中率</th>
                  <th class="r">均涨幅</th>
                  <th class="r">再板</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="c in checks.slice(0, 6)" :key="`${c.signalDate}-${c.checkDate}`">
                  <td class="mono">{{ c.signalDate }} → {{ c.checkDate }}</td>
                  <td class="r mono">
                    {{ c.candidateCount != null ? c.candidateCount : (c.missing.length ? `缺${c.missing.join('/')}` : '—') }}
                  </td>
                  <td class="r mono">{{ ratioPct(c.hitRate, 1) }}</td>
                  <td class="r mono" :class="pnlClass(c.avgPct)">{{ pctFmt(c.avgPct) }}</td>
                  <td class="r mono">{{ c.relimitCount ?? '—' }}</td>
                </tr>
              </tbody>
            </table>
          </div>
          <p v-else class="empty-note">暂无明日验证对账记录。</p>
        </section>

        <section class="glass-card">
          <header class="card-head">
            <div>
              <h3>策略实盘/模拟绩效（近 20 笔）</h3>
              <p class="sub">来自已闭环成交归因（样本为 0 时保持「样本不足」，不造假胜率）</p>
            </div>
            <NtButton size="sm" variant="quiet" @click="emit('open-panel', 'backtest')">打开回测与进化 →</NtButton>
          </header>

          <div v-if="perf && perf.sample > 0" class="kpi-grid">
            <div class="kpi-box">
              <span>样本笔数</span>
              <strong class="mono">{{ perf.sample }}</strong>
            </div>
            <div class="kpi-box">
              <span>胜率</span>
              <strong class="mono">{{ ratioPct(perf.winRate, 1) }}</strong>
            </div>
            <div class="kpi-box">
              <span>盈亏比</span>
              <strong class="mono">{{ perf.plRatio.toFixed(2) }}</strong>
            </div>
            <div class="kpi-box">
              <span>最大回撤</span>
              <strong class="mono down">{{ ratioPct(perf.maxDrawdown, 2) }}</strong>
            </div>
          </div>
          <p v-else class="empty-note">当前已闭环交易样本不足（sample = 0），待 SIM 模拟盘产生平仓成交后自动聚合胜率与盈亏比。</p>
        </section>
      </div>
    </div>
  </div>
</template>

<style scoped>
.rev-wrap {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.glass-card {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 12px 16px;
  background: var(--nt-glass-sheen), var(--nt-data-bg);
  border: 1px solid var(--nt-glass-border);
  border-radius: var(--nt-radius-l);
  box-shadow: var(--nt-edge-light);
}

.ai-card {
  border-color: var(--nt-ai-border);
  background:
    radial-gradient(circle at 0% 0%, var(--nt-ai-soft), transparent 32%),
    var(--nt-glass-sheen),
    var(--nt-data-bg);
}

.rev-bar {
  flex-direction: row;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
}

.title-group {
  display: flex;
  align-items: flex-start;
  gap: 12px;
}

.title-group h2 {
  margin: 0;
  font-size: var(--nt-fs-title);
  color: var(--nt-text-1);
}

.title-group p,
.sub {
  margin: 2px 0 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.icon-seat {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 32px;
  height: 32px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-accent-border);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-size: var(--nt-fs-num-lg);
  line-height: 1;
  flex-shrink: 0;
}

.date-strip,
.kind-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.date-chip,
.kind-chip {
  padding: 4px 12px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  color: var(--nt-text-2);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.date-chip.active,
.kind-chip.active {
  border-color: var(--nt-accent);
  background: var(--nt-accent-soft);
  color: var(--nt-accent);
  font-weight: 600;
}

.rev-grid {
  display: grid;
  grid-template-columns: minmax(0, 1.05fr) minmax(0, 1.15fr);
  gap: 12px;
  align-items: start;
}

.rev-col {
  display: flex;
  flex-direction: column;
  gap: 12px;
  min-width: 0;
}

.card-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.card-head h3 {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 700;
  color: var(--nt-text-1);
}

.warn-pill {
  padding: 2px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-warn);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
}

.kpi-grid {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: 8px;
}

.kpi-box {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.kpi-box span {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.kpi-box strong {
  font-size: var(--nt-fs-panel);
  line-height: 1.2;
  letter-spacing: -0.01em;
  color: var(--nt-text-1);
}

.kpi-box em {
  font-style: normal;
}

.ladder-strip {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 8px;
}

.ladder-card {
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.ladder-card__top {
  display: flex;
  justify-content: space-between;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.rate {
  color: var(--nt-accent);
  font-weight: 600;
}

.ladder-bar {
  height: 5px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-bg-0);
  overflow: hidden;
}

.ladder-bar span {
  display: block;
  height: 100%;
  background: var(--nt-accent);
}

.ladder-sub {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.theme-row {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.theme-chips {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.theme-pill {
  padding: 4px 8px;
  border-radius: var(--nt-radius-pill);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.theme-pill strong {
  color: var(--nt-accent);
  margin-left: 4px;
}

.review-body {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.review-pre {
  margin: 0;
  padding: 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-body);
  line-height: 1.65;
  white-space: pre-wrap;
  max-height: 360px;
  overflow-y: auto;
}

.lessons-box {
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-ai-border);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-1);
}

.lessons-box ul {
  margin: 4px 0 0;
  padding-left: 16px;
}

.prem-meta {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-2);
}

.tbl-wrap {
  width: 100%;
  overflow-x: auto;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
}

.data-tbl {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.data-tbl th {
  padding: 8px;
  text-align: left;
  color: var(--nt-text-3);
  border-bottom: 1px solid var(--nt-border-1);
}

.data-tbl td {
  padding: 8px;
  border-bottom: 1px solid var(--nt-border-1);
  color: var(--nt-text-1);
}

.data-tbl th.r,
.data-tbl td.r {
  text-align: right;
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.click-row {
  cursor: pointer;
}

.click-row:hover td {
  background: var(--nt-accent-soft);
}

.tag-pill {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.empty-note {
  margin: 0;
  padding: 16px;
  text-align: center;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font-size: var(--nt-fs-caption);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

.accent {
  color: var(--nt-accent);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

@media (max-width: 1120px) {
  .rev-grid {
    grid-template-columns: 1fr;
  }
  .kpi-grid {
    grid-template-columns: repeat(2, minmax(0, 1fr));
  }
  .ladder-strip {
    grid-template-columns: 1fr;
  }
}
</style>
