/**
 * 全站状态册（方案 §7.1）：状态文案 + tone 的唯一出处，面板禁自封文案。
 *
 * 两族入口：
 * - linkStatus(key)：链路五态（live/ok/stale/down/off），枚举对齐 NtStatusDot 的 DotStatus；
 * - statusOf(key)：业务状态册，dot 键 = '分组.状态'（如 'alert.armed'）。
 *
 * 纪律：
 * - 新增状态必须先入册再使用，文案一字锁定（status-map.test.ts 逐条断言，改文案即改测试并经评审）；
 * - tone 与 NtBadge 的 BadgeTone 同枚举，别再造 tone 词表；
 * - 批次索引：首批 20 键 →…→ 第十四批 notify.kind 18 键 → 第十五批 W1-T3 治理与行情完整词表
 *   （autopilot L0–L3、playbook PB1–PB6、lifecycle 生命周期、plan 条件单、auth/quote/board 补全）。
 */
import type { BadgeTone } from './NtBadge.vue'
import type { DotStatus } from './NtStatusDot.vue'

/** 册 tone 与 NtBadge 对齐，是唯一合法 tone 集合。 */
export type StatusTone = BadgeTone

export interface StatusEntry {
  /** 锁定文案（一字不差，测试锁死）。 */
  readonly text: string
  readonly tone: StatusTone
}

/**
 * 链路五态（§7.1 文案锁定）：「在线」仅指链路/心跳证据；「行情已过期」用 stale，
 * 不得混写「系统正常」。off「关闭」在 NtStatusDot 以 --nt-text-3 呈现，册内以 neutral 记。
 */
export const LINK_STATUS: Readonly<Record<DotStatus, StatusEntry>> = Object.freeze({
  live: { text: '在线', tone: 'success' },
  ok: { text: '正常', tone: 'success' },
  stale: { text: '陈旧', tone: 'warn' },
  down: { text: '中断', tone: 'danger' },
  off: { text: '关闭', tone: 'neutral' },
} satisfies Record<DotStatus, StatusEntry>)

/** 业务状态册（全册只读，入册才可引用）。 */
export const STATUS_MAP = Object.freeze({
  'alert.armed': { text: '布防中', tone: 'accent' },
  'alert.triggered': { text: '已触发', tone: 'warn' },
  'alert.released': { text: '已解除', tone: 'neutral' },
  'degraded.partial': { text: '部分降级', tone: 'warn' },
  'degraded.model': { text: '模型降级', tone: 'danger' },
  'degraded.data': { text: '数据缺失', tone: 'warn' },
  'degraded.retrieval': { text: '检索降级', tone: 'warn' },
  'auth.unauthorized': { text: '未授权', tone: 'danger' },
  'auth.sim': { text: '模拟SIM', tone: 'accent' },
  'auth.live': { text: '实盘LIVE·授权', tone: 'success' },
  'replay.active': { text: '回看', tone: 'accent' },
  'kb.pending': { text: '待补', tone: 'warn' },
  'kb.ingested': { text: '已入库', tone: 'accent' },
  'evolution.approved': { text: '已批准', tone: 'success' },
  'evolution.rejected': { text: '已拒绝', tone: 'danger' },
  'evolution.pending': { text: '待审', tone: 'warn' },
  'audit.success': { text: '成功', tone: 'success' },
  'audit.failure': { text: '失败', tone: 'danger' },
  'security.suspended': { text: '停牌', tone: 'neutral' },
  'security.st': { text: 'ST', tone: 'warn' },
  // —— 第二批（§7.1 散值入册，36 键）——
  // risk 风控域
  'risk.killswitch': { text: '已触发', tone: 'danger' },
  'risk.breaker': { text: '行情熔断', tone: 'warn' },
  'risk.precheck.pass': { text: '预检通过', tone: 'success' },
  'risk.precheck.blocked': { text: '预检拦截', tone: 'danger' },
  'risk.active': { text: '生效中', tone: 'danger' },
  'risk.standby': { text: '未触发', tone: 'neutral' },
  'risk.unverified': { text: '状态待核对', tone: 'warn' },
  'risk.unverified_active': { text: '待核对·上次已触发', tone: 'warn' },
  // evolution 策略演化域
  'evolution.admitted': { text: '已达准入', tone: 'success' },
  // doc 文档生命周期域
  'doc.active': { text: '有效', tone: 'success' },
  'doc.superseded': { text: '被替换', tone: 'warn' },
  'doc.expired': { text: '已过期', tone: 'warn' },
  'doc.deleted': { text: '已删除', tone: 'danger' },
  // quality 数据质量域
  'quality.high': { text: '高', tone: 'warn' },
  'quality.medium': { text: '中', tone: 'neutral' },
  'quality.low': { text: '低', tone: 'neutral' },
  // quote 行情域
  'quote.suspended': { text: '停牌', tone: 'danger' },
  'quote.nolimit': { text: '无涨跌幅', tone: 'accent' },
  'quote.stale': { text: '已过期', tone: 'warn' },
  // signal 交易信号域
  'signal.pending': { text: '待审核', tone: 'warn' },
  'signal.risk_checking': { text: '风控审核', tone: 'warn' },
  'signal.approved': { text: '已通过', tone: 'success' },
  'signal.rejected': { text: '已拦截', tone: 'danger' },
  'signal.executing': { text: '执行中', tone: 'accent' },
  'signal.done': { text: '已有成交', tone: 'success' },
  'signal.closed': { text: '已平仓', tone: 'neutral' },
  'signal.expired': { text: '已过期', tone: 'warn' },
  'signal.cancelled': { text: '已取消', tone: 'neutral' },
  // order 订单域
  'order.pending': { text: '待报', tone: 'neutral' },
  'order.submitted': { text: '已报', tone: 'accent' },
  'order.pending_confirm': { text: '待人工确认', tone: 'warn' },
  'order.partial': { text: '部成', tone: 'warn' },
  'order.filled': { text: '已成', tone: 'success' },
  'order.cancelled': { text: '已撤', tone: 'neutral' },
  'order.rejected': { text: '已拒绝', tone: 'danger' },
  'order.expired': { text: '已过期', tone: 'warn' },
  // —— 第三批（board 板块标识域，主板不入册不打标）——
  'board.cyb': { text: '创业板', tone: 'accent' },
  'board.kcb': { text: '科创板', tone: 'accent' },
  'board.bj': { text: '北交所', tone: 'warn' },
  // —— 第四批（ops 运维域，1 键）——
  'ops.unknown': { text: '未知', tone: 'neutral' },
  // —— 第五批（brain 晨报域，1 键）——
  'brain.scrub.magnitude': { text: '量级畸变', tone: 'danger' },
  // —— 第六批（B2 词汇表治理：ai 域 2 键 + monitor 巡检域 3 键）——
  'ai.segments': { text: 'AI 分段复盘', tone: 'ai' },
  'ai.weekly': { text: 'AI 周报', tone: 'ai' },
  'monitor.idle': { text: '空闲', tone: 'neutral' },
  'monitor.gap': { text: '未返回', tone: 'warn' },
  'monitor.attention': { text: '要注意', tone: 'warn' },
  // —— 第七批（move 盘中异动域 3 键）——
  'move.surge': { text: '急拉', tone: 'warn' },
  'move.limit_up': { text: '封板', tone: 'up' },
  'move.break': { text: '开板', tone: 'neutral' },
  // —— 第八批（missing 缺位徽注域 5 键）——
  'missing.data': { text: '没取到', tone: 'neutral' },
  'missing.source': { text: '源未连接', tone: 'warn' },
  'missing.unverified': { text: '未验证', tone: 'neutral' },
  'missing.undeclared': { text: '未声明', tone: 'neutral' },
  'missing.insufficient': { text: '样本不足', tone: 'warn' },
  // —— 第九批（verify 判据通过域 1 键）——
  'verify.pass': { text: '已验证', tone: 'success' },
  // —— 第十批（depth 盘口域 1 键）——
  'depth.synth': { text: '合成·待数据', tone: 'warn' },
  // —— 第十一批（audit 角色域 4 键）——
  'role.owner': { text: '属主', tone: 'accent' },
  'role.viewer': { text: '查看', tone: 'neutral' },
  'role.operator': { text: '操作员', tone: 'neutral' },
  'role.unknown': { text: '未知', tone: 'neutral' },
  // —— 第十二批（datasource 源目录域 14 键）——
  'ds.fee.free': { text: '免费', tone: 'neutral' },
  'ds.fee.freemium': { text: '免费+', tone: 'warn' },
  'ds.fee.paid': { text: '付费', tone: 'neutral' },
  'ds.req.token': { text: '需 token', tone: 'warn' },
  'ds.req.key': { text: '需密钥', tone: 'warn' },
  'ds.req.sidecar': { text: '需边车', tone: 'warn' },
  'ds.req.none': { text: '免凭证', tone: 'neutral' },
  'ds.src.official': { text: '官方', tone: 'accent' },
  'ds.src.unregistered': { text: '未启用', tone: 'neutral' },
  'ds.override.active': { text: '运行态覆盖生效', tone: 'accent' },
  'ds.override.default': { text: 'yaml 默认', tone: 'neutral' },
  'ds.cred.set': { text: '已设置', tone: 'success' },
  'ds.cred.unset': { text: '未设置', tone: 'neutral' },
  'ds.undeclared': { text: '—', tone: 'neutral' },
  // —— 第十三批（notify 通知域 1 键）——
  'notify.silenced': { text: '静默', tone: 'neutral' },
  // —— 第十四批（notify.kind 通知类别域 18 键）——
  'notify.kind.signal': { text: '信号', tone: 'accent' },
  'notify.kind.risk': { text: '风控', tone: 'warn' },
  'notify.kind.fill': { text: '成交', tone: 'success' },
  'notify.kind.briefing': { text: '晨报', tone: 'ai' },
  'notify.kind.review': { text: '复盘', tone: 'ai' },
  'notify.kind.intel': { text: '情报', tone: 'neutral' },
  'notify.kind.market': { text: '行情', tone: 'neutral' },
  'notify.kind.killswitch': { text: '急停', tone: 'danger' },
  'notify.kind.breaker': { text: '熔断', tone: 'warn' },
  'notify.kind.reject_rate': { text: '拒单飙升', tone: 'warn' },
  'notify.kind.order_unknown': { text: '订单未知', tone: 'warn' },
  'notify.kind.alert-rule': { text: '规则命中', tone: 'warn' },
  'notify.kind.surge': { text: '急拉', tone: 'warn' },
  'notify.kind.limit_up': { text: '封板', tone: 'up' },
  'notify.kind.break': { text: '开板', tone: 'neutral' },
  'notify.kind.drawdown': { text: '回撤', tone: 'warn' },
  'notify.kind.scan_zero_hit': { text: '零命中', tone: 'warn' },
  'notify.kind.alert': { text: '告警', tone: 'neutral' },
  // —— 第十五批（W1-T3 完整中文状态词表：Autopilot L0–L3、Playbooks PB1–PB6、Lifecycle、Conditional Plans、Auth/Quote/Board 补全）——
  // autopilot 自主协同档位域
  'autopilot.l0': { text: 'L0 急停锁定', tone: 'danger' },
  'autopilot.l1': { text: 'L1 人工确认', tone: 'neutral' },
  'autopilot.l2': { text: 'L2 半自动协同', tone: 'accent' },
  'autopilot.l3': { text: 'L3 托管执行', tone: 'warn' },
  'autopilot.halted': { text: '暂停新开', tone: 'warn' },
  // playbook 极端情景剧本域（PB1–PB6）
  'playbook.pb1': { text: 'PB1 指数熔断降仓', tone: 'danger' },
  'playbook.pb2': { text: 'PB2 连续回撤收缩', tone: 'warn' },
  'playbook.pb3': { text: 'PB3 高位退潮防守', tone: 'warn' },
  'playbook.pb4': { text: 'PB4 流动性枯竭限开', tone: 'warn' },
  'playbook.pb5': { text: 'PB5 跨资产冲击减仓', tone: 'danger' },
  'playbook.pb6': { text: 'PB6 严重异动标的锁', tone: 'danger' },
  'playbook.idle': { text: '待命中', tone: 'neutral' },
  'playbook.triggered': { text: '已触发', tone: 'danger' },
  // lifecycle 策略生命周期域
  'lifecycle.draft': { text: '草稿', tone: 'neutral' },
  'lifecycle.shadow': { text: '影子观察', tone: 'neutral' },
  'lifecycle.sim': { text: '模拟运行', tone: 'accent' },
  'lifecycle.paper': { text: '模拟准入', tone: 'accent' },
  'lifecycle.admitted': { text: '已准入', tone: 'success' },
  'lifecycle.live': { text: '实盘运行', tone: 'success' },
  'lifecycle.paused': { text: '已暂停', tone: 'warn' },
  'lifecycle.degraded': { text: '降级观察', tone: 'warn' },
  'lifecycle.retired': { text: '已退役', tone: 'neutral' },
  // plan 条件单计划域
  'plan.draft': { text: '草稿', tone: 'neutral' },
  'plan.pending_auth': { text: '待授权', tone: 'warn' },
  'plan.armed': { text: '已布防', tone: 'accent' },
  'plan.active': { text: '监听中', tone: 'accent' },
  'plan.triggered': { text: '已触发', tone: 'success' },
  'plan.paused': { text: '已暂停', tone: 'neutral' },
  'plan.expired': { text: '已过期', tone: 'warn' },
  'plan.cancelled': { text: '已撤销', tone: 'neutral' },
  'plan.failed': { text: '执行失败', tone: 'danger' },
  // auth / quote / board 补充键（不破坏既有键；主板仍不入册）
  'auth.live_blocked': { text: '实盘LIVE·未准入', tone: 'warn' },
  'auth.readonly': { text: '只读模式', tone: 'neutral' },
  'quote.live': { text: '实时', tone: 'success' },
  'quote.auction': { text: '集合竞价', tone: 'accent' },
  'quote.closed': { text: '已收盘', tone: 'neutral' },
  'quote.limit_up': { text: '涨停', tone: 'up' },
  'quote.limit_down': { text: '跌停', tone: 'down' },
  'board.st': { text: 'ST 风险警示', tone: 'warn' },
  'board.ipo': { text: '新股无限制', tone: 'accent' },
} as const satisfies Record<string, StatusEntry>)

export type StatusKey = keyof typeof STATUS_MAP

/** 查业务状态册：键不在册内直接编译期报错，不给运行时兜底（防自封文案回流）。 */
export function statusOf(key: StatusKey): StatusEntry {
  return STATUS_MAP[key]
}

/** 查链路五态：枚举来自 NtStatusDot，面板直接传现有 status 值。 */
export function linkStatus(key: DotStatus): StatusEntry {
  return LINK_STATUS[key]
}

/** 质量严重度章（quality.* 三键）：册外值返回 null，调用处原样回显（不自封文案）。 */
export function severityEntry(v: string | null | undefined): StatusEntry | null {
  if (v === 'high') return statusOf('quality.high')
  if (v === 'medium') return statusOf('quality.medium')
  if (v === 'low') return statusOf('quality.low')
  return null
}

/**
 * 通知类别章（notify.kind.* 十八键）：
 * 册外/空值返回 null，调用处原样回显裸 kind（不自封文案）。
 */
export function notifyKindEntry(kind: string | null | undefined): StatusEntry | null {
  if (!kind) return null
  const key = `notify.kind.${kind}`
  return Object.prototype.hasOwnProperty.call(STATUS_MAP, key) ? STATUS_MAP[key as StatusKey] : null
}

function lookupPrefixed(prefix: string, raw: string | null | undefined): StatusEntry | null {
  if (!raw) return null
  const norm = raw.trim().toLowerCase().replace(/[\s-]+/g, '_')
  const key = `${prefix}.${norm}`
  return Object.prototype.hasOwnProperty.call(STATUS_MAP, key) ? STATUS_MAP[key as StatusKey] : null
}

/** Autopilot 档位状态查询（L0–L3 / halted）。 */
export function autopilotStatusEntry(level: string | null | undefined): StatusEntry | null {
  return lookupPrefixed('autopilot', level)
}

/** 极端情景剧本状态查询（PB1–PB6 / idle / triggered）。 */
export function playbookStatusEntry(code: string | null | undefined): StatusEntry | null {
  return lookupPrefixed('playbook', code)
}

/** 策略生命周期状态查询。 */
export function lifecycleStatusEntry(stage: string | null | undefined): StatusEntry | null {
  return lookupPrefixed('lifecycle', stage)
}

/** 条件单计划状态查询。 */
export function planStatusEntry(state: string | null | undefined): StatusEntry | null {
  return lookupPrefixed('plan', state)
}
