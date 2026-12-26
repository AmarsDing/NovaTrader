import { request, type RequestOptions } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'
import type { AccountSnapshot, Fill, Order as BaseOrder, OrderDraft, Position } from './types/trade'

export interface TradeRequestOptions {
  signal?: AbortSignal
  timeoutMs?: number
}

function mergeOpts(base?: RequestOptions, opts?: TradeRequestOptions): RequestOptions | undefined {
  const hasSignal = opts?.signal !== undefined
  const hasTimeout = opts?.timeoutMs !== undefined
  if (!hasSignal && !hasTimeout) return base
  return {
    ...(base ?? {}),
    ...(hasSignal ? { signal: opts!.signal } : {}),
    ...(hasTimeout ? { timeoutMs: opts!.timeoutMs } : {}),
  }
}

function callReq<T = unknown>(path: string, base?: RequestOptions, opts?: TradeRequestOptions): Promise<T> {
  const merged = mergeOpts(base, opts)
  return merged ? request<T>(path, merged) : request<T>(path)
}

export {
  cancelAlgoOrder,
  fetchLiveTca,
  listAlgoOrders,
  planAlgoOrder,
  submitAlgoOrder,
  type AlgoChildSlice,
  type AlgoOrderRequest,
  type AlgoParentOrder,
  type AlgoPlanPreview,
  type AlgoQuoteInput,
  type AlgoStatus,
  type AlgoType,
  type LiveTcaOrder,
  type LiveTcaSummary,
} from './deep'

export interface Order extends BaseOrder {
  priceType?: string
  algo?: string
  parentOrderId?: string
}

export type { AccountSnapshot, Fill, OrderDraft, Position }

export async function getAccount(account: string, opts?: TradeRequestOptions): Promise<AccountSnapshot> {
  const raw = await callReq('/api/trade/account', { query: { account } }, opts)
  return {
    account: pick<string>(raw, 'account') || account,
    cash: num(pick(raw, 'cash')),
    equity: num(pick(raw, 'equity')),
    realized: num(pick(raw, 'realizedPnl', 'realized_pnl')),
    unrealized: num(pick(raw, 'unrealizedPnl', 'unrealized_pnl')),
    dayPnl: num(pick(raw, 'dayPnl', 'day_pnl')),
    paperDays: num(pick(raw, 'paperDays', 'paper_days')),
    openHalted: !!pick(raw, 'openHalted', 'open_halted'),
    haltReason: pick<string>(raw, 'haltReason', 'halt_reason') || '',
  }
}

export async function listPositions(account: string, opts?: TradeRequestOptions): Promise<Position[]> {
  const data = await callReq('/api/trade/positions', { query: { account } }, opts)
  return asList(data, 'positions').map((raw) => ({
    symbol: pick<string>(raw, 'symbol') || '',
    quantity: num(pick(raw, 'quantity')),
    available: num(pick(raw, 'available')),
    avgCost: num(pick(raw, 'avgCost', 'avg_cost')),
    lastPrice: num(pick(raw, 'lastPrice', 'last_price')),
  }))
}

export async function listOrders(account: string, opts?: TradeRequestOptions): Promise<Order[]> {
  const data = await callReq('/api/trade/orders', { query: { account } }, opts)
  return asList(data, 'orders', 'items').map(normalizeOrder)
}

export async function getOrder(clientOrderId: string, opts?: TradeRequestOptions): Promise<Order> {
  return normalizeOrder(await callReq(`/api/trade/orders/${encodeURIComponent(clientOrderId)}`, undefined, opts))
}

export async function listFills(account: string, opts?: TradeRequestOptions): Promise<Fill[]> {
  const data = await callReq('/api/trade/fills', { query: { account } }, opts)
  return asList(data, 'fills', 'items').map((raw) => ({
    id: pick<string>(raw, 'clientOrderId', 'client_order_id') || '',
    symbol: pick<string>(raw, 'symbol') || '',
    side: pick<string>(raw, 'side') || '',
    qty: num(pick(raw, 'qty', 'quantity', 'filled')),
    price: num(pick(raw, 'price')),
    amount: num(pick(raw, 'amount')),
    time: pick<string>(raw, 'time', 'filledAt', 'filled_at') || '',
    fee: num(pick(raw, 'fee')),
    signalId: String(pick(raw, 'signalId', 'signal_id') ?? ''),
  }))
}

export interface ChannelStatus {
  channel: string
  status: string
  since: string
}

// G7 执行通道状态读面。服务端只回真实跟踪的通道：今日只有 sim；
// 空清单 = 服务端未跟踪任何通道（与「读取失败」一样按状态未知呈现）。
export async function getChannelStatus(opts?: TradeRequestOptions): Promise<ChannelStatus[]> {
  const data = await callReq('/api/trade/channel/status', undefined, opts)
  return asList(data, 'channels').map((raw) => ({
    channel: pick<string>(raw, 'channel') || '',
    status: pick<string>(raw, 'status') || '',
    since: pick<string>(raw, 'since') || '',
  }))
}

export async function placeOrder(body: OrderDraft, opts?: TradeRequestOptions): Promise<Order> {
  return normalizeOrder(await callReq('/api/trade/orders', { method: 'POST', json: body }, opts))
}

export function cancelOrder(clientOrderId: string, opts?: TradeRequestOptions): Promise<unknown> {
  return callReq(`/api/trade/orders/${encodeURIComponent(clientOrderId)}/cancel`, { method: 'POST', json: {} }, opts)
}

export function confirmOrder(clientOrderId: string, opts?: TradeRequestOptions): Promise<unknown> {
  return callReq(`/api/trade/orders/${encodeURIComponent(clientOrderId)}/confirm`, { method: 'POST', json: {} }, opts)
}

/** 人工核对完账目后解除停机，恢复开新仓。仅 owner 可用，说明必填并写入审计。 */
export async function resolveOpenHalt(account: string, operator: string, note: string): Promise<{ openHalted: boolean; haltReason: string }> {
  const raw = await request<RawRecord>('/api/trade/live/reconcile/resolve', {
    method: 'POST',
    json: { account, operator, note },
  })
  return { openHalted: raw?.open_halted === true, haltReason: pick<string>(raw, 'halt_reason') || '' }
}

function normalizeOrder(raw: RawRecord): Order {
  const intentId = pick<string>(raw, 'intentId', 'intent_id') || ''
  const referencePrice = num(pick(raw, 'referencePrice', 'reference_price'))
  const priceType = pick<string>(raw, 'priceType', 'price_type') || ''
  const algo = pick<string>(raw, 'algo') || ''
  const parentOrderId = pick<string>(raw, 'parentOrderId', 'parent_order_id') || ''
  return {
    id: pick<string>(raw, 'clientOrderId', 'client_order_id') || '',
    account: pick<string>(raw, 'account') || '',
    symbol: pick<string>(raw, 'symbol') || '',
    side: pick<string>(raw, 'side') || '',
    status: pick<string>(raw, 'status') || '',
    price: num(pick(raw, 'price')),
    volume: num(pick(raw, 'volume')),
    filled: num(pick(raw, 'filled')),
    reason: pick<string>(raw, 'reason') || '',
    signalId: String(pick(raw, 'signalId', 'signal_id') ?? ''),
    strategyVersion: String(pick(raw, 'strategyVersion', 'strategy_version') ?? ''),
    ...(intentId ? { intentId } : {}),
    ...(referencePrice !== null ? { referencePrice } : {}),
    ...(priceType ? { priceType } : {}),
    ...(algo ? { algo } : {}),
    ...(parentOrderId ? { parentOrderId } : {}),
    createdAt: pick<string>(raw, 'createdAt', 'created_at') || '',
    source: pick<string>(raw, 'source') || '',
  }
}

/** 一个标的今天的拆分（业务深度方案 E-05）。今仓是今天买入、按 T+1 今天不能卖的部分。 */
export interface DayPnlPosition {
  symbol: string
  quantity: number | null
  todayQty: number | null
  yesterdayQty: number | null
  soldToday: number | null
  avgCost: number | null
  lastPrice: number | null
  /** 今天卖出按均价成本的毛收益（未扣费）；成本回推不出时为 null */
  realized: number | null
  /** 剔除当日 T+0 回转后，净减仓隔夜底仓的已实现毛收益；未提供为 null */
  baseRealized?: number | null
  /** 当日成对 T+0（正 T / 反 T）回转价差毛收益；未提供为 null */
  intradayT0Spread?: number | null
  /** 当日配对完成的 T+0 回转股数；未提供为 null */
  intradayT0Qty?: number | null
  fees: number | null
}

/** 当日盈亏拆分：合计 = 已实现 + 浮动 − 费用。任一项缺失为 null，不算成 0。 */
export interface DayPnl {
  tradeDate: string
  dayStartKnown: boolean
  total: number | null
  realized: number | null
  baseRealized?: number | null
  intradayT0Spread?: number | null
  intradayT0Qty?: number | null
  floating: number | null
  fees: number | null
  buyFills: number | null
  sellFills: number | null
  positions: DayPnlPosition[]
}

export function normalizeDayPnl(raw: unknown): DayPnl {
  const r = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  const known = !!pick(r, 'dayStartKnown', 'day_start_known')
  const baseRealized = num(pick(r, 'baseRealized', 'base_realized'))
  const intradayT0Spread = num(pick(r, 'intradayT0Spread', 'intraday_t0_spread'))
  const intradayT0Qty = num(pick(r, 'intradayT0Qty', 'intraday_t0_qty'))
  return {
    tradeDate: pick<string>(r, 'tradeDate', 'trade_date') || '',
    dayStartKnown: known,
    total: known ? num(pick(r, 'total')) : null,
    realized: num(pick(r, 'realized')),
    ...(baseRealized !== null ? { baseRealized } : {}),
    ...(intradayT0Spread !== null ? { intradayT0Spread } : {}),
    ...(intradayT0Qty !== null ? { intradayT0Qty } : {}),
    floating: known ? num(pick(r, 'floating')) : null,
    fees: num(pick(r, 'fees')),
    buyFills: num(pick(r, 'buyFills', 'buy_fills')),
    sellFills: num(pick(r, 'sellFills', 'sell_fills')),
    positions: asList(r, 'positions').map((p) => {
      const posBaseRealized = num(pick(p, 'baseRealized', 'base_realized'))
      const posT0Spread = num(pick(p, 'intradayT0Spread', 'intraday_t0_spread'))
      const posT0Qty = num(pick(p, 'intradayT0Qty', 'intraday_t0_qty'))
      return {
        symbol: pick<string>(p, 'symbol') || '',
        quantity: num(pick(p, 'quantity')),
        todayQty: num(pick(p, 'todayQty', 'today_qty')),
        yesterdayQty: num(pick(p, 'yesterdayQty', 'yesterday_qty')),
        soldToday: num(pick(p, 'soldToday', 'sold_today')),
        avgCost: num(pick(p, 'avgCost', 'avg_cost')),
        lastPrice: num(pick(p, 'lastPrice', 'last_price')),
        realized: num(pick(p, 'realized')),
        ...(posBaseRealized !== null ? { baseRealized: posBaseRealized } : {}),
        ...(posT0Spread !== null ? { intradayT0Spread: posT0Spread } : {}),
        ...(posT0Qty !== null ? { intradayT0Qty: posT0Qty } : {}),
        fees: num(pick(p, 'fees')),
      }
    }),
  }
}

export async function getDayPnl(account: string, opts?: TradeRequestOptions): Promise<DayPnl> {
  return normalizeDayPnl(await callReq('/api/trade/day-pnl', { query: { account } }, opts))
}

/* ── 卖出条件（业务深度方案 E-08，只用于模拟盘） ───────────────────────────── */

export type ExitKind = 'trailing_stop' | 'limit_break' | 'time_exit' | 'stop_loss' | 'take_profit' | 'open_weak'

export interface ExitRule {
  id: string
  symbol: string
  kind: string
  trailPct: number | null
  atTime: string
  /** 固定止损价或止盈价；不适用为 null */
  price: number | null
  /** 触发时卖出可卖数量的比例（分数），1 为全部 */
  sellRatio: number
  /** 开盘不及预期阈值（百分点） */
  openMinPct: number | null
  /** 移动止损记下的最高收盘价；还没有分钟线时为 null */
  highWater: number | null
  sealedSeen: boolean
  status: string
  reason: string
  clientOrderId: string
  operator: string
  validUntil: string
  triggeredAt: string
  createdAt: string
}

export const EXIT_KIND_LABEL: Record<string, string> = {
  trailing_stop: '移动止损',
  limit_break: '炸板即卖',
  time_exit: '定时卖出',
  stop_loss: '固定止损',
  take_profit: '分批止盈',
  open_weak: '开盘不及预期',
}

export const EXIT_STATUS_LABEL: Record<string, string> = {
  active: '生效中',
  triggered: '已触发',
  failed: '下单失败',
  cancelled: '已撤销',
  expired: '已过期',
}

export function normalizeExitRule(raw: unknown): ExitRule {
  const r = (raw && typeof raw === 'object' ? raw : {}) as RawRecord
  const trail = num(pick(r, 'trailPct', 'trail_pct'))
  return {
    id: String(pick(r, 'id') ?? ''),
    symbol: pick<string>(r, 'symbol') || '',
    kind: pick<string>(r, 'kind') || '',
    trailPct: trail != null && trail > 0 ? trail : null,
    atTime: pick<string>(r, 'atTime', 'at_time') || '',
    price: positiveOrNull(num(pick(r, 'price'))),
    sellRatio: num(pick(r, 'sellRatio', 'sell_ratio')) || 1,
    openMinPct: (pick<string>(r, 'kind') || '') === 'open_weak' ? num(pick(r, 'openMinPct', 'open_min_pct')) ?? 0 : null,
    highWater: num(pick(r, 'highWater', 'high_water')),
    sealedSeen: !!pick(r, 'sealedSeen', 'sealed_seen'),
    status: pick<string>(r, 'status') || '',
    reason: pick<string>(r, 'reason') || '',
    clientOrderId: pick<string>(r, 'clientOrderId', 'client_order_id') || '',
    operator: pick<string>(r, 'operator') || '',
    validUntil: pick<string>(r, 'validUntil', 'valid_until') || '',
    triggeredAt: pick<string>(r, 'triggeredAt', 'triggered_at') || '',
    createdAt: pick<string>(r, 'createdAt', 'created_at') || '',
  }
}

function positiveOrNull(v: number | null): number | null {
  return v != null && v > 0 ? v : null
}

export async function listExitRules(account = 'SIM', opts?: TradeRequestOptions): Promise<ExitRule[]> {
  const data = await callReq('/api/trade/exit-rules', { query: { account } }, opts)
  return asList(data, 'rules').map(normalizeExitRule)
}

export interface ExitRuleDraft {
  symbol: string
  kind: ExitKind
  /** 移动止损回撤比例，0.05 表示 5% */
  trailPct?: number
  /** 定时卖出时刻 HH:MM */
  atTime?: string
  /** 固定止损价或止盈价 */
  price?: number
  /** 分批止盈卖出比例（分数） */
  sellRatio?: number
  /** 开盘不及预期阈值（百分点） */
  openMinPct?: number
  operator: string
}

export async function createExitRule(d: ExitRuleDraft, opts?: TradeRequestOptions): Promise<ExitRule> {
  return normalizeExitRule(
    await callReq(
      '/api/trade/exit-rules',
      {
        method: 'POST',
        json: {
          account: 'SIM',
          symbol: d.symbol,
          kind: d.kind,
          trail_pct: d.trailPct ?? 0,
          at_time: d.atTime ?? '',
          price: d.price ?? 0,
          sell_ratio: d.sellRatio ?? 0,
          open_min_pct: d.openMinPct ?? 0,
          operator: d.operator,
        },
      },
      opts,
    ),
  )
}

export async function cancelExitRule(id: string, operator: string, opts?: TradeRequestOptions): Promise<ExitRule> {
  return normalizeExitRule(
    await callReq(
      `/api/trade/exit-rules/${encodeURIComponent(id)}/cancel`,
      { method: 'POST', json: { operator } },
      opts,
    ),
  )
}

export interface LiveChannelPolicy {
  allowed: boolean
  clientTypeLabel: string
  reason: string
  notice: string
}

/** 实盘通道（MiniQMT / 文件单）的准入声明。取不到时抛错，由调用方按「未核实」显示，不当作已放行。 */
export async function getLiveChannelPolicy(opts?: TradeRequestOptions): Promise<LiveChannelPolicy> {
  const raw = await callReq<RawRecord>('/api/trade/channel/policy', undefined, opts)
  return {
    allowed: pick(raw, 'allowed') === true,
    clientTypeLabel: pick<string>(raw, 'clientTypeLabel', 'client_type_label') || '',
    reason: pick<string>(raw, 'reason') || '',
    notice: pick<string>(raw, 'notice') || '',
  }
}
