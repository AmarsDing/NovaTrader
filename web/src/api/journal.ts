/**
 * 业务深度方案第二期：交易日志（N-01/N-02/N-03）、日计划（N-04）、调度执行记录（E-10/N-08）的前端调用。
 * 「没取到≠0」：后端 optional 字段缺省一律 null。
 */
import { request } from '@/api/http'
import { asList, num, pick, type RawRecord } from '@/utils/format'

export interface JournalTrip {
  symbol: string
  strategy: string
  signalId: string
  /** closed / open */
  status: string
  openAt: string
  closeAt: string
  qty: number
  avgEntry: number
  avgExit: number | null
  fees: number
  pnl: number | null
  /** 小数 */
  pnlPct: number | null
  holdDays: number | null
  mfe: number | null
  mae: number | null
  /** 浮盈浮亏用的是日线（近似） */
  approx: boolean
  r: number | null
  exitEff: number | null
  slippage: number | null
  delaySec: number | null
  /** auction / morning / afternoon */
  session: string
  /** 1d / 2-3d / 4d+ / open */
  holdBand: string
  board: string
  tags: string[]
  /** 交易标识（标的@首笔买入时刻），人工标签按它存取 */
  key: string
  /** 人工标签：追高、扛单、计划外等 */
  labels: string[]
}

export interface JournalGroup {
  /** strategy / session / hold / board */
  dim: string
  key: string
  trades: number
  wins: number
  winRate: number | null
  avgPnlPct: number | null
  expectancy: number | null
  totalPnl: number
  avgR: number | null
}

export interface JournalExecution {
  trades: number
  avgSlippage: number | null
  maxSlippage: number | null
  avgDelaySec: number | null
  worseThanSignal: number
}

export interface Journal {
  start: string
  end: string
  trips: JournalTrip[]
  groups: JournalGroup[]
  execution: JournalExecution
}

export function normalizeJournal(data: unknown): Journal {
  const raw = (data ?? {}) as RawRecord
  const ex = (raw.execution && typeof raw.execution === 'object' ? raw.execution : {}) as RawRecord
  return {
    start: pick<string>(raw, 'start') || '',
    end: pick<string>(raw, 'end') || '',
    trips: asList<RawRecord>(raw, 'trips').map((t) => ({
      symbol: pick<string>(t, 'symbol') || '',
      strategy: pick<string>(t, 'strategy') || '',
      signalId: pick<string>(t, 'signalId', 'signal_id') || '',
      status: pick<string>(t, 'status') || '',
      openAt: pick<string>(t, 'openAt', 'open_at') || '',
      closeAt: pick<string>(t, 'closeAt', 'close_at') || '',
      qty: num(pick(t, 'qty')) ?? 0,
      avgEntry: num(pick(t, 'avgEntry', 'avg_entry')) ?? 0,
      avgExit: num(pick(t, 'avgExit', 'avg_exit')),
      fees: num(pick(t, 'fees')) ?? 0,
      pnl: num(pick(t, 'pnl')),
      pnlPct: num(pick(t, 'pnlPct', 'pnl_pct')),
      holdDays: num(pick(t, 'holdDays', 'hold_days')),
      mfe: num(pick(t, 'mfe')),
      mae: num(pick(t, 'mae')),
      approx: !!t.approx,
      r: num(pick(t, 'r')),
      exitEff: num(pick(t, 'exitEff', 'exit_eff')),
      slippage: num(pick(t, 'slippage')),
      delaySec: num(pick(t, 'delaySec', 'delay_sec')),
      session: pick<string>(t, 'session') || '',
      holdBand: pick<string>(t, 'holdBand', 'hold_band') || '',
      board: pick<string>(t, 'board') || '',
      tags: asList(t, 'tags').map((x) => String(x)),
      key: pick<string>(t, 'key') || '',
      labels: asList(t, 'labels').map((x) => String(x)),
    })),
    groups: asList<RawRecord>(raw, 'groups').map((g) => ({
      dim: pick<string>(g, 'dim') || '',
      key: pick<string>(g, 'key') || '',
      trades: num(pick(g, 'trades')) ?? 0,
      wins: num(pick(g, 'wins')) ?? 0,
      winRate: num(pick(g, 'winRate', 'win_rate')),
      avgPnlPct: num(pick(g, 'avgPnlPct', 'avg_pnl_pct')),
      expectancy: num(pick(g, 'expectancy')),
      totalPnl: num(pick(g, 'totalPnl', 'total_pnl')) ?? 0,
      avgR: num(pick(g, 'avgR', 'avg_r')),
    })),
    execution: {
      trades: num(pick(ex, 'trades')) ?? 0,
      avgSlippage: num(pick(ex, 'avgSlippage', 'avg_slippage')),
      maxSlippage: num(pick(ex, 'maxSlippage', 'max_slippage')),
      avgDelaySec: num(pick(ex, 'avgDelaySec', 'avg_delay_sec')),
      worseThanSignal: num(pick(ex, 'worseThanSignal', 'worse_than_signal')) ?? 0,
    },
  }
}

export async function getJournal(account: string, start = '', end = ''): Promise<Journal> {
  return normalizeJournal(await request('/api/trade/journal', { query: { account, start: start || undefined, end: end || undefined } }))
}

export interface DayPlanItem {
  symbol: string
  trigger: string
  /** 小数，0 为不设 */
  maxPct: number
  note: string
}

export interface DayPlanItemCheck {
  symbol: string
  traded: boolean
  buyQty: number
  buyAvg: number | null
  sellQty: number
}

export interface DayPlan {
  date: string
  found: boolean
  outlook: string
  positionCap: number
  items: DayPlanItem[]
  operator: string
  updatedAt: string
  check: { planned: number; tradedPlanned: number; items: DayPlanItemCheck[]; offPlan: string[] }
}

export function normalizeDayPlan(data: unknown): DayPlan {
  const raw = (data ?? {}) as RawRecord
  const ck = (raw.check && typeof raw.check === 'object' ? raw.check : {}) as RawRecord
  return {
    date: pick<string>(raw, 'date') || '',
    found: !!raw.found,
    outlook: pick<string>(raw, 'outlook') || '',
    positionCap: num(pick(raw, 'positionCap', 'position_cap')) ?? 0,
    items: asList<RawRecord>(raw, 'items').map((it) => ({
      symbol: pick<string>(it, 'symbol') || '',
      trigger: pick<string>(it, 'trigger') || '',
      maxPct: num(pick(it, 'maxPct', 'max_pct')) ?? 0,
      note: pick<string>(it, 'note') || '',
    })),
    operator: pick<string>(raw, 'operator') || '',
    updatedAt: pick<string>(raw, 'updatedAt', 'updated_at') || '',
    check: {
      planned: num(pick(ck, 'planned')) ?? 0,
      tradedPlanned: num(pick(ck, 'tradedPlanned', 'traded_planned')) ?? 0,
      items: asList<RawRecord>(ck, 'items').map((c) => ({
        symbol: pick<string>(c, 'symbol') || '',
        traded: !!c.traded,
        buyQty: num(pick(c, 'buyQty', 'buy_qty')) ?? 0,
        buyAvg: num(pick(c, 'buyAvg', 'buy_avg')),
        sellQty: num(pick(c, 'sellQty', 'sell_qty')) ?? 0,
      })),
      offPlan: asList(ck, 'offPlan', 'off_plan').map((x) => String(x)),
    },
  }
}

export async function getDayPlan(account: string, date = ''): Promise<DayPlan> {
  return normalizeDayPlan(await request('/api/trade/day-plan', { query: { account, date: date || undefined } }))
}

export async function saveDayPlan(body: {
  account: string
  date: string
  outlook: string
  positionCap: number
  items: DayPlanItem[]
  operator?: string
}): Promise<DayPlan> {
  return normalizeDayPlan(
    await request('/api/trade/day-plan', {
      method: 'POST',
      json: {
        account: body.account,
        date: body.date,
        outlook: body.outlook,
        position_cap: body.positionCap,
        items: body.items.map((it) => ({ symbol: it.symbol, trigger: it.trigger, max_pct: it.maxPct, note: it.note })),
        operator: body.operator || undefined,
      },
    }),
  )
}

export interface TaskRunView {
  taskName: string
  slot: string
  attempt: number
  status: string
  startedAt: string
  finishedAt: string
  durationMs: number | null
  error: string
}

export async function listTaskRuns(date = '', prefix = ''): Promise<{ date: string; runs: TaskRunView[] }> {
  const data = await request('/api/datahub/task-runs', { query: { date: date || undefined, prefix: prefix || undefined } })
  const raw = (data ?? {}) as RawRecord
  return {
    date: pick<string>(raw, 'date') || '',
    runs: asList<RawRecord>(raw, 'runs').map((r) => ({
      taskName: pick<string>(r, 'taskName', 'task_name') || '',
      slot: pick<string>(r, 'slot') || '',
      attempt: num(pick(r, 'attempt')) ?? 1,
      status: pick<string>(r, 'status') || '',
      startedAt: pick<string>(r, 'startedAt', 'started_at') || '',
      finishedAt: pick<string>(r, 'finishedAt', 'finished_at') || '',
      durationMs: num(pick(r, 'durationMs', 'duration_ms')),
      error: pick<string>(r, 'error') || '',
    })),
  }
}

/* ── 交易人工标签（业务深度方案 N-02） ─────────────────────────────────── */

/** 允许的人工标签，和后端 biz.TradeLabels 一致 */
export const TRADE_LABELS = ['按计划', '计划外', '追高', '抄底', '扛单', '止损不坚决', '卖飞', '仓位过重', '情绪化'] as const

/** 覆盖一笔交易的人工标签；labels 为空表示清掉。 */
export async function saveTradeTags(account: string, key: string, labels: string[], operator: string): Promise<void> {
  await request('/api/trade/journal/tags', { method: 'POST', json: { account, key, labels, operator } })
}
