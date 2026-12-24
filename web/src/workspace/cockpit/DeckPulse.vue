<script setup lang="ts">
/**
 * @deprecated V1 盘面温度区块中的连板晋级与亏钱效应已收敛入 `DeckTelemetryStrip.vue` 遥测弹层；保留纯展示兼容。
 *
 * 作战中枢 ·「盘面温度」区块（业务深度方案第一期 D1，2026-12-07）。
 * 三栏回答三个问题：
 * - 情绪分时：今天情绪是在变好还是变坏，几点转的（涨停 / 跌停 / 炸板三线 + 阶段切换竖线）；
 * - 梯队与晋级：接力氛围好不好、哪一层断了（今日天梯 + 1 进 2 / 2 进 3 / 3 板以上再进，对比上一日与近 5 日）；
 * - 亏钱效应：现在追高被套的概率多大（昨板今日大跌、昨板红盘率、跌停、炸板）。
 * 纯展示：数据由 CommandDeckView 取好传入；点任何一只票 emit pick，由父组件在执行舱打开。
 */
import { computed } from 'vue'
import type { EmotionPath, LadderSummary, PremiumSummary } from '@/api/market'
import type { LimitBoard } from '@/api/types/market'
import SymbolName from '@/display/SymbolName.vue'
import NtHint from '@/ui/NtHint.vue'
import NtEmotionPath from '@/viz/NtEmotionPath.vue'
import { buildLossEffect, buildPromoteRows, buildTierBoard, latestPoint, phaseShifts, type PulseCompare, type Trend } from '@/view/deck-pulse'
import { clock, phaseName, ratioPct } from '@/utils/format'
import { formatMinute } from '@/utils/time'

const props = withDefaults(
  defineProps<{
    path: EmotionPath | null
    pathReady: boolean
    boards: LimitBoard[]
    boardsReady: boolean
    ladder: LadderSummary | null
    premium: PremiumSummary | null
    /** 情绪快照里的跌停数 / 炸板率：情绪分时没有截面时兜底 */
    fallbackDown: number | null
    fallbackBrokenRate: number | null
    loading?: boolean
    /** 情绪分时不是今天的（盘前、非交易日回看上一交易日）时传日期，标在标题旁 */
    pathDate?: string
    /** 涨停池是回看的上一交易日时传日期 */
    boardsDate?: string
    /** 上一交易日与近 5 日均值（E-01） */
    compare?: PulseCompare
  }>(),
  { loading: false, pathDate: '', boardsDate: '', compare: () => ({ prev: null, avg: null }) },
)

const emit = defineEmits<{ (e: 'pick', symbol: string): void }>()

const points = computed(() => props.path?.points ?? [])
const last = computed(() => latestPoint(points.value))
const shifts = computed(() => phaseShifts(points.value))
const lastShift = computed(() => shifts.value[shifts.value.length - 1] ?? null)

const tiers = computed(() => buildTierBoard(props.boards))
/** 天梯只画 2 板及以上 + 首板汇总一行，避免首板几十只把高度撑开 */
const tierRows = computed(() => tiers.value.rows.filter((r) => r.height >= 2 && (r.sealed > 0 || tiers.value.gaps.includes(r.height))))
const firstTier = computed(() => tiers.value.rows.find((r) => r.height === 1) ?? null)
const promote = computed(() => buildPromoteRows(props.ladder))
const ladderDate = computed(() => props.ladder?.days[0]?.tradeDate ?? '')
const loss = computed(() => buildLossEffect(props.premium, points.value, props.fallbackDown, props.fallbackBrokenRate))

const TREND_TEXT: Record<Trend, string> = { up: '↑', down: '↓', flat: '→' }
function trendClass(t: Trend | null, goodWhenUp = true): string {
  if (!t || t === 'flat') return 't3'
  return (t === 'up') === goodWhenUp ? 'up' : 'down'
}

function stepText(s: { succeeded: number; sample: number; rate: number } | null): string {
  return s ? ratioPct(s.rate, 0) : '—'
}
</script>

<template>
  <section class="nd-sec pulse" aria-label="盘面温度">
    <header class="nd-sec__head">
      <h2 class="nd-sec__title">盘面温度</h2>
      <span v-if="last" class="nd-sec__hint">
        {{ phaseName(last.phase) }}<template v-if="lastShift"> · {{ /^\d{2}:\d{2}$/.test(lastShift.time) ? lastShift.time : formatMinute(lastShift.time) || clock(lastShift.time) }} 由{{ phaseName(lastShift.from) }}转入</template>
      </span>
    </header>

    <div class="pulse__grid">
      <!-- 情绪分时 -->
      <div class="pulse__col">
        <div class="col-head">
          <span class="col-head__t">情绪分时</span>
          <NtHint text="涨停、跌停、炸板只数随时间变化，每 5 分钟一个截面。竖虚线是情绪阶段切换的时刻。竞价点单独标出。" />
          <span v-if="pathDate" class="nd-tag">{{ pathDate }}</span>
          <span class="legend" aria-hidden="true"><i class="legend__up" />涨停<i class="legend__down" />跌停<i class="legend__broken" />炸板</span>
          <span v-if="path?.partial && points.length" class="nd-tag nd-tag--warn">截面补集中</span>
        </div>
        <NtEmotionPath
          :points="points"
          :ready="pathReady"
          :loading="loading"
          :partial="false"
          phase-marks
          compact
          height="164px"
        />
      </div>

      <!-- 梯队与晋级 -->
      <div class="pulse__col">
        <div class="col-head">
          <span class="col-head__t">梯队与晋级</span>
          <NtHint text="左边是今日封板的连板天梯（2 板及以上逐层列出，首板只给只数），中间某层空了就是断层。右边晋级率 = 昨日 N 板今日继续封板的比例，3 板以上合并统计；对比上一交易日和近 5 日。" />
          <span v-if="boardsDate" class="nd-tag">{{ boardsDate }}</span>
          <span v-if="tiers.gaps.length" class="nd-tag nd-tag--warn">断层 {{ tiers.gaps.join('、') }} 板</span>
        </div>

        <div class="tier">
          <ol v-if="boardsReady && (tierRows.length || firstTier)" class="tier__list" aria-label="今日连板天梯">
            <li v-for="r in tierRows" :key="r.height" class="tier__row" :class="{ 'is-gap': r.sealed === 0 }">
              <span class="tier__h mono">{{ r.height }}板</span>
              <span class="tier__syms">
                <template v-if="r.sealed">
                  <button v-for="s in r.symbols.slice(0, 3)" :key="s" type="button" class="tier__sym" @click="emit('pick', s)">
                    <SymbolName :code="s" mode="inline" :clickable="false" />
                  </button>
                  <span v-if="r.symbols.length > 3" class="t3 mono">+{{ r.symbols.length - 3 }}</span>
                </template>
                <span v-else class="t3">空</span>
              </span>
              <span v-if="r.broken" class="tier__broken mono" title="本层炸板">炸 {{ r.broken }}</span>
            </li>
            <li v-if="firstTier" class="tier__row">
              <span class="tier__h mono">首板</span>
              <span class="tier__syms mono">{{ firstTier.sealed }} 只</span>
              <span v-if="firstTier.broken" class="tier__broken mono">炸 {{ firstTier.broken }}</span>
            </li>
          </ol>
          <p v-else-if="!boardsReady" class="t3 small">涨停池没有返回</p>
          <p v-else class="t3 small">今天还没有封板</p>

          <table v-if="promote.length" class="promo">
            <thead>
              <tr>
                <th scope="col"><span class="sr-only">档位</span></th>
                <th scope="col" class="r" :title="ladderDate ? `最近考察日 ${ladderDate}` : ''">最近</th>
                <th scope="col" class="r">上一日</th>
                <th scope="col" class="r">近 5 日</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="r in promote" :key="r.from">
                <th scope="row">{{ r.label }}</th>
                <td class="r mono">
                  <strong>{{ stepText(r.latest) }}</strong>
                  <span v-if="r.trend" :class="trendClass(r.trend)">{{ TREND_TEXT[r.trend] }}</span>
                  <small v-if="r.latest" class="t3">{{ r.latest.succeeded }}/{{ r.latest.sample }}</small>
                </td>
                <td class="r mono t2">{{ stepText(r.prev) }}</td>
                <td class="r mono t2">{{ stepText(r.total) }}</td>
              </tr>
            </tbody>
          </table>
          <p v-else class="t3 small">晋级率没有返回</p>
        </div>
      </div>

      <!-- 亏钱效应 -->
      <div class="pulse__col">
        <div class="col-head">
          <span class="col-head__t">亏钱效应</span>
          <NtHint text="昨板大跌：昨日涨停股今日收盘跌幅达到 5% 的只数，只在收盘后计算。昨板红盘率：昨日涨停股今日收盘上涨的比例，对比上一交易日。跌停、炸板取最新情绪截面。" />
        </div>
        <dl class="loss">
          <div class="loss__item">
            <dt>昨板大跌</dt>
            <dd class="mono">
              <template v-if="loss.bigDrop">
                <strong :class="loss.bigDrop.ratio >= 0.3 ? 'down-risk' : ''">{{ loss.bigDrop.count }}</strong>
                <small class="t3">/ {{ loss.bigDrop.sample }} · {{ ratioPct(loss.bigDrop.ratio, 0) }}</small>
              </template>
              <template v-else><strong class="t3">—</strong><small class="t3">收盘后计算</small></template>
            </dd>
          </div>
          <div class="loss__item">
            <dt>昨板红盘率</dt>
            <dd class="mono">
              <strong>{{ ratioPct(loss.closeWin, 0) }}</strong>
              <span v-if="loss.closeWinTrend" :class="trendClass(loss.closeWinTrend)">{{ TREND_TEXT[loss.closeWinTrend] }}</span>
              <small class="t3">上一日 {{ ratioPct(loss.closeWinPrev, 0) }}</small>
            </dd>
          </div>
          <div class="loss__item">
            <dt>跌停</dt>
            <dd class="mono">
              <strong :class="(loss.down ?? 0) >= 10 ? 'down-risk' : ''">{{ loss.down ?? '—' }}</strong><small class="t3">只</small>
              <small v-if="compare.prev" class="t3 cmp">昨 {{ compare.prev.down }} · 均 {{ compare.avg ? compare.avg.down.toFixed(0) : '—' }}</small>
            </dd>
          </div>
          <div class="loss__item">
            <dt>炸板</dt>
            <dd class="mono">
              <strong>{{ loss.broken ?? '—' }}</strong>
              <small class="t3">炸板率 {{ ratioPct(loss.brokenRate, 0) }}</small>
              <small v-if="compare.prev" class="t3 cmp">昨 {{ ratioPct(compare.prev.brokenRate, 0) }}</small>
            </dd>
          </div>
          <div v-if="compare.prev && last" class="loss__item">
            <dt>涨停</dt>
            <dd class="mono">
              <strong>{{ last.up }}</strong><small class="t3">只</small>
              <small class="t3 cmp">昨 {{ compare.prev.up }} · {{ compare.avg?.n ?? 0 }} 日均 {{ compare.avg ? compare.avg.up.toFixed(0) : '—' }}</small>
            </dd>
          </div>
          <div v-if="loss.maxHeight" class="loss__item">
            <dt>最高板</dt>
            <dd class="mono"><strong>{{ loss.maxHeight }}</strong><small class="t3">板</small></dd>
          </div>
        </dl>
      </div>
    </div>
  </section>
</template>

<style scoped>
.pulse__grid {
  display: grid;
  grid-template-columns: minmax(0, 1.35fr) minmax(0, 1.25fr) minmax(0, 0.9fr);
  min-width: 0;
}

.pulse__col {
  min-width: 0;
  padding: 4px var(--nt-gutter, 20px) 16px;
}

.pulse__col + .pulse__col {
  border-left: 1px solid var(--nt-border-0);
}

.col-head {
  display: flex;
  align-items: center;
  gap: 8px;
  min-height: 24px;
  margin-bottom: 8px;
}

.legend {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: auto;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.legend i {
  display: inline-block;
  width: 10px;
  margin-left: 4px;
  border-top: 2px solid;
}

.legend i.legend__up {
  border-color: var(--nt-up);
}

.legend i.legend__down {
  border-color: var(--nt-down);
}

.legend i.legend__broken {
  border-top-style: dashed;
  border-color: var(--nt-warn);
}

.col-head__t {
  font-size: var(--nt-fs-caption);
  font-weight: 600;
  color: var(--nt-text-2);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.t2 {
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

.down-risk {
  color: var(--nt-danger);
}

.small {
  margin: 0 0 8px;
  font-size: var(--nt-fs-caption);
}

/* 天梯 */
.tier {
  display: grid;
  gap: 12px;
}

.tier__list {
  display: grid;
  gap: 2px;
  margin: 0;
  padding: 0;
  list-style: none;
}

.tier__row {
  display: grid;
  grid-template-columns: 36px minmax(0, 1fr) auto;
  align-items: center;
  gap: 8px;
  min-height: 24px;
  font-size: var(--nt-fs-caption);
}

.tier__row.is-gap .tier__h {
  color: var(--nt-warn);
}

.tier__h {
  color: var(--nt-text-2);
}

.tier__syms {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  min-width: 0;
}

.tier__sym {
  min-height: 0;
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-text-1);
  font: inherit;
  cursor: pointer;
}

.tier__sym:hover {
  color: var(--nt-accent);
}

.tier__sym:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}

.tier__broken {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

/* 晋级率 */
.promo {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--nt-fs-caption);
}

.promo th,
.promo td {
  height: 26px;
  padding: 0 4px;
  border-top: 1px solid var(--nt-border-0);
  white-space: nowrap;
}

.promo thead th {
  border-top: 0;
  font-weight: 500;
  color: var(--nt-text-3);
}

.promo tbody th {
  font-weight: 400;
  color: var(--nt-text-2);
  text-align: left;
}

.promo .r {
  text-align: right;
}

.promo td strong {
  font-weight: 600;
  color: var(--nt-text-1);
}

.promo td span,
.promo td small {
  margin-left: 4px;
}

/* 亏钱效应 */
.loss {
  display: grid;
  gap: 8px;
  margin: 0;
}

.loss__item {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  padding-bottom: 8px;
  border-bottom: 1px solid var(--nt-border-0);
}

.loss__item:last-child {
  border-bottom: 0;
  padding-bottom: 0;
}

.loss dt {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.loss dd {
  display: flex;
  align-items: baseline;
  gap: 4px;
  margin: 0;
  white-space: nowrap;
}

.loss dd strong {
  font-size: var(--nt-fs-num-lg);
  font-weight: 500;
  color: var(--nt-text-1);
}

.loss dd strong.down-risk {
  color: var(--nt-danger);
}

.loss dd small {
  font-size: var(--nt-fs-micro);
}

.loss dd .cmp {
  margin-left: 4px;
}

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}

@container deck-main (max-width: 900px) {
  .pulse__grid {
    grid-template-columns: minmax(0, 1fr) minmax(0, 1fr);
  }

  .pulse__col:first-child {
    grid-column: 1 / -1;
  }

  .pulse__col:nth-child(2) {
    border-left: 0;
    border-top: 1px solid var(--nt-border-0);
  }

  .pulse__col:nth-child(3) {
    border-top: 1px solid var(--nt-border-0);
  }
}

@container deck-main (max-width: 560px) {
  .pulse__grid {
    grid-template-columns: minmax(0, 1fr);
  }

  .pulse__col + .pulse__col {
    border-left: 0;
    border-top: 1px solid var(--nt-border-0);
  }
}
</style>
