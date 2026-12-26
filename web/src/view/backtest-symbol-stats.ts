/**
 * 回测分标的聚合（TSP picks 表移植，研究报告 §3.1）。
 *
 * 数据纪律（CLAUDE.md §8-6）：
 * - NT 的 BacktestTrade.pnl 仅**平仓腿**携带，建仓腿为 null —— null 腿不进盈亏统计（不冒充 0 盈亏）；
 * - 胜率分母 = 有 pnl 的腿数，分母 0 → null（显示面出「—」，不编 0% 也不编 100%）；
 * - 行序确定：合计盈亏降序（无 pnl 的标的沉底），同值按成交笔数降序，再按代码升序。
 */
import type { BacktestTrade } from '@/api/types/backtest'

export interface SymbolStat {
  symbol: string
  /** 全部成交笔数（含建仓腿）。 */
  fills: number
  buys: number
  sells: number
  /** 有 pnl 腿的盈亏合计；无 → null。 */
  closedPnl: number | null
  /** 有 pnl 腿中 pnl>0 的占比；分母 0 → null。 */
  winRate: number | null
  /** closedPnl / 有 pnl 腿数；分母 0 → null。 */
  avgPnl: number | null
  /** 该标的在入参数组中的最后一笔下标（供「定位最近一笔」跳转）；无 → -1。 */
  lastIndex: number
}

export function aggregateSymbolStats(trades: readonly BacktestTrade[]): SymbolStat[] {
  interface Acc {
    symbol: string
    fills: number
    buys: number
    sells: number
    closedPnl: number
    wins: number
    closedLegs: number
    lastIndex: number
  }
  const map = new Map<string, Acc>()
  trades.forEach((trade, index) => {
    const symbol = trade.symbol
    if (!symbol) return
    let acc = map.get(symbol)
    if (!acc) {
      acc = { symbol, fills: 0, buys: 0, sells: 0, closedPnl: 0, wins: 0, closedLegs: 0, lastIndex: -1 }
      map.set(symbol, acc)
    }
    acc.fills += 1
    if (trade.side === 'buy') acc.buys += 1
    else if (trade.side === 'sell' || trade.side === 'delist') acc.sells += 1
    if (trade.pnl != null && Number.isFinite(trade.pnl)) {
      acc.closedPnl += trade.pnl
      acc.closedLegs += 1
      if (trade.pnl > 0) acc.wins += 1
    }
    acc.lastIndex = index
  })
  return [...map.values()]
    .map<SymbolStat>((acc) => ({
      symbol: acc.symbol,
      fills: acc.fills,
      buys: acc.buys,
      sells: acc.sells,
      closedPnl: acc.closedLegs > 0 ? acc.closedPnl : null,
      winRate: acc.closedLegs > 0 ? acc.wins / acc.closedLegs : null,
      avgPnl: acc.closedLegs > 0 ? acc.closedPnl / acc.closedLegs : null,
      lastIndex: acc.lastIndex,
    }))
    .sort((a, b) => {
      const pa = a.closedPnl
      const pb = b.closedPnl
      if (pa == null && pb == null) return b.fills - a.fills || a.symbol.localeCompare(b.symbol)
      if (pa == null) return 1
      if (pb == null) return -1
      if (pb !== pa) return pb - pa
      return b.fills - a.fills || a.symbol.localeCompare(b.symbol)
    })
}

/** ⑤ 交易明细「出场分布」启发式文本归类结果（显式声明非结构化枚举，无法匹配归入「未归类」）。 */
export interface ExitBucketStat {
  bucket: string
  count: number
  /** 占所有出场笔数的比例（0..1）；总出场数为 0 时为 null */
  share: number | null
  closedPnl: number | null
  winRate: number | null
  avgPnl: number | null
}

const EXIT_BUCKETS: ReadonlyArray<{ bucket: string; pattern: RegExp }> = [
  { bucket: '摘牌结清', pattern: /(摘牌|退市)/ },
  { bucket: '止损出场', pattern: /(止损|stop[\s_-]?loss|sl\b|跌破|硬止损|移动止损|trailing)/i },
  { bucket: '止盈出场', pattern: /(止盈|take[\s_-]?profit|tp\b|目标价|获利了结|达标)/i },
  { bucket: '时间/尾盘出场', pattern: /(尾盘|收盘|超时|到期|隔日|持有期|time[\s_-]?exit|eod|timeout)/i },
  { bucket: '风控/信号反转', pattern: /(风控|熔断|反转|破位|炸板|死叉|清仓|撤退|risk|reversal|veto|regime)/i },
]

export function classifyExitReasonText(reason: string): string {
  const clean = (reason || '').trim()
  if (!clean) return '未归类'
  for (const rule of EXIT_BUCKETS) {
    if (rule.pattern.test(clean)) return rule.bucket
  }
  return '未归类'
}

/**
 * 基于成交理由文本的启发式出场分布归类：
 * - 仅统计出场腿（side==='sell' 或带有效 pnl 的平仓腿）；
 * - 无法匹配关键词或理由为空的记录严格归入「未归类」，绝不捏造归因；
 * - 胜率与均盈亏分母为带有限 pnl 的笔数，分母 0 保持 null（没取到 ≠ 0）。
 */
export function classifyExitReasons(trades: readonly BacktestTrade[]): ExitBucketStat[] {
  const exits = trades.filter((t) => t.side === 'sell' || t.side === 'delist' || (t.pnl != null && Number.isFinite(t.pnl)))
  if (!exits.length) return []

  interface Acc {
    bucket: string
    count: number
    closedPnl: number
    closedLegs: number
    wins: number
  }

  const map = new Map<string, Acc>()
  for (const t of exits) {
    const bucket = classifyExitReasonText(t.reason)
    let acc = map.get(bucket)
    if (!acc) {
      acc = { bucket, count: 0, closedPnl: 0, closedLegs: 0, wins: 0 }
      map.set(bucket, acc)
    }
    acc.count += 1
    if (t.pnl != null && Number.isFinite(t.pnl)) {
      acc.closedPnl += t.pnl
      acc.closedLegs += 1
      if (t.pnl > 0) acc.wins += 1
    }
  }

  const total = exits.length
  return [...map.values()]
    .map<ExitBucketStat>((acc) => ({
      bucket: acc.bucket,
      count: acc.count,
      share: total > 0 ? acc.count / total : null,
      closedPnl: acc.closedLegs > 0 ? acc.closedPnl : null,
      winRate: acc.closedLegs > 0 ? acc.wins / acc.closedLegs : null,
      avgPnl: acc.closedLegs > 0 ? acc.closedPnl / acc.closedLegs : null,
    }))
    .sort((a, b) => {
      if (a.bucket === '未归类' && b.bucket !== '未归类') return 1
      if (b.bucket === '未归类' && a.bucket !== '未归类') return -1
      return b.count - a.count || a.bucket.localeCompare(b.bucket)
    })
}
