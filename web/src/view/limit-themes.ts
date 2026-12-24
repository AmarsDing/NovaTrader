/**
 * 涨停原因按题材归类（业务深度方案第二期 N-05 的第一版）：每只涨停股归到它所属板块里今天热度最高的一个，
 * 再按题材汇总涨停只数、最高板与龙头。这是机器归类（板块成分 × 当日热度），界面上标明「机器归类」。
 * 第二期补了人工修正（intel 的 limit_reason 表，改过的票归到人认定的题材，标「人工」）
 * 和题材历史异动（近 5 个交易日每天的涨停只数）。
 */
import type { SectorRow } from '@/api/market'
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
