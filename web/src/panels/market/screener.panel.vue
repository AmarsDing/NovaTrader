<script setup lang="ts">
/**
 * 实时多列量化选股扫描器（Institutional Quantitative Screener Grid）
 * 对标 OpenBB AG Grid + FinceptTerminal Screener + Wind iFind：
 * - 单行策略预设与紧凑 34px 筛选工具栏（flex-wrap: nowrap，零横向截断溢出）；
 * - <NtTable> 虚拟滚动 + 价格/涨幅 flash 闪烁 + 内联 kind:'sparkline' 分时曲线 + 位阶徽标 + Veto 盾牌；
 * - 单击任意行向当前面板 4 色联动组广播标的（useSymbolStore.setGroupSymbol）；
 * - 右键 <NtContextMenu> 支持：切至同组 K 线 / 打开 F10 / 发送智脑深研 / 预填下单试算；
 * - 严守「没取到 != 0」与 Fail-Closed Veto 纪律，离线经 offline-guard.ts 即时收敛至结构化空态（全指标显 —）。
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  fetchAuctionBoard,
  fetchEtfRotation,
  fetchSectorRoles,
  type CallAuctionItem,
  type EtfEvalRow,
  type SectorRoleMember,
} from '@/api/deep'
import {
  fetchSecurityBasics,
  getBars,
  getFactors,
  getQuote,
  listLimits,
  type FactorPoint,
  type LimitBoard,
  type QuoteView,
} from '@/api/market'
import { listSignals, type SignalItem } from '@/api/signals'
import { listCandidates, type Candidate } from '@/api/strategy'
import SymbolName from '@/display/SymbolName.vue'
import { useAiRequestStore } from '@/stores/ai-request'
import { useF10Store } from '@/stores/f10'
import { useSecurityStore } from '@/stores/security'
import { FDC3_CHANNELS, usePanelLinkGroup, useSymbolStore } from '@/stores/symbol'
import NtButton from '@/ui/NtButton.vue'
import NtContextMenu, { type NtContextMenuItem } from '@/ui/NtContextMenu.vue'
import NtFreshness from '@/ui/NtFreshness.vue'
import NtHint from '@/ui/NtHint.vue'
import NtIcon from '@/ui/NtIcon.vue'
import NtTable, { type NtTableColumn } from '@/ui/NtTable.vue'
import { useToast } from '@/ui/useToast'
import { minBuyLot } from '@/utils/ashare-lot'
import { compactAmount, num, pick, pnlClass, ppText, price, type RawRecord } from '@/utils/format'
import { boardTag } from '@/utils/limit'
import {
  isBackendOfflineError,
  useBackendReachability,
  withOfflineSettlement,
  type SettlementStatus,
} from '@/utils/offline-guard'
import { loadPanelPrefs, savePanelPrefs } from '@/utils/panel-prefs'
import { normalizeCode } from '@/utils/symbol'
import { getWorkbench } from '@/workspace/inject'
import { setPanelLinkGroup } from '@/workspace/panel-registry'
import { dataFrame } from '@/ws/data-frame'
import { onPush, subscribe, type WsPushMessage } from '@/ws/hub'
import { useScreenerResearch } from './screener-kronos'

type PresetKey = 'strong' | 'auction' | 'leader' | 'kronos' | 'etf'
type BoardFilter = 'all' | 'main' | 'cyb' | 'kcb' | 'bj'
type ScoreSource = 'signal' | 'auction' | 'sector' | 'etf' | ''
type RoleTier = 'space_leader' | 'turnover_leader' | 'capacity_core' | 'follower' | 'etf' | 'unknown'
type VetoStatus = 'pass' | 'veto' | 'unknown'

interface PresetDef {
  key: PresetKey
  label: string
  defaults: {
    pctMin: string
    pctMax: string
    volRatioMin: string
    turnoverMin: string
    turnoverMax: string
    kronosMin: string
    vetoOnly: boolean
  }
  defaultSortKey: string
  defaultSortDir: 'asc' | 'desc'
}

interface ScreenerRow {
  symbol: string
  name: string
  sectorName: string
  roleTier: RoleTier
  roleLabel: string
  last: number | null
  pctChg: number | null
  sparkline: (number | null)[]
  volumeRatio: number | null
  turnoverRate: number | null
  amount: number | null
  onlineKronosUpProb: number | null
  readonly kronosUpProb: number | null
  kronosVolAmp: number | null
  score: number | null
  /** 综合分口径归属：信号 / 竞价 / 板块 / ETF，避免异构分值混池无标注。 */
  scoreSource: ScoreSource
  gapSurprise: number | null
  inAuctionBoard: boolean
  auctionClass: string
  hasSignalSource: boolean
  consecutive: number | null
  tradeStatus: string
  /** 静态上游排雷拦截项（拍卖陷阱/风控驳回/候选过滤/炸板/板块告警/ETF 过滤）。 */
  staticVetoReasons: string[]
  /** 是否具备至少一项上游评估证据（竞价/信号/候选/板块/涨停/ETF）。 */
  hasRiskSourceEvidence: boolean
  /** ST / 停牌基础信息是否已在 securityStore 中核验落位。 */
  basicVerified: boolean
  /** 实时/快照行情（换手、涨跌幅、交易状态）是否已核验。 */
  quoteVerified: boolean
  vetoStatus: VetoStatus
  vetoReasons: string[]
  isEtf: boolean
  isT0: boolean
  stampDutyFree: boolean
  strategy: string
  asOf: string
  [key: string]: unknown
}

const PRESETS: readonly PresetDef[] = [
  {
    key: 'strong',
    label: '全市场强势',
    defaults: {
      pctMin: '2',
      pctMax: '',
      volRatioMin: '',
      turnoverMin: '',
      turnoverMax: '',
      kronosMin: '',
      vetoOnly: false,
    },
    defaultSortKey: 'pctChg',
    defaultSortDir: 'desc',
  },
  {
    key: 'auction',
    label: '竞价超预期',
    defaults: {
      pctMin: '1',
      pctMax: '',
      volRatioMin: '1.5',
      turnoverMin: '',
      turnoverMax: '',
      kronosMin: '',
      vetoOnly: true,
    },
    defaultSortKey: 'gapSurprise',
    defaultSortDir: 'desc',
  },
  {
    key: 'leader',
    label: '换手龙头',
    defaults: {
      pctMin: '3',
      pctMax: '',
      volRatioMin: '',
      turnoverMin: '5',
      turnoverMax: '40',
      kronosMin: '',
      vetoOnly: true,
    },
    defaultSortKey: 'roleLabel',
    defaultSortDir: 'desc',
  },
  {
    key: 'kronos',
    label: 'Kronos 高胜率',
    defaults: {
      pctMin: '',
      pctMax: '',
      volRatioMin: '',
      turnoverMin: '',
      turnoverMax: '',
      kronosMin: '60',
      vetoOnly: true,
    },
    defaultSortKey: 'kronosUpProb',
    defaultSortDir: 'desc',
  },
  {
    key: 'etf',
    label: '免税 ETF',
    defaults: {
      pctMin: '',
      pctMax: '',
      volRatioMin: '',
      turnoverMin: '',
      turnoverMax: '',
      kronosMin: '',
      vetoOnly: false,
    },
    defaultSortKey: 'score',
    defaultSortDir: 'desc',
  },
] as const

const BOARD_FILTERS: readonly { key: BoardFilter; label: string }[] = [
  { key: 'all', label: '全部' },
  { key: 'main', label: '主板' },
  { key: 'cyb', label: '创业板' },
  { key: 'kcb', label: '科创板' },
  { key: 'bj', label: '北交所' },
] as const

const SCORE_SOURCE_META: Record<Exclude<ScoreSource, ''>, { label: string; title: string }> = {
  signal: { label: '信号', title: '策略信号 / 候选综合分' },
  auction: { label: '竞价', title: '集合竞价策略分' },
  sector: { label: '板块', title: '板块角色生态分' },
  etf: { label: 'ETF', title: 'ETF 动量趋势分（×100）' },
}

const ROLE_ORDER: Record<RoleTier, number> = {
  space_leader: 5,
  turnover_leader: 4,
  capacity_core: 3,
  etf: 2,
  follower: 1,
  unknown: 0,
}

const LEADER_CORE_TIERS: ReadonlySet<RoleTier> = new Set(['space_leader', 'turnover_leader', 'capacity_core'])

const VETO_ORDER: Record<VetoStatus, number> = {
  pass: 3,
  unknown: 2,
  veto: 1,
}

const PREFS_KEY = 'nt.prefs.panel.screener.v1'
const PREFS_ALLOW = {
  preset: ['strong', 'auction', 'leader', 'kronos', 'etf'],
  vetoOnly: ['0', '1'],
} as const

const MAX_BASICS_BATCH = 100
const ENRICH_WAVE_SIZE = 24
const MAX_ENRICH_UNIVERSE = 100
const ENRICH_WAVE_DELAY_MS = 40
const ENRICH_CONCURRENCY = 6
const SPARKLINE_MAX_POINTS = 48
const PUSH_REFRESH_MIN_MS = 20000
const SCROLL_ENRICH_DEBOUNCE_MS = 120
const DENSE_ROW_HEIGHT_PX = 22

const savedPrefs = loadPanelPrefs(PREFS_KEY, PREFS_ALLOW)
const initialPreset = (savedPrefs.preset as PresetKey | undefined) ?? 'strong'
const initialPresetDef = PRESETS.find((p) => p.key === initialPreset) ?? PRESETS[0]!

const symbolStore = useSymbolStore()
const securityStore = useSecurityStore()
const f10Store = useF10Store()
const aiRequestStore = useAiRequestStore()
const toast = useToast()
const reachability = useBackendReachability()
const { session: research, refresh: refreshResearch, probability: researchProbability } = useScreenerResearch()

const pageEl = ref<HTMLElement | null>(null)
const panelId = ref('screener')
const activePreset = ref<PresetKey>(initialPresetDef.key)
/** 用户显式点击「清空」时允许临时放宽预设域语义过滤（切预设时自动恢复严格域过滤）。 */
const presetDomainRelaxed = ref(false)

/* ---------- 筛选状态 ---------- */
const boardFilter = ref<BoardFilter>('all')
const pctMin = ref(initialPresetDef.defaults.pctMin)
const pctMax = ref(initialPresetDef.defaults.pctMax)
const volRatioMin = ref(initialPresetDef.defaults.volRatioMin)
const turnoverMin = ref(initialPresetDef.defaults.turnoverMin)
const turnoverMax = ref(initialPresetDef.defaults.turnoverMax)
const kronosMin = ref(initialPresetDef.defaults.kronosMin)
const vetoOnly = ref(
  savedPrefs.vetoOnly !== undefined ? savedPrefs.vetoOnly === '1' : initialPresetDef.defaults.vetoOnly,
)
const queryText = ref('')

const sortKey = ref<string>(initialPresetDef.defaultSortKey)
const sortDir = ref<'' | 'asc' | 'desc'>(initialPresetDef.defaultSortDir)

/* ---------- 面板数据与离线收敛状态 ---------- */
const rows = ref<ScreenerRow[]>([])
const status = ref<SettlementStatus>('idle')
const loading = ref(false)
const errorText = ref('')
const missingSources = ref<string[]>([])
const offlineReason = ref('')
const freshAt = ref<number | null>(null)
const selectedSymbol = ref('')

/* ---------- FDC3 4 色符号联动组（usePanelLinkGroup + 回声抑制） ---------- */
const panelLink = usePanelLinkGroup(panelId)
const linkGroup = panelLink.group
const linkGroupMeta = panelLink.channel
const activeGroupSymbol = panelLink.symbol

watch(
  activeGroupSymbol,
  (sym) => {
    if (panelLink.isSelfEcho.value) return
    if (sym) selectedSymbol.value = sym
  },
  { immediate: true },
)

const linkMenuOpen = ref(false)
const linkMenuX = ref(0)
const linkMenuY = ref(0)
const linkBtnRef = ref<HTMLElement | null>(null)

const linkMenuItems = computed<NtContextMenuItem[]>(() =>
  FDC3_CHANNELS.map((opt) => ({
    id: `link-${opt.id}`,
    label: `[${opt.glyph}] ${opt.label}`,
    checked: linkGroup.value === opt.id,
    shortcut: opt.id === 'unlinked' ? '局部' : symbolStore.getGroupSymbol(opt.id) || '—',
    action: () => {
      setPanelLinkGroup(panelId.value, opt.id)
      panelLink.setGroup(opt.id)
      if (opt.id !== 'global' && opt.id !== 'unlinked' && !symbolStore.getGroupSymbol(opt.id) && selectedSymbol.value) {
        symbolStore.setGroupSymbol(opt.id, selectedSymbol.value, `${panelId.value}:group`)
      }
    },
  })),
)

function openLinkMenu(event: MouseEvent) {
  const rect = (event.currentTarget as HTMLElement | null)?.getBoundingClientRect()
  linkMenuX.value = rect ? rect.left : event.clientX
  linkMenuY.value = rect ? rect.bottom + 4 : event.clientY
  linkMenuOpen.value = !linkMenuOpen.value
}

/* ---------- 表格列定义（证券固定左列，Veto 固定右列） ---------- */
const columns: NtTableColumn<ScreenerRow>[] = [
  { key: 'symbol', title: '证券', kind: 'symbol', symbolMode: 'inline', pinned: 'left', hideable: false, sortable: true, width: '154px' },
  {
    key: 'roleLabel',
    title: '位阶',
    width: '74px',
    sortable: true,
    compare: (a, b) =>
      ROLE_ORDER[a.roleTier] - ROLE_ORDER[b.roleTier] ||
      (a.score ?? -Infinity) - (b.score ?? -Infinity) ||
      (a.pctChg ?? -Infinity) - (b.pctChg ?? -Infinity),
  },
  { key: 'last', title: '现价', align: 'right', mono: true, flash: 'price', sortable: true, width: '74px' },
  { key: 'pctChg', title: '涨幅%', align: 'right', mono: true, flash: 'diff', sortable: true, width: '80px' },
  { key: 'gapSurprise', title: '竞价差%', align: 'right', mono: true, sortable: true, width: '74px' },
  {
    key: 'sparkline',
    title: '分时',
    kind: 'sparkline',
    sparkWidth: 66,
    sparkHeight: 18,
    sparkFill: true,
    sparkStroke: (row) => {
      if (row.pctChg != null && row.pctChg > 0) return 'var(--nt-up)'
      if (row.pctChg != null && row.pctChg < 0) return 'var(--nt-down)'
      return 'var(--nt-accent)'
    },
    width: '78px',
  },
  { key: 'volumeRatio', title: '量比', align: 'right', mono: true, sortable: true, width: '60px' },
  { key: 'turnoverRate', title: '换手%', align: 'right', mono: true, sortable: true, width: '70px' },
  { key: 'amount', title: '成交额', align: 'right', mono: true, sortable: true, width: '82px' },
  { key: 'kronosUpProb', title: 'Kronos↑%', align: 'right', mono: true, flash: 'diff', sortable: true, width: '88px' },
  { key: 'score', title: '综合分', align: 'right', mono: true, sortable: true, width: '98px' },
  {
    key: 'vetoStatus',
    title: 'Veto 闸门',
    align: 'center',
    pinned: 'right',
    width: '84px',
    sortable: true,
    compare: (a, b) => VETO_ORDER[a.vetoStatus] - VETO_ORDER[b.vetoStatus],
  },
]

/* ---------- 数值筛选与真实量化预设语义 ---------- */
function parseBound(raw: string): number | null {
  const trimmed = raw.trim()
  if (!trimmed) return null
  const val = Number(trimmed)
  return Number.isFinite(val) ? val : null
}

const hasActiveNumericFilter = computed(
  () =>
    pctMin.value.trim() !== '' ||
    pctMax.value.trim() !== '' ||
    volRatioMin.value.trim() !== '' ||
    turnoverMin.value.trim() !== '' ||
    turnoverMax.value.trim() !== '' ||
    kronosMin.value.trim() !== '' ||
    queryText.value.trim() !== '',
)

const hasDomainConstraint = computed(
  () => !presetDomainRelaxed.value && (activePreset.value === 'auction' || activePreset.value === 'leader'),
)

const hasBoardFilter = computed(() => activePreset.value !== 'etf' && boardFilter.value !== 'all')

const hasAnyFilter = computed(
  () => hasActiveNumericFilter.value || vetoOnly.value || hasDomainConstraint.value || hasBoardFilter.value,
)

function boardKindOf(symbol: string): Exclude<BoardFilter, 'all'> {
  const tag = boardTag(symbol)
  if (tag === 'board.cyb') return 'cyb'
  if (tag === 'board.kcb') return 'kcb'
  if (tag === 'board.bj') return 'bj'
  return 'main'
}

function matchesBoardFilter(row: ScreenerRow): boolean {
  if (activePreset.value === 'etf' || boardFilter.value === 'all') return true
  return boardKindOf(row.symbol) === boardFilter.value
}

function matchesPresetDomain(row: ScreenerRow, preset: PresetKey, relaxed: boolean): boolean {
  if (preset === 'etf') return row.isEtf
  if (row.isEtf) return false
  if (relaxed) return true
  if (preset === 'auction') {
    if (!row.inAuctionBoard) return false
    return row.auctionClass === 'SuperExpectedWeakToStrong' || (row.gapSurprise !== null && row.gapSurprise > 0)
  }
  if (preset === 'leader') {
    return LEADER_CORE_TIERS.has(row.roleTier)
  }
  return true
}

function invertedRange(min: string, max: string) {
  const low = parseBound(min)
  const high = parseBound(max)
  return low != null && high != null && low > high
}

const pctInvalid = computed(() => invertedRange(pctMin.value, pctMax.value))
const turnoverInvalid = computed(() => invertedRange(turnoverMin.value, turnoverMax.value))
const rangeError = computed(() => {
  const fields = [pctInvalid.value && '涨幅', turnoverInvalid.value && '换手率'].filter(Boolean)
  return fields.length ? `${fields.join('、')}下限不能高于上限，请调整区间` : ''
})

const filteredRows = computed<ScreenerRow[]>(() => {
  if (rangeError.value) return []
  const pMin = parseBound(pctMin.value)
  const pMax = parseBound(pctMax.value)
  const vMin = parseBound(volRatioMin.value)
  const tMin = parseBound(turnoverMin.value)
  const tMax = parseBound(turnoverMax.value)
  const kMin = parseBound(kronosMin.value)
  const q = queryText.value.trim().toLowerCase()

  return rows.value.filter((row) => {
    if (!matchesPresetDomain(row, activePreset.value, presetDomainRelaxed.value)) return false
    if (!matchesBoardFilter(row)) return false
    if (vetoOnly.value && row.vetoStatus !== 'pass') return false

    if (pMin !== null && (row.pctChg === null || row.pctChg < pMin)) return false
    if (pMax !== null && (row.pctChg === null || row.pctChg > pMax)) return false
    if (vMin !== null && (row.volumeRatio === null || row.volumeRatio < vMin)) return false
    if (tMin !== null && (row.turnoverRate === null || row.turnoverRate < tMin)) return false
    if (tMax !== null && (row.turnoverRate === null || row.turnoverRate > tMax)) return false
    if (kMin !== null && (row.kronosUpProb === null || row.kronosUpProb < kMin)) return false

    if (q) {
      const sym = row.symbol.toLowerCase()
      const resolvedName = (row.name || securityStore.resolve(row.symbol).name || '').toLowerCase()
      const sector = row.sectorName.toLowerCase()
      if (!sym.includes(q) && !resolvedName.includes(q) && !sector.includes(q)) return false
    }
    return true
  })
})

const isOffline = computed(() => status.value === 'offline')
const universeCount = computed(() => rows.value.filter((r) => (activePreset.value === 'etf' ? r.isEtf : !r.isEtf)).length)
const vetoPassCount = computed(() => filteredRows.value.filter((r) => r.vetoStatus === 'pass').length)
const kronosCoveredCount = computed(() => filteredRows.value.filter((r) => r.kronosUpProb !== null).length)

function selectPreset(key: PresetKey) {
  const def = PRESETS.find((p) => p.key === key)
  if (!def) return
  const prevPreset = activePreset.value
  activePreset.value = def.key
  presetDomainRelaxed.value = false
  pctMin.value = def.defaults.pctMin
  pctMax.value = def.defaults.pctMax
  volRatioMin.value = def.defaults.volRatioMin
  turnoverMin.value = def.defaults.turnoverMin
  turnoverMax.value = def.defaults.turnoverMax
  kronosMin.value = def.defaults.kronosMin
  vetoOnly.value = def.defaults.vetoOnly
  sortKey.value = def.defaultSortKey
  sortDir.value = def.defaultSortDir

  const switchedDomain = (prevPreset === 'etf') !== (def.key === 'etf')
  if (switchedDomain || rows.value.length === 0 || isOffline.value) {
    void loadData(false)
  } else {
    // 切换预设时立即为新预设高优但尚未补齐的标的执行增量补数，消除补数饥饿。
    void triggerIncrementalEnrich()
  }
}

function clearFilters() {
  boardFilter.value = 'all'
  pctMin.value = ''
  pctMax.value = ''
  volRatioMin.value = ''
  turnoverMin.value = ''
  turnoverMax.value = ''
  kronosMin.value = ''
  queryText.value = ''
  vetoOnly.value = false
  presetDomainRelaxed.value = true
  void triggerIncrementalEnrich(0)
}

function selectBoardFilter(next: BoardFilter) {
  if (boardFilter.value === next) return
  boardFilter.value = next
  void triggerIncrementalEnrich(0)
}

function onSortChange(key: string, dir: '' | 'asc' | 'desc') {
  sortKey.value = key
  sortDir.value = dir
  void triggerIncrementalEnrich(0)
}

watch([activePreset, vetoOnly], () => {
  savePanelPrefs(PREFS_KEY, PREFS_ALLOW, {
    preset: activePreset.value,
    vetoOnly: vetoOnly.value ? '1' : '0',
  })
})

/* ---------- 角色、Fail-Closed Veto 与数据归一（严守「没取到 != 0」） ---------- */

function mapRoleTier(role: string, roleCn: string): { tier: RoleTier; label: string } {
  const r = role.trim()
  if (r === 'SpaceLeader' || roleCn.includes('空间')) return { tier: 'space_leader', label: '空间龙' }
  if (r === 'TurnoverLeader' || roleCn.includes('换手')) return { tier: 'turnover_leader', label: '换手龙' }
  if (r === 'CapacityCore' || roleCn.includes('中军')) return { tier: 'capacity_core', label: '中军' }
  if (r === 'Follower' || roleCn.includes('杂毛') || roleCn.includes('跟风')) return { tier: 'follower', label: '杂毛' }
  return { tier: 'unknown', label: '' }
}

function normalizeProbPct(raw: number | null): number | null {
  if (raw === null || !Number.isFinite(raw)) return null
  const pct = raw >= 0 && raw <= 1 ? raw * 100 : raw
  return Math.max(0, Math.min(100, pct))
}

function appendStaticVetoReasons(row: ScreenerRow, warnings: string[]): void {
  if (!warnings.length) return
  const seen = new Set(row.staticVetoReasons)
  for (const w of warnings) {
    const clean = w.trim()
    if (clean && !seen.has(clean)) {
      seen.add(clean)
      row.staticVetoReasons.push(clean)
    }
  }
}

/**
 * Fail-Closed 动态 Veto 评估：
 * - 静态上游拦截项（staticVetoReasons）与动态重算项（ST/停牌/盘中停牌/死亡换手）严格分离；
 * - 任一红线命中立即判 veto；若后续行情修复（如 pctChg 回正），动态项自动清除；
 * - 仅当最低核验条件齐备（基础信息 ST/停牌已核验 + 实时行情/换手已核验 + 风险源已评估）且零拦截时才放行 pass，
 *   未核验完毕一律保持 unknown（待验），杜绝 Fail-Open 误标绿色「通过」。
 */
function recomputeVeto(row: ScreenerRow): void {
  const basic = securityStore.get(row.symbol)
  if (basic && (basic.updatedAt != null || basic.st !== undefined || basic.suspended !== undefined)) {
    row.basicVerified = true
  }

  const reasons = new Set<string>(row.staticVetoReasons)
  if (basic?.st === true) reasons.add('ST 风险标的一票否决')
  if (basic?.suspended === true) reasons.add('停牌标的拦截')
  if (row.tradeStatus && /suspend|halt|停牌/i.test(row.tradeStatus)) {
    reasons.add('盘中停牌拦截')
  }
  if (row.turnoverRate !== null && row.turnoverRate > 45 && row.pctChg !== null && row.pctChg < 0) {
    reasons.add('高位死亡换手（>45% 且走弱）')
  }

  row.vetoReasons = [...reasons]
  if (row.vetoReasons.length > 0) {
    row.vetoStatus = 'veto'
    return
  }

  if (row.isEtf) {
    row.vetoStatus = row.hasRiskSourceEvidence ? 'pass' : 'unknown'
    return
  }

  const hasTurnoverCheckInputs = row.quoteVerified || (row.pctChg !== null && row.turnoverRate !== null)
  if (row.hasRiskSourceEvidence && row.basicVerified && hasTurnoverCheckInputs) {
    row.vetoStatus = 'pass'
  } else {
    row.vetoStatus = 'unknown'
  }
}

/** securityStore.basics 任意字段更新（含已有代码补回 st/suspended/updatedAt）时响应式重算 Veto。 */
watch(
  () =>
    rows.value.map((r) => {
      const b = securityStore.get(r.symbol)
      return `${b?.updatedAt ?? ''}:${b?.st ?? ''}:${b?.suspended ?? ''}`
    }),
  () => {
    for (const row of rows.value) {
      recomputeVeto(row)
    }
  },
)

function ensureRow(map: Map<string, ScreenerRow>, rawSymbol: string, name = '', isEtf = false): ScreenerRow | null {
  const code = normalizeCode(rawSymbol)
  if (!code) return null
  let existing = map.get(code)
  if (!existing) {
    const basic = securityStore.get(code)
    existing = {
      symbol: code,
      name: name || securityStore.resolve(code).name || '',
      sectorName: '',
      roleTier: isEtf ? 'etf' : 'unknown',
      roleLabel: isEtf ? '免税ETF' : '',
      last: null,
      pctChg: null,
      sparkline: [],
      volumeRatio: null,
      turnoverRate: null,
      amount: null,
      onlineKronosUpProb: null,
      get kronosUpProb(): number | null {
        return this.onlineKronosUpProb ?? (isEtf ? null : researchProbability(code))
      },
      kronosVolAmp: null,
      score: null,
      scoreSource: isEtf ? 'etf' : '',
      gapSurprise: null,
      inAuctionBoard: false,
      auctionClass: '',
      hasSignalSource: false,
      consecutive: null,
      tradeStatus: '',
      staticVetoReasons: [],
      hasRiskSourceEvidence: false,
      basicVerified: Boolean(basic && (basic.updatedAt != null || basic.st !== undefined || basic.suspended !== undefined)),
      quoteVerified: false,
      vetoStatus: 'unknown',
      vetoReasons: [],
      isEtf,
      isT0: false,
      stampDutyFree: isEtf,
      strategy: '',
      asOf: '',
    }
    map.set(code, existing)
  } else if (name) {
    existing.name = name
  }
  return existing
}

// 每次 put 都会持久化整份证券字典。先合并跨板块的同一代码，再一次性写入名称。
function storeNames(list: ScreenerRow[]) {
  const names = list
    .filter((row) => row.name && row.name !== securityStore.get(row.symbol)?.name)
    .map(({ symbol, name }) => ({ code: symbol, name }))
  if (names.length) securityStore.put(names)
}

function applyScoreWithSource(row: ScreenerRow, nextScore: number | null, source: Exclude<ScoreSource, ''>) {
  if (nextScore === null || !Number.isFinite(nextScore)) return
  if (row.score === null || nextScore > row.score) {
    row.score = nextScore
    row.scoreSource = source
  } else if (!row.scoreSource) {
    row.scoreSource = source
  }
}

function inferSignalScoreSource(strategy: string, inAuctionBoard: boolean): 'signal' | 'auction' {
  if (/auction|竞价/i.test(strategy) || (inAuctionBoard && !strategy)) return 'auction'
  return 'signal'
}

function mergeSectorMember(map: Map<string, ScreenerRow>, member: SectorRoleMember, sectorName: string) {
  const row = ensureRow(map, member.symbol, member.name, false)
  if (!row) return
  if (sectorName && !row.sectorName) row.sectorName = sectorName
  const mapped = mapRoleTier(member.role, member.roleCn)
  if (ROLE_ORDER[mapped.tier] > ROLE_ORDER[row.roleTier]) {
    row.roleTier = mapped.tier
    row.roleLabel = mapped.label
  }
  if (member.pctChg !== null) row.pctChg = member.pctChg
  if (member.turnoverRate !== null && member.turnoverRate > 0) row.turnoverRate = member.turnoverRate
  if (member.amount !== null && member.amount > 0) row.amount = member.amount
  if (member.score !== null) applyScoreWithSource(row, member.score, 'sector')
  if (member.consecutive !== null && member.consecutive > 0) row.consecutive = member.consecutive
  row.hasRiskSourceEvidence = true
  appendStaticVetoReasons(row, member.warnings)
  recomputeVeto(row)
}

function mergeAuctionItem(map: Map<string, ScreenerRow>, item: CallAuctionItem) {
  const row = ensureRow(map, item.symbol, item.name, false)
  if (!row) return
  row.inAuctionBoard = true
  if (item.classification) row.auctionClass = item.classification
  if (item.todayGap !== null && row.pctChg === null) row.pctChg = item.todayGap
  if (item.gapSurprise !== null) row.gapSurprise = item.gapSurprise
  if (item.auctionVolRatio !== null) row.volumeRatio = item.auctionVolRatio
  if (item.auctionTurnover !== null && item.auctionTurnover > 0 && row.turnoverRate === null) {
    row.turnoverRate = item.auctionTurnover
  }
  if (item.auctionAmount !== null && item.auctionAmount > 0 && row.amount === null) row.amount = item.auctionAmount
  if (item.prevConsecutive !== null && row.consecutive === null) row.consecutive = item.prevConsecutive
  if (item.asOf && !row.asOf) row.asOf = item.asOf

  const warnings: string[] = [...item.trapFlags]
  if (item.classification === 'FakeSpoofTrap') warnings.push('竞价撤单诱多陷阱')
  if (item.classification === 'UnderperformingTrap') warnings.push('竞价不及预期陷阱')
  row.hasRiskSourceEvidence = true
  appendStaticVetoReasons(row, warnings)
  recomputeVeto(row)
}

function mergeLimitBoard(map: Map<string, ScreenerRow>, board: LimitBoard) {
  const row = ensureRow(map, board.symbol, '', false)
  if (!row) return
  if (board.limitPrice !== null && board.limitPrice > 0 && row.last === null) row.last = board.limitPrice
  if (board.consecutive !== null && board.consecutive > 0) {
    row.consecutive = row.consecutive === null ? board.consecutive : Math.max(row.consecutive, board.consecutive)
  }
  if (board.asOf && !row.asOf) row.asOf = board.asOf
  if (row.roleTier === 'unknown' && board.consecutive !== null && board.consecutive >= 3) {
    row.roleTier = 'space_leader'
    row.roleLabel = '空间龙'
  }
  row.hasRiskSourceEvidence = true
  if (board.status === 'BROKEN') appendStaticVetoReasons(row, ['涨停炸板未回封'])
  recomputeVeto(row)
}

function mergeSignal(map: Map<string, ScreenerRow>, sig: SignalItem) {
  const row = ensureRow(map, sig.symbol, sig.name, false)
  if (!row) return
  row.hasSignalSource = true
  if (sig.strategy && !row.strategy) row.strategy = sig.strategy
  if (sig.score !== null) {
    applyScoreWithSource(row, sig.score, inferSignalScoreSource(sig.strategy || row.strategy, row.inAuctionBoard))
  }
  if (sig.entry !== null && sig.entry > 0 && row.last === null) row.last = sig.entry
  if (sig.time && !row.asOf) row.asOf = sig.time
  row.hasRiskSourceEvidence = true
  if (sig.status === 'rejected') appendStaticVetoReasons(row, [sig.reason || '风控/Veto 驳回'])
  recomputeVeto(row)
}

function mergeCandidate(map: Map<string, ScreenerRow>, cand: Candidate) {
  const row = ensureRow(map, cand.symbol, cand.name, false)
  if (!row) return
  row.hasSignalSource = true
  if (cand.strategy && !row.strategy) row.strategy = cand.strategy
  const src = inferSignalScoreSource(cand.strategy || row.strategy, row.inAuctionBoard)
  if (cand.finalScore !== null) applyScoreWithSource(row, cand.finalScore, src)
  else if (cand.ruleScore !== null && row.score === null) applyScoreWithSource(row, cand.ruleScore, src)
  if (cand.refPrice !== null && cand.refPrice > 0 && row.last === null) row.last = cand.refPrice
  row.hasRiskSourceEvidence = true
  if (cand.missReason) appendStaticVetoReasons(row, [`候选拦截：${cand.missReason}`])
  recomputeVeto(row)
}

function mergeEtfRow(map: Map<string, ScreenerRow>, etf: EtfEvalRow) {
  const row = ensureRow(map, etf.symbol, etf.name, true)
  if (!row) return
  row.isEtf = true
  row.isT0 = etf.isT0
  row.stampDutyFree = etf.stampDutyFree
  row.sectorName = etf.assetClass || 'ETF'
  row.roleTier = 'etf'
  row.roleLabel = etf.isT0 ? 'T+0 ETF' : '免税ETF'
  if (etf.lastClose !== null && etf.lastClose > 0) row.last = etf.lastClose
  if (etf.trendScore !== null) {
    row.score = Number((etf.trendScore * 100).toFixed(1))
    row.scoreSource = 'etf'
  }
  row.hasRiskSourceEvidence = etf.dataReady
  if (etf.filtered) {
    appendStaticVetoReasons(row, etf.filterReasons.length ? etf.filterReasons : ['ETF 拥挤/溢价过滤'])
  }
  recomputeVeto(row)
}

function applyQuote(row: ScreenerRow, q: QuoteView) {
  if (q.name) row.name = q.name
  if (q.tradeStatus) row.tradeStatus = q.tradeStatus
  if (q.last > 0) row.last = q.last
  if (q.prevClose > 0) row.pctChg = q.pctChg
  if (q.amount > 0) row.amount = q.amount
  if (q.turnoverRate > 0) row.turnoverRate = q.turnoverRate
  if (q.volumeRatio !== null) row.volumeRatio = q.volumeRatio
  if (q.asOf) row.asOf = q.asOf
  row.quoteVerified = true
  recomputeVeto(row)
}

/**
 * 扫描全部 FactorPoint（跨 intraday / close / auction / capital）提取 Kronos 概率与波动放大倍数，
 * 避免向后端传非法 kind='kronos' 导致 HTTP 400。
 */
function extractFactorsTelemetry(points: FactorPoint[]): {
  upProb: number | null
  volAmp: number | null
  volRatio: number | null
} {
  const kindRank = (kind: string): number => {
    if (kind === 'intraday') return 0
    if (kind === 'close') return 1
    if (kind === 'auction') return 2
    if (kind === 'capital') return 3
    return 4
  }
  const ordered = [...points].sort((a, b) => kindRank(a.kind) - kindRank(b.kind))
  let upProb: number | null = null
  let volAmp: number | null = null
  let volRatio: number | null = null

  for (const pt of ordered) {
    for (const item of pt.values) {
      if (item.value === null) continue
      if (upProb === null && (item.name === 'kronos_up_prob' || item.name === 'upside_prob')) {
        upProb = normalizeProbPct(item.value)
      } else if (volAmp === null && (item.name === 'kronos_vol_amp' || item.name === 'volatility_amp')) {
        volAmp = item.value
      } else if (volRatio === null && (item.name === 'volume_ratio' || item.name === 'vol_ratio')) {
        volRatio = item.value
      }
    }
  }
  return { upProb, volAmp, volRatio }
}

/* ---------- 异步拉数、按预设优先级增量补数与离线收敛 ---------- */

let loadSeq = 0
let enrichSeq = 0
let disposed = false
let activeAbort: AbortController | null = null
let enrichAbort: AbortController | null = null
let scrollEnrichTimer: ReturnType<typeof setTimeout> | null = null
const enrichedSymbols = new Set<string>()
const enrichingSymbols = new Set<string>()
const basicsFetchedSymbols = new Set<string>()

/** 按当前预设业务相关性计算补数优先级（防止被前 24 只板块成员饿死）。 */
function enrichmentPriority(row: ScreenerRow, preset: PresetKey): number {
  let score = 0
  if (preset === 'auction') {
    if (row.inAuctionBoard) score += 1000
    if (row.auctionClass === 'SuperExpectedWeakToStrong') score += 400
    if (row.gapSurprise !== null) score += Math.min(200, Math.max(-50, row.gapSurprise * 20))
    if (row.volumeRatio !== null) score += Math.min(50, row.volumeRatio * 10)
    return score
  }
  if (preset === 'leader') {
    if (LEADER_CORE_TIERS.has(row.roleTier)) score += 1000
    score += ROLE_ORDER[row.roleTier] * 120
    if (row.consecutive !== null) score += row.consecutive * 40
    if (row.score !== null) score += row.score
    if (row.pctChg !== null) score += row.pctChg * 5
    return score
  }
  if (preset === 'kronos') {
    if (row.hasSignalSource) score += 800
    if (row.inAuctionBoard) score += 350
    if (LEADER_CORE_TIERS.has(row.roleTier)) score += 300
    if (row.score !== null) score += row.score * 4
    if (row.pctChg !== null) score += row.pctChg * 6
    return score
  }
  if (preset === 'etf') {
    return 500 + (row.score ?? 0)
  }
  // strong（全市场强势）：信号/竞价/连板龙头/高涨幅综合优先
  if (row.hasSignalSource) score += 450
  if (row.inAuctionBoard) score += 320
  if (LEADER_CORE_TIERS.has(row.roleTier)) score += 280
  if (row.consecutive !== null && row.consecutive >= 2) score += 200 + row.consecutive * 30
  if (row.pctChg !== null) score += row.pctChg * 15
  if (row.score !== null) score += row.score * 2
  return score
}

/** 按当前用户排序键（与 NtTable 同口径）排序，确保可见切片与前排候选优先补数。 */
function compareByActiveSort(a: ScreenerRow, b: ScreenerRow): number {
  const dir = sortDir.value
  const key = sortKey.value
  if (!dir || !key) return 0
  const col = columns.find((c) => c.key === key)
  if (!col) return 0
  const av = a[col.key]
  const bv = b[col.key]
  const ab = av == null || av === ''
  const bb = bv == null || bv === ''
  if (ab && bb) return 0
  if (ab) return 1
  if (bb) return -1
  const base = col.compare
    ? col.compare(a, b)
    : typeof av === 'number' && typeof bv === 'number'
      ? av - bv
      : String(av).localeCompare(String(bv))
  return dir === 'desc' ? -base : base
}

/** 小集合按代码查，大集合读取全量字典。避免只为首屏提供名称及 ST/停牌核验。 */
async function ensureUniverseBasics(pool: ScreenerRow[], seqAtStart: number, signal: AbortSignal): Promise<boolean> {
  const needBasics = pool
    .filter((r) => !r.isEtf && (!r.basicVerified || !securityStore.get(r.symbol)?.name) && !basicsFetchedSymbols.has(r.symbol))
    .map((r) => r.symbol)
  if (!needBasics.length || signal.aborted || disposed || seqAtStart !== loadSeq) return true

  try {
    const patches = await fetchSecurityBasics(needBasics.length > MAX_BASICS_BATCH ? undefined : needBasics)
    if (disposed || seqAtStart !== loadSeq || signal.aborted) return false
    needBasics.forEach((s) => basicsFetchedSymbols.add(s))
    if (patches.length > 0) {
      securityStore.put(patches)
    }
    for (const row of pool) recomputeVeto(row)
    return true
  } catch (err) {
    if (isBackendOfflineError(err)) return false
    return true
  }
}

async function enrichBatch(targetRows: ScreenerRow[], seqAtStart: number, runEnrichSeq: number, signal: AbortSignal): Promise<boolean> {
  if (!targetRows.length) return true

  let cursor = 0
  let offlineAborted = false

  const worker = async () => {
    while (
      cursor < targetRows.length &&
      !offlineAborted &&
      !disposed &&
      seqAtStart === loadSeq &&
      runEnrichSeq === enrichSeq &&
      !signal.aborted
    ) {
      const idx = cursor++
      const row = targetRows[idx]
      if (!row || enrichedSymbols.has(row.symbol) || enrichingSymbols.has(row.symbol)) continue
      enrichingSymbols.add(row.symbol)
      try {
        const [quoteRes, factorsRes, barsRes] = await Promise.allSettled([
          getQuote(row.symbol),
          // 传空串 kind='' 匹配后端 GetFactorsCross 全部合法 kind（intraday/close/auction/capital）
          getFactors(row.symbol, ''),
          getBars(row.symbol, '1m', { limit: 32 }),
        ])
        if (disposed || seqAtStart !== loadSeq || signal.aborted) return

        for (const settled of [quoteRes, factorsRes, barsRes]) {
          if (settled.status === 'rejected' && isBackendOfflineError(settled.reason)) {
            offlineAborted = true
            return
          }
        }

        if (quoteRes.status === 'fulfilled' && quoteRes.value.found) {
          applyQuote(row, quoteRes.value)
          const ts = Date.parse(quoteRes.value.asOf || '')
          if (Number.isFinite(ts) && (freshAt.value === null || ts > freshAt.value)) {
            freshAt.value = ts
          }
        }

        if (factorsRes.status === 'fulfilled' && factorsRes.value.length > 0) {
          const telemetry = extractFactorsTelemetry(factorsRes.value)
          if (telemetry.upProb !== null) row.onlineKronosUpProb = telemetry.upProb
          if (telemetry.volAmp !== null) row.kronosVolAmp = telemetry.volAmp
          if (telemetry.volRatio !== null && row.volumeRatio === null) row.volumeRatio = telemetry.volRatio
        }

        if (barsRes.status === 'fulfilled' && barsRes.value.length >= 2) {
          row.sparkline = barsRes.value
            .slice(-SPARKLINE_MAX_POINTS)
            .map((b) => (b.close !== null && b.close > 0 ? b.close : null))
        }

        enrichedSymbols.add(row.symbol)
      } finally {
        enrichingSymbols.delete(row.symbol)
      }
    }
  }

  const workers = Array.from({ length: Math.min(ENRICH_CONCURRENCY, targetRows.length) }, () => worker())
  await Promise.all(workers)
  return !offlineAborted
}

/**
 * 渐进式可见/排序切片补数（彻底消除 MAX_ENRICH_SYMBOLS=24 饿死问题）：
 * 1) 先批量 fetchSecurityBasics 落位名称与 ST/停牌基础核验；
 * 2) 优先补齐当前可视窗口（visibleStart 起）与排序前列，再分波渐进覆盖至多 100 只候选，
 *    确保 vetoOnly 预设下第 25+ 只候选不再永久滞留 Fail-Closed「待验」。
 */
async function triggerIncrementalEnrich(visibleStart = 0) {
  if (disposed || isOffline.value || !rows.value.length) return
  enrichAbort?.abort()
  const ctrl = new AbortController()
  enrichAbort = ctrl
  const runEnrichSeq = ++enrichSeq
  const seqAtStart = loadSeq
  const preset = activePreset.value

  const domainPool = rows.value.filter(
    (r) => (preset === 'etf' ? r.isEtf : !r.isEtf) && matchesBoardFilter(r),
  )
  if (!domainPool.length) return

  const basicsOk = await ensureUniverseBasics(domainPool, seqAtStart, ctrl.signal)
  if (!basicsOk || disposed || seqAtStart !== loadSeq || runEnrichSeq !== enrichSeq || ctrl.signal.aborted) return

  // 构建补数优先队列：1) 可视滚动窗口内的行优先；2) 当前过滤排序序列；3) 其余预设域内待核验行。
  const sortedVisible = [...filteredRows.value].sort(compareByActiveSort)
  const clampedStart = Math.max(0, Math.min(visibleStart, Math.max(0, sortedVisible.length - 1)))
  const viewportSlice = sortedVisible.slice(clampedStart, clampedStart + ENRICH_WAVE_SIZE)
  const prioritizedPool = [...domainPool].sort(
    (a, b) => compareByActiveSort(a, b) || enrichmentPriority(b, preset) - enrichmentPriority(a, preset),
  )

  const ordered: ScreenerRow[] = []
  const picked = new Set<string>()
  for (const list of [viewportSlice, sortedVisible, prioritizedPool]) {
    for (const row of list) {
      if (picked.has(row.symbol) || enrichedSymbols.has(row.symbol) || enrichingSymbols.has(row.symbol)) continue
      picked.add(row.symbol)
      ordered.push(row)
      if (ordered.length >= MAX_ENRICH_UNIVERSE) break
    }
    if (ordered.length >= MAX_ENRICH_UNIVERSE) break
  }

  if (!ordered.length) return

  for (let offset = 0; offset < ordered.length; offset += ENRICH_WAVE_SIZE) {
    if (disposed || seqAtStart !== loadSeq || runEnrichSeq !== enrichSeq || ctrl.signal.aborted) return
    const wave = ordered.slice(offset, offset + ENRICH_WAVE_SIZE)
    const ok = await enrichBatch(wave, seqAtStart, runEnrichSeq, ctrl.signal)
    if (!ok) return
    if (offset + ENRICH_WAVE_SIZE < ordered.length && !ctrl.signal.aborted) {
      await new Promise<void>((resolve) => setTimeout(resolve, ENRICH_WAVE_DELAY_MS))
    }
  }
}

function onTableScrollCapture(event: Event) {
  const target = event.target as HTMLElement | null
  if (!target || !target.classList?.contains('nt-table')) return
  const startIdx = Math.max(0, Math.floor(target.scrollTop / DENSE_ROW_HEIGHT_PX))
  if (scrollEnrichTimer) clearTimeout(scrollEnrichTimer)
  scrollEnrichTimer = setTimeout(() => {
    scrollEnrichTimer = null
    if (!disposed && !isOffline.value) void triggerIncrementalEnrich(startIdx)
  }, SCROLL_ENRICH_DEBOUNCE_MS)
}

async function loadData(forceRetry = false) {
  activeAbort?.abort()
  enrichAbort?.abort()
  const ctrl = new AbortController()
  activeAbort = ctrl
  const seq = ++loadSeq
  enrichedSymbols.clear()
  enrichingSymbols.clear()
  basicsFetchedSymbols.clear()

  loading.value = true
  errorText.value = ''
  missingSources.value = []
  if (forceRetry) {
    offlineReason.value = ''
  }

  const settlementOpts = {
    timeoutMs: 3500,
    fastFailIfOffline: !forceRetry,
    signal: ctrl.signal,
  }

  if (activePreset.value === 'etf') {
    const etfRes = await withOfflineSettlement((sig) => fetchEtfRotation({ signal: sig }), settlementOpts)
    if (disposed || seq !== loadSeq) return
    if (!etfRes.ok) {
      rows.value = []
      freshAt.value = null
      status.value = etfRes.status
      if (etfRes.offline) {
        offlineReason.value = etfRes.reason
      } else {
        errorText.value = etfRes.reason
      }
      loading.value = false
      return
    }
    const map = new Map<string, ScreenerRow>()
    if (etfRes.data.result?.rows?.length) {
      for (const r of etfRes.data.result.rows) mergeEtfRow(map, r)
    } else {
      for (const spec of etfRes.data.universe) {
        const row = ensureRow(map, spec.symbol, spec.name, true)
        if (row) {
          row.isT0 = spec.isT0
          row.stampDutyFree = spec.stampDutyFree
          row.roleLabel = spec.isT0 ? 'T+0 ETF' : '免税ETF'
          row.sectorName = spec.assetClass || 'ETF'
        }
      }
    }
    const list = [...map.values()]
    storeNames(list)
    rows.value = list
    status.value = 'ready'
    offlineReason.value = ''
    const ts = Date.parse(etfRes.data.asOf || '')
    freshAt.value = Number.isFinite(ts) ? ts : Date.now()
    loading.value = false
    void triggerIncrementalEnrich()
    return
  }

  // 截面与候选池独立加载，任一先到都能覆盖全表，不受在线补数批次限制。
  void refreshResearch(ctrl.signal)
  // 多源并发拉取，全部纳入有界离线收敛，杜绝无限骨架屏
  const [rolesRes, auctionRes, limitsRes, signalsRes, candsRes] = await Promise.all([
    withOfflineSettlement((sig) => fetchSectorRoles({ top: 12, view: 'screener' }, { signal: sig }), settlementOpts),
    withOfflineSettlement((sig) => fetchAuctionBoard({ top: 40 }, { signal: sig }), settlementOpts),
    withOfflineSettlement(() => listLimits('UP'), settlementOpts),
    withOfflineSettlement(() => listSignals(), settlementOpts),
    withOfflineSettlement(() => listCandidates({ limit: 80 }), settlementOpts),
  ])

  if (disposed || seq !== loadSeq) return

  const results = [rolesRes, auctionRes, limitsRes, signalsRes, candsRes]
  const anyOk = results.some((r) => r.ok)
  if (anyOk) {
    missingSources.value = ['板块角色', '竞价', '涨停', '交易信号', '候选池'].filter((_, i) => !results[i]?.ok)
  }
  if (!anyOk) {
    rows.value = []
    freshAt.value = null
    const firstOffline = results.find((r) => !r.ok && r.offline)
    if (firstOffline && !firstOffline.ok) {
      status.value = 'offline'
      offlineReason.value = firstOffline.reason
    } else {
      status.value = 'error'
      const firstErr = results.find((r) => !r.ok)
      errorText.value = firstErr && !firstErr.ok ? firstErr.reason : '选股数据拉取失败'
    }
    loading.value = false
    return
  }

  const map = new Map<string, ScreenerRow>()
  const times: number[] = []
  const pushAsOf = (iso?: string) => {
    const t = Date.parse(iso || '')
    if (Number.isFinite(t)) times.push(t)
  }

  if (signalsRes.ok) {
    for (const s of signalsRes.data) {
      pushAsOf(s.time)
      mergeSignal(map, s)
    }
  }
  if (auctionRes.ok) {
    pushAsOf(auctionRes.data.asOf)
    for (const item of auctionRes.data.items) mergeAuctionItem(map, item)
  }
  if (limitsRes.ok) {
    for (const b of limitsRes.data) {
      pushAsOf(b.asOf)
      mergeLimitBoard(map, b)
    }
  }
  if (candsRes.ok) {
    for (const c of candsRes.data) mergeCandidate(map, c)
  }
  if (rolesRes.ok) {
    pushAsOf(rolesRes.data.asOf)
    for (const sec of rolesRes.data.sectors) {
      for (const m of sec.members) mergeSectorMember(map, m, sec.sectorName)
    }
  }

  const list = [...map.values()]
  storeNames(list)
  securityStore.ensure(list.map((r) => r.symbol))
  rows.value = list
  status.value = 'ready'
  offlineReason.value = ''
  freshAt.value = times.length ? Math.max(...times) : Date.now()
  loading.value = false

  void triggerIncrementalEnrich()
}

/* ---------- 实时 WebSocket 帧增量刷新（触发 NtTable flash 闪烁与动态 Veto 重算） ---------- */

function onWsPush(msg: WsPushMessage) {
  if (disposed) return
  if (msg.topic === 'market') {
    const d = (msg.data && typeof msg.data === 'object' ? msg.data : {}) as RawRecord
    const rawSym = pick<string>(d, 'symbol', 'code')
    if (!rawSym) return
    const code = normalizeCode(rawSym)
    const target = rows.value.find((r) => r.symbol === code)
    if (!target) return

    const nextLast = num(pick(d, 'last', 'close', 'price'))
    const nextPct = num(pick(d, 'pctChg', 'pct_chg', 'changePct', 'change_pct'))
    const nextVolRatio = num(pick(d, 'volumeRatio', 'volume_ratio'))
    const nextTurnover = num(pick(d, 'turnoverRate', 'turnover_rate'))
    const nextAmount = num(pick(d, 'amount'))
    const nextKronos = normalizeProbPct(num(pick(d, 'kronosUpProb', 'kronos_up_prob', 'upside_prob')))
    const nextKronosAmp = num(pick(d, 'kronosVolAmp', 'kronos_vol_amp', 'volatility_amp'))
    const nextTradeStatus = pick<string>(d, 'tradeStatus', 'trade_status')

    if (nextLast !== null && nextLast > 0) {
      target.last = nextLast
      const prev = target.sparkline
      if (prev.length === 0 || prev[prev.length - 1] !== nextLast) {
        target.sparkline = [...prev.slice(-(SPARKLINE_MAX_POINTS - 1)), nextLast]
      }
    }
    if (nextPct !== null) target.pctChg = nextPct
    if (nextVolRatio !== null) target.volumeRatio = nextVolRatio
    if (nextTurnover !== null && nextTurnover > 0) target.turnoverRate = nextTurnover
    if (nextAmount !== null && nextAmount > 0) target.amount = nextAmount
    if (nextKronos !== null) target.onlineKronosUpProb = nextKronos
    if (nextKronosAmp !== null) target.kronosVolAmp = nextKronosAmp
    if (nextTradeStatus) target.tradeStatus = nextTradeStatus
    if (nextLast !== null && nextPct !== null) target.quoteVerified = true

    recomputeVeto(target)
    freshAt.value = Date.now()
    return
  }

  if (msg.topic === 'signal') {
    dataFrame.scheduleThrottled(`screener:${panelId.value}`, PUSH_REFRESH_MIN_MS, () => {
      if (!disposed && !isOffline.value) void loadData(false)
    })
  }
}

/* ---------- 行点击、双击与右键菜单（4 色联动 / K 线 / F10 / 智脑 / 下单试算） ---------- */

function broadcastSymbol(row: ScreenerRow) {
  selectedSymbol.value = row.symbol
  const resolvedName = row.name || securityStore.resolve(row.symbol).name || undefined
  panelLink.broadcast(row.symbol, resolvedName, { forceSelfRefetch: false })
}

function openGroupKline(row: ScreenerRow) {
  broadcastSymbol(row)
  getWorkbench()?.openPanel('market', {
    symbol: row.symbol,
    linkGroup: linkGroup.value,
  })
}

function openF10(row: ScreenerRow) {
  broadcastSymbol(row)
  f10Store.openFor(row.symbol)
}

function sendToBrain(row: ScreenerRow) {
  broadcastSymbol(row)
  const parts: string[] = [`策略预设=${PRESETS.find((p) => p.key === activePreset.value)?.label ?? activePreset.value}`]
  if (row.roleLabel) parts.push(`位阶=${row.roleLabel}`)
  if (row.pctChg !== null) parts.push(`涨幅=${row.pctChg >= 0 ? '+' : ''}${row.pctChg.toFixed(2)}%`)
  if (row.gapSurprise !== null) parts.push(`竞价预期差=${row.gapSurprise >= 0 ? '+' : ''}${row.gapSurprise.toFixed(2)}%`)
  if (row.turnoverRate !== null) parts.push(`换手=${row.turnoverRate.toFixed(2)}%`)
  if (row.onlineKronosUpProb !== null) parts.push(`Kronos↑=${row.onlineKronosUpProb.toFixed(1)}%`)
  if (row.kronosVolAmp !== null) parts.push(`波动放大=${row.kronosVolAmp.toFixed(2)}×`)
  parts.push(`Veto=${row.vetoStatus === 'pass' ? '通过' : row.vetoStatus === 'veto' ? `拦截(${row.vetoReasons.join('、')})` : '待验'}`)
  aiRequestStore.ask('diagnose', row.symbol, parts.join('，'))
  toast.info(`已发送 ${row.symbol} 至智脑深研`)
}

function prefillOrderTicket(row: ScreenerRow) {
  broadcastSymbol(row)
  const payload = {
    symbol: row.symbol,
    side: 'buy' as const,
    price: row.last !== null && row.last > 0 ? row.last : undefined,
    volume: minBuyLot(row.symbol),
    autoExecute: false as const,
  }
  window.dispatchEvent(new CustomEvent('nt:quick-price', { detail: payload }))
  getWorkbench()?.openPanel('trade-bar', payload)
  toast.info(`已预填 ${row.symbol} 买单试算`)
}

function onRowClick(row: ScreenerRow) {
  broadcastSymbol(row)
}

function onRowDblClick(row: ScreenerRow) {
  openGroupKline(row)
}

const ctxOpen = ref(false)
const ctxX = ref(0)
const ctxY = ref(0)
const ctxRow = ref<ScreenerRow | null>(null)

const ctxItems = computed<NtContextMenuItem[]>(() => {
  const row = ctxRow.value
  if (!row) return []
  return [
    {
      id: 'ctx-kline',
      label: `切至同组 K 线（${linkGroupMeta.value.shortLabel}）`,
      icon: 'chart',
      shortcut: 'GP',
      action: () => openGroupKline(row),
    },
    {
      id: 'ctx-f10',
      label: '打开 F10 基本面',
      icon: 'intel',
      shortcut: 'F10',
      action: () => openF10(row),
    },
    {
      id: 'ctx-brain',
      label: '发送智脑深研',
      icon: 'brain',
      shortcut: 'AI',
      action: () => sendToBrain(row),
    },
    { id: 'ctx-div-1', divider: true },
    {
      id: 'ctx-order',
      label: '预填下单试算',
      icon: 'trade',
      shortcut: 'Alt+B',
      action: () => prefillOrderTicket(row),
    },
  ]
})

function onRowContextMenu(row: ScreenerRow, event: MouseEvent) {
  selectedSymbol.value = row.symbol
  ctxRow.value = row
  ctxX.value = event.clientX
  ctxY.value = event.clientY
  ctxOpen.value = true
}

/* ---------- 展示格式辅助（严守「没取到 != 0」） ---------- */

function formatSignedPct(val: number | null): string {
  if (val === null) return '—'
  return `${val > 0 ? '+' : ''}${val.toFixed(2)}%`
}

function formatRatio(val: number | null | undefined): string {
  if (val == null || !Number.isFinite(val)) return '—'
  return val.toFixed(2)
}

function formatKronos(val: number | null): string {
  if (val === null) return '—'
  return `${val.toFixed(1)}%`
}

function scoreSourceLabel(src: ScoreSource): string {
  return src ? SCORE_SOURCE_META[src].label : ''
}

function scoreTooltip(row: ScreenerRow): string {
  if (row.score === null) return '综合分未返回'
  const meta = row.scoreSource ? SCORE_SOURCE_META[row.scoreSource] : null
  return meta ? `${meta.title}：${row.score.toFixed(1)}` : `综合分：${row.score.toFixed(1)}`
}

function kronosTooltip(row: ScreenerRow): string {
  const prob = row.kronosUpProb !== null ? `${row.kronosUpProb.toFixed(1)}%` : '—'
  if (row.onlineKronosUpProb === null) {
    if (row.kronosUpProb === null || !research.value) return '暂无可用的 Kronos 上涨概率'
    return `${research.value.detail} · 上涨 ${research.value.up.get(row.symbol)}/${research.value.paths}（${prob}）`
  }
  const amp = row.kronosVolAmp !== null ? `${row.kronosVolAmp.toFixed(2)}×` : '—'
  return `Kronos 在线因子 · 上涨概率 ${prob} · 波动放大倍数 ${amp}`
}

function gapSurpriseTooltip(row: ScreenerRow): string {
  if (row.gapSurprise === null) return '竞价预期差未返回'
  const clsMap: Record<string, string> = {
    SuperExpectedWeakToStrong: '超预期弱转强',
    UnderperformingTrap: '不及预期陷阱',
    FakeSpoofTrap: '撤单诱多陷阱',
    Normal: '常规竞价',
  }
  const tag = clsMap[row.auctionClass] ?? '竞价截面'
  return `${tag} · 预期差 ${formatSignedPct(row.gapSurprise)}`
}

function vetoLabel(row: ScreenerRow): string {
  if (row.vetoStatus === 'pass') return '通过'
  if (row.vetoStatus === 'veto') return '拦截'
  return '待验'
}

function vetoTooltip(row: ScreenerRow): string {
  if (row.vetoStatus === 'pass') return 'Veto 硬排雷检查通过（ST/停牌/陷阱/死亡换手均已核验）'
  if (row.vetoStatus === 'veto') return `Veto 拦截：${row.vetoReasons.join('；')}`
  const missing: string[] = []
  if (!row.isEtf && !row.basicVerified) missing.push('ST/停牌基础核验')
  if (!row.isEtf && !row.quoteVerified && (row.pctChg === null || row.turnoverRate === null)) missing.push('实时换手行情')
  if (!row.hasRiskSourceEvidence) missing.push('上游评估快照')
  return missing.length ? `待验（缺 ${missing.join('、')}，Fail-Closed 不放行）` : '暂缺完整 Veto 排雷评估证据'
}

/* ---------- Dockview 实例 ID 识别与生命周期 ---------- */

function syncPanelIdFromDom() {
  const host = pageEl.value?.closest<HTMLElement>('[data-nt-panel-id]')
  const detected = host?.dataset.ntPanelId?.trim()
  if (detected && detected !== panelId.value) {
    panelId.value = detected
  }
}

function onPanelIdAssigned() {
  syncPanelIdFromDom()
}

let offPush: (() => void) | undefined
let unsubMarket: (() => void) | undefined
let unsubSignal: (() => void) | undefined
let subscribedMarketKey = ''
const MAX_WS_MARKET_SYMBOLS = 60

/** 仅按当前命中标的定向收窄订阅 market_filters，严禁无过滤裸订阅破坏全局 market_filters 收窄。 */
function syncMarketSubscription() {
  if (disposed) return
  const symbols = filteredRows.value
    .slice(0, MAX_WS_MARKET_SYMBOLS)
    .map((r) => r.symbol)
    .filter(Boolean)
  const key = [...symbols].sort().join(',')
  if (key === subscribedMarketKey) return
  unsubMarket?.()
  unsubMarket = undefined
  subscribedMarketKey = key
  if (symbols.length > 0) {
    unsubMarket = subscribe('market', { symbols })
  }
}

watch(filteredRows, () => {
  syncMarketSubscription()
})

onMounted(() => {
  syncPanelIdFromDom()
  window.addEventListener('nt:panel-id-assigned', onPanelIdAssigned)
  unsubSignal = subscribe('signal')
  offPush = onPush(onWsPush)
  void loadData(false)
})

onBeforeUnmount(() => {
  disposed = true
  loadSeq++
  enrichSeq++
  if (scrollEnrichTimer) {
    clearTimeout(scrollEnrichTimer)
    scrollEnrichTimer = null
  }
  activeAbort?.abort()
  activeAbort = null
  enrichAbort?.abort()
  enrichAbort = null
  window.removeEventListener('nt:panel-id-assigned', onPanelIdAssigned)
  offPush?.()
  unsubMarket?.()
  unsubMarket = undefined
  subscribedMarketKey = ''
  unsubSignal?.()
})
</script>

<template>
  <div ref="pageEl" class="screener-card nt-terminal-card" @contextmenu.prevent>
    <!-- 顶行：34px 单行标题 + 策略预设胶囊 + 4 色联动组 + 新鲜度 + 刷新 -->
    <header class="nt-card-head screener-head">
      <div class="screener-head__left">
        <h1 class="nt-card-head__title">量化选股</h1>
        <NtHint
          text="多源实时量化扫描器：支持全市场强势/竞价超预期/换手龙头/Kronos 高胜率/免税 ETF 预设；点击行向当前 4 色联动组广播代码，右键可切同组 K 线、开 F10、发智脑深研或预填试算；未取到字段严守显示 —，Veto 实行 Fail-Closed 核验。"
          placement="bottom"
        />
        <span class="screener-sep" aria-hidden="true" />
        <div class="preset-strip" role="tablist" aria-label="选股策略预设">
          <button
            v-for="p in PRESETS"
            :key="p.key"
            type="button"
            role="tab"
            class="preset-pill"
            :class="{ 'is-active': activePreset === p.key, 'is-ai': p.key === 'kronos' }"
            :aria-selected="activePreset === p.key"
            @click="selectPreset(p.key)"
          >
            {{ p.label }}
          </button>
        </div>
      </div>

      <div class="screener-head__right">
        <button
          ref="linkBtnRef"
          type="button"
          class="link-indicator"
          :title="`当前符号联动组 [${linkGroupMeta.glyph}]：${linkGroupMeta.label}（${activeGroupSymbol || '未选'}）· 点击切换`"
          :aria-label="`符号联动组 [${linkGroupMeta.glyph}]：${linkGroupMeta.label}`"
          aria-haspopup="menu"
          :aria-expanded="linkMenuOpen"
          @click="openLinkMenu"
        >
          <span class="link-dot" :data-group="linkGroup" aria-hidden="true" />
          <span class="link-glyph" aria-hidden="true">{{ linkGroupMeta.glyph }}</span>
          <span class="link-indicator__text">{{ linkGroupMeta.shortLabel }}</span>
        </button>

        <NtFreshness label="选股" :at="freshAt" :stale-after-ms="45000" />
        <NtButton size="sm" variant="quiet" icon="refresh" :loading="loading" @click="loadData(true)">刷新</NtButton>
      </div>
    </header>

    <!-- 第二行：定量数值 + 板块筛选工具栏（@container 响应式折行，保证 Veto 开关与清空始终可见） -->
    <div class="filter-bar" role="region" aria-label="量化因子筛选条件">
      <div v-if="activePreset !== 'etf'" class="board-strip" role="group" aria-label="板块筛选">
        <button
          v-for="b in BOARD_FILTERS"
          :key="b.key"
          type="button"
          class="board-pill"
          :class="{ 'is-active': boardFilter === b.key }"
          :aria-pressed="boardFilter === b.key"
          @click="selectBoardFilter(b.key)"
        >
          {{ b.label }}
        </button>
      </div>

      <div class="filter-group">
        <span class="filter-label">涨幅%</span>
        <input
          v-model="pctMin"
          :aria-invalid="pctInvalid"
          type="text"
          inputmode="decimal"
          class="filter-input"
          placeholder="低"
          aria-label="最小涨幅百分比"
        />
        <span class="filter-tilde" aria-hidden="true">~</span>
        <input
          v-model="pctMax"
          :aria-invalid="pctInvalid"
          type="text"
          inputmode="decimal"
          class="filter-input"
          placeholder="高"
          aria-label="最大涨幅百分比"
        />
      </div>

      <div class="filter-group">
        <span class="filter-label">量比</span>
        <span class="filter-op" aria-hidden="true">≥</span>
        <input
          v-model="volRatioMin"
          type="text"
          inputmode="decimal"
          class="filter-input"
          placeholder="1.5"
          aria-label="最小量比"
        />
      </div>

      <div class="filter-group">
        <span class="filter-label">换手%</span>
        <input
          v-model="turnoverMin"
          :aria-invalid="turnoverInvalid"
          type="text"
          inputmode="decimal"
          class="filter-input"
          placeholder="低"
          aria-label="最小换手率百分比"
        />
        <span class="filter-tilde" aria-hidden="true">~</span>
        <input
          v-model="turnoverMax"
          :aria-invalid="turnoverInvalid"
          type="text"
          inputmode="decimal"
          class="filter-input"
          placeholder="高"
          aria-label="最大换手率百分比"
        />
      </div>

      <div class="filter-group filter-group--ai">
        <span class="filter-label filter-label--ai">Kronos↑%</span>
        <span class="filter-op" aria-hidden="true">≥</span>
        <input
          v-model="kronosMin"
          type="text"
          inputmode="decimal"
          class="filter-input"
          placeholder="60"
          aria-label="最小 Kronos 上涨概率百分比"
        />
      </div>

      <div class="filter-actions">
        <input
          v-model="queryText"
          type="text"
          class="filter-search"
          placeholder="代码/简称"
          aria-label="按代码或名称过滤"
        />
        <button
          type="button"
          class="veto-toggle"
          :class="{ 'is-on': vetoOnly }"
          :aria-pressed="vetoOnly"
          @click="vetoOnly = !vetoOnly"
        >
          <NtIcon name="shield" :size="12" />
          <span>仅看通过 Veto</span>
        </button>
        <button
          v-if="hasAnyFilter"
          type="button"
          class="filter-reset"
          title="清空全部筛选与预设域限制"
          @click="clearFilters"
        >
          清空
        </button>
      </div>
    </div>

    <div v-if="missingSources.length" class="source-gap" role="status">
      <span>{{ missingSources.join('、') }}未加载，当前仅显示部分样本</span>
      <NtButton size="sm" variant="quiet" icon="refresh" :loading="loading" @click="loadData(true)">重试</NtButton>
    </div>
    <!-- 主数据区：离线即刻收敛结构化空态，在线呈现高密度虚拟滚动网格 -->
    <div class="screener-body" @scroll.capture.passive="onTableScrollCapture">
      <div v-if="isOffline" class="screener-offline-wrap">
        <div class="nt-offline-state" role="status" aria-live="polite">
          <span class="nt-offline-state__badge">
            <NtIcon name="warning" :size="12" />
            <span>后端离线</span>
          </span>
          <div class="nt-offline-state__title">量化选股数据服务暂不可达</div>
          <div class="nt-offline-state__meta">
            {{ offlineReason || reachability.reason || '后端服务 admin（2001）离线或不可达' }} · 缺失指标严格以 — 表达
          </div>
          <NtButton size="sm" variant="primary" icon="refresh" :loading="loading" @click="loadData(true)">
            重新连接
          </NtButton>
        </div>
      </div>

      <div v-else-if="status === 'error'" class="screener-offline-wrap">
        <div class="nt-offline-state" role="alert">
          <span class="nt-offline-state__badge">
            <NtIcon name="warning" :size="12" />
            <span>拉取异常</span>
          </span>
          <div class="nt-offline-state__title">{{ errorText || '选股接口返回异常' }}</div>
          <NtButton size="sm" variant="quiet" icon="refresh" :loading="loading" @click="loadData(true)">重试</NtButton>
        </div>
      </div>

      <div v-else-if="rangeError" role="alert" class="filter-error">{{ rangeError }}</div>
      <NtTable
        v-else
        class="screener-table"
        :columns="columns"
        :rows="filteredRows"
        row-key="symbol"
        table-id="market-screener-v2"
        dense
        clickable
        virtual
        height="100%"
        :selected-key="selectedSymbol"
        :sort-key="sortKey"
        :sort-dir="sortDir"
        @sort-change="onSortChange"
        @row-click="onRowClick"
        @row-dblclick="onRowDblClick"
        @row-contextmenu="onRowContextMenu"
      >
        <template #cell-symbol="{ row }">
          <div class="sym-cell">
            <SymbolName :code="row.symbol" mode="inline" :clickable="false" />
            <span v-if="row.consecutive != null && row.consecutive >= 2" class="streak-tag">
              {{ row.consecutive }}板
            </span>
          </div>
        </template>

        <template #cell-roleLabel="{ row }">
          <span v-if="row.roleLabel" class="role-pill" :class="`role-pill--${row.roleTier}`">
            {{ row.roleLabel }}
          </span>
          <span v-else class="cell-muted">—</span>
        </template>

        <template #cell-last="{ row }">
          <span :class="row.last === null ? 'cell-muted' : ''">{{ row.last !== null ? price(row.last, row.symbol) : '—' }}</span>
        </template>

        <template #cell-pctChg="{ row }">
          <span :class="row.pctChg === null ? 'cell-muted' : pnlClass(row.pctChg)">
            {{ formatSignedPct(row.pctChg) }}
          </span>
        </template>

        <template #cell-gapSurprise="{ row }">
          <span
            v-if="row.gapSurprise !== null"
            class="gap-cell"
            :class="[pnlClass(row.gapSurprise), { 'gap-cell--super': row.auctionClass === 'SuperExpectedWeakToStrong' }]"
            :title="gapSurpriseTooltip(row)"
          >
            {{ formatSignedPct(row.gapSurprise) }}
          </span>
          <span v-else class="cell-muted">—</span>
        </template>

        <template #cell-volumeRatio="{ row }">
          <span :class="row.volumeRatio === null ? 'cell-muted' : ''">{{ formatRatio(row.volumeRatio) }}</span>
        </template>

        <template #cell-turnoverRate="{ row }">
          <span :class="row.turnoverRate === null ? 'cell-muted' : ''">
            {{ row.turnoverRate !== null ? ppText(row.turnoverRate) : '—' }}
          </span>
        </template>

        <template #cell-amount="{ row }">
          <span :class="row.amount === null ? 'cell-muted' : ''">{{ compactAmount(row.amount) }}</span>
        </template>

        <template #cell-kronosUpProb="{ row }">
          <span
            v-if="row.kronosUpProb !== null"
            class="kronos-val"
            :class="{ 'kronos-val--high': row.kronosUpProb >= 60 }"
            :title="kronosTooltip(row)"
          >
            <span>{{ formatKronos(row.kronosUpProb) }}</span>
            <span v-if="row.kronosVolAmp !== null && row.kronosVolAmp >= 1.5" class="kronos-amp">
              ×{{ row.kronosVolAmp.toFixed(1) }}
            </span>
          </span>
          <span v-else class="cell-muted" :title="kronosTooltip(row)">—</span>
        </template>

        <template #cell-score="{ row }">
          <span v-if="row.score !== null" class="score-cell" :title="scoreTooltip(row)">
            <span v-if="row.scoreSource" class="score-src" :class="`score-src--${row.scoreSource}`">
              {{ scoreSourceLabel(row.scoreSource) }}
            </span>
            <span>{{ row.score.toFixed(1) }}</span>
          </span>
          <span v-else class="cell-muted">—</span>
        </template>

        <template #cell-vetoStatus="{ row }">
          <span class="veto-pill" :class="`veto-pill--${row.vetoStatus}`" :title="vetoTooltip(row)">
            <NtIcon name="shield" :size="11" />
            <span>{{ vetoLabel(row) }}</span>
          </span>
        </template>

        <template #empty>
          <div class="screener-empty">
            <span class="screener-empty__text">
              {{
                loading
                  ? '正在汇总多源实时选股快照…'
                  : universeCount > 0
                    ? `当前筛选条件无命中（候选池 ${universeCount} 只，缺值及未核验标的遵循 Fail-Closed 不放行）`
                    : '当前预设暂无实时候选样本（非交易时段或等待引擎截面落库）'
              }}
            </span>
            <NtButton v-if="hasAnyFilter && universeCount > 0" size="sm" variant="quiet" @click="clearFilters">
              放宽筛选条件
            </NtButton>
          </div>
        </template>
      </NtTable>
    </div>

    <!-- 紧凑单行状态尾条（≤26px） -->
    <footer class="screener-foot">
      <div class="screener-foot__metrics nt-tabular">
        <span>样本 <b>{{ isOffline ? '—' : universeCount }}</b></span>
        <span>命中 <b>{{ isOffline || rangeError ? '—' : filteredRows.length }}</b></span>
        <span>Veto 通过 <b class="foot-pass">{{ isOffline || rangeError ? '—' : vetoPassCount }}</b></span>
        <span>Kronos <b class="foot-ai">{{ isOffline || rangeError ? '—' : kronosCoveredCount }}</b></span>
        <span class="foot-link">
          <span class="link-dot" :data-group="linkGroup" aria-hidden="true" />
          <span>{{ linkGroupMeta.glyph }} {{ linkGroupMeta.shortLabel }}</span>
          <b>{{ activeGroupSymbol || '—' }}</b>
        </span>
      </div>
      <span
        v-if="research && status === 'ready' && activePreset !== 'etf'"
        class="screener-foot__research nt-tabular"
        aria-live="polite"
        :title="research.detail"
      >仅研究 · Kronos-mini {{ research.asOf }} → {{ research.target }} · {{ research.paths }} 路径</span>
      <span v-else class="screener-foot__hint">单击联动 · 双击 K 线 · 右键菜单</span>
    </footer>

    <!-- 行右键上下文菜单 -->
    <NtContextMenu
      v-model:open="ctxOpen"
      :x="ctxX"
      :y="ctxY"
      :items="ctxItems"
      aria-label="选股标的操作菜单"
    />

    <!-- 4 色联动组切换菜单 -->
    <NtContextMenu
      v-model:open="linkMenuOpen"
      :x="linkMenuX"
      :y="linkMenuY"
      :items="linkMenuItems"
      :ignore-outside="linkBtnRef"
      aria-label="选择符号联动组"
    />
  </div>
</template>

<style scoped>
.screener-card {
  container-type: inline-size;
  height: 100%;
  min-height: 0;
  min-width: 0;
  background: var(--nt-bg-1);
}

.screener-head {
  flex-wrap: nowrap;
  gap: var(--nt-sp-2);
  overflow: visible;
}

.screener-head__left {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-2);
  min-width: 0;
  flex: 1 1 auto;
  padding: 2px 0;
  overflow-x: auto;
  overflow-y: visible;
  scrollbar-width: none;
}

.screener-head__left::-webkit-scrollbar {
  display: none;
}

.screener-head__right {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-2);
  flex-shrink: 0;
  white-space: nowrap;
}

.screener-sep {
  width: 1px;
  height: 14px;
  background: var(--nt-border-1);
  flex-shrink: 0;
}

.preset-strip {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-1);
  flex-wrap: nowrap;
  flex-shrink: 0;
}

.preset-pill {
  display: inline-flex;
  align-items: center;
  height: 24px;
  min-height: 0;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    color var(--nt-dur-1) var(--nt-ease),
    background-color var(--nt-dur-1) var(--nt-ease),
    border-color var(--nt-dur-1) var(--nt-ease);
}

.preset-pill:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.preset-pill.is-active {
  color: var(--nt-accent);
  background: var(--nt-accent-soft);
  border-color: var(--nt-accent-border);
  font-weight: 600;
}

.preset-pill.is-ai.is-active {
  color: var(--nt-ai);
  background: var(--nt-ai-soft);
  border-color: var(--nt-ai-border);
}

.preset-pill:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -1px;
}

/* 4 色符号联动指示器（CVD 安全 --nt-link-1..4 + 字母数字徽标） */
.link-indicator {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  height: 24px;
  min-height: 0;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
  line-height: 1;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    background-color var(--nt-dur-1) var(--nt-ease),
    border-color var(--nt-dur-1) var(--nt-ease),
    color var(--nt-dur-1) var(--nt-ease);
}

.link-indicator:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
  border-color: var(--nt-border-2);
}

.link-indicator:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: -1px;
}

.link-glyph {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  color: var(--nt-text-2);
}

.link-dot {
  display: inline-block;
  width: 8px;
  height: 8px;
  border-radius: var(--nt-radius-pill);
  flex-shrink: 0;
  background: var(--nt-text-2);
  box-sizing: border-box;
}

.link-dot[data-group='global'] {
  background: var(--nt-text-2);
}

.link-dot[data-group='red'] {
  background: var(--nt-link-1, var(--nt-up));
}

.link-dot[data-group='blue'] {
  background: var(--nt-link-2, var(--nt-accent));
}

.link-dot[data-group='green'] {
  background: var(--nt-link-3, var(--nt-down));
}

.link-dot[data-group='purple'] {
  background: var(--nt-link-4, var(--nt-ai));
}

.link-dot[data-group='unlinked'] {
  background: transparent;
  border: 1.5px solid var(--nt-text-3);
}

/* 响应式因子筛选工具栏：窄屏下自动整洁折行，绝不静默截断「仅看通过 Veto」与「清空」 */
.filter-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px var(--nt-sp-2);
  min-height: 34px;
  padding: 4px var(--nt-sp-3);
  background: var(--nt-data-bg);
  border-bottom: 1px solid var(--nt-border-1);
  overflow: visible;
  flex-shrink: 0;
}

.board-strip {
  display: inline-flex;
  align-items: center;
  gap: 2px;
  padding: 2px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  flex-shrink: 0;
}

.board-pill {
  display: inline-flex;
  align-items: center;
  height: 20px;
  min-height: 0;
  padding: 0 6px;
  border: none;
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
  cursor: pointer;
  transition:
    color var(--nt-dur-1) var(--nt-ease),
    background-color var(--nt-dur-1) var(--nt-ease);
}

.board-pill:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.board-pill.is-active {
  color: var(--nt-accent);
  background: var(--nt-accent-soft);
  font-weight: 600;
}

.board-pill:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.filter-group {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  padding: 0 6px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  flex-shrink: 0;
  white-space: nowrap;
  transition: border-color var(--nt-dur-1) var(--nt-ease);
}

.filter-group:focus-within {
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 1px var(--nt-focus-ring);
}

.filter-group--ai:focus-within {
  border-color: var(--nt-ai);
  box-shadow: 0 0 0 1px var(--nt-ai-border);
}

.filter-label {
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  user-select: none;
}

.filter-label--ai {
  color: var(--nt-ai);
}

.filter-tilde,
.filter-op {
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
}

.filter-input {
  width: 38px;
  height: 20px;
  min-height: 0;
  padding: 0 2px;
  border: none;
  background: transparent;
  color: var(--nt-text-1);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-caption);
  text-align: right;
  outline: none;
}

.filter-input::placeholder {
  color: var(--nt-text-3);
  opacity: 1;
}

.filter-group:has([aria-invalid="true"]) {
  border-color: var(--nt-danger);
}

.source-gap {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-1) var(--nt-sp-3);
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
  font-size: var(--nt-fs-caption);
}

.filter-error {
  padding: var(--nt-sp-3);
  color: var(--nt-danger);
  font-size: var(--nt-fs-caption);
}

.filter-actions {
  display: inline-flex;
  align-items: center;
  flex-wrap: wrap;
  gap: var(--nt-sp-2);
  margin-left: auto;
  flex-shrink: 0;
}

@container (max-width: 820px) {
  .filter-bar {
    gap: 5px 6px;
    padding: 5px var(--nt-sp-2);
  }

  .filter-actions {
    margin-left: 0;
    flex: 1 1 auto;
    justify-content: flex-end;
  }

  .filter-search {
    width: 84px;
  }
}

.filter-search {
  width: 96px;
  height: 24px;
  min-height: 0;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-1);
  font-family: var(--nt-font-mono);
  font-size: var(--nt-fs-caption);
  outline: none;
  flex-shrink: 0;
}

.filter-search:focus {
  border-color: var(--nt-accent);
  box-shadow: 0 0 0 1px var(--nt-focus-ring);
}

.filter-search::placeholder {
  color: var(--nt-text-3);
}

.veto-toggle {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 24px;
  min-height: 0;
  padding: 0 8px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: var(--nt-bg-0);
  color: var(--nt-text-2);
  font-size: var(--nt-fs-caption);
  line-height: 1;
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
  transition:
    color var(--nt-dur-1) var(--nt-ease),
    background-color var(--nt-dur-1) var(--nt-ease),
    border-color var(--nt-dur-1) var(--nt-ease);
}

.veto-toggle:hover {
  color: var(--nt-text-1);
  border-color: var(--nt-border-2);
  background: var(--nt-bg-2);
}

.veto-toggle.is-on {
  color: var(--nt-success);
  background: var(--nt-success-soft);
  border-color: color-mix(in srgb, var(--nt-success) 44%, transparent);
  font-weight: 600;
}

.veto-toggle:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

.filter-reset {
  display: inline-flex;
  align-items: center;
  height: 24px;
  min-height: 0;
  padding: 0 6px;
  border: 1px solid var(--nt-border-1);
  border-radius: var(--nt-radius-s);
  background: transparent;
  color: var(--nt-text-3);
  font-size: var(--nt-fs-micro);
  white-space: nowrap;
  flex-shrink: 0;
  cursor: pointer;
}

.filter-reset:hover {
  color: var(--nt-text-1);
  background: var(--nt-bg-2);
}

.filter-reset:focus-visible {
  outline: 2px solid var(--nt-accent);
  outline-offset: 1px;
}

/* 主网格区 */
.screener-body {
  position: relative;
  flex: 1 1 auto;
  min-height: 0;
  display: flex;
  flex-direction: column;
  overflow: hidden;
  background: var(--nt-data-bg);
}

.screener-table {
  flex: 1 1 auto;
  min-height: 0;
  border: none;
  border-radius: 0;
}

.screener-offline-wrap {
  flex: 1 1 auto;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--nt-sp-4);
  background: var(--nt-data-bg);
}

.screener-empty {
  display: inline-flex;
  flex-direction: column;
  align-items: center;
  gap: var(--nt-sp-2);
  padding: var(--nt-sp-4) 0;
}

.screener-empty__text {
  font-size: var(--nt-fs-caption);
  color: var(--nt-text-3);
}

/* 表格单元格精工微件 */
.sym-cell {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.streak-tag {
  display: inline-flex;
  align-items: center;
  padding: 0 4px;
  height: 16px;
  border-radius: var(--nt-radius-s);
  background: var(--nt-up-soft);
  color: var(--nt-up);
  font-family: var(--nt-font-mono);
  font-variant-numeric: tabular-nums;
  font-size: var(--nt-fs-micro);
  font-weight: 600;
  line-height: 1;
  flex-shrink: 0;
}

.role-pill {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  height: 18px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
}

.role-pill--space_leader {
  color: var(--nt-up);
  background: var(--nt-up-soft);
}

.role-pill--turnover_leader {
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
}

.role-pill--capacity_core {
  color: var(--nt-accent);
  background: var(--nt-accent-soft);
}

.role-pill--etf {
  color: var(--nt-success);
  background: var(--nt-success-soft);
}

.role-pill--follower {
  color: var(--nt-text-2);
  background: var(--nt-bg-2);
}

.gap-cell {
  display: inline-block;
}

.gap-cell--super {
  font-weight: 600;
}

.veto-pill {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  height: 18px;
  padding: 0 6px;
  border-radius: var(--nt-radius-s);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
}

.veto-pill--pass {
  color: var(--nt-success);
  background: var(--nt-success-soft);
}

.veto-pill--veto {
  color: var(--nt-danger);
  background: var(--nt-danger-soft);
}

.veto-pill--unknown {
  color: var(--nt-text-3);
  background: var(--nt-bg-2);
}

.kronos-val {
  display: inline-flex;
  align-items: baseline;
  justify-content: flex-end;
  gap: 4px;
  color: var(--nt-text-2);
}

.kronos-val--high {
  color: var(--nt-ai);
  font-weight: 600;
}

.kronos-amp {
  font-size: var(--nt-fs-micro);
  color: var(--nt-warn);
  font-weight: 500;
}

.score-cell {
  display: inline-flex;
  align-items: center;
  justify-content: flex-end;
  gap: 4px;
}

.score-src {
  display: inline-flex;
  align-items: center;
  height: 15px;
  padding: 0 4px;
  border-radius: var(--nt-radius-s);
  font-family: var(--nt-font-sans);
  font-size: var(--nt-fs-micro);
  font-weight: 500;
  line-height: 1;
  white-space: nowrap;
}

.score-src--signal {
  color: var(--nt-accent);
  background: var(--nt-accent-soft);
}

.score-src--auction {
  color: var(--nt-warn);
  background: var(--nt-warn-soft);
}

.score-src--sector {
  color: var(--nt-accent-2);
  background: var(--nt-bg-2);
}

.score-src--etf {
  color: var(--nt-success);
  background: var(--nt-success-soft);
}

.cell-muted {
  color: var(--nt-text-3);
}

.up {
  color: var(--nt-up);
}

.down {
  color: var(--nt-down);
}

/* 紧凑单行状态尾条（≤26px） */
.screener-foot {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--nt-sp-2);
  height: var(--nt-footer-h, 26px);
  min-height: 24px;
  max-height: 28px;
  padding: 0 var(--nt-sp-3);
  background: var(--nt-bg-1);
  border-top: 1px solid var(--nt-border-1);
  font-size: var(--nt-fs-micro);
  color: var(--nt-text-3);
  flex-shrink: 0;
  white-space: nowrap;
  overflow: hidden;
}

.screener-foot__metrics {
  display: inline-flex;
  align-items: center;
  gap: var(--nt-sp-3);
  min-width: 0;
  overflow: hidden;
}

.screener-foot__metrics b {
  color: var(--nt-text-1);
  font-weight: 600;
}

.screener-foot__metrics .foot-pass {
  color: var(--nt-success);
}

.screener-foot__metrics .foot-ai {
  color: var(--nt-ai);
}

.foot-link {
  display: inline-flex;
  align-items: center;
  gap: 4px;
}

.screener-foot__hint {
  flex-shrink: 0;
  color: var(--nt-text-3);
}

.screener-foot__research {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  font-family: var(--nt-font-mono);
  color: var(--nt-ai);
}

@container (max-width: 780px) {
  .screener-foot:has(.screener-foot__research) .foot-link {
    display: none;
  }
}
</style>
