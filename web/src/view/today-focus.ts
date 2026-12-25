/**
 * 简洁视图「今天该看什么」的纯编排：把已有状态翻成一句话待办，按轻重排序。
 * 只做挑选和措辞，不产生新的业务数字；阈值只有一个（离止损 2%），用来决定「要不要提醒你看一眼」，不影响风控。
 * 数据纪律：没取到的来源出「没取到」条目，绝不因为缺数据而显示「一切正常」。
 */
import { price, ratioPct } from '@/utils/format'
import type { BudgetRow, HoldingRow } from './deck-pulse'

export type FocusLevel = 'now' | 'soon' | 'info'
export type FocusAction = 'risk' | 'reconnect' | 'symbol' | 'sell' | 'signals' | 'desk' | 'intel'

export interface FocusItem {
  id: string
  level: FocusLevel
  text: string
  /** 为什么要看：一句话，可空 */
  why: string
  action: FocusAction
  actionLabel: string
  symbol?: string
}

export interface FocusInput {
  offline: boolean
  live: boolean
  /** 离线或断线时，屏上数字最后更新的时刻文字；从没取到过为空串 */
  asOfText: string
  killActive: boolean
  killReason: string
  openHalted: boolean
  haltReason: string
  positionsReady: boolean
  holdings: HoldingRow[]
  nameOf: (symbol: string) => string
  signalsReady: boolean
  pendingCount: number
  hitlCount: number
  budgetReady: boolean
  budgets: BudgetRow[]
}

/** 现价离止损不到 2% 时提醒看一眼。 */
export const NEAR_STOP = 0.02
const LEVEL_ORDER: Record<FocusLevel, number> = { now: 0, soon: 1, info: 2 }

export function buildTodayFocus(input: FocusInput): FocusItem[] {
  const out: FocusItem[] = []
  if (input.killActive) {
    out.push({ id: 'kill', level: 'now', text: '急停已触发，系统不会再买入', why: input.killReason || '确认没有问题后，由你手动解除。', action: 'risk', actionLabel: '去看风控' })
  }
  if (input.offline) {
    out.push({ id: 'offline', level: 'now', text: '连不上后台，数字不是最新的', why: input.asOfText ? `下面停在 ${input.asOfText}，先别按它做决定。` : '还没有取到任何数据，空白不代表空仓或没有风险。', action: 'reconnect', actionLabel: '重新连接' })
  } else if (!input.live) {
    out.push({ id: 'stale', level: 'soon', text: '实时推送断了，正在用最近一次的数据', why: input.asOfText ? `更新到 ${input.asOfText}。` : '', action: 'reconnect', actionLabel: '重新连接' })
  }
  for (const h of input.holdings) {
    const name = input.nameOf(h.symbol)
    if (h.stopHit) {
      out.push({ id: `stop-${h.symbol}`, level: 'now', text: `${name} 已跌破止损价 ${price(h.stop, h.symbol)}`, why: `现价 ${price(h.lastPrice, h.symbol)}。${h.available === 0 ? '今天买入的部分要到下个交易日才能卖。' : '按计划该考虑卖出了。'}`, action: h.available === 0 ? 'symbol' : 'sell', actionLabel: h.available === 0 ? '看走势' : '准备卖出', symbol: h.symbol })
    } else if (h.toStop != null && h.toStop <= 0 && Math.abs(h.toStop) <= NEAR_STOP) {
      out.push({ id: `near-${h.symbol}`, level: 'soon', text: `${name} 离止损只剩 ${ratioPct(Math.abs(h.toStop), 1)}`, why: `止损价 ${price(h.stop, h.symbol)}，现价 ${price(h.lastPrice, h.symbol)}。`, action: 'symbol', actionLabel: '看走势', symbol: h.symbol })
    }
  }
  if (input.hitlCount > 0) {
    out.push({ id: 'hitl', level: 'now', text: `有 ${input.hitlCount} 笔委托停下来等你决定`, why: '系统觉得不寻常，到时间没人处理会自动作废。', action: 'desk', actionLabel: '去处理' })
  }
  if (input.openHalted) {
    out.push({ id: 'halted', level: 'soon', text: '账户今天不能再开新仓', why: input.haltReason || '已有持仓仍可以卖出。', action: 'risk', actionLabel: '看原因' })
  }
  for (const b of input.budgets) {
    if (b.tone !== 'danger' && b.tone !== 'warn') continue
    out.push({ id: `budget-${b.key}`, level: b.tone === 'danger' ? 'now' : 'soon', text: `${b.name}额度已用 ${b.ratio == null ? '—' : ratioPct(b.ratio, 0)}`, why: `已用 ${b.usedText}，上限 ${b.limitText}${b.leftText ? `，${b.leftText}` : ''}。`, action: 'risk', actionLabel: '看风控' })
  }
  const noStop = input.holdings.filter((h) => h.stop == null)
  if (noStop.length) {
    out.push({ id: 'no-stop', level: 'info', text: `${noStop.length} 只持仓没有止损价`, why: `${noStop.slice(0, 3).map((h) => input.nameOf(h.symbol)).join('、')}${noStop.length > 3 ? ' 等' : ''}：系统没法提醒你什么时候该认错。`, action: 'desk', actionLabel: '去看看' })
  }
  if (input.signalsReady && input.pendingCount > 0) {
    out.push({ id: 'signals', level: 'info', text: `有 ${input.pendingCount} 条新信号可以看`, why: '先读理由和反对意见，再决定要不要跟。', action: 'signals', actionLabel: '看信号' })
  }
  if (!input.offline) {
    const missing = [!input.positionsReady && '持仓', !input.signalsReady && '信号', !input.budgetReady && '风险额度'].filter(Boolean)
    if (missing.length) {
      out.push({ id: 'missing', level: 'soon', text: `${missing.join('、')}还没取到`, why: '空白不等于没有，稍后会自动重试。', action: 'reconnect', actionLabel: '重试' })
    }
  }
  return out.sort((a, b) => LEVEL_ORDER[a.level] - LEVEL_ORDER[b.level])
}

/** 情绪阶段的一句大白话。没收录的阶段返回空串，不猜。 */
const STAGE_ADVICE: Record<string, string> = {
  ICE: '多数短线票在亏钱，少动手，现金为主。',
  RECOVER: '刚从低迷里缓过来，可以小仓位试。',
  WARM: '赚钱的票多起来了，按计划做，不追高。',
  HOT: '大家都很兴奋，离回落也近了，注意落袋。',
  FADE: '热度在退，昨天的强势股容易补跌，先保本金。',
}

export function stageAdvice(stage: string): string {
  return STAGE_ADVICE[stage.trim().toUpperCase()] ?? ''
}
