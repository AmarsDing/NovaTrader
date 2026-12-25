/**
 * G2 F1 功能卡索引：纯数据与纯构造（无副作用，浮层与测试共用）。
 * - cardOf：F1 快照取卡——打开瞬间按聚焦面板定格（随后切面板不追踪，关闭即弃）；
 * - cardByPrefix / helpCandidates：命令面板「帮助 <助记符>」入口的取卡与候选（精确命中置顶）；
 * - parseHelpQuery / buildHelpSpecs：帮助态分流判据与行构造（组件仅余门闸，审查闭环回写）；
 * - usageOf：彭博式「prefix 参数」用法行；
 * - HOTKEY_ROWS：全局热键清单的呈现副本（与 shortcuts.ts / WorkbenchView Ctrl 表同源同步）。
 */
import { configCategories, type ConfigCategory } from '@/view/config-catalog'
import { functionIndex, type FunctionCard } from './command-grammar'

/** 按面板 id 取功能卡；面板未挂助记符（或未注册）返回 null，浮层按「无卡面板」呈现。 */
export function cardOf(
  panelId: string | undefined,
  cards: FunctionCard[] = functionIndex(),
): FunctionCard | null {
  if (!panelId) return null
  return cards.find((c) => c.id === panelId) ?? null
}

/** 按助记符取卡（命令面板「帮助 <助记符>」入口）：prefix/alias 大写归一精确命中，未知归 null。 */
export function cardByPrefix(
  token: string,
  cards: FunctionCard[] = functionIndex(),
): FunctionCard | null {
  const t = token.trim().toUpperCase()
  if (!t) return null
  return (
    cards.find((c) => c.prefix === t || c.aliases.some((alias) => alias.toUpperCase() === t)) ?? null
  )
}

/** 「帮助 <词>」候选：精确命中优先，其后按 prefix/alias/标题子串补齐（保持注册表顺序）。 */
export function helpCandidates(
  term: string,
  cards: FunctionCard[] = functionIndex(),
  limit = 5,
): FunctionCard[] {
  const t = term.trim().toUpperCase()
  if (!t) return cards.slice(0, limit)
  const exact = cardByPrefix(t, cards)
  const rest = cards.filter(
    (c) =>
      c !== exact &&
      (c.prefix.includes(t) ||
        c.title.toUpperCase().includes(t) || // 三条匹配路径统一大写归一（拉丁标题不对称潜伏告警）
        c.aliases.some((alias) => alias.toUpperCase().includes(t))),
  )
  return [...(exact ? [exact] : []), ...rest].slice(0, limit)
}

/** 「帮助」查询分流：命中「帮助[词]」语法返回词尾（空词归空串），非帮助查询归 null。命令态（`>`）由调用方门闸。 */
export function parseHelpQuery(keyword: string): string | null {
  const m = /^帮助\s*(.*)$/.exec(keyword)
  return m ? m[1].trim() : null
}

export interface HelpRowSpec {
  id: string
  label: string
  hint: string
  /** 显式带卡时的面板 id；缺省（索引行）表示开浮层定格当前面板。 */
  panelId?: string
  /** open = 行可执行（开浮层）；none = 提示行（Enter 忽略）。 */
  action: 'open' | 'none'
}

/** 帮助行动项纯构造：空词出索引行；有词精确卡置顶 + 子串候选；零命中出提示行（不杜撰）。 */
export function buildHelpSpecs(term: string, cards: FunctionCard[] = functionIndex()): HelpRowSpec[] {
  if (!term) {
    return [{ id: 'help:index', label: '功能卡索引', hint: 'F1 · 打开即定格当前面板', action: 'open' }]
  }
  const hits = helpCandidates(term, cards)
  if (hits.length) {
    return hits.map((c) => ({
      id: `help:${c.id}`,
      label: `帮助 ${c.prefix} — ${c.title}`,
      hint: `${usageOf(c)} · Enter 看功能卡`,
      panelId: c.id,
      action: 'open' as const,
    }))
  }
  return [
    { id: 'help:none', label: `帮助 ${term}`, hint: '未找到该助记符的功能卡（示例：帮助 GP / 帮助 JY）', action: 'none' },
  ]
}

/** 用法行：无参数面板直开；有参数面板拼 Bloomberg 式「prefix 参数形态」。 */
export function usageOf(card: FunctionCard): string {
  if (card.argKind === 'none') return `${card.prefix}（无参数直接开）`
  return card.argHint ? `${card.prefix} ${card.argHint}` : card.prefix
}

export interface HotkeyRow {
  keys: string
  action: string
  scope?: 'global' | 'cockpit' | 'dock' | 'desktop'
}

export interface CockpitLaneCard {
  id: 'command' | 'intel' | 'autopilot' | 'pipeline' | 'review'
  key: string
  title: string
  en: string
  description: string
  freshness: string
  panelHotkeys: string[]
}

export interface SyntaxExample {
  syntax: string
  meaning: string
}

export const COCKPIT_LANE_CARDS: readonly CockpitLaneCard[] = [
  {
    id: 'command',
    key: '1',
    title: '作战中枢',
    en: 'Command',
    description: '盘前/竞价/盘中/盘后作战主屏：三栏扫描队列、K 线主战区与右侧买/卖执行舱及归因证据。',
    freshness: '行情实时 ≤500ms · 信号 30s 降噪兜底',
    panelHotkeys: ['Alt+B 买入预填', 'Alt+S 卖出预填', 'F10 个股基本面', 'j/k 队列切换'],
  },
  {
    id: 'intel',
    key: '2',
    title: '情报与追踪',
    en: 'Intel',
    description: '涨停梯队与炸板池、龙虎榜席位生态、叙事雷达、事件因果图与公告排雷。',
    freshness: '情报 ≤3s · 龙虎榜按 T-1 交易日标注',
    panelHotkeys: ['600519 LHB 直达席位', 'Shift+M 涨停梯队', 'Ctrl+K 拼音搜票'],
  },
  {
    id: 'autopilot',
    key: '3',
    title: '自动交易与风控',
    en: 'Autopilot',
    description: 'R01–R19 风控链、极端情景剧本、条件计划准入与 20 日模拟盘准入进度。',
    freshness: '风控 10s 轮询 + WS 实时推送',
    panelHotkeys: ['Shift+R 风控链', 'Shift+K Kill Switch', 'L0–L3 顶栏档位'],
  },
  {
    id: 'pipeline',
    key: '4',
    title: '数据管线拓扑',
    en: 'Pipeline',
    description: '数据源降级链、NATS/通道状态、补采任务与本地大模型用量观测。',
    freshness: '链路 /healthz 5s 心跳 + 延迟 RTT',
    panelHotkeys: ['Ctrl+K → 重连行情通道', '配置数据源'],
  },
  {
    id: 'review',
    key: '5',
    title: '复盘与绩效',
    en: 'Review',
    description: '机构绩效总览、Brinson 归因、样本外 Walk-Forward、TCA 校准与盘中交易回放。',
    freshness: '盘后定稿 + 按账本与窗口切换',
    panelHotkeys: ['点击标的回作战中枢', 'F10 个股核验'],
  },
] as const

export function cockpitLaneOf(tab: string | undefined): CockpitLaneCard | null {
  if (!tab) return null
  return COCKPIT_LANE_CARDS.find((lane) => lane.id === tab) ?? null
}

export const SYNTAX_EXAMPLES: readonly SyntaxExample[] = [
  { syntax: 'GP 600519 / gzmt GP', meaning: '双向直达个股行情（支持代码 / 拼音 / 简称）' },
  { syntax: '600519 F10 / 贵州茅台 F10', meaning: '直接打开指定标的 F10 基本面与公告抽屉' },
  { syntax: '600519 LHB', meaning: '直达该标的龙虎榜与资金席位视图' },
  { syntax: '600519 AI', meaning: '打开随行智脑抽屉并锁定该标的研判' },
  { syntax: 'BUY 600519 100 / SELL 600519', meaning: '仅预填买/卖单并触发 M08 试算（绝不自动提交）' },
  { syntax: '帮助 GP / 设置 风控', meaning: '检索面板功能卡或直达配置中心指定分组' },
] as const

export const WINDOW_POLICY_NOTES: readonly string[] = [
  'Ctrl+Shift+N 为系统级桌面热键：窗口最小化或隐入托盘时可一键唤起主窗（若被其他软件占用则自动降级告警，不阻塞启动）。',
  '专家多屏支持 22 个只读/行情面板弹出至独立副屏；下单（trade / trade-bar）、配置（settings）、数据源凭据与运维面板禁止弹出，防止多窗状态分裂。',
  '桌面运行时自动屏蔽 F5 / Ctrl+R / Ctrl+P / Alt+←→ 破坏性浏览器默认热键，并全局禁用非输入区原生右键菜单。',
] as const

/**
 * 全局热键清单（呈现副本）：与 workspace/shortcut-registry.ts / shortcuts.ts 一一对应。
 * 裸 B / S 已彻底废除，统一收敛为单主人的 Alt+B / Alt+S 预填热键。
 */
export const HOTKEY_ROWS: readonly HotkeyRow[] = [
  { keys: 'Alt+B / Alt+S', action: '安全买入 / 卖出预填（驾驶舱聚焦执行舱 / 多屏预填交易面板，绝不自动提交）', scope: 'global' },
  { keys: 'Ctrl+K / /', action: '打开命令面板（标的拼音直达 / 双向助记符 / 面板）', scope: 'global' },
  { keys: 'Ctrl+Shift+P / Ctrl+Shift+K', action: '打开命令面板（命令态 `>`）', scope: 'global' },
  { keys: '1..5 / 1..9', action: '切到左侧第 N 个入口（专业视图是五航道，简洁视图是今日 / 交易 / 情报 / 复盘；多屏模式聚焦组内第 N 面板）', scope: 'global' },
  { keys: 'Shift+V', action: '简洁视图 / 专业视图切换（只换显示，不影响交易与风控）', scope: 'global' },
  { keys: 'F10', action: '打开当前标的 F10 基本面与公告抽屉', scope: 'global' },
  { keys: 'Shift+T', action: '模式感知打开交易执行（驾驶舱切作战中枢 / 多屏开交易面板）', scope: 'global' },
  { keys: 'Shift+K', action: '打开 Kill Switch 急停确认对话框（需二次确认）', scope: 'global' },
  { keys: 'Shift+M', action: '打开涨停梯队（驾驶舱切情报航道 / 多屏开涨停梯队面板）', scope: 'global' },
  { keys: 'Shift+R', action: '打开风控链（驾驶舱切自动风控航道 / 多屏开风控链面板）', scope: 'global' },
  { keys: 'Shift+1..4', action: '切换交易时段桌（盘前 / 竞价 / 打板 / 复盘，仅专家多屏 Dock 模式）', scope: 'dock' },
  { keys: 'Shift+5..9', action: '套用已保存的布局预设（仅专家多屏 Dock 模式）', scope: 'dock' },
  { keys: 'Ctrl+Z / Ctrl+Shift+Z / Ctrl+Y', action: '布局撤销 / 重做（含 Windows 标准 Ctrl+Y，仅专家多屏 Dock 模式）', scope: 'dock' },
  { keys: 'Ctrl+Shift+N', action: '桌面全局热键：从托盘或后台唤起 NovaTrader 主窗口', scope: 'desktop' },
  { keys: 'F1', action: '打开本功能卡与热键帮助浮层', scope: 'global' },
]

/* ---------- 「设置 <关键词>」直达（§9.3，S2 批） ----------
 * 复用 G2 帮助态三件套（parse → candidates/specs 纯构造 → palette 结果池整段接管）：
 * ConfigCenter 分组为词库单源（config-catalog 叶子模块，无环）；
 * 行动作约定：派发 window 事件 nt:open-config 并带 detail.category=分组 id，
 * ConfigCenter（overlay 挂载前暂存 / 存活面板即时）双侧接收定位，见 view/ConfigCenter.vue。 */

export interface SettingRowSpec {
  id: string
  label: string
  hint: string
  /** 显式带组时的 ConfigCenter 分组 id（nav 成员，含 config-catalog 业务分组）。 */
  categoryId?: string
  /** open = 行可执行（开配置并定位分组）；none = 提示行（Enter 忽略）。 */
  action: 'open' | 'none'
}

/** 「设置 <词>」分流判据（同 parseHelpQuery 纪律）：首词「设置」命中即接管，词尾空串=出全部分组。 */
export function parseSettingsQuery(keyword: string): string | null {
  const m = /^设置\s*(.*)$/.exec(keyword)
  return m ? m[1].trim() : null
}

/** 「设置 <词>」候选：标题/说明/字段名与提示的宽松子串命中；空词出全部；保持 catalog 原顺序。 */
export function settingsCandidates(
  term: string,
  categories: ConfigCategory[] = configCategories,
): ConfigCategory[] {
  const t = term.trim().toLowerCase()
  if (!t) return categories
  return categories.filter((cat) =>
    [cat.title, cat.note, ...cat.fields.map((f) => `${f.key} ${f.label} ${f.hint}`)]
      .join(' ')
      .toLowerCase()
      .includes(t),
  )
}

/** 设置行动项纯构造：空词=全分组索引；有词=命中组可执行；零命中出提示行（不杜撰分组）。 */
export function buildSettingsSpecs(
  term: string,
  categories: ConfigCategory[] = configCategories,
): SettingRowSpec[] {
  const hits = settingsCandidates(term, categories)
  if (hits.length) {
    return hits.map((cat) => ({
      id: `setting:${cat.id}`,
      label: `设置 ${cat.title}`,
      hint: `${cat.note} · Enter 打开并定位`,
      categoryId: cat.id,
      action: 'open' as const,
    }))
  }
  return [
    { id: 'setting:none', label: `设置 ${term}`, hint: '没有匹配的配置分组（示例：设置 数据源 / 设置 模型 / 设置 风控）', action: 'none' },
  ]
}

