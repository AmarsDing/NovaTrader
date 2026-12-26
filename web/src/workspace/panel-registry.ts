/**
 * 面板注册表：dockview 面板 id → 视图懒加载入口。
 * P3 先把 9 个既有页面注册为面板；P4 的新业务面板追加到这里即可。
 * - singleton：同一 id 只开一个实例，重复打开 = 聚焦；
 * - group：默认落位提示（默认预设用），用户拖走后以持久化布局为准；
 * - shortcut（G2）：彭博式助记符元数据，命令面板 `GP 600519` 语法与
 *   功能卡的唯一数据源。prefix/aliases 全局唯一由 registry-integrity 测试锁定。
 */
import { reactive, type Component } from 'vue'
import { SYMBOL_LINK_GROUPS, type SymbolLinkGroup } from '@/stores/symbol'
import { panelAllowed } from '@/utils/product'

const LINK_GROUPS_STORAGE_KEY = 'nt.panel.linkgroups.v1'
const VALID_LINK_GROUPS = new Set<string>(SYMBOL_LINK_GROUPS)

function loadSavedLinkGroups(): Record<string, SymbolLinkGroup> {
  try {
    const raw = localStorage.getItem(LINK_GROUPS_STORAGE_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw) as Record<string, unknown>
    if (!parsed || typeof parsed !== 'object') return {}
    const out: Record<string, SymbolLinkGroup> = {}
    for (const [k, v] of Object.entries(parsed)) {
      if (typeof v === 'string' && VALID_LINK_GROUPS.has(v)) {
        out[k] = v as SymbolLinkGroup
      }
    }
    return out
  } catch {
    return {}
  }
}

const panelLinkGroups = reactive<Record<string, SymbolLinkGroup>>(loadSavedLinkGroups())

function persistLinkGroups(): void {
  try {
    localStorage.setItem(LINK_GROUPS_STORAGE_KEY, JSON.stringify(panelLinkGroups))
  } catch {
    /* localStorage 不可用时保持内存态 */
  }
}

/** 剥离多实例后缀（例如 `market#2` → `market`），用于查定义、弹窗白名单与通知归属。 */
export function basePanelId(id: string): string {
  const idx = id.indexOf('#')
  return idx > 0 ? id.slice(0, idx) : id
}

/** 读取面板实例绑定的 4 色符号联动组（默认 `global`）。 */
export function getPanelLinkGroup(panelId: string): SymbolLinkGroup {
  return panelLinkGroups[panelId] ?? 'global'
}

/** 设置面板实例的 4 色符号联动组并持久化，同时通知工作区云同步。 */
export function setPanelLinkGroup(panelId: string, group: SymbolLinkGroup): void {
  if (!panelId || !VALID_LINK_GROUPS.has(group)) return
  if (panelLinkGroups[panelId] === group) return
  panelLinkGroups[panelId] = group
  persistLinkGroups()
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent('nt:workspace-prefs-dirty', { detail: { source: 'link-group', panelId, group } }))
  }
}

/** 导出全部面板实例的联动组映射（供云同步与布局撤销栈序列化）。 */
export function allPanelLinkGroups(): Record<string, SymbolLinkGroup> {
  return { ...panelLinkGroups }
}

/** 原子替换全部面板联动组映射（布局 Undo / Redo 恢复专用，同步写盘与通知 store，避免逐键触发脏标回环）。 */
export function replacePanelLinkGroups(map: Record<string, unknown> | null | undefined): void {
  const next: Record<string, SymbolLinkGroup> = {}
  if (map && typeof map === 'object') {
    for (const [panelId, group] of Object.entries(map)) {
      if (typeof group === 'string' && VALID_LINK_GROUPS.has(group)) {
        next[panelId] = group as SymbolLinkGroup
      }
    }
  }
  for (const key of Object.keys(panelLinkGroups)) {
    if (!(key in next)) delete panelLinkGroups[key]
  }
  for (const [panelId, group] of Object.entries(next)) {
    panelLinkGroups[panelId] = group
  }
  persistLinkGroups()
  if (typeof window !== 'undefined') {
    window.dispatchEvent(new CustomEvent('nt:link-groups-restored', { detail: { linkGroups: next } }))
  }
}

/** 从云端偏好回填联动组映射（非法值静默跳过）。 */
export function hydratePanelLinkGroups(map: Record<string, unknown> | null | undefined): void {
  if (!map || typeof map !== 'object') return
  let changed = false
  for (const [panelId, group] of Object.entries(map)) {
    if (typeof group === 'string' && VALID_LINK_GROUPS.has(group) && panelLinkGroups[panelId] !== group) {
      panelLinkGroups[panelId] = group as SymbolLinkGroup
      changed = true
    }
  }
  if (changed) persistLinkGroups()
}

export type PanelCadence = 'realtime' | 'intraday' | 'periodic' | 'eod' | 'on-demand'

export interface PanelProvenance {
  /** 数据主要来源说明（如通达信快照 / 风控引擎 / 策略引擎 / 大模型等）。 */
  source: string
  /** 更新节奏档位。 */
  cadence: PanelCadence
  /** 典型轮询或推送节拍毫秒（纯推送或按需触发为 null）。 */
  cadenceMs?: number | null
}

export interface PanelShortcut {
  /** 助记符前缀（大写 2–4 位字母/数字），命令面板首段精确匹配。 */
  prefix: string
  /** 兼容别名（彭博/A 股惯用别名，与 prefix 一起全局唯一）。 */
  aliases?: string[]
  /** 参数形态：ticker=6 位代码；side=买/卖；none=无参数。 */
  argKind: 'ticker' | 'side' | 'none'
  /** 参数示例（占位符/提示文案用）。 */
  argHint?: string
  /** 功能卡描述：这个面板显示什么、什么时候用（F1 卡片正文）。 */
  description: string
}

export interface PanelDef {
  id: string
  title: string
  /** 图标字（等宽渲染的短标记，P6 换 NtIcon 内联 SVG）。 */
  icon: string
  loader: () => Promise<{ default: Component }>
  group: 'center' | 'left' | 'right' | 'bottom'
  singleton: boolean
  /** 是否承载证券标的联动（true 显示 FDC3 4 色通道选择器；非标的运维/配置/复盘面板隐藏）。 */
  symbolLinked?: boolean
  /** 数据来源与刷新节奏元数据（供功能卡与面板信息提示统一消费）。 */
  provenance?: PanelProvenance
  /**
   * U10 核心面板标记：默认屏（desks.DEFAULT_LAYOUT）成员置 true。
   * 本批只落元数据；defaultHidden 等消费点后置，registry-integrity
   * 以「core 集合 === DEFAULT_LAYOUT ids 集合」「数量恒定」双断言锁死。
   */
  core?: boolean
  shortcut?: PanelShortcut
}

/** 判定面板是否支持 FDC3 符号联动组（隐藏非标的运维/配置/管理面板的联动圆点）。 */
export function isSymbolLinkedPanel(id: string): boolean {
  return getPanel(id)?.symbolLinked === true
}

/** 允许弹出成独立窗口的面板（order-ticket 类写入面板禁弹，见 M12 P5）。 */
export const POPOUT_ALLOWED = new Set([
  'overview',
  'signals',
  'market',
  'market-board',
  'screener',
  'intel',
  'backtest',
  'limit-ladder',
  'intraday-alerts',
  'quote-sidebar',
  'morning-briefing',
  'emotion-review',
  'brain-monitor',
  'watchlist',
  'pool-manager',
  'risk-chain',
  'risk-report',
  'evolution',
  'notify-center',
  'kb-search',
  'datasource-health',
  'audit-trail',
])

export function canPopout(id: string): boolean {
  return POPOUT_ALLOWED.has(basePanelId(id))
}

const defs: PanelDef[] = [
  {
    id: 'overview',
    title: '决策台',
    icon: '策',
    loader: () => import('@/view/OverviewView.vue'),
    group: 'center',
    singleton: true,
    core: true,
    provenance: { source: '全链路聚合（行情/信号/账户/风控）', cadence: 'intraday', cadenceMs: 30000 },
    shortcut: {
      prefix: 'JT',
      argKind: 'none',
      description: '一日作战总览：盘前/盘中/盘后脉冲、缺口提示与各模块快捷入口。',
    },
  },
  {
    id: 'signals',
    title: '信号',
    icon: '信',
    loader: () => import('@/view/SignalView.vue'),
    group: 'right',
    singleton: true,
    symbolLinked: true,
    core: true,
    provenance: { source: '策略与大模型四维评分引擎（WS signal + 30s 兜底）', cadence: 'realtime', cadenceMs: 2000 },
    shortcut: {
      prefix: 'XG',
      argKind: 'none',
      description: '大模型四维评分产出的标准化交易信号（入场/止损/止盈）与状态流转。',
    },
  },
  {
    id: 'market',
    title: '行情',
    icon: '情',
    loader: () => import('@/view/MarketView.vue'),
    group: 'center',
    singleton: false,
    symbolLinked: true,
    core: true,
    provenance: { source: '通达信 / DataHub K 线与定向 WS market 推送', cadence: 'realtime', cadenceMs: null },
    shortcut: {
      prefix: 'GP',
      aliases: ['HQ'],
      argKind: 'ticker',
      argHint: '600519',
      description: '个股 K 线与盘口行情：GP 600519 直接开图；行情源通达信。',
    },
  },
  {
    id: 'trade',
    title: '交易',
    icon: '易',
    loader: () => import('@/view/TradeView.vue'),
    group: 'bottom',
    singleton: true,
    symbolLinked: true,
    provenance: { source: '交易账本与实时 TCA 引擎（WS position + 10s 轮询）', cadence: 'realtime', cadenceMs: 10000 },
    shortcut: {
      prefix: 'JY',
      aliases: ['PORT'],
      argKind: 'side',
      argHint: 'buy|sell',
      description: '下单与持仓：JY buy / PORT 预填买单、JY sell 预填卖单（与 Alt+B/Alt+S 热键同源）。',
    },
  },
  {
    id: 'trade-bar',
    title: '下单条',
    icon: '下',
    loader: () => import('@/panels/trade/trade-bar.panel.vue'),
    group: 'bottom',
    singleton: true,
    symbolLinked: true,
    core: true,
    provenance: { source: '交易账本与 M08 试算引擎（10s 账本同步）', cadence: 'realtime', cadenceMs: 10000 },
    shortcut: {
      prefix: 'XD',
      argKind: 'side',
      argHint: 'buy|sell',
      description: '底条恒随的轻量下单：试算 → 提交两段拦截，当前委托/持仓一屏看；全量订单中心走 JY。',
    },
  },
  {
    id: 'intel',
    title: '情报',
    icon: '报',
    loader: () => import('@/view/IntelView.vue'),
    group: 'right',
    singleton: false,
    symbolLinked: true,
    provenance: { source: '公告 / 财联社 / 叙事事件引擎（30s 静默轮询）', cadence: 'intraday', cadenceMs: 30000 },
    shortcut: {
      prefix: 'QB',
      aliases: ['NEWS'],
      argKind: 'ticker',
      argHint: '600519',
      description: '个股消息面聚合：公告、新闻与情绪线索，QB / NEWS 600519 直达个股。',
    },
  },
  {
    id: 'backtest',
    title: '回测',
    icon: '测',
    loader: () => import('@/view/BacktestView.vue'),
    group: 'center',
    singleton: true,
    provenance: { source: '回测撮合与历史归因引擎', cadence: 'on-demand', cadenceMs: null },
    shortcut: {
      prefix: 'HC',
      argKind: 'none',
      description: '策略回测：历史区间绩效、交易明细与参数对比。',
    },
  },
  {
    id: 'ops',
    title: '运维',
    icon: '维',
    loader: () => import('@/view/OpsView.vue'),
    group: 'bottom',
    singleton: true,
    provenance: { source: '平台就绪门与服务健康探针', cadence: 'periodic', cadenceMs: 15000 },
    shortcut: {
      prefix: 'YW',
      argKind: 'none',
      description: '平台运维：任务、消费者积压与链路健康观测。',
    },
  },
  {
    id: 'settings',
    title: '配置',
    icon: '设',
    loader: () => import('@/view/SettingsView.vue'),
    group: 'right',
    singleton: true,
    provenance: { source: '本地外观偏好与服务端版本化配置', cadence: 'on-demand', cadenceMs: null },
    shortcut: {
      prefix: 'PZ',
      argKind: 'none',
      description: '应用与外观配置入口（主题、密度、色觉等）。',
    },
  },
  {
    id: 'limit-ladder',
    title: '涨停梯队',
    icon: '停',
    loader: () => import('@/panels/market/limit-ladder.panel.vue'),
    group: 'right',
    singleton: true,
    symbolLinked: true,
    provenance: { source: '涨跌停生态与情绪路径引擎（15s 节流同步）', cadence: 'intraday', cadenceMs: 15000 },
    shortcut: {
      prefix: 'DB',
      aliases: ['LHB'],
      argKind: 'none',
      description: '连板高度、梯队结构与开板率，打板情绪一屏看全（别名 LHB）。',
    },
  },
  {
    // TSP 看板信息架构的 NT 重述（docs/NovaTrader/plan/2026-11-08-market-board-implementation-plan.md）。
    // prefix 原计划 KB，与 kb-search 冲突改 MB；非 core（默认屏四件不动）。
    id: 'market-board',
    title: '市场看板',
    icon: '板',
    loader: () => import('@/panels/market/market-board.panel.vue'),
    group: 'center',
    singleton: true,
    symbolLinked: true,
    provenance: { source: '指数/情绪/广度/梯队/板块/异动分档拉取（15s/30s/60s）', cadence: 'intraday', cadenceMs: 15000 },
    shortcut: {
      prefix: 'MB',
      argKind: 'none',
      description: '市场全局看板：指数 / 情绪 / 广度 / 梯队 / 板块 / 异动九卡一屏总览。',
    },
  },
  {
    id: 'screener',
    title: '量化选股',
    icon: '筛',
    loader: () => import('@/panels/market/screener.panel.vue'),
    group: 'center',
    singleton: false,
    symbolLinked: true,
    provenance: { source: '多源量化扫描（板块角色/竞价/涨停/信号/Kronos + 定向 WS）', cadence: 'realtime', cadenceMs: 20000 },
    shortcut: {
      prefix: 'SC',
      aliases: ['SX', 'SCAN'],
      argKind: 'none',
      description: '实时多列量化选股扫描器：策略预设、多因子区间筛选、Veto 闸门与 4 色联动组（别名 SCAN）。',
    },
  },
  {
    id: 'intraday-alerts',
    title: '异动流',
    icon: '异',
    loader: () => import('@/panels/market/intraday-alerts.panel.vue'),
    group: 'right',
    singleton: true,
    symbolLinked: true,
    provenance: { source: '盘中急拉/封板/炸板 WS alert/move 实时流', cadence: 'realtime', cadenceMs: null },
    shortcut: {
      prefix: 'YD',
      argKind: 'none',
      description: '急拉（3min ≥1.5%）/ 封板 / 开板实时流，支持幅度筛选与候选池聚焦。',
    },
  },
  {
    id: 'quote-sidebar',
    title: '行情侧栏',
    icon: '券',
    loader: () => import('@/panels/market/quote-sidebar.panel.vue'),
    group: 'right',
    singleton: false,
    symbolLinked: true,
    provenance: { source: '通达信定向 WS compactDepth 五档 + 筹码/席位快照', cadence: 'realtime', cadenceMs: null },
    shortcut: {
      prefix: 'QL',
      aliases: ['DES'],
      argKind: 'ticker',
      argHint: '600519',
      description: '单券快照侧栏：报价/五档/概况恒随当前证券，QL / DES 600519 直达。',
    },
  },
  {
    id: 'morning-briefing',
    title: '晨报',
    icon: '晨',
    loader: () => import('@/panels/brain/morning-briefing.panel.vue'),
    group: 'center',
    singleton: true,
    provenance: { source: '盘前大模型简报与三档数字核对引擎', cadence: 'eod', cadenceMs: null },
    shortcut: {
      prefix: 'CB',
      argKind: 'none',
      description: '隔夜外围、要闻摘要与今日观察清单。',
    },
  },
  {
    id: 'emotion-review',
    title: '情绪复盘',
    icon: '复',
    loader: () => import('@/panels/brain/emotion-review.panel.vue'),
    group: 'center',
    singleton: true,
    provenance: { source: '15:35 收盘情绪定稿 / 明日验证 / 分段 AI 复盘', cadence: 'eod', cadenceMs: null },
    shortcut: {
      prefix: 'ER',
      argKind: 'none',
      description: '收盘定稿读数 / 明日验证对账 / 程序版八格复盘。',
    },
  },
  {
    id: 'brain-monitor',
    title: '模型链路',
    icon: '脑',
    loader: () => import('@/panels/brain/brain-monitor.panel.vue'),
    group: 'center',
    singleton: true,
    provenance: { source: 'Brain 分层统计（10s 看门狗）与 WS brain 推理流', cadence: 'periodic', cadenceMs: 10000 },
    shortcut: {
      prefix: 'BR',
      argKind: 'none',
      description: '各 agent 调用链、延迟与失败观测。',
    },
  },
  {
    id: 'watchlist',
    title: '自选扫描',
    icon: '选',
    loader: () => import('@/panels/market/watchlist.panel.vue'),
    group: 'right',
    singleton: true,
    symbolLinked: true,
    provenance: { source: '候选池 10m 租约 / 实时报价 / 策略扫描与批量智脑分析', cadence: 'on-demand', cadenceMs: null },
    shortcut: {
      prefix: 'HY',
      argKind: 'none',
      description: '自选池内的实时报价、策略信号与异动筛选。',
    },
  },
  {
    id: 'pool-manager',
    title: '股池黑名单',
    icon: '池',
    loader: () => import('@/panels/strategy/pool-manager.panel.vue'),
    group: 'center',
    singleton: true,
    provenance: { source: '策略候选股池与风控黑名单注册表', cadence: 'on-demand', cadenceMs: null },
    shortcut: {
      prefix: 'GC',
      argKind: 'none',
      description: '股池白名单休整、黑名单禁买。',
    },
  },
  {
    id: 'risk-chain',
    title: '风控链',
    icon: '控',
    loader: () => import('@/panels/risk/risk-chain.panel.vue'),
    group: 'center',
    singleton: true,
    provenance: { source: 'M08 R01–R19 规则引擎、限额用量与实时拒绝明细', cadence: 'periodic', cadenceMs: 10000 },
    shortcut: {
      prefix: 'FK',
      aliases: ['RISK'],
      argKind: 'none',
      description: 'R01–R19 规则逐条状态、限额用量与订单预检（别名 RISK）。',
    },
  },
  {
    id: 'risk-report',
    title: '风控日报',
    icon: '风',
    loader: () => import('@/panels/risk/risk-report.panel.vue'),
    group: 'right',
    singleton: true,
    provenance: { source: 'M08 日度风控聚合与 7 日拒绝趋势', cadence: 'eod', cadenceMs: null },
    shortcut: {
      prefix: 'FR',
      argKind: 'none',
      description: '日度风控事件与处置回顾。',
    },
  },
  {
    id: 'alert-rules',
    title: '告警规则',
    icon: '警',
    loader: () => import('@/panels/risk/alert-rules.panel.vue'),
    group: 'right',
    singleton: true,
    provenance: { source: 'M08 AlertCenter 2s 盯盘引擎（15s 列表同步）', cadence: 'periodic', cadenceMs: 15000 },
    shortcut: {
      prefix: 'GJ',
      aliases: ['ALERT'],
      argKind: 'none',
      description: '价格三态（上破/下破/穿越）的列表、新建编辑与布防重置，附分级静默窗口（别名 ALERT）。',
    },
  },
  {
    id: 'evolution',
    title: '影子进化',
    icon: '化',
    loader: () => import('@/panels/strategy/evolution.panel.vue'),
    group: 'center',
    singleton: true,
    provenance: { source: '影子后验 / Live Arena / 自省与 20 日准入检查', cadence: 'eod', cadenceMs: null },
    shortcut: {
      prefix: 'YJ',
      argKind: 'none',
      description: '策略影子运行的对照与晋级检查。',
    },
  },
  {
    id: 'notify-center',
    title: '通知中心',
    icon: '铃',
    loader: () => import('@/panels/notify/notify-center.panel.vue'),
    group: 'right',
    singleton: true,
    provenance: { source: 'M10 通知历史与 WS alert 实时漏斗', cadence: 'realtime', cadenceMs: null },
    shortcut: {
      prefix: 'TZ',
      argKind: 'none',
      description: '告警与系统消息的历史列表。',
    },
  },
  {
    id: 'kb-search',
    title: '知识库',
    icon: '库',
    loader: () => import('@/panels/kb/kb-search.panel.vue'),
    group: 'center',
    singleton: true,
    provenance: { source: 'M04 文档/案例混合检索库', cadence: 'on-demand', cadenceMs: null },
    shortcut: {
      prefix: 'KB',
      argKind: 'none',
      description: '文档检索与相似案例回放。',
    },
  },
  {
    id: 'datasource-health',
    title: '数据源',
    icon: '源',
    loader: () => import('@/panels/datahub/datasource-health.panel.vue'),
    group: 'right',
    singleton: true,
    provenance: { source: 'DataHub 源健康与延迟探针', cadence: 'periodic', cadenceMs: 15000 },
    shortcut: {
      prefix: 'DY',
      argKind: 'none',
      description: '通达信 / Tushare / AkShare 等数据源接入状态。',
    },
  },
  {
    // 含 /api/config 凭证写面（token 只写不读），与 settings 同级按禁弹处理——不加入 POPOUT_ALLOWED。
    id: 'datasource-center',
    title: '数据源中心',
    icon: '中',
    loader: () => import('@/panels/datahub/datasource-center.panel.vue'),
    group: 'center',
    singleton: true,
    provenance: { source: 'DataHub 源墙、降级链与凭证管理', cadence: 'on-demand', cadenceMs: null },
    shortcut: {
      prefix: 'ZY',
      argKind: 'none',
      description: '源墙（域徽章/费用档/凭证）、域降级链排序与健康总览。',
    },
  },
  {
    id: 'audit-trail',
    title: '审计日志',
    icon: '审',
    loader: () => import('@/panels/admin/audit-trail.panel.vue'),
    group: 'bottom',
    singleton: true,
    provenance: { source: '不可篡改操作与风控留痕流水', cadence: 'on-demand', cadenceMs: null },
    shortcut: {
      prefix: 'SJ',
      argKind: 'none',
      description: '操作与系统事件留痕。',
    },
  },
]

const byId = new Map(defs.map((d) => [d.id, d]))

export function listPanels(): PanelDef[] {
  return defs.filter((d) => panelAllowed(d.id))
}

export function getPanel(id: string): PanelDef | undefined {
  const def = byId.get(id) ?? byId.get(basePanelId(id))
  return def && panelAllowed(def.id) ? def : undefined
}
