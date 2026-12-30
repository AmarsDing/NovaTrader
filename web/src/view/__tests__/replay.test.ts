import { describe, expect, it } from 'vitest'
import type { EmotionPathPoint, IntradayAlert } from '@/api/market'
import type { JournalTrip } from '@/api/journal'
import type { LimitBoard } from '@/api/types/market'
import { pointTime, replayAt, replayTimes, tripsOnDay } from '@/view/replay'

const T = (hm: string) => `2026-12-04T${hm}:00+08:00`
const pt = (hm: string, up: number): EmotionPathPoint => ({ time: T(hm), auction: false, up, down: 0, broken: 0, brokenRate: 0, maxHeight: 0, profitEffect: 0, advance: 0, decline: 0, amount: 0, phase: 'warm', scoreCoef: 1, stale: false })
const bd = (symbol: string, seal: string, status = 'SEALED', breakAt?: string): LimitBoard => ({ symbol, tradeDate: '2026-12-04', direction: 'UP', status, limitPrice: 1, firstSealAt: T(seal), lastSealAt: '', lastBreakAt: breakAt ? T(breakAt) : undefined, openCount: null, sealAmount: null, consecutive: 1, asOf: '' })
const al = (symbol: string, hm: string): IntradayAlert => ({ symbol, name: '', kind: 'surge', time: T(hm), pct: 2, price: 1 })

describe('replayAt', () => {
  it('开板后至回封前标记已炸，不提前读取无开板时间的收盘状态', () => {
    const boards = [{ ...bd('A', '09:40', 'SEALED', '10:05'), lastSealAt: T('10:30') }, bd('B', '09:45', 'BROKEN')]
    const statuses = (t: string) => replayAt(T(t), [], boards, [], [], '2026-12-04').sealed.map((s) => s.brokenNow)
    expect(statuses('10:10')).toEqual([false, true])
    expect(statuses('10:30')).toEqual([false, false])
    expect(statuses('15:00')).toEqual([true, false])
  })

  it('隔夜仓位今日平仓不重复报昨日开仓', () => {
    const trip = { openAt: '2026-12-03T06:00:00Z', closeAt: T('10:00') } as JournalTrip
    expect(replayAt(T('15:00'), [], [], [], [trip], '2026-12-04').trades.map((trade) => trade.kind)).toEqual(['close'])
  })

  it('只显示到这一刻为止发生的事', () => {
    const s = replayAt(T('10:00'), [pt('09:35', 5), pt('10:00', 12), pt('10:30', 20)], [bd('A', '09:40'), bd('B', '10:20'), bd('C', '09:50', 'BROKEN', '10:10')], [al('X', '09:45'), al('Y', '10:15')], [])
    expect(s.point?.up).toBe(12)
    expect(s.sealed.map((x) => x.symbol)).toEqual(['C', 'A'])
    expect(s.sealed.find((x) => x.symbol === 'C')!.brokenNow).toBe(false)
    expect(s.alerts.map((a) => a.symbol)).toEqual(['X'])
    const later = replayAt(T('10:15'), [], [bd('C', '09:50', 'BROKEN', '10:10')], [], [])
    expect(later.sealed[0]!.brokenNow).toBe(true)
  })

  it('自己的开仓与平仓按时刻出现', () => {
    const trip = { symbol: 'A', openAt: T('09:42'), closeAt: T('14:00'), pnlPct: 0.02 } as JournalTrip
    expect(replayAt(T('10:00'), [], [], [], [trip]).trades).toEqual([{ symbol: 'A', at: T('09:42'), kind: 'open', pnlPct: null }])
    expect(replayAt(T('14:30'), [], [], [], [trip]).trades[0]!.kind).toBe('close')
  })
})

describe('tripsOnDay', () => {
  it('按上海日期筛选开仓或平仓在当天的交易', () => {
    const a = { openAt: '2026-12-04T01:42:00Z', closeAt: '' } as JournalTrip
    const b = { openAt: '2026-12-03T06:00:00Z', closeAt: '2026-12-04T02:00:00Z' } as JournalTrip
    const c = { openAt: '2026-12-02T02:00:00Z', closeAt: '2026-12-03T02:00:00Z' } as JournalTrip
    expect(tripsOnDay([a, b, c], '2026-12-04')).toEqual([a, b])
  })
})

describe('pointTime', () => {
  it('HH:MM 配上交易日变成完整时刻', () => {
    expect(pointTime('10:30', '2026-12-04')).toBe('2026-12-04T10:30:00+08:00')
    expect(pointTime('2026-12-04T10:30:00+08:00', '2026-12-04')).toBe('2026-12-04T10:30:00+08:00')
    const p = { ...pt('09:35', 1), time: '09:35' }
    expect(replayTimes([p], '2026-12-04')).toEqual(['2026-12-04T09:35:00+08:00'])
    expect(replayAt('2026-12-04T09:40:00+08:00', [p], [], [], [], '2026-12-04').point?.up).toBe(1)
  })
})
