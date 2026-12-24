<script lang="ts">
export type ScannerTab = 'signals' | 'auction' | 'sectors'
export type SignalSortKey = 'score' | 'time' | 'rr'
</script>

<script setup lang="ts">
/**
 * 作战中枢 · 左栏实时可执行扫描器（DeckScannerColumn · 曜石 Obsidian）：
 * 34px 紧凑三页签标题栏，高密度机构扫描视图：
 * - Tab 1：信号队列（粘性表头 + 紧凑 42px 双行列表 + ↑/↓ 键盘遍历；默认保护性卖出退出置顶，支持按综合分/时间/统一中值盈亏比显式重排 + Veto 红牌）
 * - Tab 2：竞价博弈（09:15–09:25，对接 fetchAuctionBoard()：6 指标高密网格 预期差/撤单诱多/爆量比/未匹配/斜率/昨封成色 + trapFlags 警示胶囊）
 * - Tab 3：主线与位阶（对接 fetchSectorRoles()：四角色确定性排序 空间龙→换手龙→趋势中军→跟风杂毛 + 传递熵降序；sectorRoles 为空时保留缓存 fallbackSectors）
 * 严守「没取到 ≠ 0」与离线零无限骨架屏纪律。
 */
import { computed, nextTick, ref } from 'vue'
import type { CallAuctionBoardReport, CallAuctionItem, SectorRoleGroup, SectorRoleMember, SectorRolesReport } from '@/api/deep'
import type { SectorRow } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { clock, missLabel, pnlClass, price, ratioPct, sideLabel, strategyLabel } from '@/utils/format'
import {
  effectiveTicketScore,
  laneRemainText,
  riskRewardOf,
  sortDeskTickets,
  sortSectorRoleMembers,
  type DeskTicket,
  type MissTicket,
} from '@/view/decision-desk'

const props = withDefaults(
  defineProps<{
    activeTab: ScannerTab
    /* Tab 1: 信号队列 */
    deckTab: 'pending' | 'executed' | 'missed'
    radarFilter: 'all' | 'gold' | 'buy' | 'warn'
    signalReady: boolean
    candidatesReady?: boolean
    pendingCount: number
    executedCount: number
    tabTickets: DeskTicket[]
    missed: MissTicket[]
    selectedId: string
    activeSymbol: string
    nowTick: number
    /* Tab 2: 竞价博弈 */
    auctionReport: CallAuctionBoardReport | null
    auctionLoading: boolean
    auctionOffline: boolean
    auctionError?: string
    /* Tab 3: 主线与位阶 */
    sectorRoles: SectorRolesReport | null
    sectorRolesLoading: boolean
    sectorRolesOffline: boolean
    sectorRolesError?: string
    fallbackSectors?: SectorRow[]
    /* 全局 */
    offline?: boolean
    loading?: boolean
  }>(),
  {
    candidatesReady: false,
    auctionError: '',
    sectorRolesError: '',
    fallbackSectors: () => [],
    offline: false,
    loading: false,
  },
)

const emit = defineEmits<{
  (e: 'update:activeTab', tab: ScannerTab): void
  (e: 'pick-deck-tab', tab: 'pending' | 'executed' | 'missed'): void
  (e: 'set-filter', filter: 'all' | 'gold' | 'buy' | 'warn'): void
  (e: 'select-ticket', id: string): void
  (e: 'select-symbol', symbol: string): void
  (e: 'refresh-scanner', tab: ScannerTab): void
}>()

const sortKey = ref<SignalSortKey>('score')
const explicitSort = ref(false)
const signalListRef = ref<HTMLElement | null>(null)

function pickSort(key: SignalSortKey) {
  if (key === 'score' && sortKey.value === 'score' && explicitSort.value) {
    // 再次点击当前「分↓」恢复默认保护性卖出置顶排序
    explicitSort.value = false
    return
  }
  sortKey.value = key
  explicitSort.value = true
}

function scoreOf(t: DeskTicket): number | null {
  return effectiveTicketScore(t)
}

function isVetoedTicket(t: DeskTicket): boolean {
  return t.status.toLowerCase() === 'rejected' || Boolean(t.risk.rule)
}

const sortedTickets = computed<DeskTicket[]>(() =>
  sortDeskTickets(props.tabTickets, sortKey.value, explicitSort.value),
)

const visibleMissed = computed<MissTicket[]>(() => props.missed.slice(0, 40))

function focusRowAt(index: number) {
  void nextTick(() => {
    const rows = signalListRef.value?.querySelectorAll<HTMLButtonElement>('.sig-row')
    const target = rows?.[index]
    if (!target) return
    target.focus()
    target.scrollIntoView?.({ block: 'nearest' })
  })
}

function onSignalListKeydown(ev: KeyboardEvent) {
  if (ev.key !== 'ArrowDown' && ev.key !== 'ArrowUp' && ev.key !== 'Home' && ev.key !== 'End') return
  if (props.deckTab === 'missed') {
    const list = visibleMissed.value
    if (!list.length) return
    ev.preventDefault()
    const cur = list.findIndex((m) => m.symbol.toUpperCase() === props.activeSymbol.toUpperCase())
    let next: number
    if (ev.key === 'Home') next = 0
    else if (ev.key === 'End') next = list.length - 1
    else if (ev.key === 'ArrowDown') next = cur < 0 ? 0 : Math.min(list.length - 1, cur + 1)
    else next = cur < 0 ? 0 : Math.max(0, cur - 1)
    const row = list[next]
    if (row) {
      emit('select-symbol', row.symbol)
      focusRowAt(next)
    }
    return
  }

  const list = sortedTickets.value
  if (!list.length) return
  ev.preventDefault()
  const cur = list.findIndex((t) => t.id === props.selectedId)
  let next: number
  if (ev.key === 'Home') next = 0
  else if (ev.key === 'End') next = list.length - 1
  else if (ev.key === 'ArrowDown') next = cur < 0 ? 0 : Math.min(list.length - 1, cur + 1)
  else next = cur < 0 ? 0 : Math.max(0, cur - 1)
  const row = list[next]
  if (row) {
    emit('select-ticket', row.id)
    focusRowAt(next)
  }
}

/* ── Tab 2: 竞价博弈语义归一化 ────────────────────────────────────────── */

function auctionBadge(item: CallAuctionItem): { label: string; tone: BadgeTone } {
  if (item.classification === 'SuperExpectedWeakToStrong') {
    return { label: '真弱转强', tone: 'up' }
  }
  if (item.classification === 'FakeSpoofTrap') {
    return { label: '诱多陷阱', tone: 'danger' }
  }
  if (item.classification === 'UnderperformingTrap') {
    return { label: '不及预期', tone: 'warn' }
  }
  return { label: '常规竞价', tone: 'neutral' }
}

function fmtSignedPct(val: number | null, scale100 = false): string {
  if (val == null || !Number.isFinite(val)) return '—'
  const num = scale100 ? val * 100 : val
  return `${num > 0 ? '+' : ''}${num.toFixed(2)}%`
}

function fmtPct(val: number | null): string {
  if (val == null || !Number.isFinite(val)) return '—'
  // 后端比例既可能是 0..1 也可能是百分比，>1.5 视为百分数
  const pct = Math.abs(val) <= 1.5 ? val * 100 : val
  return `${pct.toFixed(1)}%`
}

function fmtSignedNum(val: number | null, digits = 2): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return `${val > 0 ? '+' : ''}${val.toFixed(digits)}`
}

function fmtUnmatched(shares: number | null): string {
  if (shares == null || !Number.isFinite(shares)) return '—'
  const sign = shares > 0 ? '+' : shares < 0 ? '-' : ''
  const abs = Math.abs(shares)
  if (abs >= 1e8) return `${sign}${(abs / 1e8).toFixed(2)}亿`
  if (abs >= 1e4) return `${sign}${(abs / 1e4).toFixed(1)}万`
  return `${sign}${Math.round(abs)}股`
}

function isExplosionHot(val: number | null): boolean {
  if (val == null || !Number.isFinite(val)) return false
  // backend/pkg/market/microstructure.go: explosion_ratio 为竞价额/昨日全天额小数比率（≥0.08 即 8.0% 抢筹放量）
  const fraction = Math.abs(val) <= 1.5 ? val : val / 100
  return fraction >= 0.08
}

/* ── Tab 3: 主线与四角色位阶 ──────────────────────────────────────────── */

function roleBadgeOf(member: SectorRoleMember): { label: string; tone: BadgeTone } {
  const role = member.role
  if (role === 'SpaceLeader') return { label: '空间龙', tone: 'up' }
  if (role === 'TurnoverLeader') return { label: '换手龙', tone: 'accent' }
  if (role === 'CapacityCore') return { label: '趋势中军', tone: 'ai' }
  if (role === 'Follower') return { label: '跟风杂毛', tone: 'warn' }
  return { label: member.roleCn || '成员', tone: 'neutral' }
}

function orderedMembers(group: SectorRoleGroup): SectorRoleMember[] {
  const raw = group.members.length
    ? group.members
    : [
        ...group.spaceLeaders,
        ...group.turnoverLeaders,
        ...group.capacityCores,
        ...group.followers,
      ]
  return sortSectorRoleMembers(raw).slice(0, 6)
}

function fmtTe(val: number | null): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return val.toFixed(3)
}

function sectorHeatLookup(code: string, name: string): SectorRow | undefined {
  return props.fallbackSectors.find((s) => (code && s.code === code) || (name && s.name === name))
}
</script>

<template>
  <section class="nt-terminal-card scanner" aria-label="实时可执行扫描器">
    <!-- 34px 单行三页签标题栏 -->
    <header class="nt-card-head scanner__head">
      <div class="scanner__tabs" role="tablist" aria-label="扫描维度">
        <button
          type="button"
          role="tab"
          class="scanner__tab"
          :class="{ 'is-active': activeTab === 'signals' }"
          :aria-selected="activeTab === 'signals'"
          @click="emit('update:activeTab', 'signals')"
        >
          <span>信号队列</span>
          <span class="scanner__cnt mono">{{ signalReady && !offline ? pendingCount : '—' }}</span>
        </button>
        <button
          type="button"
          role="tab"
          class="scanner__tab"
          :class="{ 'is-active': activeTab === 'auction' }"
          :aria-selected="activeTab === 'auction'"
          @click="emit('update:activeTab', 'auction')"
        >
          <span>竞价博弈</span>
        </button>
        <button
          type="button"
          role="tab"
          class="scanner__tab"
          :class="{ 'is-active': activeTab === 'sectors' }"
          :aria-selected="activeTab === 'sectors'"
          @click="emit('update:activeTab', 'sectors')"
        >
          <span>主线与位阶</span>
        </button>
      </div>

      <div class="nt-card-head__actions">
        <NtButton
          size="sm"
          variant="ghost"
          :loading="activeTab === 'signals' ? loading : activeTab === 'auction' ? auctionLoading : sectorRolesLoading"
          title="刷新当前扫描列表"
          @click="emit('refresh-scanner', activeTab)"
        >
          刷新
        </NtButton>
        <NtHint text="左栏可执行扫描器：信号队列按评分/时间/盈亏比排序并置顶 Veto 否决红牌；竞价博弈展示预期差与 9:15–9:20 撤单诱多率；主线与位阶呈现板块四角色与传递熵传染分。" />
      </div>
    </header>

    <!-- ══ Tab 1: 信号队列 ══ -->
    <div v-if="activeTab === 'signals'" class="scanner__body" role="tabpanel" aria-label="信号队列">
      <div class="scanner__subbar">
        <div class="sub-lanes" role="tablist" aria-label="信号状态筛选">
          <button
            type="button"
            role="tab"
            class="sub-btn"
            :class="{ 'is-on': deckTab === 'pending' }"
            :aria-selected="deckTab === 'pending'"
            @click="emit('pick-deck-tab', 'pending')"
          >
            待执行 <em class="mono">{{ signalReady && !offline ? pendingCount : '—' }}</em>
          </button>
          <button
            type="button"
            role="tab"
            class="sub-btn"
            :class="{ 'is-on': deckTab === 'executed' }"
            :aria-selected="deckTab === 'executed'"
            @click="emit('pick-deck-tab', 'executed')"
          >
            已执行 <em class="mono">{{ signalReady && !offline ? executedCount : '—' }}</em>
          </button>
          <button
            type="button"
            role="tab"
            class="sub-btn"
            :class="{ 'is-on': deckTab === 'missed' }"
            :aria-selected="deckTab === 'missed'"
            @click="emit('pick-deck-tab', 'missed')"
          >
            漏选 <em class="mono">{{ candidatesReady && !offline ? missed.length : '—' }}</em>
          </button>
        </div>

        <div v-if="deckTab !== 'missed'" class="sub-sort" role="group" aria-label="排序方式">
          <button
            type="button"
            class="sort-chip"
            :class="{ 'is-on': sortKey === 'score' }"
            :title="explicitSort ? '按综合分降序（再点恢复退出置顶）' : '默认：保护性卖出置顶 + 分数降序'"
            @click="pickSort('score')"
          >
            {{ explicitSort || sortKey !== 'score' ? '分↓' : '护盘·分↓' }}
          </button>
          <button
            type="button"
            class="sort-chip"
            :class="{ 'is-on': sortKey === 'time' && explicitSort }"
            @click="pickSort('time')"
          >
            时↓
          </button>
          <button
            type="button"
            class="sort-chip"
            :class="{ 'is-on': sortKey === 'rr' && explicitSort }"
            @click="pickSort('rr')"
          >
            R:R↓
          </button>
        </div>
      </div>

      <div v-if="deckTab !== 'missed'" class="scanner__filters" role="group" aria-label="快速过滤">
        <button type="button" class="flt-chip" :class="{ 'is-on': radarFilter === 'all' }" @click="emit('set-filter', 'all')">全部</button>
        <button type="button" class="flt-chip" :class="{ 'is-on': radarFilter === 'gold' }" @click="emit('set-filter', 'gold')">黄金≥80</button>
        <button type="button" class="flt-chip" :class="{ 'is-on': radarFilter === 'buy' }" @click="emit('set-filter', 'buy')">买入</button>
        <button type="button" class="flt-chip" :class="{ 'is-on': radarFilter === 'warn' }" @click="emit('set-filter', 'warn')">异议/降级</button>
      </div>

      <div class="scanner__scroll scanner__scroll--flush">
        <div v-if="offline && !sortedTickets.length && !missed.length" class="nt-offline-state scanner__empty">
          <span class="nt-offline-state__badge">OFFLINE</span>
          <span class="nt-offline-state__title">信号服务离线 · 读数 —</span>
          <span class="nt-offline-state__meta">后端 admin 恢复后点击刷新同步实时队列</span>
        </div>

        <!-- 漏选视图 -->
        <template v-else-if="deckTab === 'missed'">
          <div v-if="visibleMissed.length" class="sig-table">
            <div class="sig-head mono" aria-hidden="true">
              <span>标的 / 策略</span>
              <span>漏选原因 · 规则/综合</span>
            </div>
            <div
              ref="signalListRef"
              class="sig-list"
              role="list"
              aria-label="漏选候选列表（支持上下方向键遍历）"
              @keydown="onSignalListKeydown"
            >
              <button
                v-for="m in visibleMissed"
                :key="`${m.symbol}-${m.strategy}`"
                type="button"
                role="listitem"
                class="sig-row"
                :class="{ 'is-selected': activeSymbol.toUpperCase() === m.symbol.toUpperCase() }"
                @click="emit('select-symbol', m.symbol)"
              >
                <div class="sig-row__top">
                  <SymbolName :code="m.symbol" mode="inline" :clickable="false" />
                  <NtBadge tone="warn">{{ missLabel(m.reason) }}</NtBadge>
                </div>
                <div class="sig-row__bot mono">
                  <span class="sig-strat">{{ strategyLabel(m.strategy) }}</span>
                  <span>规 {{ m.ruleScore ?? '—' }} · 综 {{ m.finalScore ?? '—' }}</span>
                </div>
              </button>
            </div>
          </div>
          <div v-else class="scanner__blank">当前无漏选候选记录</div>
        </template>

        <!-- 信号列表（粘性表头 + 紧凑 ~42px 双行 + ↑/↓ 键盘遍历） -->
        <template v-else>
          <div v-if="sortedTickets.length" class="sig-table">
            <div class="sig-head mono" aria-hidden="true">
              <span>标的 / 策略 · 入-止-盈</span>
              <span>分 · R:R / 效期</span>
            </div>
            <div
              ref="signalListRef"
              class="sig-list"
              role="list"
              aria-label="信号队列（支持上下方向键遍历）"
              @keydown="onSignalListKeydown"
            >
              <button
                v-for="t in sortedTickets"
                :key="t.id"
                type="button"
                role="listitem"
                class="sig-row"
                :class="{
                  'is-selected': selectedId === t.id,
                  'is-vetoed': isVetoedTicket(t),
                  'is-exit': t.side === 'sell',
                }"
                :aria-selected="selectedId === t.id"
                @click="emit('select-ticket', t.id)"
              >
                <div class="sig-row__top">
                  <div class="sig-row__sym">
                    <SymbolName :code="t.symbol" mode="inline" :clickable="false" />
                    <span class="sig-side" :class="t.side === 'buy' ? 'is-up' : 'is-down'">
                      {{ sideLabel(t.side) }}
                    </span>
                  </div>
                  <div class="sig-row__badges">
                    <NtBadge v-if="isVetoedTicket(t)" tone="danger" dot>VETO 否决</NtBadge>
                    <NtBadge v-else-if="t.objections.length > 0" tone="warn">异议 {{ t.objections.length }}</NtBadge>
                    <NtBadge v-else-if="t.degraded" tone="warn">规则分</NtBadge>
                    <span
                      class="sig-score mono"
                      :class="{ 'is-high': (scoreOf(t) ?? 0) >= 80 && !isVetoedTicket(t) }"
                    >
                      {{ scoreOf(t) ?? '—' }}
                    </span>
                  </div>
                </div>

                <div class="sig-row__bot mono">
                  <span class="sig-row__plan">
                    <span class="sig-strat">{{ strategyLabel(t.strategy) }}</span>
                    <span class="sig-prices">
                      入 {{ price(t.entryLow, t.symbol) }}–{{ price(t.entryHigh, t.symbol) }}
                      <em class="sig-sl">止{{ price(t.stop, t.symbol) }}</em>
                      <em class="sig-tp">盈{{ price(t.take, t.symbol) }}</em>
                    </span>
                  </span>
                  <span class="sig-row__meta">
                    <span class="sig-rr">{{ riskRewardOf(t) }}</span>
                    <span class="sig-time">
                      {{ t.lane === 'executed' ? (t.closedAt ? clock(t.closedAt) : '—') : laneRemainText(t.validUntil, nowTick) }}
                    </span>
                  </span>
                </div>
              </button>
            </div>
          </div>
          <div v-else class="scanner__blank">
            {{ signalReady ? '当前筛选条件下暂无信号' : '等待策略信号同步（读数 —）' }}
          </div>
        </template>
      </div>
    </div>

    <!-- ══ Tab 2: 竞价博弈 (09:15–09:25 · 6 指标微结构网格 + trapFlags) ══ -->
    <div v-else-if="activeTab === 'auction'" class="scanner__body" role="tabpanel" aria-label="竞价博弈 09:15-09:25">
      <div class="auc-kpis mono">
        <div class="auc-kpi">
          <span class="auc-kpi__k">真弱转强</span>
          <strong class="auc-kpi__v is-up">
            {{ !auctionOffline && auctionReport?.found && auctionReport.superExpectedCount != null ? auctionReport.superExpectedCount : '—' }}
          </strong>
        </div>
        <div class="auc-kpi">
          <span class="auc-kpi__k">诱多陷阱</span>
          <strong class="auc-kpi__v is-danger">
            {{ !auctionOffline && auctionReport?.found && auctionReport.fakeSpoofTrapCount != null ? auctionReport.fakeSpoofTrapCount : '—' }}
          </strong>
        </div>
        <div class="auc-kpi">
          <span class="auc-kpi__k">不及预期</span>
          <strong class="auc-kpi__v is-warn">
            {{ !auctionOffline && auctionReport?.found && auctionReport.underperformingTrapCount != null ? auctionReport.underperformingTrapCount : '—' }}
          </strong>
        </div>
      </div>

      <div class="scanner__scroll scanner__scroll--flush">
        <div v-if="auctionOffline" class="nt-offline-state scanner__empty">
          <span class="nt-offline-state__badge">OFFLINE</span>
          <span class="nt-offline-state__title">竞价博弈看板离线 · 读数 —</span>
          <span class="nt-offline-state__meta">{{ auctionError || '09:15–09:25 集合竞价微结构数据未连接' }}</span>
        </div>

        <div v-else-if="auctionReport?.items.length" class="auc-list" role="list">
          <button
            v-for="item in auctionReport.items"
            :key="item.symbol"
            type="button"
            role="listitem"
            class="auc-row"
            :class="{
              'is-selected': activeSymbol.toUpperCase() === item.symbol.toUpperCase(),
              'is-trap': item.classification === 'FakeSpoofTrap',
            }"
            @click="emit('select-symbol', item.symbol)"
          >
            <div class="auc-row__top">
              <div class="auc-row__sym">
                <SymbolName :code="item.symbol" mode="inline" :clickable="false" />
                <span v-if="item.prevConsecutive != null && item.prevConsecutive > 0" class="auc-streak mono">
                  {{ item.prevConsecutive }}板
                </span>
                <span class="auc-gap mono" :class="pnlClass(item.todayGap)" title="今日高开幅度">
                  {{ fmtSignedPct(item.todayGap) }}
                </span>
              </div>
              <NtBadge :tone="auctionBadge(item).tone">
                {{ auctionBadge(item).label }}
              </NtBadge>
            </div>

            <div class="auc-metrics mono">
              <div class="auc-m">
                <span class="auc-m__k">预期差</span>
                <strong :class="pnlClass(item.gapSurprise)">{{ fmtSignedPct(item.gapSurprise) }}</strong>
              </div>
              <div class="auc-m">
                <span class="auc-m__k">撤单诱多</span>
                <strong :class="(item.withdrawTrapRatio ?? 0) >= 0.35 ? 'is-danger' : ''">
                  {{ fmtPct(item.withdrawTrapRatio) }}
                </strong>
              </div>
              <div class="auc-m">
                <span class="auc-m__k">爆量比</span>
                <strong :class="isExplosionHot(item.explosionRatio) ? 'is-accent' : ''">
                  {{ fmtPct(item.explosionRatio) }}
                </strong>
              </div>
              <div class="auc-m">
                <span class="auc-m__k">未匹配</span>
                <strong :class="pnlClass(item.auctionUnmatched)">
                  {{ fmtUnmatched(item.auctionUnmatched) }}
                </strong>
              </div>
              <div class="auc-m">
                <span class="auc-m__k">斜率</span>
                <strong :class="pnlClass(item.rampSlope)">
                  {{ fmtSignedNum(item.rampSlope, 2) }}
                </strong>
              </div>
              <div class="auc-m">
                <span class="auc-m__k">昨封成色</span>
                <strong>{{ item.prevSealType || '—' }}</strong>
              </div>
            </div>

            <div v-if="item.trapFlags.length" class="auc-traps" aria-label="竞价陷阱标签">
              <span v-for="flag in item.trapFlags" :key="flag" class="auc-trap-chip">{{ flag }}</span>
            </div>
          </button>
        </div>

        <div v-else class="scanner__blank">
          {{ auctionLoading ? '正在加载竞价博弈截面…' : '暂无 09:15–09:25 竞价博弈样本（读数 —）' }}
        </div>
      </div>
    </div>

    <!-- ══ Tab 3: 主线与位阶 ══ -->
    <div v-else class="scanner__body" role="tabpanel" aria-label="主线与位阶">
      <div class="scanner__scroll">
        <div v-if="sectorRoles?.sectors.length" class="sec-groups">
          <article v-for="group in sectorRoles.sectors" :key="group.sectorCode || group.sectorName" class="sec-card">
            <header class="sec-card__head">
              <div class="sec-card__name">
                <strong>{{ group.sectorName || group.sectorCode }}</strong>
                <span
                  v-if="sectorHeatLookup(group.sectorCode, group.sectorName)?.heat != null"
                  class="sec-card__heat mono"
                >
                  热 {{ sectorHeatLookup(group.sectorCode, group.sectorName)!.heat!.toFixed(0) }}
                </span>
              </div>
              <span class="sec-card__te mono" title="板块平均传递熵（Transfer Entropy 龙头向跟风传导强度）">
                TE {{ fmtTe(group.avgContagionTe) }}
              </span>
            </header>

            <div class="sec-members" role="list">
              <button
                v-for="m in orderedMembers(group)"
                :key="m.symbol"
                type="button"
                role="listitem"
                class="sec-m"
                :class="{ 'is-selected': activeSymbol.toUpperCase() === m.symbol.toUpperCase() }"
                @click="emit('select-symbol', m.symbol)"
              >
                <div class="sec-m__left">
                  <NtBadge :tone="roleBadgeOf(m).tone">{{ roleBadgeOf(m).label }}</NtBadge>
                  <SymbolName :code="m.symbol" mode="inline" :clickable="false" />
                </div>
                <div class="sec-m__right mono">
                  <span :class="pnlClass(m.pctChg)">{{ fmtSignedPct(m.pctChg) }}</span>
                  <span class="sec-m__te" title="个股传递熵传染分">
                    TE {{ fmtTe(m.contagionTe ?? m.normalizedTe) }}
                  </span>
                </div>
              </button>
            </div>
          </article>
        </div>

        <!-- 当 sector-roles 为空（含离线）但存在缓存板块热力时，保留可见并诚实标注四角色/TE 缺失态 -->
        <div v-else-if="fallbackSectors.length" class="sec-groups">
          <div class="sec-fallback-note">
            {{ sectorRolesOffline ? '四角色服务离线 · 展示缓存板块热力（TE —）：' : '四角色位阶与 TE 待产出，展示实时板块热力前排：' }}
          </div>
          <button
            v-for="s in fallbackSectors.slice(0, 8)"
            :key="s.code || s.name"
            type="button"
            class="sec-fb-row"
            @click="s.leader ? emit('select-symbol', s.leader) : undefined"
          >
            <span class="sec-fb-row__name">{{ s.name }}</span>
            <span class="mono" :class="pnlClass(s.avgPct)">{{ fmtSignedPct(s.avgPct) }}</span>
            <span class="mono sec-fb-row__meta">涨停 {{ s.upLimitCount ?? '—' }} · 胜 {{ ratioPct(s.advanceRatio, 0) }}</span>
          </button>
        </div>

        <div v-else-if="sectorRolesOffline" class="nt-offline-state scanner__empty">
          <span class="nt-offline-state__badge">OFFLINE</span>
          <span class="nt-offline-state__title">主线与四角色服务离线 · 读数 —</span>
          <span class="nt-offline-state__meta">{{ sectorRolesError || '板块位阶与传递熵数据未连接' }}</span>
        </div>

        <div v-else class="scanner__blank">
          {{ sectorRolesLoading ? '正在加载板块主线与位阶…' : '暂无板块主线与四角色位阶数据（读数 —）' }}
        </div>
      </div>
    </div>
  </section>
</template>

<style scoped>
.scanner {
  height: 100%;
  min-height: 0;
  background: var(--nt-bg-1);
}

.scanner__head {
  padding: 0 8px;
}

.scanner__tabs {
  display: inline-flex;
  align-items: stretch;
  gap: 2px;
  height: 100%;
  min-width: 0;
}

.scanner__tab {
  position: relative;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  padding: 0 7px;
  border: 0;
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  white-space: nowrap;
  cursor: pointer;
  transition: color var(--nt-dur-1) var(--nt-ease);
}

.scanner__tab:hover {
  color: var(--nt-text-1);
}

.scanner__tab.is-active {
  color: var(--nt-text-0);
  font-weight: 600;
}

.scanner__tab.is-active::after {
  content: '';
  position: absolute;
  left: 6px;
  right: 6px;
  bottom: 0;
  height: 2px;
  border-radius: var(--nt-radius-pill);
  background: var(--nt-accent);
}

.scanner__tab:focus-visible,
.sub-btn:focus-visible,
.sort-chip:focus-visible,
.flt-chip:focus-visible,
.sig-row:focus-visible,
.auc-row:focus-visible,
.sec-m:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.scanner__cnt {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-2);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-micro);
}

.scanner__body {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.scanner__subbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 6px 8px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  flex-shrink: 0;
}

.sub-lanes {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.sub-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 22px;
  padding: 0 6px;
  border: 1px solid transparent;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
}

.sub-btn em {
  font-style: normal;
  color: var(--nt-text-2);
}

.sub-btn.is-on {
  color: var(--nt-text-0);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-1);
}

.sub-sort {
  display: inline-flex;
  align-items: center;
  gap: 2px;
}

.sort-chip,
.flt-chip {
  height: 20px;
  padding: 0 5px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
}

.sort-chip.is-on,
.flt-chip.is-on {
  color: var(--nt-accent);
  border-color: var(--nt-accent-border);
  background: var(--nt-accent-soft);
}

.scanner__filters {
  display: flex;
  align-items: center;
  gap: 4px;
  padding: 4px 8px 6px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  flex-shrink: 0;
}

.scanner__scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 6px;
  background: var(--nt-data-bg);
}

.scanner__scroll--flush {
  padding: 0;
}

.scanner__empty {
  margin: 0;
  border: 0;
  border-top: 1px solid var(--nt-border-0);
  border-bottom: 1px solid var(--nt-border-0);
  border-left: 2px solid var(--nt-warn);
  border-radius: 0;
  padding: 12px 10px;
}

.scanner__blank {
  padding: 20px 12px;
  text-align: center;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* ── Tab 1: 机构紧凑双行表 (~42px/行 + 粘性表头) ── */
.sig-table {
  display: flex;
  flex-direction: column;
}

.sig-head {
  position: sticky;
  top: 0;
  z-index: 2;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  height: 22px;
  padding: 0 8px;
  background: var(--nt-th-bg);
  border-bottom: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.sig-list,
.auc-list {
  display: flex;
  flex-direction: column;
}

.sec-groups {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.sig-row {
  width: 100%;
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 2px;
  min-height: 42px;
  padding: 4px 8px;
  border: 0;
  border-bottom: 1px solid var(--nt-border-0);
  border-left: 2px solid transparent;
  border-radius: 0;
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background var(--nt-dur-1) var(--nt-ease);
}

.sig-row:hover {
  background: var(--nt-row-hover);
}

.sig-row.is-selected {
  background: var(--nt-bg-3);
  border-left-color: var(--nt-accent);
}

.sig-row.is-exit:not(.is-vetoed):not(.is-selected) {
  border-left-color: var(--nt-down);
}

.sig-row.is-vetoed {
  border-left-color: var(--nt-danger);
}

.auc-row {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  border: 0;
  border-bottom: 1px solid var(--nt-border-0);
  border-left: 2px solid transparent;
  border-radius: 0;
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  text-align: left;
  cursor: pointer;
  transition: background var(--nt-dur-1) var(--nt-ease);
}

.auc-row:hover {
  background: var(--nt-row-hover);
}

.auc-row.is-selected {
  background: var(--nt-bg-3);
  border-left-color: var(--nt-accent);
}

.auc-row.is-trap {
  border-left-color: var(--nt-danger);
}

.sig-row__top,
.auc-row__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  min-width: 0;
}

.sig-row__sym,
.auc-row__sym {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
}

.sig-side {
  padding: 0 5px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  flex-shrink: 0;
}

.sig-side.is-up {
  color: var(--nt-up);
  background: var(--nt-up-soft);
}

.sig-side.is-down {
  color: var(--nt-down);
  background: var(--nt-down-soft);
}

.sig-row__badges {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.sig-score {
  min-width: 24px;
  text-align: right;
  font-size: var(--nt-fs-body);
  font-weight: 700;
  color: var(--nt-text-2);
}

.sig-score.is-high {
  color: var(--nt-accent);
}

.sig-row__bot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  min-width: 0;
}

.sig-row__plan {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
  overflow: hidden;
  white-space: nowrap;
}

.sig-prices {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.sig-prices em {
  font-style: normal;
}

.sig-row__meta {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  flex-shrink: 0;
  white-space: nowrap;
}

.sig-strat {
  font-family: var(--nt-font-sans);
  color: var(--nt-text-2);
  flex-shrink: 0;
}

.sig-rr {
  color: var(--nt-text-2);
  font-weight: 600;
  flex-shrink: 0;
}

.sig-time {
  color: var(--nt-text-3);
  flex-shrink: 0;
}

.sig-sl {
  color: var(--nt-down);
}

.sig-tp {
  color: var(--nt-up);
}

/* ── Tab 2: 竞价博弈 (6 指标密集网格) ── */
.auc-kpis {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-bg-1);
  flex-shrink: 0;
}

.auc-kpi {
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: 4px 4px;
}

.auc-kpi + .auc-kpi {
  border-left: 1px solid var(--nt-border-0);
}

.auc-kpi__k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.auc-kpi__v {
  font-size: var(--nt-fs-panel);
  font-weight: 700;
  color: var(--nt-text-1);
}

.auc-streak {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-up-soft);
  color: var(--nt-up);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.auc-gap {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.auc-metrics {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 3px 6px;
  padding-top: 3px;
  border-top: 1px solid var(--nt-border-0);
}

.auc-m {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 4px;
  min-width: 0;
}

.auc-m__k {
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  white-space: nowrap;
}

.auc-m strong {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-1);
  white-space: nowrap;
}

.auc-traps {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
}

.auc-trap-chip {
  padding: 0 5px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
  font-size: var(--nt-fs-micro);
  line-height: 16px;
}

/* ── Tab 3: 主线与位阶 ── */
.sec-card {
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: var(--nt-data-inset);
  overflow: hidden;
}

.sec-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 10px;
  background: var(--nt-bg-1);
  border-bottom: 1px solid var(--nt-border-0);
}

.sec-card__name {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-0);
}

.sec-card__heat {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-up-soft);
  color: var(--nt-up);
  font-size: var(--nt-fs-micro);
}

.sec-card__te {
  font-size: var(--nt-fs-micro);
  color: var(--nt-ai);
  white-space: nowrap;
}

.sec-members {
  display: flex;
  flex-direction: column;
}

.sec-m {
  width: 100%;
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 6px 10px;
  border: 0;
  border-top: 1px solid var(--nt-border-0);
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
  transition: background var(--nt-dur-1) var(--nt-ease);
}

.sec-m:first-child {
  border-top: 0;
}

.sec-m:hover {
  background: var(--nt-bg-2);
}

.sec-m.is-selected {
  background: var(--nt-bg-3);
  box-shadow: inset 2px 0 0 var(--nt-accent);
}

.sec-m__left {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.sec-m__right {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
  font-size: var(--nt-fs-micro);
}

.sec-m__te {
  color: var(--nt-text-3);
}

.sec-fallback-note {
  padding: 4px 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.sec-fb-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 7px 10px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-m);
  background: var(--nt-data-inset);
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.sec-fb-row:hover {
  background: var(--nt-bg-2);
}

.sec-fb-row__name {
  font-weight: 600;
}

.sec-fb-row__meta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.mono {
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
}

.up,
.is-up {
  color: var(--nt-up);
}

.down,
.is-down {
  color: var(--nt-down);
}

.is-warn {
  color: var(--nt-warn);
}

.is-danger {
  color: var(--nt-danger);
}

.is-accent {
  color: var(--nt-accent);
}
</style>
