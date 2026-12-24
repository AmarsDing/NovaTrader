/**
 * 涨停原因按题材归类（业务深度方案第二期 N-05 的第一版）：每只涨停股归到它所属板块里今天热度最高的一个，
 * 再按题材汇总涨停只数、最高板与龙头。这是机器归类（板块成分 × 当日热度），界面上标明「机器归类」。
 * 第二期补了人工修正（intel 的 limit_reason 表，改过的票归到人认定的题材，标「人工」）
 * 和题材历史异动（近 5 个交易日每天的涨停只数）。
 */
import type { LadderSummary, SectorRow } from '@/api/market'
import type { LimitBoard } from '@/api/types/market'
import type { SectorMembershipItem } from '@/api/membership'

export interface ThemeMember {
  symbol: string
  height: number | null
  sealed: boolean
  firstSealAt: string
  /** 题材是人工修正的 */
  manual: boolean
}

export interface ThemeGroup {
  name: string
  code: string
  /** 板块今日热度名次；不在热度榜里为 null */
  rank: number | null
  members: ThemeMember[]
  sealed: number
  broken: number
  maxHeight: number | null
  /** 最高板里最早封板的那只 */
  leader: string
  /** 组里有几只是人工修正进来的 */
  manual: number
}

/**
 * 属性类板块：交易资格、指数成分、持仓机构、财务状态、昨日表现之类，不是涨停原因。
 * 机器归类时跳过它们；一只票只属于这类板块时归到「未归属板块」，等人工修正。
 */
const ATTRIBUTE_SECTOR =
  /^(融资融券|深股通|沪股通|港股通|机构重仓|基金(重仓|增仓|减仓)|QFII|私募重仓|社保重仓|证金持股|富时罗素|标准普尔|标普|MSCI|创业板综|中证\d+|深成\d+|上证\d+|沪深\d+|(大|中|小|微)盘|连续亏损|破(增发价|发|净)股|昨日|\d{4}(年报|中报|三季报|一季报)|预(亏|盈|增|减)|扭亏|次新|注册制次新|转债标的|AH股|AB股|高股息|(高|低)(市净率|市盈率)|(高|低)价股)/

export function isAttributeSector(name: string): boolean {
  return ATTRIBUTE_SECTOR.test(name)
}

/** overrides：代码 → 人工认定的题材名；命中的票不走机器归类。 */
export function groupLimitThemes(
  boards: LimitBoard[],
  membership: SectorMembershipItem[],
  heat: SectorRow[],
  overrides: Map<string, string> = new Map(),
): ThemeGroup[] {
  const rankByCode = new Map<string, number>()
  const rankByName = new Map<string, number>()
  heat.forEach((s, i) => {
    const r = s.rank ?? i + 1
    if (s.code) rankByCode.set(s.code, r)
    if (s.name) rankByName.set(s.name, r)
  })
  const memberOf = new Map(membership.map((m) => [m.symbol, m.sectors]))
  const groups = new Map<string, ThemeGroup>()
  for (const b of boards) {
    if ((b.direction || 'UP').toUpperCase() !== 'UP') continue
    const sectors = memberOf.get(b.symbol) ?? []
    let best: { code: string; name: string } | null = null
    let bestRank = Infinity
    const manualTheme = overrides.get(b.symbol)
    if (manualTheme) {
      // 人工题材按名称并组；名称和某个板块同名时并进那个板块
      const hit = heat.find((h) => h.name === manualTheme)
      best = { code: hit?.code ?? '', name: manualTheme }
      bestRank = rankByName.get(manualTheme) ?? Infinity
    } else {
      for (const s of sectors) {
        if (isAttributeSector(s.name)) continue
        const r = rankByCode.get(s.code) ?? rankByName.get(s.name) ?? Infinity
        if (r < bestRank || !best) {
          best = s
          bestRank = r
        }
      }
    }
    const key = best ? best.code || `name:${best.name}` : '__none__'
    const g = groups.get(key) ?? {
      name: best ? best.name : '未归属板块',
      code: best?.code ?? '',
      rank: Number.isFinite(bestRank) ? bestRank : null,
      members: [],
      sealed: 0,
      broken: 0,
      maxHeight: null,
      leader: '',
      manual: 0,
    }
    const sealed = (b.status || '').toUpperCase() !== 'BROKEN'
    g.members.push({ symbol: b.symbol, height: b.consecutive, sealed, firstSealAt: b.firstSealAt, manual: !!manualTheme })
    if (manualTheme) g.manual++
    if (sealed) g.sealed++
    else g.broken++
    groups.set(key, g)
  }
  for (const g of groups.values()) {
    g.members.sort((a, b) => (b.height ?? 0) - (a.height ?? 0) || String(a.firstSealAt).localeCompare(String(b.firstSealAt)))
    const top = g.members.find((m) => m.sealed)
    g.maxHeight = top?.height ?? null
    g.leader = top?.symbol ?? ''
  }
  return [...groups.values()].sort((a, b) => b.sealed - a.sealed || (a.rank ?? 999) - (b.rank ?? 999))
}

/** 一个交易日的涨停池与当天的人工修正，用来算题材历史。 */
export interface ThemeDay {
  date: string
  boards: LimitBoard[]
  overrides: Map<string, string>
}

/**
 * 题材历史异动：每个题材在过去几天（由早到晚）每天有几只涨停（封住的）。
 * 一只票当天有人工修正就按修正的题材算，否则只要它属于这个板块就算进去（不再取热度最高的一个，
 * 因为历史热度没有存）；人工题材组只数人工修正。
 */
export function themeHistory(groups: ThemeGroup[], days: ThemeDay[], membership: SectorMembershipItem[]): Map<ThemeGroup, number[]> {
  const sectorsOf = new Map(membership.map((m) => [m.symbol, m.sectors]))
  const out = new Map<ThemeGroup, number[]>()
  for (const g of groups) {
    out.set(
      g,
      days.map((d) => {
        let n = 0
        for (const b of d.boards) {
          if ((b.direction || 'UP').toUpperCase() !== 'UP' || (b.status || '').toUpperCase() === 'BROKEN') continue
          const manual = d.overrides.get(b.symbol)
          if (manual) {
            if (manual === g.name) n++
            continue
          }
          if (!g.code) continue
          if ((sectorsOf.get(b.symbol) ?? []).some((s) => s.code === g.code)) n++
        }
        return n
      }),
    )
  }
  return out
}

/* ── A 股连板梯队、非ST/ST 广度、炸板池与跌停池纯函数（Wave 2 Track C） ────── */

export interface SymbolBasicMeta {
  name?: string | null
  isSt?: boolean
  circMv?: number | null
}

/** 判定是否为 ST / *ST 风险警示标的（显式标记优先，辅以名称前缀识别）。 */
export function isStSymbol(meta?: SymbolBasicMeta | null): boolean {
  if (!meta) return false
  if (meta.isSt === true) return true
  const name = (meta.name || '').trim()
  return /^(?:\*?ST|S\*?ST)/i.test(name)
}

export interface PromotionStepView {
  fromHeight: number
  label: string
  sample: number
  succeeded: number
  /** 晋级率小数比率（0..1）；sample <= 0 时严格为 null（没取到/无样本 ≠ 0）。 */
  rate: number | null
}

/** 从 getLadder() 响应提取 1→2 / 2→3 / 3+ 晋级率；无样本严格返回 null。 */
export function extractLadderPromotions(ladder: LadderSummary | null | undefined): PromotionStepView[] {
  const sourceSteps =
    ladder?.days?.find((d) => d.steps?.length)?.steps ??
    ladder?.total ??
    []
  const byHeight = new Map(sourceSteps.map((s) => [s.fromHeight, s]))
  const defs: Array<{ fromHeight: number; label: string }> = [
    { fromHeight: 1, label: '1→2' },
    { fromHeight: 2, label: '2→3' },
    { fromHeight: 3, label: '3+晋级' },
  ]
  return defs.map(({ fromHeight, label }) => {
    const step = byHeight.get(fromHeight)
    if (!step || step.sample <= 0) {
      return { fromHeight, label, sample: 0, succeeded: 0, rate: null }
    }
    const rate =
      Number.isFinite(step.rate) && step.rate >= 0
        ? step.rate
        : step.succeeded / step.sample
    return {
      fromHeight,
      label,
      sample: step.sample,
      succeeded: step.succeeded,
      rate,
    }
  })
}

export interface LimitBreadthSplit {
  totalUp: number
  sealedUp: number
  brokenUp: number
  nonStSealed: number
  stSealed: number
  downCount: number
  /** 炸板率 = brokenUp / (sealedUp + brokenUp)；分母为 0 时严格返回 null。 */
  brokenRate: number | null
  maxHeight: number | null
}

export function summarizeLimitBreadth(
  upBoards: LimitBoard[],
  downBoards: LimitBoard[] = [],
  metaLookup?: (symbol: string) => SymbolBasicMeta | undefined,
): LimitBreadthSplit {
  let sealedUp = 0
  let brokenUp = 0
  let nonStSealed = 0
  let stSealed = 0
  let maxHeight: number | null = null

  for (const b of upBoards) {
    if ((b.direction || 'UP').toUpperCase() !== 'UP') continue
    const broken = (b.status || '').toUpperCase() === 'BROKEN'
    if (broken) {
      brokenUp += 1
      continue
    }
    sealedUp += 1
    if (isStSymbol(metaLookup?.(b.symbol))) stSealed += 1
    else nonStSealed += 1
    if (b.consecutive != null && Number.isFinite(b.consecutive)) {
      maxHeight = maxHeight == null ? b.consecutive : Math.max(maxHeight, b.consecutive)
    }
  }

  const downCount = downBoards.filter((b) => (b.direction || 'DOWN').toUpperCase() === 'DOWN').length
  const totalUp = sealedUp + brokenUp
  return {
    totalUp,
    sealedUp,
    brokenUp,
    nonStSealed,
    stSealed,
    downCount,
    brokenRate: totalUp > 0 ? brokenUp / totalUp : null,
    maxHeight,
  }
}

export interface LadderStockItem {
  symbol: string
  consecutive: number | null
  firstSealAt: string
  lastSealAt: string
  sealAmount: number | null
  /** 封流比 = sealAmount / circMv（小数比率）；缺封单额或流通市值时严格为 null。 */
  sealFloatRatio: number | null
  openCount: number | null
  limitPrice: number | null
  isSt: boolean
}

export interface LadderTierGroup {
  key: string
  label: string
  height: number
  isSpaceBoard: boolean
  items: LadderStockItem[]
}

/** 按连板高度分层：最高连板(>=2)为「空间板」、中位为「N连板」、1板/未知为「首板」；层内按首封时刻升序。 */
export function groupLimitLadder(
  upBoards: LimitBoard[],
  metaLookup?: (symbol: string) => SymbolBasicMeta | undefined,
): LadderTierGroup[] {
  const sealed = upBoards.filter(
    (b) => (b.direction || 'UP').toUpperCase() === 'UP' && (b.status || '').toUpperCase() !== 'BROKEN',
  )
  if (!sealed.length) return []

  const buckets = new Map<number, LadderStockItem[]>()
  for (const b of sealed) {
    const h = b.consecutive != null && Number.isFinite(b.consecutive) && b.consecutive >= 1 ? Math.round(b.consecutive) : 1
    const meta = metaLookup?.(b.symbol)
    const circMv = meta?.circMv ?? null
    const sealFloatRatio =
      b.sealAmount != null && Number.isFinite(b.sealAmount) && b.sealAmount > 0 && circMv != null && Number.isFinite(circMv) && circMv > 0
        ? b.sealAmount / circMv
        : null
    const item: LadderStockItem = {
      symbol: b.symbol,
      consecutive: b.consecutive,
      firstSealAt: b.firstSealAt || '',
      lastSealAt: b.lastSealAt || '',
      sealAmount: b.sealAmount,
      sealFloatRatio,
      openCount: b.openCount,
      limitPrice: b.limitPrice,
      isSt: isStSymbol(meta),
    }
    const list = buckets.get(h)
    if (list) list.push(item)
    else buckets.set(h, [item])
  }

  const heights = [...buckets.keys()].sort((a, b) => b - a)
  const topHeight = heights[0] ?? 1
  return heights.map((h) => {
    const items = (buckets.get(h) ?? []).sort((a, b) => {
      if (a.firstSealAt && b.firstSealAt) return a.firstSealAt.localeCompare(b.firstSealAt)
      if (a.firstSealAt) return -1
      if (b.firstSealAt) return 1
      return (b.sealAmount ?? -1) - (a.sealAmount ?? -1)
    })
    const isSpaceBoard = h >= 2 && h === topHeight
    const label = isSpaceBoard ? `空间板 · ${h}板` : h >= 2 ? `${h}连板` : '首板'
    return {
      key: isSpaceBoard ? 'space' : h >= 2 ? `streak-${h}` : 'first',
      label,
      height: h,
      isSpaceBoard,
      items,
    }
  })
}

export interface BrokenPoolItem {
  symbol: string
  consecutive: number | null
  openCount: number | null
  lastBreakAt: string
  firstSealAt: string
  limitPrice: number | null
  isSt: boolean
}

/** 炸板池：当日触板未封（direction=UP, status=BROKEN），按高度/开板次数/最后开板时间降序。 */
export function buildBrokenPool(
  upBoards: LimitBoard[],
  metaLookup?: (symbol: string) => SymbolBasicMeta | undefined,
): BrokenPoolItem[] {
  return upBoards
    .filter((b) => (b.direction || 'UP').toUpperCase() === 'UP' && (b.status || '').toUpperCase() === 'BROKEN')
    .map((b) => ({
      symbol: b.symbol,
      consecutive: b.consecutive,
      openCount: b.openCount,
      lastBreakAt: b.lastBreakAt || '',
      firstSealAt: b.firstSealAt || '',
      limitPrice: b.limitPrice,
      isSt: isStSymbol(metaLookup?.(b.symbol)),
    }))
    .sort(
      (a, b) =>
        (b.consecutive ?? 0) - (a.consecutive ?? 0) ||
        (b.openCount ?? 0) - (a.openCount ?? 0) ||
        String(b.lastBreakAt).localeCompare(String(a.lastBreakAt)),
    )
}

export interface LimitDownPoolItem {
  symbol: string
  status: 'sealed' | 'broken'
  consecutive: number | null
  openCount: number | null
  sealAmount: number | null
  lastBreakAt: string
  limitPrice: number | null
  isSt: boolean
}

/** 跌停池：direction=DOWN（含封死跌停与翘板），按连板/封单额降序。 */
export function buildLimitDownPool(
  downBoards: LimitBoard[],
  metaLookup?: (symbol: string) => SymbolBasicMeta | undefined,
): LimitDownPoolItem[] {
  return downBoards
    .filter((b) => (b.direction || 'DOWN').toUpperCase() === 'DOWN')
    .map((b) => ({
      symbol: b.symbol,
      status: ((b.status || '').toUpperCase() === 'BROKEN' ? 'broken' : 'sealed') as 'sealed' | 'broken',
      consecutive: b.consecutive,
      openCount: b.openCount,
      sealAmount: b.sealAmount,
      lastBreakAt: b.lastBreakAt || '',
      limitPrice: b.limitPrice,
      isSt: isStSymbol(metaLookup?.(b.symbol)),
    }))
    .sort(
      (a, b) =>
        (b.consecutive ?? 0) - (a.consecutive ?? 0) ||
        (b.sealAmount ?? -1) - (a.sealAmount ?? -1),
    )
}
