/**
 * G2 命令助记符与键盘精灵直达语法：
 * - 100% 保留彭博式「前缀 + 参数」助记符解析（`GP 600519`、`JY buy`、`DB`、`HQ sz000001` 等）；
 * - 升级键盘精灵瞬时跳转：支持裸 6 位代码（`600519` / `600519.SH` / `SH600519`）、
 *   3–5 位数字前缀联想（`600` / `6005` / `60051`）、中文简称与拼音首字母（`贵州茅台` / `gzmt` / `payh`）；
 * - 本模块保持纯函数（不直接执行面板切换或路由），便于命令面板与单测复用。
 */
import { normalizeCode } from '@/utils/symbol'
import { listPanels, type PanelDef, type PanelShortcut } from './panel-registry'

export interface ParsedInput {
  /** 大写后的助记符候选。 */
  prefix: string
  /** 前缀之后的全部参数文本（已 trim）。 */
  arg: string
}

/** 首段字母数字 1–4 位 + 可选空格参数；不匹配返回 null。 */
export function parseMnemonic(input: string): ParsedInput | null {
  const text = input.trim()
  if (!text) return null
  const m = text.match(/^([A-Za-z0-9]{1,4})(?:\s+(.*))?$/)
  if (!m) return null
  return { prefix: m[1].toUpperCase(), arg: (m[2] ?? '').trim() }
}

const TICKER_RE = /^\d{6}$/
const CODE_PREFIX_RE = /^\d{3,5}$/
const CJK_RE = /[\u4e00-\u9fff]/
const PINYIN_QUERY_RE = /^[A-Za-z][A-Za-z0-9]{1,11}$/

/** 归一股票代码为 6 位数字：`600519.SH`、`SH600519`、`sz000001` 均可；无法归一则 null。 */
export function normalizeTicker(raw: string): string | null {
  let t = raw.trim().toUpperCase()
  if (!t) return null
  t = t.replace(/^(SH|SZ|BJ)/, '').replace(/\.(SH|SZ|BJ)$/, '')
  return TICKER_RE.test(t) ? t : null
}

/** 已归一的 6 位代码形态判定（recent 纪律同源）。 */
export function isTicker(raw: string): boolean {
  return TICKER_RE.test(raw.trim())
}

export type TradeSide = 'buy' | 'sell'

/** 归一买卖方向：buy/b/买 → buy，sell/s/卖 → sell，其余 null。 */
export function normalizeSide(raw: string): TradeSide | null {
  const t = raw.trim().toLowerCase()
  if (t === 'buy' || t === 'b' || t === '买') return 'buy'
  if (t === 'sell' || t === 's' || t === '卖') return 'sell'
  return null
}

export type ArgState = 'empty' | 'partial' | 'valid' | 'invalid'

export interface MnemonicResolution {
  def: PanelDef
  shortcut: PanelShortcut
  /** 原始参数文本（已 trim，可为 ''）。 */
  arg: string
  /** 参数状态：empty 直接开面板；partial 输入中；valid 带参执行；invalid 报错提示。 */
  state: ArgState
  /** state=valid 且 argKind=ticker 时的 6 位归一代码。 */
  ticker: string | null
  /** state=valid 且 argKind=side 时的方向。 */
  side: TradeSide | null
}

/** prefix/alias → 面板索引（每次解析重建，27 条成本可忽略）。 */
function shortcutIndex(panels: PanelDef[]): Map<string, PanelDef> {
  const map = new Map<string, PanelDef>()
  for (const def of panels) {
    const s = def.shortcut
    if (!s) continue
    map.set(s.prefix.toUpperCase(), def)
    for (const alias of s.aliases ?? []) map.set(alias.toUpperCase(), def)
  }
  return map
}

function findMarketPanel(panels: PanelDef[]): PanelDef | undefined {
  return panels.find((p) => p.id === 'market' && p.shortcut) ?? panels.find((p) => p.shortcut?.argKind === 'ticker')
}

/** 解析一条助记符命令；支持彭博助记符（优先）以及裸 6 位代码 / 3–5 位数字前缀直达行情面板。 */
export function resolveMnemonic(input: string, panels: PanelDef[] = listPanels()): MnemonicResolution | null {
  const trimmed = input.trim()
  if (!trimmed) return null

  const parsed = parseMnemonic(trimmed)
  if (parsed) {
    const def = shortcutIndex(panels).get(parsed.prefix)
    if (def?.shortcut) {
      const shortcut = def.shortcut
      const arg = parsed.arg

      let state: ArgState
      let ticker: string | null = null
      let side: TradeSide | null = null

      if (shortcut.argKind === 'none') {
        // 无参数面板：多余参数按彭博宽松纪律忽略，照常打开。
        state = 'valid'
      } else if (!arg) {
        state = 'empty'
      } else if (shortcut.argKind === 'ticker') {
        ticker = normalizeTicker(arg)
        if (ticker) state = 'valid'
        else if (/^\d{1,5}$/.test(arg.trim())) state = 'partial'
        else state = 'invalid'
      } else {
        side = normalizeSide(arg)
        state = side ? 'valid' : 'invalid'
      }

      return { def, shortcut, arg, state, ticker, side }
    }
  }

  // 键盘精灵裸码直达：未命中助记符前缀时，识别裸 6 位代码（含 SH/SZ/BJ 前后缀）与 3–5 位代码前缀。
  const market = findMarketPanel(panels)
  if (!market?.shortcut) return null

  const bareTicker = normalizeTicker(trimmed)
  if (bareTicker) {
    return {
      def: market,
      shortcut: market.shortcut,
      arg: trimmed,
      state: 'valid',
      ticker: bareTicker,
      side: null,
    }
  }

  if (CODE_PREFIX_RE.test(trimmed)) {
    return {
      def: market,
      shortcut: market.shortcut,
      arg: trimmed,
      state: 'partial',
      ticker: null,
      side: null,
    }
  }

  return null
}

/* ---------- 键盘精灵：零依赖中文拼音首字母与证券直达检索 ---------- */

const PINYIN_COLLATOR = new Intl.Collator('zh-Hans-CN-u-co-pinyin')

/** 单调有序的 CLDR 拼音首字母分界表（已验证在 V8/Chromium/WebView2 严格单调）。 */
const PINYIN_BOUNDARIES: ReadonlyArray<readonly [letter: string, boundary: string]> = [
  ['a', '阿'],
  ['b', '八'],
  ['c', '擦'],
  ['d', '搭'],
  ['e', '蛾'],
  ['f', '发'],
  ['g', '旮'],
  ['h', '哈'],
  ['j', '讥'],
  ['k', '咔'],
  ['l', '垃'],
  ['m', '妈'],
  ['n', '拿'],
  ['o', '哦'],
  ['p', '啪'],
  ['q', '七'],
  ['r', '然'],
  ['s', '仨'],
  ['t', '他'],
  ['w', '挖'],
  ['x', '夕'],
  ['y', '丫'],
  ['z', '匝'],
]

/** A 股证券简称高频多音字纠偏（如「平安银行」→ payh、「长江电力」→ cjdl、「厦门钨业」→ xmwy）。 */
const FINANCIAL_POLYPHONES: Record<string, string> = {
  行: 'h',
  长: 'c',
  重: 'z',
  藏: 'z',
  厦: 'x',
  乐: 'l',
  券: 'q',
  广: 'g',
  沈: 's',
  曾: 'z',
  宁: 'n',
  晟: 's',
}

function charPinyinInitial(ch: string, nextCh: string): string {
  // 地名特例：「重庆」读 chóng qìng → cq，「重工/重科」读 zhòng → zg/zk
  if (ch === '重' && nextCh === '庆') return 'c'
  if (FINANCIAL_POLYPHONES[ch]) return FINANCIAL_POLYPHONES[ch]
  for (let i = PINYIN_BOUNDARIES.length - 1; i >= 0; i--) {
    if (PINYIN_COLLATOR.compare(ch, PINYIN_BOUNDARIES[i]![1]) >= 0) {
      return PINYIN_BOUNDARIES[i]![0]
    }
  }
  return ''
}

/** 将中文证券简称转为小写拼音首字母串（保留字母与数字，去除空格与星号，如「*ST 贵州茅台」→「stgzmt」、「沪深300」→「hs300」）。 */
export function toPinyinInitials(text: string): string {
  const chars = [...text.trim()]
  let out = ''
  for (let i = 0; i < chars.length; i++) {
    const ch = chars[i]!
    if (CJK_RE.test(ch)) {
      out += charPinyinInitial(ch, chars[i + 1] ?? '')
    } else if (/[A-Za-z0-9]/.test(ch)) {
      out += ch.toLowerCase()
    }
  }
  return out
}

export interface SecurityCandidate {
  code: string
  name: string
  /** 可选预计算拼音首字母；缺省由 toPinyinInitials(name) 即时计算。 */
  pinyin?: string
}

export type JumpMatchKind = 'exact_code' | 'prefix_code' | 'chinese_name' | 'pinyin_initial'

export interface SymbolJumpMatch {
  /** 规范全码（如 `600519.SH`）。 */
  code: string
  /** 6 位纯数字代码（如 `600519`）。 */
  ticker: string
  name: string
  pinyin: string
  matchKind: JumpMatchKind
  score: number
}

export interface SymbolJumpResult {
  kind: 'exact_code' | 'prefix_code' | 'name_or_pinyin'
  query: string
  /** 裸 6 位精确命中时的 6 位代码；其余为 null（或由首位候选提供）。 */
  ticker: string | null
  matches: SymbolJumpMatch[]
}

/**
 * 键盘精灵证券瞬时跳转解析：
 * - 裸 6 位代码（`600519` / `600519.SH` / `SH600519`）：直接精确命中；
 * - 3–5 位数字前缀（`600` / `6005` / `60051`）：前缀匹配候选池代码；
 * - 中文名称（`贵州茅台` / `茅台`）或拼音首字母（`gzmt` / `payh` / `hs300`）：按精确 > 前缀 > 子串打分排序。
 */
export function resolveSymbolJump(
  input: string,
  candidates: readonly SecurityCandidate[],
  limit = 10,
): SymbolJumpResult | null {
  const query = input.trim()
  if (!query) return null

  // 1. 裸 6 位精确代码（含 SH/SZ/BJ 前后缀）
  const exactTicker = normalizeTicker(query)
  if (exactTicker) {
    const normalized = normalizeCode(query)
    const found = candidates.find((c) => normalizeTicker(c.code) === exactTicker)
    const name = found?.name ?? ''
    const match: SymbolJumpMatch = {
      code: found ? normalizeCode(found.code) : normalized,
      ticker: exactTicker,
      name,
      pinyin: found?.pinyin ? found.pinyin.toLowerCase() : name ? toPinyinInitials(name) : '',
      matchKind: 'exact_code',
      score: 100,
    }
    return {
      kind: 'exact_code',
      query,
      ticker: exactTicker,
      matches: [match],
    }
  }

  // 2. 3–5 位代码前缀联想
  if (CODE_PREFIX_RE.test(query)) {
    const matches: SymbolJumpMatch[] = []
    for (const c of candidates) {
      const ticker = normalizeTicker(c.code)
      if (!ticker || !ticker.startsWith(query)) continue
      matches.push({
        code: normalizeCode(c.code),
        ticker,
        name: c.name,
        pinyin: c.pinyin ? c.pinyin.toLowerCase() : toPinyinInitials(c.name),
        matchKind: 'prefix_code',
        score: 90,
      })
    }
    matches.sort((a, b) => a.ticker.localeCompare(b.ticker))
    return {
      kind: 'prefix_code',
      query,
      ticker: null,
      matches: matches.slice(0, limit),
    }
  }

  // 3. 中文简称匹配
  if (CJK_RE.test(query)) {
    const qLower = query.toLowerCase()
    const matches: SymbolJumpMatch[] = []
    for (const c of candidates) {
      if (!c.name) continue
      const nameLower = c.name.toLowerCase()
      const idx = nameLower.indexOf(qLower)
      if (idx < 0) continue
      const ticker = normalizeTicker(c.code) ?? c.code
      const score = nameLower === qLower ? 100 : idx === 0 ? 88 : 72 - Math.min(idx, 20)
      matches.push({
        code: normalizeCode(c.code),
        ticker,
        name: c.name,
        pinyin: c.pinyin ? c.pinyin.toLowerCase() : toPinyinInitials(c.name),
        matchKind: 'chinese_name',
        score,
      })
    }
    if (!matches.length) return null
    matches.sort((a, b) => b.score - a.score || a.ticker.localeCompare(b.ticker))
    return {
      kind: 'name_or_pinyin',
      query,
      ticker: matches[0]?.ticker ?? null,
      matches: matches.slice(0, limit),
    }
  }

  // 4. 拼音首字母瞬时跳转（如 gzmt / GZMT / payh / hs300）
  if (PINYIN_QUERY_RE.test(query)) {
    const qLower = query.toLowerCase()
    const matches: SymbolJumpMatch[] = []
    for (const c of candidates) {
      const pinyin = c.pinyin ? c.pinyin.toLowerCase() : toPinyinInitials(c.name)
      if (!pinyin) continue
      const idx = pinyin.indexOf(qLower)
      if (idx < 0) continue
      const ticker = normalizeTicker(c.code) ?? c.code
      const score = pinyin === qLower ? 98 : idx === 0 ? 85 : 68 - Math.min(idx, 20)
      matches.push({
        code: normalizeCode(c.code),
        ticker,
        name: c.name,
        pinyin,
        matchKind: 'pinyin_initial',
        score,
      })
    }
    if (!matches.length) return null
    matches.sort((a, b) => b.score - a.score || a.ticker.localeCompare(b.ticker))
    return {
      kind: 'name_or_pinyin',
      query,
      ticker: matches[0]?.ticker ?? null,
      matches: matches.slice(0, limit),
    }
  }

  return null
}

export type UnifiedCommand =
  | { kind: 'mnemonic'; mnemonic: MnemonicResolution }
  | { kind: 'symbol_jump'; jump: SymbolJumpResult }

export interface ResolveCommandOptions {
  panels?: PanelDef[]
  candidates?: readonly SecurityCandidate[]
  limit?: number
}

/**
 * 统一命令解析入口：
 * 1. 显式彭博助记符优先（如 `GP 600519`、`DB`、`JY buy`）；
 * 2. 否则尝试键盘精灵证券直达（裸 6 位代码、3–5 位数字前缀、中文简称、拼音首字母）。
 */
export function resolveCommand(input: string, opts: ResolveCommandOptions = {}): UnifiedCommand | null {
  const panels = opts.panels ?? listPanels()
  const candidates = opts.candidates ?? []
  const trimmed = input.trim()
  if (!trimmed) return null

  // 优先匹配显式彭博助记符（必须命中已登记 prefix/alias）
  const parsed = parseMnemonic(trimmed)
  if (parsed && shortcutIndex(panels).has(parsed.prefix)) {
    const mn = resolveMnemonic(trimmed, panels)
    if (mn) return { kind: 'mnemonic', mnemonic: mn }
  }

  // 其次匹配键盘精灵直达
  const jump = resolveSymbolJump(trimmed, candidates, opts.limit)
  if (jump) return { kind: 'symbol_jump', jump }

  return null
}

/** F1 功能卡（注册表自动生成）：面板概况 + 助记符 + 参数说明。 */
export interface FunctionCard {
  id: string
  title: string
  prefix: string
  aliases: string[]
  argKind: PanelShortcut['argKind']
  argHint: string
  description: string
}

export function functionIndex(panels: PanelDef[] = listPanels()): FunctionCard[] {
  return panels.flatMap((def) => {
    const s = def.shortcut
    if (!s) return []
    return [
      {
        id: def.id,
        title: def.title,
        prefix: s.prefix,
        aliases: [...(s.aliases ?? [])],
        argKind: s.argKind,
        argHint: s.argHint ?? '',
        description: s.description,
      },
    ]
  })
}
