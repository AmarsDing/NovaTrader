<script setup lang="ts">
/**
 * 持仓事件冲击透视卡（Holding Event Shock X-Ray + 持仓排雷雷达，曜石 Obsidian）：
 * - 主数字为收益率口径：预计剩余影响（bp）与单次实际走势的 80% 区间；没有历史样本的写明「先验、无幅度」；
 * - 旧的 ±100 综合分只作次要排序信息；同一件事的转载折叠为「转载 n 篇」；
 * - 统一融合监管异动（dev3/dev10 + ST）、问询/减持/解禁公告与未来 7–30 日日历事件，
 *   严格区分「排雷接口异常/离线」与「已核验确实无雷」；
 * - 支持一键联动 Lane 1 作战台、K 线追踪、F10 全景与智脑事件推演（autoExecute: false）。
 */
import { computed, ref } from 'vue'
import type { HoldingShockDriver, HoldingShockItem, HoldingShockReport } from '@/api/causal'
import type { RegRisk } from '@/api/market'
import { CALENDAR_KIND_LABEL } from '@/api/intel'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSegmented, { type SegmentOption } from '@/ui/NtSegmented.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import { compactAmount } from '@/utils/format'
import EvidenceTag from './EvidenceTag.vue'
import { actionText, actionTone, bpAsPct, dirClass, fmtBp, fmtRange, NO_EVIDENCE } from './impact-text'

export interface HoldingMinefieldAnnouncement {
  id: string
  title: string
  time: string
  kind: string
}

export interface HoldingMinefieldCalendar {
  id: string
  date: string
  kind: string
  title: string
  inDays: number
}

export interface HoldingMinefieldEntry {
  symbol: string
  regRisk?: RegRisk | null
  mineAnnouncements: HoldingMinefieldAnnouncement[]
  calendarEvents: HoldingMinefieldCalendar[]
}

const BOOK_OPTIONS: SegmentOption[] = [
  { value: '', label: '全部' },
  { value: 'sim', label: '模拟' },
  { value: 'live', label: '实盘' },
]

const props = withDefaults(
  defineProps<{
    report: HoldingShockReport | null
    book?: string
    loading?: boolean
    offline?: boolean
    /** 接口报错（非离线）。没有缓存时写「没取到」，不能写成「暂无」。 */
    failed?: boolean
    offlineReason?: string
    minefieldBySymbol?: Record<string, HoldingMinefieldEntry>
    minefieldStatus?: 'idle' | 'loading' | 'ready' | 'offline' | 'error'
    minefieldError?: string
  }>(),
  {
    book: '',
    loading: false,
    offline: false,
    failed: false,
    offlineReason: '',
    minefieldBySymbol: () => ({}),
    minefieldStatus: 'idle',
    minefieldError: '',
  },
)

const emit = defineEmits<{
  (e: 'update:book', book: string): void
  (e: 'refresh'): void
  (e: 'retry'): void
  (e: 'inspect-symbol', symbol: string): void
  (e: 'drill-command', symbol: string): void
  (e: 'open-f10', symbol: string, tab?: 'quote' | 'announce'): void
  (e: 'ask-ai', item: HoldingShockItem): void
  (e: 'select-driver', driver: HoldingShockDriver): void
  (e: 'explain', driver: HoldingShockDriver): void
}>()

const showUnexposed = ref(false)

function minefieldOf(symbol: string): HoldingMinefieldEntry | null {
  return props.minefieldBySymbol[symbol] ?? null
}

function hasMinefieldHazard(symbol: string): boolean {
  const mf = minefieldOf(symbol)
  if (!mf) return false
  const reg = mf.regRisk
  const regFlag = Boolean(reg && (reg.st || reg.status === 'near' || reg.status === 'abnormal' || reg.status === 'severe'))
  return regFlag || mf.mineAnnouncements.length > 0 || mf.calendarEvents.length > 0
}

function regRiskLabel(reg: RegRisk | null | undefined): { label: string; tone: BadgeTone; title: string } | null {
  if (!reg) return null
  const parts: string[] = []
  if (reg.dev3 != null && Number.isFinite(reg.dev3)) parts.push(`3日偏离 ${reg.dev3 > 0 ? '+' : ''}${reg.dev3.toFixed(1)}%`)
  if (reg.dev10 != null && Number.isFinite(reg.dev10)) parts.push(`10日偏离 ${reg.dev10 > 0 ? '+' : ''}${reg.dev10.toFixed(1)}%`)
  if (reg.threshold != null && Number.isFinite(reg.threshold)) parts.push(`阈值 ${reg.threshold.toFixed(0)}%`)
  const title = parts.join(' · ') || '监管异动监控'
  if (reg.status === 'severe') return { label: `严重异动${reg.dev10 != null ? ` ${reg.dev10.toFixed(0)}%` : ''}`, tone: 'danger', title }
  if (reg.status === 'abnormal') return { label: `异动${reg.dev3 != null ? ` 3d:${reg.dev3.toFixed(0)}%` : ''}`, tone: 'danger', title }
  if (reg.status === 'near') return { label: `近异动${reg.dev3 != null ? ` 3d:${reg.dev3.toFixed(0)}%` : ''}`, tone: 'warn', title }
  if (reg.st) return { label: 'ST 警示', tone: 'danger', title }
  return null
}

const totalMinefieldCount = computed(() => {
  let count = 0
  for (const mf of Object.values(props.minefieldBySymbol)) {
    const reg = mf.regRisk
    if (reg && (reg.st || reg.status === 'near' || reg.status === 'abnormal' || reg.status === 'severe')) count += 1
    count += mf.mineAnnouncements.length + mf.calendarEvents.length
  }
  return count
})

const sortedItems = computed(() => {
  const list = props.report?.items ?? []
  return [...list].sort((a, b) => {
    const ha = hasMinefieldHazard(a.symbol) ? 1 : 0
    const hb = hasMinefieldHazard(b.symbol) ? 1 : 0
    if (hb !== ha) return hb - ha
    const sa = a.netShockScore !== null && Number.isFinite(a.netShockScore) ? Math.abs(a.netShockScore) : -1
    const sb = b.netShockScore !== null && Number.isFinite(b.netShockScore) ? Math.abs(b.netShockScore) : -1
    return sb - sa
  })
})

const exposedItems = computed(() =>
  sortedItems.value.filter(
    (it) =>
      (it.shockLabel !== 'unexposed' && (it.drivers.length > 0 || it.netShockScore !== null)) ||
      hasMinefieldHazard(it.symbol),
  ),
)

const unexposedItems = computed(() =>
  sortedItems.value.filter(
    (it) =>
      (it.shockLabel === 'unexposed' || (it.drivers.length === 0 && it.netShockScore === null)) &&
      !hasMinefieldHazard(it.symbol),
  ),
)

/** 组合总市值（仅累加有效正值，用于计算市值加权冲击贡献）。 */
const totalPortfolioMv = computed(() => {
  let sum = 0
  for (const it of props.report?.items ?? []) {
    if (it.marketValue !== null && Number.isFinite(it.marketValue) && it.marketValue > 0) {
      sum += it.marketValue
    }
  }
  return sum
})

function mvWeightOf(item: HoldingShockItem): number | null {
  if (totalPortfolioMv.value <= 0) return null
  if (item.marketValue === null || !Number.isFinite(item.marketValue) || item.marketValue <= 0) return null
  return item.marketValue / totalPortfolioMv.value
}

/* ── 收益率口径 ─────────────────────────────────────────────── */

const maxAbsBp = computed(() =>
  Math.max(
    100,
    ...exposedItems.value.flatMap((it) => {
      const e = it.impact?.estimate
      return e ? [Math.abs(e.predLo80 ?? e.meanBp), Math.abs(e.predHi80 ?? e.meanBp)] : []
    }),
  ),
)

/** bp 在居中零轴上的位置，0..100%。 */
function bpPos(v: number): number {
  return Math.min(100, Math.max(0, 50 + (v / maxAbsBp.value) * 50))
}

function rangeStyle(item: HoldingShockItem): { left: string; width: string } | null {
  const e = item.impact?.estimate
  if (!e || e.predLo80 === null || e.predHi80 === null) return null
  const lo = bpPos(e.predLo80)
  return { left: `${lo}%`, width: `${Math.max(1, bpPos(e.predHi80) - lo)}%` }
}

/** 组合预计：只把有实测幅度的持仓按市值加权，并写明覆盖了几只。 */
const portfolioBp = computed<{ bp: number; n: number } | null>(() => {
  let sum = 0
  let n = 0
  for (const it of props.report?.items ?? []) {
    const w = mvWeightOf(it)
    const e = it.impact?.estimate
    if (w === null || !e) continue
    sum += w * e.meanBp
    n += 1
  }
  return n > 0 ? { bp: sum, n } : null
})

function countedDrivers(item: HoldingShockItem): HoldingShockDriver[] {
  return item.drivers.filter((d) => d.countedWeight !== 0)
}

function reprintCount(item: HoldingShockItem): number {
  return item.drivers.length - countedDrivers(item).length
}

function driverTooltip(drv: HoldingShockDriver): string {
  const parts: string[] = [drv.eventTitle || drv.targetNodeName || '驱动事件']
  if (drv.decayedShock !== null && Number.isFinite(drv.decayedShock)) {
    parts.push(`衰减冲击 ${drv.decayedShock > 0 ? '+' : ''}${drv.decayedShock.toFixed(1)}`)
  }
  if (drv.credibilityTier) parts.push(`信源 ${drv.credibilityTier}`)
  if (drv.actOrThreat) parts.push(drv.actOrThreat)
  if (drv.matchType) parts.push(`匹配 ${drv.matchType}`)
  parts.push('点击联动叙事与因果图谱')
  return parts.join(' · ')
}

function polarityMeta(item: HoldingShockItem): { label: string; tone: BadgeTone } {
  const lbl = (item.shockLabel || '').toLowerCase()
  if (lbl === 'bullish' || (item.netShockScore !== null && item.netShockScore > 0.5)) {
    return { label: '利好暴露', tone: 'up' }
  }
  if (lbl === 'bearish' || (item.netShockScore !== null && item.netShockScore < -0.5)) {
    return { label: '利空冲击', tone: 'down' }
  }
  if (lbl === 'unexposed') return { label: '未暴露', tone: 'neutral' }
  return { label: '中性', tone: 'neutral' }
}

function formatShock(score: number | null | undefined): string | null {
  if (score === null || score === undefined || !Number.isFinite(score)) return null
  return `${score > 0 ? '+' : ''}${score.toFixed(1)}`
}

function bookLabel(book: string): string {
  if (book === 'live') return '实盘'
  if (book === 'sim' || book === 'paper') return '模拟'
  return book || ''
}

function formatHop(hop: number | null | undefined): string {
  if (hop === null || hop === undefined || !Number.isFinite(hop)) return '—'
  if (hop === 0) return '直连'
  return `${hop}跳`
}
</script>

<template>
  <section class="shock" aria-label="持仓事件冲击透视">
    <header class="shock__head nt-card-head">
      <div class="shock__title-wrap">
        <h2 class="shock__title">持仓事件冲击透视</h2>
        <NtHint
          text="主数字是预计剩余影响（1 bp = 0.01%），横条是单次实际走势的 80% 区间（红=利好、绿=利空）；斜线底纹表示只有经验判断。同步融合监管偏离（dev3/dev10 + ST）、问询/减持/解禁公告与未来 7–30 日日历地雷。"
        />
        <NtBadge v-if="offline && report" tone="warn" dot>离线缓存</NtBadge>
        <NtBadge v-else-if="offline" tone="warn" dot>离线</NtBadge>
        <NtBadge v-else-if="minefieldStatus === 'error'" tone="warn" :title="minefieldError || '持仓排雷接口返回异常'">
          排雷异常
        </NtBadge>
        <NtBadge v-else-if="totalMinefieldCount > 0" tone="danger" class="mono">
          雷区 {{ totalMinefieldCount }}
        </NtBadge>
      </div>

      <div class="shock__tools">
        <NtSegmented
          :model-value="book"
          :options="BOOK_OPTIONS"
          size="sm"
          @update:model-value="emit('update:book', String($event))"
        />
        <NtButton
          size="sm"
          variant="quiet"
          aria-label="刷新持仓冲击"
          title="刷新持仓冲击"
          :loading="loading && !offline"
          @click="emit('refresh')"
        >
          <NtIcon name="refresh" :size="14" />
        </NtButton>
      </div>
    </header>

    <div class="shock__summary mono">
      <div class="shock__stat">
        <span class="shock__stat-k">暴露标的</span>
        <strong class="shock__stat-v">
          <template v-if="report && report.exposedHoldingCount !== null && report.holdingCount !== null">
            {{ report.exposedHoldingCount }} / {{ report.holdingCount }}
          </template>
          <NtMissing v-else label="—" />
        </strong>
      </div>
      <div class="shock__stat">
        <span class="shock__stat-k">组合预计影响</span>
        <strong class="shock__stat-v" :class="dirClass(portfolioBp?.bp)">
          <template v-if="portfolioBp">
            <span :title="`按市值加权，约 ${bpAsPct(portfolioBp.bp)}；只计入 ${portfolioBp.n} 只有历史样本的持仓`">{{ fmtBp(portfolioBp.bp) }}</span>
          </template>
          <span v-else-if="report" class="shock__prior-word" :title="NO_EVIDENCE">无幅度</span>
          <NtMissing v-else label="—" />
        </strong>
      </div>
    </div>

    <div v-if="offline && !report" class="shock__offline-slot" role="status">
      <span class="shock__offline-title">暂无数据 · 离线</span>
      <span class="shock__offline-meta">{{ offlineReason || '后端离线，持仓事件冲击透视已收敛 · 暴露标的 —' }}</span>
    </div>

    <div v-else-if="loading && !report" class="shock__loading">
      <NtSkeleton :rows="4" />
    </div>

    <NtEmpty
      v-else-if="failed && !report"
      state="missing"
      title="持仓冲击没取到"
      hint="接口返回错误，不代表你没有持仓或持仓不受影响。"
      action="重试"
      @action="emit('refresh')"
    />

    <NtEmpty
      v-else-if="!report || !report.items.length"
      state="empty"
      title="暂无持仓冲击暴露"
      hint="当前账户尚无持仓记录，或暂无活跃叙事命中持仓标的。"
    />

    <div v-else class="shock__body">
      <ul v-if="exposedItems.length" class="shock__list">
        <li v-for="item in exposedItems" :key="`${item.book}-${item.symbol}`" class="shock__row">
          <div class="shock__row-top">
            <div class="shock__sym">
              <button type="button" class="shock__sym-btn" @click="emit('inspect-symbol', item.symbol)">
                <SymbolName :code="item.symbol" :name="item.name" mode="inline" :clickable="false" />
              </button>
              <NtBadge v-if="bookLabel(item.book)" tone="neutral">{{ bookLabel(item.book) }}</NtBadge>
              <NtBadge :tone="polarityMeta(item).tone">{{ polarityMeta(item).label }}</NtBadge>
            </div>

            <div class="shock__val mono">
              <span class="shock__score">
                <EvidenceTag :bp="item.impact?.estimate?.meanBp ?? null" :range="fmtRange(item.impact?.estimate?.predLo80, item.impact?.estimate?.predHi80)" />
              </span>
              <span v-if="item.marketValue !== null" class="shock__mv">
                {{ compactAmount(item.marketValue) }}
              </span>
            </div>
          </div>

          <div class="shock__impact">
            <div
              class="shock__meter"
              :class="{ 'is-prior': !item.impact?.estimate }"
              role="img"
              :aria-label="item.impact?.estimate ? `预计 ${fmtBp(item.impact.estimate.meanBp)}，80% 区间 ${fmtRange(item.impact.estimate.predLo80, item.impact.estimate.predHi80) ?? '未知'}` : NO_EVIDENCE"
            >
              <template v-if="item.impact?.estimate">
                <i v-if="rangeStyle(item)" class="shock__meter-range" :class="dirClass(item.impact.estimate.meanBp)" :style="rangeStyle(item)!" />
                <i class="shock__meter-point" :class="dirClass(item.impact.estimate.meanBp)" :style="{ left: `${bpPos(item.impact.estimate.meanBp)}%` }" />
              </template>
              <span class="shock__meter-zero" aria-hidden="true" />
            </div>
            <p class="shock__impact-line">
              <template v-if="item.impact?.estimate">80% 区间 <span class="mono">{{ fmtRange(item.impact.estimate.predLo80, item.impact.estimate.predHi80) ?? '—' }}</span></template>
              <template v-else>{{ NO_EVIDENCE }}</template>
              <span
                v-if="formatShock(item.netShockScore) !== null"
                class="shock__contrib mono"
                :title="`旧口径 ±100 综合分，只用于排序，不代表涨跌幅${mvWeightOf(item) !== null ? `；占组合市值 ${(mvWeightOf(item)! * 100).toFixed(1)}%` : ''}`"
              >综合分 {{ formatShock(item.netShockScore) }}</span>
            </p>
          </div>

          <p v-if="item.impact?.decision && item.impact.decision.action !== 'notify'" class="shock__decision">
            <NtBadge :tone="actionTone(item.impact.decision)">{{ actionText(item.impact.decision) }}</NtBadge>
            <span>{{ item.impact.decision.reasons.join('；') }}{{ item.impact.decision.needConfirm ? '（需你确认，不会自动下单）' : '' }}</span>
          </p>

          <div v-if="item.drivers.length || item.riskFlags.length" class="shock__drivers">
            <button
              v-for="(drv, idx) in countedDrivers(item).slice(0, 2)"
              :key="`${item.symbol}-drv-${idx}`"
              type="button"
              class="shock__driver"
              :title="driverTooltip(drv)"
              @click="emit('select-driver', drv)"
            >
              <span class="shock__driver-hop mono">{{ formatHop(drv.hopCount) }}</span>
              <span class="shock__driver-title">{{ drv.eventTitle || drv.targetNodeName }}</span>
              <NtBadge v-if="drv.leakageWarning" tone="danger">泄密</NtBadge>
              <NtBadge v-if="!drv.autoBuyAllowed" tone="warn">禁自动买</NtBadge>
            </button>

            <span v-if="reprintCount(item) > 0" class="shock__reprint" title="同一件事的多家报道只计一次">转载 {{ reprintCount(item) }} 篇</span>
            <NtBadge v-for="flag in item.riskFlags.slice(0, 2)" :key="flag" tone="danger">
              {{ flag }}
            </NtBadge>
          </div>

          <div v-if="hasMinefieldHazard(item.symbol)" class="shock__minefield" aria-label="持仓排雷提示">
            <NtBadge
              v-if="minefieldOf(item.symbol)?.regRisk?.st"
              tone="danger"
              title="ST / 风险警示标的"
            >
              ST
            </NtBadge>
            <NtBadge
              v-if="regRiskLabel(minefieldOf(item.symbol)?.regRisk)"
              :tone="regRiskLabel(minefieldOf(item.symbol)?.regRisk)!.tone"
              :title="regRiskLabel(minefieldOf(item.symbol)?.regRisk)!.title"
              class="mono"
            >
              {{ regRiskLabel(minefieldOf(item.symbol)?.regRisk)!.label }}
            </NtBadge>
            <button
              v-for="ann in (minefieldOf(item.symbol)?.mineAnnouncements ?? []).slice(0, 2)"
              :key="`ann-${ann.id || ann.title}`"
              type="button"
              class="shock__mine-chip shock__mine-chip--danger"
              :title="ann.title"
              @click="emit('open-f10', item.symbol, 'announce')"
            >
              公告 · {{ ann.title }}
            </button>
            <span
              v-for="ev in (minefieldOf(item.symbol)?.calendarEvents ?? []).slice(0, 2)"
              :key="`cal-${ev.id}`"
              class="shock__mine-chip"
              :class="ev.inDays <= 7 ? 'shock__mine-chip--danger' : 'shock__mine-chip--warn'"
              :title="`${ev.date} ${ev.title}`"
            >
              {{ ev.inDays === 0 ? '今日' : `${ev.inDays}天后` }}{{ CALENDAR_KIND_LABEL[ev.kind] || ev.kind }}
            </span>
          </div>

          <div class="shock__acts">
            <button v-if="countedDrivers(item)[0]?.profileId" type="button" class="shock__act" @click="emit('explain', countedDrivers(item)[0]!)">影响说明</button>
            <button type="button" class="shock__act" @click="emit('drill-command', item.symbol)">作战</button>
            <button type="button" class="shock__act" @click="emit('inspect-symbol', item.symbol)">K线</button>
            <button type="button" class="shock__act" @click="emit('open-f10', item.symbol)">全景</button>
            <button type="button" class="shock__act shock__act--ai" @click="emit('ask-ai', item)">问智脑</button>
          </div>
        </li>
      </ul>

      <p v-else class="shock__calm">
        <template v-if="minefieldStatus === 'error'">
          排雷接口异常（{{ minefieldError || '未能核验监管/公告/日历地雷' }}），请重试核验。
        </template>
        <template v-else-if="minefieldStatus === 'ready'">
          已核验持仓监管、公告与未来 30 日日历，暂无高危事件冲击。
        </template>
        <template v-else>
          当前持仓未命中高强度活跃叙事冲击。
        </template>
      </p>

      <div v-if="unexposedItems.length" class="shock__unexposed">
        <button
          type="button"
          class="shock__fold-btn"
          :aria-expanded="showUnexposed"
          @click="showUnexposed = !showUnexposed"
        >
          <span>
            未暴露持仓 <span class="mono">{{ unexposedItems.length }}</span> 只
          </span>
          <span class="shock__fold-act">{{ showUnexposed ? '收起' : '查看' }}</span>
        </button>

        <div v-if="showUnexposed" class="shock__unexposed-list">
          <button
            v-for="item in unexposedItems"
            :key="`unexp-${item.book}-${item.symbol}`"
            type="button"
            class="shock__chip"
            @click="emit('inspect-symbol', item.symbol)"
          >
            <span class="mono">{{ item.symbol }}</span>
            <span>{{ item.name || '' }}</span>
          </button>
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.shock {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px 10px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
  min-width: 0;
  min-height: 0;
  height: 100%;
  overflow: hidden;
}

.shock__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 32px;
  height: var(--nt-card-head-h, 34px);
  max-height: 34px;
  padding: 0 0 6px;
  background: transparent;
  border-bottom: 1px solid var(--nt-border-0);
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.shock__title-wrap {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  min-width: 0;
  white-space: nowrap;
}

.shock__title {
  margin: 0;
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  line-height: 1.35;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.shock__tools {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.shock__summary {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  gap: 6px;
  flex-shrink: 0;
}

.shock__stat {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.shock__stat-k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.shock__stat-v {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.shock__offline-slot {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 6px;
  flex: 1 1 auto;
  min-height: 0;
  padding: 14px 12px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
  text-align: center;
}

.shock__offline-title {
  font-size: var(--nt-fs-body);
  font-weight: 600;
  color: var(--nt-text-2);
}

.shock__offline-meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  max-width: 38ch;
}

.shock__loading {
  padding: 8px 0;
}

.shock__body {
  display: flex;
  flex-direction: column;
  gap: 8px;
  flex: 1 1 0;
  min-height: 0;
  overflow-y: auto;
  padding-right: 2px;
}

.shock__list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.shock__row {
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 8px 12px;
  border-radius: var(--nt-radius-m);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-data-inset);
}

.shock__row-top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
}

.shock__sym {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  flex-wrap: wrap;
}

.shock__sym-btn {
  display: inline-flex;
  align-items: center;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  color: var(--nt-text-1);
  cursor: pointer;
}

.shock__sym-btn:hover {
  color: var(--nt-accent);
}

.shock__minefield {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
}

.shock__mine-chip {
  display: inline-flex;
  align-items: center;
  max-width: 220px;
  height: 20px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-1);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

button.shock__mine-chip {
  cursor: pointer;
}

.shock__mine-chip--danger {
  border-color: color-mix(in srgb, var(--nt-danger) 45%, transparent);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.shock__mine-chip--warn {
  border-color: color-mix(in srgb, var(--nt-warn) 45%, transparent);
  background: color-mix(in srgb, var(--nt-warn) 10%, transparent);
  color: var(--nt-warn);
}

.shock__val {
  display: inline-flex;
  align-items: baseline;
  gap: 8px;
  flex-shrink: 0;
}

.shock__score :deep(.ev__v) {
  font-size: var(--nt-fs-panel);
}

.shock__score {
  font-size: var(--nt-fs-panel);
  font-weight: 600;
  color: var(--nt-text-1);
}

.shock__contrib {
  padding: 1px 5px;
  border-radius: var(--nt-radius-s);
  border: 1px solid var(--nt-border-0);
  background: var(--nt-bg-2);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  white-space: nowrap;
}

.shock__mv {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.is-up {
  color: var(--nt-up);
}

.is-down {
  color: var(--nt-down);
}

.shock__impact {
  display: flex;
  flex-direction: column;
  gap: 4px;
}

.shock__impact-line,
.shock__decision {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px 8px;
  margin: 0;
  font-size: var(--nt-fs-micro);
  line-height: 1.5;
  color: var(--nt-text-2);
}

.shock__reprint,
.shock__prior-word {
  font-size: var(--nt-fs-micro);
  font-weight: 400;
  color: var(--nt-text-3);
}

.shock__meter {
  position: relative;
  height: 8px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  overflow: hidden;
}

.shock__meter.is-prior {
  background: repeating-linear-gradient(135deg, var(--nt-bg-2) 0 4px, var(--nt-border-1) 4px 5px);
}

.shock__meter-zero {
  position: absolute;
  left: 50%;
  top: 0;
  bottom: 0;
  width: 1px;
  background: var(--nt-text-3);
}

.shock__meter-range {
  position: absolute;
  top: 2px;
  bottom: 2px;
  background: var(--nt-bg-3);
}

.shock__meter-range.is-up {
  background: color-mix(in srgb, var(--nt-up) 35%, transparent);
}

.shock__meter-range.is-down {
  background: color-mix(in srgb, var(--nt-down) 35%, transparent);
}

.shock__meter-point {
  position: absolute;
  top: 0;
  bottom: 0;
  width: 3px;
  margin-left: -1.5px;
  background: var(--nt-text-1);
}

.shock__meter-point.is-up {
  background: var(--nt-up);
}

.shock__meter-point.is-down {
  background: var(--nt-down);
}

.shock__drivers {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
}

.shock__driver {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  max-width: 100%;
  padding: 4px 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  cursor: pointer;
  transition:
    border-color var(--nt-dur-1, 120ms) var(--nt-ease, ease),
    color var(--nt-dur-1, 120ms) var(--nt-ease, ease);
}

.shock__driver:hover {
  border-color: var(--nt-accent-border);
  color: var(--nt-text-0);
}

.shock__driver:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.shock__driver-hop {
  color: var(--nt-accent);
  font-weight: 600;
}

.shock__driver-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 220px;
}

.shock__acts {
  display: flex;
  justify-content: flex-end;
  gap: 12px;
}

.shock__act {
  padding: 0;
  border: 0;
  background: none;
  color: var(--nt-accent);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.shock__act--ai {
  color: var(--nt-ai);
}

.shock__act:hover {
  text-decoration: underline;
}

.shock__act:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
  border-radius: var(--nt-radius-s);
}

.shock__calm {
  margin: 0;
  padding: 12px;
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

.shock__unexposed {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.shock__fold-btn {
  display: flex;
  align-items: center;
  justify-content: space-between;
  width: 100%;
  height: 28px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  color: var(--nt-text-3);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.shock__fold-btn:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.shock__fold-btn:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 2px;
}

.shock__fold-act {
  color: var(--nt-accent);
  font-size: var(--nt-fs-micro);
}

.shock__unexposed-list {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
}

.shock__chip {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 8px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.shock__chip:hover {
  border-color: var(--nt-accent-border);
  color: var(--nt-text-1);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}
</style>
