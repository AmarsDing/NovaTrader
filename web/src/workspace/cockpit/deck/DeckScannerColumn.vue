<script lang="ts">
export type ScannerTab = 'signals' | 'auction' | 'sectors'
export type SignalSortKey = 'score' | 'time' | 'rr'

export interface StageBuyPayload {
  symbol: string
  price?: number | null
  stop?: number | null
  take?: number | null
  ticketId?: string
  autoExecute: false
}
</script>

<script setup lang="ts">
/**
 * 作战中枢 · 左栏实时可执行扫描器（DeckScannerColumn · 曜石 Obsidian）：
 * 34px 单行三页签标题栏 + 28px 紧凑副栏，高密度机构扫描视图：
 * - Tab 1：信号队列（实时现价与入/止/盈偏离%、追高风险、分离式异议数与降级徽标、创建时间、1-click 预填买单；
 *          选中行展开 1 行研判摘要 + 紧凑 DeckSignalEvidence；支持 j/k/↑/↓/Home/End/Space/Enter/'/' 键盘遍历）
 * - Tab 2：竞价博弈（09:15–09:25，对接 fetchAuctionBoard()：09:19:50–09:25:00「不可撤单」醒目倒计时胶囊；
 *          真实小数比率无量级猜测；补全竞价额/弱转强分/买撤卖撤比 + 1-click 预填买单）
 * - Tab 3：主线与位阶（齐平全出血布局：轮动状态 rotationRegime、Jaccard 换手率、热度/排名变化、加速斜率、
 *          含补涨在内的全部现存角色与连板徽标 + 1-click 预填买单）
 * - 全 3 页签统一 role="listbox" / role="option" ARIA，行数 >80 自动启用 useVirtualRows，
 *   声明 data-nt-panel-id="command-deck-scanner" 配合宿主自我回声抑制（forceSelfRefetch: false）。
 */
import { computed, nextTick, ref } from 'vue'
import type { CallAuctionBoardReport, CallAuctionItem, SectorRoleGroup, SectorRoleMember, SectorRolesReport } from '@/api/deep'
import type { SectorRow } from '@/api/market'
import SymbolName from '@/display/SymbolName.vue'
import NtBadge, { type BadgeTone } from '@/ui/NtBadge.vue'
import NtButton from '@/ui/NtButton.vue'
import NtHint from '@/ui/NtHint.vue'
import { useVirtualRows } from '@/ui/useVirtualRows'
import { clock, compactAmount, missLabel, pnlClass, price, ratioPct, sideLabel, strategyLabel } from '@/utils/format'
import { isNoCancelWindow, noCancelWindowCountdown } from '@/utils/limit'
import {
  computeTicketLiveDistance,
  effectiveTicketScore,
  laneRemainText,
  riskRewardOf,
  rotationRegimeLabel,
  sortDeskTickets,
  sortSectorRoleMembers,
  voteObjectionCount,
  type DeskTicket,
  type LiveQuoteHint,
  type MissTicket,
  type TicketLiveDistance,
} from '@/view/decision-desk'
import DeckSignalEvidence from '@/workspace/cockpit/DeckSignalEvidence.vue'
import DeckExpiredSignals from './DeckExpiredSignals.vue'

const VIRTUAL_THRESHOLD = 80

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
    /** 队列标的实时行情字典（symbol.toUpperCase() -> { last, pctChg }），缺省时优雅降级显示计划价 */
    liveQuotes?: Record<string, LiveQuoteHint>
    /** 当前市场情绪阶段（传给选中行紧凑 DeckSignalEvidence） */
    phase?: string
    /** 当前账本（传给选中行紧凑 DeckSignalEvidence） */
    book?: string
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
    liveQuotes: () => ({}),
    phase: '',
    book: 'SIM',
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
  (e: 'select-symbol', symbol: string, side?: 'buy' | 'sell'): void
  (e: 'stage-buy', payload: StageBuyPayload): void
  (e: 'ask-ticket', ticket: DeskTicket): void
  (e: 'open-chart', symbol: string): void
  (e: 'refresh-scanner', tab: ScannerTab): void
}>()

const sortKey = ref<SignalSortKey>('score')
const explicitSort = ref(false)
const quickSearch = ref('')
const searchInputRef = ref<HTMLInputElement | null>(null)
const signalScrollRef = ref<HTMLElement | null>(null)
const signalListRef = ref<HTMLElement | null>(null)
const auctionScrollRef = ref<HTMLElement | null>(null)
const auctionListRef = ref<HTMLElement | null>(null)
const sectorScrollRef = ref<HTMLElement | null>(null)
const sectorListRef = ref<HTMLElement | null>(null)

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

function voteObjectionsOf(t: DeskTicket): number {
  return voteObjectionCount(t)
}

function distOf(t: DeskTicket): TicketLiveDistance {
  const q = props.liveQuotes[t.symbol.toUpperCase()]
  return computeTicketLiveDistance(t, q)
}

function thesisOf(t: DeskTicket): string {
  const first = t.reasons[0]?.trim() || t.reason?.trim()
  if (first) return first
  return t.degraded ? '规则分触发，四维模型未复核' : '暂无研判摘要'
}

function matchesQuery(symbol: string, name?: string, extra?: string): boolean {
  const q = quickSearch.value.trim().toLowerCase()
  if (!q) return true
  return (
    symbol.toLowerCase().includes(q) ||
    (name || '').toLowerCase().includes(q) ||
    (extra || '').toLowerCase().includes(q)
  )
}

const sortedTickets = computed<DeskTicket[]>(() => {
  const ordered = sortDeskTickets(props.tabTickets, sortKey.value, explicitSort.value)
  if (!quickSearch.value.trim()) return ordered
  return ordered.filter((t) => matchesQuery(t.symbol, t.name, strategyLabel(t.strategy)))
})

const filteredMissed = computed<MissTicket[]>(() => {
  const base = props.missed
  if (!quickSearch.value.trim()) return base
  return base.filter((m) => matchesQuery(m.symbol, m.name, strategyLabel(m.strategy)))
})

const filteredAuctionItems = computed<CallAuctionItem[]>(() => {
  const items = props.auctionReport?.items ?? []
  if (!quickSearch.value.trim()) return items
  return items.filter((item) => matchesQuery(item.symbol, item.name))
})

/* ── 虚拟滚动（行 > 80 自动启用，<= 80 零开销） ─────────────────────────── */
const sigRowHeight = ref(46)
const sigVirtualEnabled = computed(
  () => props.activeTab === 'signals' && props.deckTab !== 'missed' && sortedTickets.value.length > VIRTUAL_THRESHOLD,
)
const sigTotal = computed(() => sortedTickets.value.length)
const sigVirtual = useVirtualRows({
  enabled: sigVirtualEnabled,
  total: sigTotal,
  rowHeight: sigRowHeight,
  viewportRef: signalScrollRef,
})

const renderedTickets = computed(() =>
  sigVirtualEnabled.value
    ? sortedTickets.value.slice(sigVirtual.window.value.start, sigVirtual.window.value.end)
    : sortedTickets.value,
)

const missRowHeight = ref(44)
const missVirtualEnabled = computed(
  () => props.activeTab === 'signals' && props.deckTab === 'missed' && filteredMissed.value.length > VIRTUAL_THRESHOLD,
)
const missTotal = computed(() => filteredMissed.value.length)
const missVirtual = useVirtualRows({
  enabled: missVirtualEnabled,
  total: missTotal,
  rowHeight: missRowHeight,
  viewportRef: signalScrollRef,
})

const renderedMissed = computed(() =>
  missVirtualEnabled.value
    ? filteredMissed.value.slice(missVirtual.window.value.start, missVirtual.window.value.end)
    : filteredMissed.value,
)

const aucRowHeight = ref(98)
const aucVirtualEnabled = computed(
  () => props.activeTab === 'auction' && filteredAuctionItems.value.length > VIRTUAL_THRESHOLD,
)
const aucTotal = computed(() => filteredAuctionItems.value.length)
const aucVirtual = useVirtualRows({
  enabled: aucVirtualEnabled,
  total: aucTotal,
  rowHeight: aucRowHeight,
  viewportRef: auctionScrollRef,
})

const renderedAuctionItems = computed(() =>
  aucVirtualEnabled.value
    ? filteredAuctionItems.value.slice(aucVirtual.window.value.start, aucVirtual.window.value.end)
    : filteredAuctionItems.value,
)

function onSignalScroll(ev: Event) {
  if (sigVirtualEnabled.value) sigVirtual.onScroll(ev)
  if (missVirtualEnabled.value) missVirtual.onScroll(ev)
}

function onAuctionScroll(ev: Event) {
  if (aucVirtualEnabled.value) aucVirtual.onScroll(ev)
}

/* ── Tab 2: 集合竞价不可撤单倒计时 & 无猜测纯小数比率格式化 ─────────────── */

const noCancelOpen = computed(() => {
  if (!isNoCancelWindow(props.nowTick)) return null
  const info = noCancelWindowCountdown(props.nowTick)
  if (!info.active || info.phase !== 'open') return null
  return info
})

function fmtMmSs(totalSec: number): string {
  const s = Math.max(0, Math.floor(totalSec))
  const m = Math.floor(s / 60)
  const rem = s % 60
  return `${String(m).padStart(2, '0')}:${String(rem).padStart(2, '0')}`
}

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

function isBullishAuction(item: CallAuctionItem): boolean {
  if (item.classification === 'SuperExpectedWeakToStrong') return true
  if (item.classification === 'FakeSpoofTrap' || item.classification === 'UnderperformingTrap') return false
  return (item.gapSurprise != null && item.gapSurprise > 0) || (item.todayGap != null && item.todayGap > 0)
}

function fmtSignedPct(val: number | null, scale100 = false): string {
  if (val == null || !Number.isFinite(val)) return '—'
  const num = scale100 ? val * 100 : val
  return `${num > 0 ? '+' : ''}${num.toFixed(2)}%`
}

function fmtSignedShortPct(ratio: number | null): string {
  if (ratio == null || !Number.isFinite(ratio)) return '—'
  const pct = ratio * 100
  return `${pct > 0 ? '+' : ''}${pct.toFixed(1)}%`
}

/**
 * 纯小数比率格式化（严格遵守 0.数据纪律，彻底移除 <= 1.5 量级猜测）：
 * - 0.085 -> '8.5%'
 * - 0.52  -> '52.0%'
 * - 1.8   -> '180%'（>=100% 去掉无意义小数尾，保持高密网格清晰）
 */
function fmtRatioPct(val: number | null): string {
  if (val == null || !Number.isFinite(val)) return '—'
  const pct = val * 100
  return Math.abs(pct) >= 100 ? `${Math.round(pct)}%` : `${pct.toFixed(1)}%`
}

function fmtSignedNum(val: number | null, digits = 2): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return `${val > 0 ? '+' : ''}${val.toFixed(digits)}`
}

function fmtSignedInt(val: number | null): string {
  if (val == null || !Number.isFinite(val)) return '—'
  const n = Math.round(val)
  return `${n > 0 ? '+' : ''}${n}`
}

function fmtUnmatched(shares: number | null): string {
  if (shares == null || !Number.isFinite(shares)) return '—'
  const sign = shares > 0 ? '+' : shares < 0 ? '-' : ''
  const abs = Math.abs(shares)
  if (abs >= 1e8) return `${sign}${(abs / 1e8).toFixed(2)}亿`
  if (abs >= 1e4) return `${sign}${(abs / 1e4).toFixed(1)}万`
  return `${sign}${Math.round(abs)}股`
}

/** backend/pkg/market/microstructure.go: explosion_ratio 恒为竞价额/昨日全天额小数比率（≥0.08 即 8% 抢筹放量，1.8 即 180% 爆量）。 */
function isExplosionHot(val: number | null): boolean {
  if (val == null || !Number.isFinite(val)) return false
  return val >= 0.08
}

/* ── Tab 3: 主线与全角色位阶（含补涨） ──────────────────────────────────── */

function isCatchUpRole(member: SectorRoleMember): boolean {
  const role = member.role.toLowerCase()
  return (
    role === 'catchup' ||
    role === 'catch_up' ||
    role === 'catchupleader' ||
    role === 'supplement' ||
    member.roleCn.includes('补涨')
  )
}

function roleBadgeOf(member: SectorRoleMember): { label: string; tone: BadgeTone } {
  const role = member.role
  if (role === 'SpaceLeader') return { label: '空间龙', tone: 'up' }
  if (role === 'TurnoverLeader') return { label: '换手龙', tone: 'accent' }
  if (role === 'CapacityCore') return { label: '趋势中军', tone: 'ai' }
  if (isCatchUpRole(member)) return { label: member.roleCn || '补涨', tone: 'info' }
  if (role === 'Follower') return { label: '跟风杂毛', tone: 'warn' }
  return { label: member.roleCn || '成员', tone: 'neutral' }
}

function isLeaderRole(member: SectorRoleMember): boolean {
  return (
    member.role === 'SpaceLeader' ||
    member.role === 'TurnoverLeader' ||
    member.role === 'CapacityCore' ||
    isCatchUpRole(member)
  )
}

/** 保留全部现存角色（包含补涨与跟风），绝不截断丢弃任何已存在角色。 */
function orderedMembers(group: SectorRoleGroup): SectorRoleMember[] {
  const raw = group.members.length
    ? group.members
    : [
        ...group.spaceLeaders,
        ...group.turnoverLeaders,
        ...group.capacityCores,
        ...group.followers,
      ]
  const sorted = sortSectorRoleMembers(raw)
  if (!quickSearch.value.trim()) return sorted
  return sorted.filter((m) => matchesQuery(m.symbol, m.name, group.sectorName))
}

const visibleSectors = computed(() =>
  (props.sectorRoles?.sectors ?? [])
    .map((group) => ({ ...group, members: orderedMembers(group) }))
    .filter((group) => group.members.length),
)
const visibleFallback = computed(() => props.sectorRoles?.sectors.length
  ? []
  : props.fallbackSectors.slice(0, 8).filter((s) => matchesQuery(s.leader || '', s.name, s.code)),
)
const flatSectorSymbols = computed<string[]>(() => visibleSectors.value.length
  ? visibleSectors.value.flatMap((group) => group.members.map((member) => member.symbol))
  : visibleFallback.value.map((s) => s.leader).filter(Boolean),
)

const auctionLabels: Record<string, string> = {
  one_word: '一字板', t_board: 'T 字板', early_seal: '早封', rotational_seal: '换手封',
  tail_seal: '尾封', broken_seal: '炸板', none: '未封板',
  withdraw_spoof_920: '锁单前撤单诱多', indicative_gap_drop_920: '锁单前高开回落',
  negative_ramp_dump: '竞价走低抛压', one_word_underperform: '一字板不及预期',
}

function auctionLabel(value: string) {
  if (!value) return '—'
  return auctionLabels[value] || (/[\u4e00-\u9fff]/.test(value) ? value : '其他')
}

function fmtTe(val: number | null): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return val.toFixed(3)
}

function sectorHeatLookup(code: string, name: string): SectorRow | undefined {
  return props.fallbackSectors.find((s) => (code && s.code === code) || (name && s.name === name))
}

/* ── 1-Click 预填买单（强制 autoExecute: false） ───────────────────────── */

function stageBuyTicket(t: DeskTicket) {
  const d = distOf(t)
  emit('stage-buy', {
    symbol: t.symbol,
    price: d.last ?? t.entry ?? t.entryLow ?? null,
    stop: t.stop,
    take: t.take,
    ticketId: t.id,
    autoExecute: false,
  })
}

function stageBuySymbol(symbol: string) {
  if (!symbol) return
  emit('stage-buy', { symbol, autoExecute: false })
}

/* ── 全 3 页签统一作用域键盘导航（j/k/↑/↓/Home/End/Space/Enter/'/'） ────── */

function focusOptionByIndex(container: HTMLElement | null, selector: string, index: number) {
  void nextTick(() => {
    const rows = container?.querySelectorAll<HTMLElement>(selector)
    const target = rows?.[index]
    if (!target) return
    target.focus()
    target.scrollIntoView?.({ block: 'nearest' })
  })
}

function computeNextIndex(key: string, cur: number, total: number): number | null {
  if (total <= 0) return null
  if (key === 'Home') return 0
  if (key === 'End') return total - 1
  if (key === 'ArrowDown' || key === 'j' || key === 'J') {
    return cur < 0 ? 0 : Math.min(total - 1, cur + 1)
  }
  if (key === 'ArrowUp' || key === 'k' || key === 'K') {
    return cur < 0 ? 0 : Math.max(0, cur - 1)
  }
  return null
}

function onScannerKeydown(ev: KeyboardEvent) {
  const target = ev.target as HTMLElement | null
  const isInput = target?.tagName === 'INPUT' || target?.tagName === 'TEXTAREA' || target?.tagName === 'SELECT'
  if (isInput) {
    if (ev.key === 'Escape') {
      ev.preventDefault()
      quickSearch.value = ''
      target.blur()
    }
    return
  }

  if (ev.key === '/') {
    ev.preventDefault()
    searchInputRef.value?.focus()
    searchInputRef.value?.select()
    return
  }

  // 若焦点位于行内具体操作按钮（如「预填买单」「K线」「问智脑」），Enter/Space 交给按钮原生触发
  const isInnerBtn = target?.tagName === 'BUTTON' && target.getAttribute('role') !== 'option'
  if ((ev.key === 'Enter' || ev.key === ' ') && isInnerBtn) return

  if (props.activeTab === 'signals') {
    handleSignalKeydown(ev)
  } else if (props.activeTab === 'auction') {
    handleAuctionKeydown(ev)
  } else {
    handleSectorKeydown(ev)
  }
}

function handleSignalKeydown(ev: KeyboardEvent) {
  if (props.deckTab === 'missed') {
    const list = filteredMissed.value
    if (!list.length) return
    const cur = list.findIndex((m) => m.symbol.toUpperCase() === props.activeSymbol.toUpperCase())
    if (ev.key === 'Enter' || ev.key === ' ') {
      const row = list[cur >= 0 ? cur : 0]
      if (row) {
        ev.preventDefault()
        emit('select-symbol', row.symbol, 'buy')
      }
      return
    }
    const next = computeNextIndex(ev.key, cur, list.length)
    if (next == null) return
    ev.preventDefault()
    const row = list[next]
    if (row) {
      emit('select-symbol', row.symbol, 'buy')
      if (missVirtualEnabled.value) missVirtual.scrollToIndex(next)
      focusOptionByIndex(signalListRef.value, '.sig-row', missVirtualEnabled.value ? next - missVirtual.window.value.start : next)
    }
    return
  }

  const list = sortedTickets.value
  if (!list.length) return
  const cur = list.findIndex((t) => t.id === props.selectedId)
  if (ev.key === 'Enter' || ev.key === ' ') {
    const row = list[cur >= 0 ? cur : 0]
    if (row) {
      ev.preventDefault()
      emit('select-ticket', row.id)
    }
    return
  }
  const next = computeNextIndex(ev.key, cur, list.length)
  if (next == null) return
  ev.preventDefault()
  const row = list[next]
  if (row) {
    emit('select-ticket', row.id)
    if (sigVirtualEnabled.value) sigVirtual.scrollToIndex(next)
    focusOptionByIndex(signalListRef.value, '.sig-row', sigVirtualEnabled.value ? next - sigVirtual.window.value.start : next)
  }
}

function handleAuctionKeydown(ev: KeyboardEvent) {
  const list = filteredAuctionItems.value
  if (!list.length) return
  const cur = list.findIndex((item) => item.symbol.toUpperCase() === props.activeSymbol.toUpperCase())
  if (ev.key === 'Enter' || ev.key === ' ') {
    const row = list[cur >= 0 ? cur : 0]
    if (row) {
      ev.preventDefault()
      emit('select-symbol', row.symbol, 'buy')
    }
    return
  }
  const next = computeNextIndex(ev.key, cur, list.length)
  if (next == null) return
  ev.preventDefault()
  const row = list[next]
  if (row) {
    emit('select-symbol', row.symbol, 'buy')
    if (aucVirtualEnabled.value) aucVirtual.scrollToIndex(next)
    focusOptionByIndex(auctionListRef.value, '.auc-row', aucVirtualEnabled.value ? next - aucVirtual.window.value.start : next)
  }
}

function handleSectorKeydown(ev: KeyboardEvent) {
  const list = flatSectorSymbols.value
  if (!list.length) return
  const cur = list.findIndex((s) => s.toUpperCase() === props.activeSymbol.toUpperCase())
  if (ev.key === 'Enter' || ev.key === ' ') {
    const sym = list[cur >= 0 ? cur : 0]
    if (sym) {
      ev.preventDefault()
      emit('select-symbol', sym, 'buy')
    }
    return
  }
  const next = computeNextIndex(ev.key, cur, list.length)
  if (next == null) return
  ev.preventDefault()
  const sym = list[next]
  if (sym) {
    emit('select-symbol', sym, 'buy')
    focusOptionByIndex(sectorListRef.value, '[role="option"]', next)
  }
}
</script>

<template>
  <section
    class="nt-terminal-card scanner"
    data-nt-panel-id="command-deck-scanner"
    aria-label="实时可执行扫描器"
    @keydown="onScannerKeydown"
  >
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
        <NtHint text="左栏可执行扫描器：信号队列支持实时偏离%、追高警示、选中行紧凑证据与 1 键预填买单；竞价博弈实时提示 09:20 不可撤单倒计时；主线与位阶完整展示轮动状态与补涨角色。按 / 快速筛选，j/k 或 ↑/↓ 遍历。" />
      </div>
    </header>

    <!-- 28px 快捷搜索条（'/' 快捷键直达） -->
    <div class="nt-card-subbar scanner__searchbar">
      <input
        ref="searchInputRef"
        v-model="quickSearch"
        type="text"
        class="scanner__search-in mono"
        placeholder="按 / 筛选代码或策略…"
        aria-label="扫描器快捷筛选"
      />
      <button
        v-if="quickSearch"
        type="button"
        class="scanner__search-clr"
        aria-label="清空筛选"
        @click="quickSearch = ''"
      >
        清空筛选
      </button>
      <DeckExpiredSignals v-if="activeTab === 'signals'" />
    </div>

    <!-- ══ Tab 1: 信号队列 ══ -->
    <div v-if="activeTab === 'signals'" class="scanner__body" role="tabpanel" aria-label="信号队列">
      <div class="nt-card-subbar scanner__subbar">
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
            class="sort-chip sort-chip--score"
            :class="{ 'is-on': sortKey === 'score' }"
            :title="explicitSort ? '按综合分降序（再点恢复退出置顶）' : '默认：保护性卖出置顶 + 分数降序'"
            @click="pickSort('score')"
          >
            {{ explicitSort || sortKey !== 'score' ? '分↓' : '护盘·分' }}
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

      <div v-if="deckTab !== 'missed'" class="nt-card-subbar scanner__filters" role="group" aria-label="快速过滤">
        <button type="button" class="flt-chip" :class="{ 'is-on': radarFilter === 'all' }" @click="emit('set-filter', 'all')">全部</button>
        <button type="button" class="flt-chip" :class="{ 'is-on': radarFilter === 'gold' }" @click="emit('set-filter', 'gold')">黄金≥80</button>
        <button type="button" class="flt-chip" :class="{ 'is-on': radarFilter === 'buy' }" @click="emit('set-filter', 'buy')">买入</button>
        <button type="button" class="flt-chip" :class="{ 'is-on': radarFilter === 'warn' }" @click="emit('set-filter', 'warn')">异议/降级</button>
      </div>

      <div ref="signalScrollRef" class="scanner__scroll scanner__scroll--flush" @scroll="onSignalScroll">
        <div v-if="offline && !sortedTickets.length && !filteredMissed.length" class="nt-offline-state scanner__empty">
          <span class="nt-offline-state__badge">OFFLINE</span>
          <span class="nt-offline-state__title">信号服务离线 · 读数 —</span>
          <span class="nt-offline-state__meta">后端 admin 恢复后点击刷新同步实时队列</span>
        </div>

        <!-- 漏选视图 -->
        <template v-else-if="deckTab === 'missed'">
          <div v-if="filteredMissed.length" class="sig-table">
            <div class="sig-head mono" aria-hidden="true">
              <span>标的 / 策略</span>
              <span>漏选原因 · 规则/综合</span>
            </div>
            <div
              ref="signalListRef"
              class="sig-list"
              role="listbox"
              tabindex="0"
              aria-label="漏选候选列表（支持 j/k/上下方向键遍历）"
            >
              <div
                v-if="missVirtualEnabled && missVirtual.window.value.padTop > 0"
                class="virt-spacer"
                :style="{ height: `${missVirtual.window.value.padTop}px` }"
                aria-hidden="true"
              />
              <div
                v-for="m in renderedMissed"
                :key="`${m.symbol}-${m.strategy}`"
                role="option"
                tabindex="0"
                class="sig-row"
                :class="{ 'is-selected': activeSymbol.toUpperCase() === m.symbol.toUpperCase() }"
                :aria-selected="activeSymbol.toUpperCase() === m.symbol.toUpperCase()"
                @click="emit('select-symbol', m.symbol, 'buy')"
              >
                <div class="sig-row__top">
                  <SymbolName :code="m.symbol" :name="m.name" :title="m.name" mode="inline" :clickable="false" />
                  <NtBadge tone="warn">{{ missLabel(m.reason) }}</NtBadge>
                </div>
                <div class="sig-row__bot mono">
                  <span class="sig-strat">{{ strategyLabel(m.strategy) }}</span>
                  <span>规 {{ m.ruleScore ?? '—' }} · 综 {{ m.finalScore ?? '—' }}</span>
                </div>
              </div>
              <div
                v-if="missVirtualEnabled && missVirtual.window.value.padBottom > 0"
                class="virt-spacer"
                :style="{ height: `${missVirtual.window.value.padBottom}px` }"
                aria-hidden="true"
              />
            </div>
          </div>
          <div v-else class="scanner__blank" role="status">
            {{ missed.length ? '无匹配，请清空筛选' : candidatesReady && !offline ? '当前无漏选候选记录' : '候选清单没读到，漏选未知' }}
          </div>
        </template>

        <!-- 信号列表（粘性表头 + 紧凑双行 + 选中行展开 1-line thesis & DeckSignalEvidence） -->
        <template v-else>
          <div v-if="sortedTickets.length" class="sig-table">
            <div class="sig-head mono" aria-hidden="true">
              <span>标的 / 现价·入-止-盈</span>
              <span>分 · R:R / 时·效</span>
            </div>
            <div
              ref="signalListRef"
              class="sig-list"
              role="listbox"
              tabindex="0"
              aria-label="信号队列（支持 j/k/上下方向键遍历）"
            >
              <div
                v-if="sigVirtualEnabled && sigVirtual.window.value.padTop > 0"
                class="virt-spacer"
                :style="{ height: `${sigVirtual.window.value.padTop}px` }"
                aria-hidden="true"
              />
              <div
                v-for="t in renderedTickets"
                :key="t.id"
                role="option"
                tabindex="0"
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
                    <NtBadge v-if="voteObjectionsOf(t) > 0" tone="warn" data-testid="sig-objection-badge">
                      异议 {{ voteObjectionsOf(t) }}
                    </NtBadge>
                    <NtBadge v-if="t.degraded" tone="warn" data-testid="sig-degraded-badge">规则分</NtBadge>
                    <NtBadge v-if="distOf(t).chaseRisk" tone="danger" data-testid="sig-chase-badge">追高</NtBadge>
                    <span
                      class="sig-score mono"
                      :class="{ 'is-high': (scoreOf(t) ?? 0) >= 80 && !isVetoedTicket(t) }"
                    >
                      {{ scoreOf(t) ?? '—' }}
                    </span>
                    <button
                      v-if="t.side === 'buy' && t.lane === 'pending' && !isVetoedTicket(t)"
                      type="button"
                      class="scan-stage-btn"
                      title="一键预填买单至执行舱（仅试算，绝不自动下单）"
                      @click.stop="stageBuyTicket(t)"
                    >
                      预填买单
                    </button>
                  </div>
                </div>

                <!-- 精简 ≤6 高信号字段，351px 窄列永不截断止损/止盈 -->
                <div class="sig-row__bot mono">
                  <span class="sig-row__plan">
                    <span class="sig-strat">{{ strategyLabel(t.strategy) }}</span>
                    <template v-if="distOf(t).last != null">
                      <span class="sig-live" data-testid="sig-live-price">
                        现 {{ price(distOf(t).last, t.symbol) }}
                      </span>
                      <span class="sig-dist" :class="distOf(t).chaseRisk ? 'is-danger' : pnlClass(distOf(t).toEntryPct)">
                        入{{ fmtSignedShortPct(distOf(t).toEntryPct) }}
                      </span>
                      <span class="sig-sl">止{{ fmtSignedShortPct(distOf(t).toStopPct) }}</span>
                      <span class="sig-tp">盈{{ fmtSignedShortPct(distOf(t).toTakePct) }}</span>
                    </template>
                    <template v-else>
                      <span class="sig-prices">
                        <span>入{{ price(t.entryLow, t.symbol) }}–{{ price(t.entryHigh, t.symbol) }}</span>
                        <em class="sig-sl">止{{ price(t.stop, t.symbol) }}</em>
                        <em class="sig-tp">盈{{ price(t.take, t.symbol) }}</em>
                      </span>
                    </template>
                  </span>
                  <span class="sig-row__meta">
                    <span class="sig-rr">{{ riskRewardOf(t) }}</span>
                    <span class="sig-created" title="信号生成时刻">{{ t.time ? clock(t.time).slice(0, 5) : '—' }}</span>
                    <span class="sig-time">
                      {{ t.lane === 'executed' ? (t.closedAt ? clock(t.closedAt).slice(0, 5) : '—') : laneRemainText(t.validUntil, nowTick) }}
                    </span>
                  </span>
                </div>

                <!-- 选中行展开：1-line thesis + 紧凑 DeckSignalEvidence -->
                <div v-if="selectedId === t.id" class="sig-expanded" @click.stop>
                  <p class="sig-thesis" :title="thesisOf(t)">{{ thesisOf(t) }}</p>
                  <DeckSignalEvidence
                    :ticket="t"
                    :phase="phase"
                    :book="book"
                    :offline="offline"
                    compact
                    @ask="emit('ask-ticket', t)"
                    @chart="(s) => emit('open-chart', s)"
                  />
                </div>
              </div>
              <div
                v-if="sigVirtualEnabled && sigVirtual.window.value.padBottom > 0"
                class="virt-spacer"
                :style="{ height: `${sigVirtual.window.value.padBottom}px` }"
                aria-hidden="true"
              />
            </div>
          </div>
          <div v-else class="scanner__blank" role="status">
            {{ tabTickets.length && quickSearch.trim() ? '无匹配，请清空筛选' : signalReady ? '当前筛选条件下暂无信号' : '等待策略信号同步（读数 —）' }}
          </div>
        </template>
      </div>
    </div>

    <!-- ══ Tab 2: 竞价博弈 (09:15–09:25 · 09:19:50–09:25:00 不可撤单倒计时 + 全量微结构) ══ -->
    <div v-else-if="activeTab === 'auction'" class="scanner__body" role="tabpanel" aria-label="竞价博弈 09:15-09:25">
      <!-- 09:19:50–09:25:00 不可撤单醒目倒计时胶囊（isNoCancelWindow 单源） -->
      <div
        v-if="noCancelOpen"
        class="auc-nocancel-bar mono"
        :class="noCancelOpen.locked ? 'is-locked' : 'is-warn'"
        role="alert"
        data-testid="auction-nocancel-pill"
      >
        <span class="auc-nocancel-bar__tag">不可撤单</span>
        <span class="auc-nocancel-bar__txt">
          {{
            noCancelOpen.locked
              ? `09:20–09:25 锁定期 · 剩 ${fmtMmSs(noCancelOpen.remainingSeconds)}`
              : `即将 09:20 锁单 · ${noCancelOpen.secondsToLock}s`
          }}
        </span>
      </div>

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

      <div v-if="!auctionOffline && auctionReport?.found" class="nt-card-subbar auc-scope mono" role="status">
        <span>汇总 {{ auctionReport.totalCount ?? '—' }} · 列表 {{ auctionReport.items.length }}</span>
        <span v-if="quickSearch.trim()">匹配 {{ filteredAuctionItems.length }}</span>
        <span v-if="auctionReport.degraded" class="is-warn">降级</span>
        <span v-if="auctionReport.stale" class="is-warn">过期</span>
      </div>
      <div ref="auctionScrollRef" class="scanner__scroll scanner__scroll--flush" @scroll="onAuctionScroll">
        <div v-if="auctionOffline" class="nt-offline-state scanner__empty">
          <span class="nt-offline-state__badge">OFFLINE</span>
          <span class="nt-offline-state__title">竞价博弈看板离线 · 读数 —</span>
          <span class="nt-offline-state__meta">{{ auctionError || '09:15–09:25 集合竞价微结构数据未连接' }}</span>
        </div>

        <div
          v-else-if="filteredAuctionItems.length"
          ref="auctionListRef"
          class="auc-list"
          role="listbox"
          tabindex="0"
          aria-label="集合竞价博弈列表（支持 j/k/上下方向键遍历）"
        >
          <div
            v-if="aucVirtualEnabled && aucVirtual.window.value.padTop > 0"
            class="virt-spacer"
            :style="{ height: `${aucVirtual.window.value.padTop}px` }"
            aria-hidden="true"
          />
          <div
            v-for="item in renderedAuctionItems"
            :key="item.symbol"
            role="option"
            tabindex="0"
            class="auc-row"
            :class="{
              'is-selected': activeSymbol.toUpperCase() === item.symbol.toUpperCase(),
              'is-trap': item.classification === 'FakeSpoofTrap',
            }"
            :aria-selected="activeSymbol.toUpperCase() === item.symbol.toUpperCase()"
            @click="emit('select-symbol', item.symbol, 'buy')"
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
              <div class="auc-row__right">
                <NtBadge :tone="auctionBadge(item).tone">
                  {{ auctionBadge(item).label }}
                </NtBadge>
                <button
                  v-if="isBullishAuction(item)"
                  type="button"
                  class="scan-stage-btn"
                  title="一键预填买单至执行舱（仅试算，绝不自动下单）"
                  @click.stop="stageBuySymbol(item.symbol)"
                >
                  预填买单
                </button>
              </div>
            </div>

            <div class="auc-metrics mono">
              <div class="auc-m">
                <span class="auc-m__k">预期差</span>
                <strong :class="pnlClass(item.gapSurprise)">{{ fmtSignedPct(item.gapSurprise) }}</strong>
              </div>
              <div class="auc-m">
                <span class="auc-m__k">撤单诱多</span>
                <strong :class="(item.withdrawTrapRatio ?? 0) >= 0.35 ? 'is-danger' : ''">
                  {{ fmtRatioPct(item.withdrawTrapRatio) }}
                </strong>
              </div>
              <div class="auc-m">
                <span class="auc-m__k">爆量比</span>
                <strong :class="isExplosionHot(item.explosionRatio) ? 'is-accent' : ''">
                  {{ fmtRatioPct(item.explosionRatio) }}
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
                <strong :title="item.prevSealType">{{ auctionLabel(item.prevSealType) }}</strong>
              </div>
              <div class="auc-m">
                <span class="auc-m__k">竞价额</span>
                <strong>{{ compactAmount(item.auctionAmount) }}</strong>
              </div>
              <div class="auc-m">
                <span class="auc-m__k">弱转强分</span>
                <strong :class="(item.weakToStrongScore ?? 0) >= 75 ? 'is-up' : ''">
                  {{ item.weakToStrongScore != null ? item.weakToStrongScore.toFixed(0) : '—' }}
                </strong>
              </div>
              <div class="auc-m" title="买单深度撤单比 / 卖单撤单比">
                <span class="auc-m__k">买/卖撤</span>
                <strong>
                  {{ fmtRatioPct(item.bidDepthWithdrawRatio ?? null) }}/{{ fmtRatioPct(item.askWithdrawRatio ?? null) }}
                </strong>
              </div>
            </div>

            <div v-if="item.trapFlags.length" class="auc-traps" aria-label="竞价陷阱标签">
              <span v-for="flag in item.trapFlags" :key="flag" class="auc-trap-chip" :title="flag">{{ auctionLabel(flag) }}</span>
            </div>
          </div>
          <div
            v-if="aucVirtualEnabled && aucVirtual.window.value.padBottom > 0"
            class="virt-spacer"
            :style="{ height: `${aucVirtual.window.value.padBottom}px` }"
            aria-hidden="true"
          />
        </div>

        <div v-else class="scanner__blank" role="status">
          {{ auctionReport?.items.length && quickSearch.trim() ? '无匹配，请清空筛选' : auctionLoading ? '正在加载竞价博弈截面…' : auctionError ? `竞价截面没读到：${auctionError}` : '暂无 09:15–09:25 竞价博弈样本（读数 —）' }}
        </div>
      </div>
    </div>

    <!-- ══ Tab 3: 主线与位阶（齐平全出血布局 + 轮动状态 + Jaccard + 补涨 + 连板徽标） ══ -->
    <div v-else class="scanner__body" role="tabpanel" aria-label="主线与位阶">
      <!-- 轮动全局状态条 -->
      <div
        v-if="sectorRoles && (sectorRoles.rotationRegime || sectorRoles.jaccardChurnRate != null)"
        class="nt-card-subbar sec-regime-bar mono"
        data-testid="sector-regime-bar"
      >
        <span class="sec-regime-bar__item">
          <em class="sec-regime-bar__k">轮动</em>
          <strong>{{ rotationRegimeLabel(sectorRoles.rotationRegime) }}</strong>
        </span>
        <span class="sec-regime-bar__item" title="前后交易日主线板块 Jaccard 换手率">
          <em class="sec-regime-bar__k">换手</em>
          <strong :class="(sectorRoles.jaccardChurnRate ?? 0) >= 0.6 ? 'is-warn' : ''">
            {{ fmtRatioPct(sectorRoles.jaccardChurnRate ?? null) }}
          </strong>
        </span>
        <span v-if="sectorRoles.avgJaccardChurn5d != null" class="sec-regime-bar__item">
          <em class="sec-regime-bar__k">5日均</em>
          <strong>{{ fmtRatioPct(sectorRoles.avgJaccardChurn5d) }}</strong>
        </span>
      </div>

      <div ref="sectorScrollRef" class="scanner__scroll scanner__scroll--flush">
        <div
          v-if="visibleSectors.length"
          ref="sectorListRef"
          class="sec-groups"
          role="listbox"
          tabindex="0"
          aria-label="板块主线与角色位阶列表（支持 j/k/上下方向键遍历）"
        >
          <article v-for="group in visibleSectors" :key="group.sectorCode || group.sectorName" class="sec-card">
            <header class="sec-card__head">
              <div class="sec-card__name">
                <strong>{{ group.sectorName || group.sectorCode }}</strong>
                <span
                  v-if="sectorHeatLookup(group.sectorCode, group.sectorName)?.heat != null"
                  class="sec-card__heat mono"
                >
                  热 {{ sectorHeatLookup(group.sectorCode, group.sectorName)!.heat!.toFixed(0) }}
                </span>
                <span
                  v-if="group.heatDelta != null"
                  class="sec-card__delta mono"
                  :class="pnlClass(group.heatDelta)"
                  title="板块热度日变化"
                >
                  Δ热 {{ fmtSignedNum(group.heatDelta, 1) }}
                </span>
                <span
                  v-if="group.rankDelta != null"
                  class="sec-card__delta mono"
                  :class="pnlClass(group.rankDelta)"
                  title="板块排名变化"
                >
                  位 {{ fmtSignedInt(group.rankDelta) }}
                </span>
                <span
                  v-if="group.rotationAccel != null"
                  class="sec-card__delta mono"
                  :class="pnlClass(group.rotationAccel)"
                  title="轮动加速度"
                >
                  速 {{ fmtSignedNum(group.rotationAccel, 2) }}
                </span>
              </div>
              <span class="sec-card__te mono" title="板块平均传递熵（Transfer Entropy 龙头向跟风传导强度）">
                TE {{ fmtTe(group.avgContagionTe) }}
              </span>
            </header>

            <div class="sec-members">
              <div
                v-for="m in group.members"
                :key="m.symbol"
                role="option"
                tabindex="0"
                class="sec-m"
                :class="{ 'is-selected': activeSymbol.toUpperCase() === m.symbol.toUpperCase() }"
                :aria-selected="activeSymbol.toUpperCase() === m.symbol.toUpperCase()"
                @click="emit('select-symbol', m.symbol, 'buy')"
              >
                <div class="sec-m__left">
                  <NtBadge :tone="roleBadgeOf(m).tone">{{ roleBadgeOf(m).label }}</NtBadge>
                  <SymbolName :code="m.symbol" :name="m.name" :title="m.name" mode="inline" :clickable="false" />
                  <span v-if="m.consecutive != null && m.consecutive > 0" class="sec-streak mono">
                    {{ m.consecutive }}板
                  </span>
                  <span v-if="m.oneWord" class="sec-oneword">一字</span>
                </div>
                <div class="sec-m__right mono">
                  <span :class="pnlClass(m.pctChg)">{{ fmtSignedPct(m.pctChg) }}</span>
                  <span class="sec-m__te" title="个股传递熵传染分">
                    TE {{ fmtTe(m.contagionTe ?? m.normalizedTe) }}
                  </span>
                  <button
                    v-if="isLeaderRole(m)"
                    type="button"
                    class="scan-stage-btn"
                    title="一键预填买单至执行舱（仅试算，绝不自动下单）"
                    aria-label="预填买单"
                    @click.stop="stageBuySymbol(m.symbol)"
                  >
                    预填
                  </button>
                </div>
              </div>
            </div>
          </article>
        </div>

        <!-- 当 sector-roles 为空（含离线）但存在缓存板块热力时，保留可见并诚实标注四角色/TE 缺失态 -->
        <div
          v-else-if="visibleFallback.length"
          ref="sectorListRef"
          class="sec-groups"
          role="listbox"
          tabindex="0"
          aria-label="缓存板块热力列表"
        >
          <div class="sec-fallback-note">
            {{ sectorRolesOffline ? '四角色服务离线 · 展示缓存板块热力（TE —）：' : '四角色位阶与 TE 待产出，展示实时板块热力前排：' }}
          </div>
          <div
            v-for="s in visibleFallback"
            :key="s.code || s.name"
            role="option"
            tabindex="0"
            class="sec-fb-row"
            :aria-selected="Boolean(s.leader && activeSymbol.toUpperCase() === s.leader.toUpperCase())"
            @click="s.leader ? emit('select-symbol', s.leader, 'buy') : undefined"
          >
            <span class="sec-fb-row__name">{{ s.name }}</span>
            <span class="mono" :class="pnlClass(s.avgPct)">{{ fmtSignedPct(s.avgPct) }}</span>
            <span class="mono sec-fb-row__meta">涨停 {{ s.upLimitCount ?? '—' }} · 胜 {{ ratioPct(s.advanceRatio, 0) }}</span>
            <button
              v-if="s.leader"
              type="button"
              class="scan-stage-btn"
              @click.stop="stageBuySymbol(s.leader)"
            >
              预填买单
            </button>
          </div>
        </div>

        <div v-else-if="quickSearch.trim() && (sectorRoles?.sectors.length || fallbackSectors.length)" class="scanner__blank" role="status">
          无匹配，请清空筛选
        </div>
        <div v-else-if="sectorRolesOffline" class="nt-offline-state scanner__empty">
          <span class="nt-offline-state__badge">OFFLINE</span>
          <span class="nt-offline-state__title">主线与四角色服务离线 · 读数 —</span>
          <span class="nt-offline-state__meta">{{ sectorRolesError || '板块位阶与传递熵数据未连接' }}</span>
        </div>

        <div v-else class="scanner__blank" role="status">
          {{ sectorRolesLoading ? '正在加载板块主线与位阶…' : sectorRolesError ? `板块主线没读到：${sectorRolesError}` : '暂无板块主线与四角色位阶数据（读数 —）' }}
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
.sec-m:focus-visible,
.sec-fb-row:focus-visible,
.scan-stage-btn:focus-visible {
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

/* 28px 二级工具条（对齐 04-落地检查清单） */
.nt-card-subbar {
  display: flex;
  align-items: center;
  min-height: 28px;
  height: 28px;
  padding: 0 8px;
  border-bottom: 1px solid var(--nt-border-0);
  background: var(--nt-data-bg);
  flex-shrink: 0;
}

.scanner__searchbar {
  gap: 4px;
  background: var(--nt-bg-0);
}

.scanner__search-in {
  flex: 1 1 auto;
  min-width: 0;
  height: 20px;
  padding: 0 4px;
  border: 0;
  background: transparent;
  color: var(--nt-text-1);
  font-size: var(--nt-fs-micro);
  outline: none;
}

.scanner__search-in::placeholder {
  color: var(--nt-text-3);
}

.scanner__search-clr {
  padding: 0 4px;
  border: 0;
  background: transparent;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  cursor: pointer;
}

.scanner__search-clr:hover {
  color: var(--nt-text-1);
}

.scanner__body {
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.scanner__subbar {
  justify-content: space-between;
  gap: 4px;
}

.sub-lanes {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.sub-btn {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  height: 20px;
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
  flex-shrink: 0;
}

/* 固定宽度排序芯片，避免切换文案时跳动 */
.sort-chip {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-width: 32px;
  height: 20px;
  padding: 0 4px;
  border: 1px solid var(--nt-border-0);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font: inherit;
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  cursor: pointer;
}

.sort-chip--score {
  min-width: 48px;
}

.flt-chip {
  height: 20px;
  padding: 0 6px;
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
  gap: 4px;
}

.scanner__scroll {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 8px;
  background: var(--nt-data-bg);
}

.scanner__scroll--flush {
  padding: 0;
}

.virt-spacer {
  flex: none;
  pointer-events: none;
}

.scanner__empty {
  margin: 0;
  border: 0;
  border-top: 1px solid var(--nt-border-0);
  border-bottom: 1px solid var(--nt-border-0);
  border-left: 2px solid var(--nt-warn);
  border-radius: 0;
  padding: 12px 8px;
}

.scanner__blank {
  padding: 20px 12px;
  text-align: center;
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* 1-Click 预填买单按钮 */
.scan-stage-btn {
  display: inline-flex;
  align-items: center;
  height: 18px;
  padding: 0 5px;
  border: 1px solid color-mix(in srgb, var(--nt-up) 45%, var(--nt-border-1));
  border-radius: var(--nt-radius-s);
  background: var(--nt-up-soft);
  color: var(--nt-up);
  font: inherit;
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  white-space: nowrap;
  cursor: pointer;
  flex-shrink: 0;
}

.scan-stage-btn:hover {
  background: color-mix(in srgb, var(--nt-up) 22%, var(--nt-bg-1));
}

/* ── Tab 1: 机构紧凑双行表 + 选中行内嵌紧凑证据 ── */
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
.auc-list,
.sec-groups {
  display: flex;
  flex-direction: column;
  outline: none;
}

/* 列表容器本身可聚焦（方向键选行），键盘进来时要看得见焦点在哪 */
.sig-list:focus-visible,
.auc-list:focus-visible,
.sec-groups:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -2px;
}

.sig-row {
  width: 100%;
  display: flex;
  flex-direction: column;
  justify-content: center;
  gap: 4px;
  min-height: 44px;
  padding: 4px 8px;
  border: 0;
  border-bottom: 1px solid var(--nt-border-0);
  border-left: 2px solid transparent;
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  text-align: left;
  cursor: pointer;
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

.sig-row__top,
.auc-row__top {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 4px;
  min-width: 0;
}

.sig-row__sym,
.auc-row__sym {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  font-size: var(--nt-fs-caption);
  font-weight: 600;
}

.sig-side {
  padding: 0 4px;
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

.sig-row__badges,
.auc-row__right {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
}

.sig-score {
  min-width: 22px;
  text-align: right;
  font-size: var(--nt-fs-body);
  font-weight: 700;
  color: var(--nt-text-2);
}

.sig-score.is-high {
  color: var(--nt-accent);
}

/* 351px 零截断：允许必要换行而非 overflow:hidden 切掉止损/止盈 */
.sig-row__bot {
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 2px 6px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  min-width: 0;
}

.sig-row__plan {
  display: inline-flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 4px;
  min-width: 0;
}

.sig-prices {
  display: inline-flex;
  align-items: baseline;
  flex-wrap: wrap;
  gap: 4px;
}

.sig-prices em {
  font-style: normal;
}

.sig-live {
  color: var(--nt-text-1);
  font-weight: 600;
}

.sig-dist {
  font-weight: 600;
}

.sig-row__meta {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  flex-shrink: 0;
  white-space: nowrap;
  margin-left: auto;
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

.sig-created,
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

/* 选中行展开：1-line thesis + 紧凑证据 */
.sig-expanded {
  margin-top: 4px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  overflow: hidden;
  cursor: default;
}

.sig-thesis {
  margin: 0;
  padding: 4px 8px;
  background: var(--nt-bg-1);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* ── Tab 2: 竞价博弈（09:19:50–09:25:00 不可撤单倒计时 + 9 指标网格） ── */
.auc-nocancel-bar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  min-height: 28px;
  padding: 0 8px;
  border-bottom: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-micro);
  font-weight: 700;
  flex-shrink: 0;
}

.auc-nocancel-bar.is-warn {
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
}

.auc-nocancel-bar.is-locked {
  background: var(--nt-danger-soft);
  color: var(--nt-danger);
}

.auc-nocancel-bar__tag {
  padding: 1px 6px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: inherit;
}

.auc-scope {
  gap: 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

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
  padding: 4px;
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

.auc-row {
  width: 100%;
  display: flex;
  flex-direction: column;
  gap: 4px;
  padding: 6px 8px;
  border: 0;
  border-bottom: 1px solid var(--nt-border-0);
  border-left: 2px solid transparent;
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  text-align: left;
  cursor: pointer;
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

.auc-streak,
.sec-streak {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-up-soft);
  color: var(--nt-up);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  flex-shrink: 0;
}

.sec-oneword {
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-warn-soft);
  color: var(--nt-warn);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  flex-shrink: 0;
}

.auc-gap {
  font-size: var(--nt-fs-micro);
  font-weight: 600;
}

.auc-metrics {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 4px 6px;
  padding-top: 4px;
  border-top: 1px solid var(--nt-border-0);
}

.auc-m {
  display: flex;
  flex-wrap: wrap;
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

/* ── Tab 3: 主线与位阶（齐平全出血布局） ── */
.sec-regime-bar {
  gap: 12px;
  font-size: var(--nt-fs-micro);
  background: var(--nt-bg-1);
}

.sec-regime-bar__item {
  display: inline-flex;
  align-items: baseline;
  gap: 4px;
  white-space: nowrap;
}

.sec-regime-bar__k {
  font-family: var(--nt-font-sans);
  font-style: normal;
  color: var(--nt-text-3);
}

.sec-regime-bar__item strong {
  color: var(--nt-text-1);
  font-weight: 600;
}

.sec-card {
  border-bottom: 1px solid var(--nt-border-1);
  background: var(--nt-data-bg);
}

.sec-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  padding: 6px 8px;
  background: var(--nt-bg-1);
  border-bottom: 1px solid var(--nt-border-0);
}

.sec-card__name {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 4px 6px;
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

.sec-card__delta {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-2);
}

.sec-card__te {
  font-size: var(--nt-fs-micro);
  color: var(--nt-ai);
  white-space: nowrap;
  flex-shrink: 0;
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
  padding: 6px 8px;
  border: 0;
  border-top: 1px solid var(--nt-border-0);
  border-left: 2px solid transparent;
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.sec-m:first-child {
  border-top: 0;
}

.sec-m:hover {
  background: var(--nt-row-hover);
}

.sec-m.is-selected {
  background: var(--nt-bg-3);
  border-left-color: var(--nt-accent);
}

.sec-m__left :deep(.sn),
.auc-row__sym :deep(.sn) {
  min-width: 0;
}

.sec-m__left :deep(.sn__code),
.auc-row__sym :deep(.sn__code) {
  flex-shrink: 0;
}

.sec-m__left {
  display: inline-flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  min-width: 0;
}

.sec-m__right {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex-shrink: 0;
  font-size: var(--nt-fs-micro);
}

.sec-m__te {
  color: var(--nt-text-3);
}

.sec-fallback-note {
  padding: 6px 8px;
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  border-bottom: 1px solid var(--nt-border-0);
}

.sec-fb-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 6px;
  padding: 6px 8px;
  border-bottom: 1px solid var(--nt-border-0);
  background: transparent;
  color: var(--nt-text-1);
  font: inherit;
  font-size: var(--nt-fs-caption);
  cursor: pointer;
}

.sec-fb-row:hover {
  background: var(--nt-row-hover);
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
