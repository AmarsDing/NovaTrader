/** M09 交易执行。经 admin 代理 /api/trade/*。SIM 模拟 / LIVE 实盘严格分开。 */

export type Book = 'SIM' | 'LIVE'

export interface AccountSnapshot {
  account: string
  cash: number | null
  equity: number | null
  realized: number | null
  unrealized: number | null
  dayPnl: number | null
  paperDays: number | null
  openHalted: boolean
  haltReason: string
}

export interface Position {
  symbol: string
  quantity: number | null
  available: number | null
  avgCost: number | null
  lastPrice: number | null
}

export type OrderSide = 'buy' | 'sell' | string

export interface Order {
  id: string
  account: string
  symbol: string
  side: OrderSide
  status: string
  price: number | null
  volume: number | null
  filled: number | null
  reason: string
  signalId?: string
  strategyVersion?: string
  intentId?: string
  referencePrice?: number
  /** 业务深度方案 E-04：委托时间（RFC3339）与来源 auto / manual；后端没记录时为空串 */
  createdAt?: string
  source?: string
}

export interface Fill {
  id: string
  symbol: string
  side: OrderSide
  qty: number | null
  price: number | null
  amount: number | null
  time: string
  /** 业务深度方案 E-04：本笔费用与关联信号 */
  fee?: number | null
  signalId?: string
}

export interface OrderDraft {
  clientOrderId: string
  account: Book | string
  symbol: string
  side: OrderSide
  price: number
  volume: number
  source: string
  operator: string
  signalId?: string
  strategyVersion?: string
  intentId?: string
  referencePrice?: number
}
