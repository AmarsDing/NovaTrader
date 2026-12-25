import { describe, expect, it } from 'vitest'
import { SENTIMENT_STAGES } from '@/utils/format'
import type { BudgetRow, HoldingRow } from '../deck-pulse'
import { buildTodayFocus, stageAdvice, type FocusInput } from '../today-focus'

const holding = (over: Partial<HoldingRow> = {}): HoldingRow => ({
  symbol: '002230.SZ', quantity: 1000, available: 1000, lastPrice: 50, avgCost: 48, pnl: 2000, pnlPct: 0.04,
  stop: 45, take: 60, toStop: -0.1, toTake: 0.2, stopHit: false, ...over,
})
const budget = (over: Partial<BudgetRow> = {}): BudgetRow => ({
  key: 'risk.max_total_pct', name: '总仓位', note: '', ratio: 0.5, tone: 'ok', usedText: '30%', limitText: '60%', leftText: '', ...over,
})
const input = (over: Partial<FocusInput> = {}): FocusInput => ({
  offline: false, live: true, asOfText: '10:30:00', killActive: false, killReason: '', openHalted: false, haltReason: '',
  positionsReady: true, holdings: [holding()], nameOf: () => '科大讯飞', signalsReady: true, pendingCount: 0, hitlCount: 0,
  budgetReady: true, budgets: [budget()], ...over,
})

describe('buildTodayFocus', () => {
  it('一切正常时返回空，由界面写「没有要马上处理的事」', () => {
    expect(buildTodayFocus(input())).toEqual([])
  })

  it('没取到的数据必须点名，不能当成一切正常', () => {
    const items = buildTodayFocus(input({ positionsReady: false, holdings: [], signalsReady: false, budgetReady: false, budgets: [] }))
    expect(items).toHaveLength(1)
    expect(items[0].text).toBe('持仓、信号、风险额度还没取到')
  })

  it('离线排在最前面，并说清数字停在什么时候；从没取到过时明说空白不代表空仓', () => {
    expect(buildTodayFocus(input({ offline: true }))[0]).toMatchObject({ id: 'offline', level: 'now', why: '下面停在 10:30:00，先别按它做决定。' })
    expect(buildTodayFocus(input({ offline: true, asOfText: '' }))[0].why).toContain('空白不代表空仓')
  })

  it('跌破止损：能卖的引导卖出预填，今天刚买的说明 T+1', () => {
    const hit = { stopHit: true, toStop: 0.02, lastPrice: 44 }
    expect(buildTodayFocus(input({ holdings: [holding(hit)] }))[0]).toMatchObject({ level: 'now', action: 'sell', symbol: '002230.SZ' })
    const locked = buildTodayFocus(input({ holdings: [holding({ ...hit, available: 0 })] }))[0]
    expect(locked.action).toBe('symbol')
    expect(locked.why).toContain('下个交易日')
  })

  it('离止损 2% 以内才提醒，2% 以外不打扰', () => {
    expect(buildTodayFocus(input({ holdings: [holding({ toStop: -0.013 })] }))[0]).toMatchObject({ level: 'soon', text: '科大讯飞 离止损只剩 1.3%' })
    expect(buildTodayFocus(input({ holdings: [holding({ toStop: -0.021 })] }))).toEqual([])
  })

  it('按轻重排序：马上看 → 留意 → 可以看', () => {
    const items = buildTodayFocus(input({ pendingCount: 3, openHalted: true, hitlCount: 1, killActive: true, budgets: [budget({ tone: 'warn', ratio: 0.75 })] }))
    expect(items.map((i) => i.level)).toEqual(['now', 'now', 'soon', 'soon', 'info'])
    expect(items[0].id).toBe('kill')
  })

  it('五个情绪阶段大小写都有大白话，没收录的不猜', () => {
    for (const s of SENTIMENT_STAGES) {
      expect(stageAdvice(s.code)).not.toBe('')
      expect(stageAdvice(s.code.toLowerCase())).toBe(stageAdvice(s.code))
    }
    expect(stageAdvice('sideways')).toBe('')
  })
})
