import { describe, expect, it } from 'vitest'
import {
  boardTag,
  cageBenchmark,
  calcPriceCage,
  callAuctionPhaseOf,
  isBrokenLimitUp,
  isCallAuctionPhase,
  isNoCancelWindow,
  limitPrices,
  limitRatio,
  limitState,
  noCancelWindowCountdown,
  onTick,
} from '../limit'

describe('limitRatio：代码前缀 → 涨跌幅档', () => {
  it('主板代码为 10%（含带后缀与裸码）', () => {
    expect(limitRatio('600519.SH')).toBe(0.1)
    expect(limitRatio('000001.SZ')).toBe(0.1)
    expect(limitRatio('002594.SZ')).toBe(0.1)
  })

  it('创业板 300/301/302 与科创板 68x 为 20%', () => {
    expect(limitRatio('300750.SZ')).toBe(0.2)
    expect(limitRatio('301269.SZ')).toBe(0.2)
    expect(limitRatio('688981.SH')).toBe(0.2)
    expect(limitRatio('689009.SH')).toBe(0.2)
  })

  it('北交所（920 段与老 4/8 段）为 30%', () => {
    expect(limitRatio('920001.BJ')).toBe(0.3)
    expect(limitRatio('430090.BJ')).toBe(0.3)
    expect(limitRatio('830799.BJ')).toBe(0.3)
    expect(limitRatio('871981.BJ')).toBe(0.3)
  })

  it('空串/非数字前缀落到主板默认档 10%', () => {
    expect(limitRatio('')).toBe(0.1)
    expect(limitRatio('HK.00700')).toBe(0.1)
  })
})

describe('limitState：封板判定', () => {
  it('收盘=理论限制价且最高=收盘 → 涨停', () => {
    expect(limitState(11, 11, 10.5, 10, '600519.SH')).toBe('up')
    // 昨收带两位小数导致限制价需取整：3.33×1.1=3.663 → 3.66
    expect(limitState(3.66, 3.66, 3.2, 3.33, '000001.SZ')).toBe('up')
  })

  it('收盘=理论限制价且最低=收盘 → 跌停', () => {
    expect(limitState(9, 9.6, 9, 10, '600519.SH')).toBe('down')
  })

  it('触板未封（最高>收盘）与普通涨幅都不算', () => {
    expect(limitState(10.95, 11, 10.5, 10, '600519.SH')).toBeNull()
    expect(limitState(10.4, 10.5, 10.1, 10, '600519.SH')).toBeNull()
  })

  it('20% 档的股票 +10% 封死不被误亮（按自己档位判定）', () => {
    expect(limitState(11, 11, 10.2, 10, '300750.SZ')).toBeNull()
    expect(limitState(12, 12, 10.8, 10, '688981.SH')).toBe('up')
  })

  it('昨收缺失或数据非法 → null（宁缺勿误）', () => {
    expect(limitState(11, 11, 10.5, null, '600519.SH')).toBeNull()
    expect(limitState(11, 11, 10.5, 0, '600519.SH')).toBeNull()
    expect(limitState(NaN, 11, 10.5, 10, '600519.SH')).toBeNull()
  })

  it('ETF / LOF / 可转债 / REITs 按 3 位小数精算理论涨跌停价并判封板', () => {
    // 510300.SH ETF: 1.234 * 1.1 = 1.3574 -> 1.357, 1.234 * 0.9 = 1.1106 -> 1.111
    expect(limitPrices(1.234, '510300.SH')).toEqual({ up: 1.357, down: 1.111 })
    expect(limitState(1.357, 1.357, 1.24, 1.234, '510300.SH')).toBe('up')
    expect(limitState(1.111, 1.22, 1.111, 1.234, '510300.SH')).toBe('down')
    // 2 位取整 1.36 不再误中 ETF
    expect(limitState(1.36, 1.36, 1.24, 1.234, '510300.SH')).toBeNull()
    // 113050.SH 可转债 / 161725.SZ LOF / 508001.SH REITs 均按 3 位小数取整
    expect(limitPrices(101.234, '113050.SH')).toEqual({ up: 111.357, down: 91.111 })
    expect(limitPrices(0.876, '161725.SZ')).toEqual({ up: 0.964, down: 0.788 })
    expect(limitPrices(3.456, '508001.SH')).toEqual({ up: 3.802, down: 3.11 })
    // 股票按 2 位小数取整
    expect(limitPrices(3.33, '000001.SZ')).toEqual({ up: 3.66, down: 3 })
    expect(limitPrices(10, '300750.SZ')).toEqual({ up: 12, down: 8 })
    expect(limitPrices(null, '600519.SH')).toBeNull()
    expect(limitPrices(0, '600519.SH')).toBeNull()
  })

  it('isBrokenLimitUp 精确判定触及涨停后开板回落（炸板）', () => {
    expect(isBrokenLimitUp(10.85, 11, 10, '600519.SH')).toBe(true)
    expect(isBrokenLimitUp(11, 11, 10, '600519.SH')).toBe(false)
    expect(isBrokenLimitUp(10.5, 10.9, 10, '600519.SH')).toBe(false)
    expect(isBrokenLimitUp(1.34, 1.357, 1.234, '510300.SH')).toBe(true)
    expect(isBrokenLimitUp(10.85, 11, null, '600519.SH')).toBe(false)
  })
})

describe('boardTag：板块角标册键（status-map board.* 三键）', () => {
  it('创业板 300/301/302 → board.cyb', () => {
    expect(boardTag('300750.SZ')).toBe('board.cyb')
    expect(boardTag('301269.SZ')).toBe('board.cyb')
    expect(boardTag('302132.SZ')).toBe('board.cyb')
  })

  it('科创板 68x（含 689）→ board.kcb', () => {
    expect(boardTag('688981.SH')).toBe('board.kcb')
    expect(boardTag('689009.SH')).toBe('board.kcb')
  })

  it('北交所（920 段与老 4/8 段）→ board.bj', () => {
    expect(boardTag('920001.BJ')).toBe('board.bj')
    expect(boardTag('430090.BJ')).toBe('board.bj')
    expect(boardTag('830799.BJ')).toBe('board.bj')
  })

  it('主板与无法判定一律 null（默认态不打标）', () => {
    expect(boardTag('600519.SH')).toBeNull()
    expect(boardTag('000001.SZ')).toBeNull()
    expect(boardTag('002594.SZ')).toBeNull()
    expect(boardTag('')).toBeNull()
    expect(boardTag('HK.00700')).toBeNull()
  })

  it('与 limitRatio 同前缀口径（单源共存）：非主板档恰好全打标', () => {
    for (const sym of ['600519.SH', '000001.SZ', '300750.SZ', '688981.SH', '689009.SH', '920001.BJ', '430090.BJ', '830799.BJ', '']) {
      expect(boardTag(sym) !== null).toBe(limitRatio(sym) !== 0.1)
    }
  })
})

describe('boardTag：板块角标册键（status-map board.* 三键）', () => {
  it('创业板 300/301/302 → board.cyb', () => {
    expect(boardTag('300750.SZ')).toBe('board.cyb')
    expect(boardTag('301269.SZ')).toBe('board.cyb')
    expect(boardTag('302132.SZ')).toBe('board.cyb')
  })

  it('科创板 68x（含 689）→ board.kcb', () => {
    expect(boardTag('688981.SH')).toBe('board.kcb')
    expect(boardTag('689009.SH')).toBe('board.kcb')
  })

  it('北交所（920 段与老 4/8 段）→ board.bj', () => {
    expect(boardTag('920001.BJ')).toBe('board.bj')
    expect(boardTag('430090.BJ')).toBe('board.bj')
    expect(boardTag('830799.BJ')).toBe('board.bj')
    expect(boardTag('871981.BJ')).toBe('board.bj')
  })

  it('主板与无法判定一律 null（默认态不打标）', () => {
    expect(boardTag('600519.SH')).toBeNull()
    expect(boardTag('000001.SZ')).toBeNull()
    expect(boardTag('002594.SZ')).toBeNull()
    expect(boardTag('')).toBeNull()
    expect(boardTag('HK.00700')).toBeNull()
  })

  it('与 limitRatio 同前缀口径：角标键恰好落在 20%/30% 非常规档', () => {
    for (const sym of ['300750.SZ', '688981.SH', '689009.SH', '920001.BJ', '430090.BJ']) {
      expect(boardTag(sym), sym).not.toBeNull()
      expect(limitRatio(sym), sym).toBeGreaterThan(0.1)
    }
    for (const sym of ['600519.SH', '000001.SZ', '002594.SZ']) {
      expect(boardTag(sym), sym).toBeNull()
      expect(limitRatio(sym), sym).toBe(0.1)
    }
  })
})

describe('W1-T2：ST 2026-07-06 切换、IPO 前 5 日无涨跌幅限制', () => {
  it('主板 ST 在 2026-07-06 之前为 5%，2026-07-06 起为 10%；创业板/科创板 ST 恒 20%，北交所 ST 恒 30%', () => {
    expect(limitRatio('600519.SH', { st: true, date: '2026-07-03' })).toBe(0.05)
    expect(limitRatio('600519.SH', { st: true, date: '2026-07-05' })).toBe(0.05)
    expect(limitRatio('600519.SH', { st: true, date: '2026-07-06' })).toBe(0.1)
    expect(limitRatio('000001.SZ', { st: true, date: '2026-12-24' })).toBe(0.1)
    expect(limitRatio('300750.SZ', { st: true, date: '2026-07-03' })).toBe(0.2)
    expect(limitRatio('688981.SH', { st: true, date: '2026-07-03' })).toBe(0.2)
    expect(limitRatio('830799.BJ', { st: true, date: '2026-07-03' })).toBe(0.3)
    expect(limitPrices(10, '600519.SH', { st: true, date: '2026-07-03' })).toEqual({ up: 10.5, down: 9.5 })
    expect(limitPrices(10, '600519.SH', { st: true, date: '2026-07-06' })).toEqual({ up: 11, down: 9 })
  })

  it('新股上市前 5 个交易日（listedDays <= 5）无涨跌幅限制返回 null', () => {
    expect(limitRatio('600519.SH', { listedDays: 1 })).toBeNull()
    expect(limitRatio('300750.SZ', { listedDays: 5 })).toBeNull()
    expect(limitPrices(10, '688981.SH', { listedDays: 3 })).toBeNull()
    expect(limitRatio('600519.SH', { listedDays: 6 })).toBe(0.1)
    expect(limitRatio('300750.SZ', { listedDays: null })).toBe(0.2)
  })
})

describe('W1-T2：连续竞价价格笼子（逐分镜像 backend/pkg/ashare/cage.go）', () => {
  const continuousNow = '2026-12-24T10:15:00+08:00'

  it('基准价顺序：买 ask1->bid1->last->prevClose；卖 bid1->ask1->last->prevClose', () => {
    expect(cageBenchmark('buy', { ask1: 10, bid1: 9.99, last: 9.98, prevClose: 9.5 })).toBe(10)
    expect(cageBenchmark('buy', { ask1: 0, bid1: 9.99, last: 9.98, prevClose: 9.5 })).toBe(9.99)
    expect(cageBenchmark('buy', { ask1: null, bid1: 0, last: 9.98, prevClose: 9.5 })).toBe(9.98)
    expect(cageBenchmark('sell', { ask1: 10, bid1: 9.99, last: 9.98, prevClose: 9.5 })).toBe(9.99)
    expect(cageBenchmark('sell', { ask1: 0, bid1: 0, last: 0, prevClose: 9.5 })).toBe(9.5)
    expect(cageBenchmark('sell', { ask1: 0, bid1: 0, last: 0, prevClose: 0 })).toBeNull()
  })

  it('全板块价格笼子数值与 Go TestCage 18 组用例逐分一致', () => {
    const cases: Array<{
      symbol: string
      side: 'buy' | 'sell'
      bench: number
      want: number
      action: 'REJECTED' | 'STAGED_INACTIVE'
    }> = [
      { symbol: '600519.SH', side: 'buy', bench: 10.0, want: 10.2, action: 'REJECTED' },
      { symbol: '600519.SH', side: 'buy', bench: 3.0, want: 3.1, action: 'REJECTED' },
      { symbol: '600519.SH', side: 'sell', bench: 10.0, want: 9.8, action: 'REJECTED' },
      { symbol: '600519.SH', side: 'sell', bench: 3.0, want: 2.9, action: 'REJECTED' },
      { symbol: '000001.SZ', side: 'buy', bench: 3.0, want: 3.1, action: 'REJECTED' },
      { symbol: '000001.SZ', side: 'sell', bench: 3.0, want: 2.9, action: 'REJECTED' },
      { symbol: '300750.SZ', side: 'buy', bench: 3.0, want: 3.06, action: 'STAGED_INACTIVE' },
      { symbol: '300750.SZ', side: 'sell', bench: 3.0, want: 2.94, action: 'STAGED_INACTIVE' },
      { symbol: '300750.SZ', side: 'buy', bench: 10.0, want: 10.2, action: 'STAGED_INACTIVE' },
      { symbol: '301001.SZ', side: 'buy', bench: 3.0, want: 3.06, action: 'STAGED_INACTIVE' },
      { symbol: '301001.SZ', side: 'sell', bench: 3.0, want: 2.94, action: 'STAGED_INACTIVE' },
      { symbol: '688981.SH', side: 'buy', bench: 3.0, want: 3.06, action: 'REJECTED' },
      { symbol: '688981.SH', side: 'sell', bench: 3.0, want: 2.94, action: 'REJECTED' },
      { symbol: '830001.BJ', side: 'buy', bench: 10.5, want: 11.02, action: 'REJECTED' },
      { symbol: '830001.BJ', side: 'sell', bench: 9.5, want: 9.03, action: 'REJECTED' },
      { symbol: '830001.BJ', side: 'buy', bench: 1.0, want: 1.1, action: 'REJECTED' },
      { symbol: '600519.SH', side: 'buy', bench: 10.01, want: 10.21, action: 'REJECTED' },
      { symbol: '600519.SH', side: 'sell', bench: 10.01, want: 9.81, action: 'REJECTED' },
    ]
    for (const c of cases) {
      const res = calcPriceCage({
        symbol: c.symbol,
        side: c.side,
        ask1: c.side === 'buy' ? c.bench : 0,
        bid1: c.side === 'sell' ? c.bench : 0,
        now: continuousNow,
      })
      expect(res.active, `${c.symbol} ${c.side}`).toBe(true)
      expect(res.outOfCageAction).toBe(c.action)
      expect(res.benchmark).toBe(c.bench)
      if (c.side === 'buy') {
        expect(res.upper, `${c.symbol} buy ${c.bench}`).toBe(c.want)
        expect(res.lower).toBeNull()
      } else {
        expect(res.lower, `${c.symbol} sell ${c.bench}`).toBe(c.want)
        expect(res.upper).toBeNull()
      }
    }
    expect(onTick(10.01)).toBe(true)
    expect(onTick(10.015)).toBe(false)
  })

  it('开盘（09:15–09:25）与收盘（14:57–15:00）集合竞价期间价格笼子不生效（active: false）', () => {
    const openRes = calcPriceCage({
      symbol: '600519.SH',
      side: 'buy',
      ask1: 10,
      now: '2026-12-24T09:20:30+08:00',
    })
    expect(openRes.active).toBe(false)
    expect(openRes.upper).toBeNull()
    expect(openRes.lower).toBeNull()

    const closeRes = calcPriceCage({
      symbol: '300750.SZ',
      side: 'sell',
      bid1: 10,
      now: '2026-12-24T14:58:00+08:00',
    })
    expect(closeRes.active).toBe(false)
    expect(closeRes.lower).toBeNull()
    expect(closeRes.outOfCageAction).toBe('STAGED_INACTIVE')
  })

  it('isCallAuctionPhase / isNoCancelWindow / noCancelWindowCountdown 精准识别不可撤单窗口与剩余秒数', () => {
    expect(isCallAuctionPhase('2026-12-24T09:15:00+08:00')).toBe(true)
    expect(callAuctionPhaseOf('2026-12-24T09:24:59+08:00')).toBe('open')
    expect(isCallAuctionPhase('2026-12-24T09:25:00+08:00')).toBe(false)
    expect(callAuctionPhaseOf('2026-12-24T14:57:00+08:00')).toBe('close')
    expect(isCallAuctionPhase('2026-12-24T15:00:00+08:00')).toBe(false)

    // 09:19:50 前 10 秒预警
    expect(isNoCancelWindow('2026-12-24T09:19:49+08:00')).toBe(false)
    expect(isNoCancelWindow('2026-12-24T09:19:50+08:00')).toBe(true)
    const openWarn = noCancelWindowCountdown('2026-12-24T09:19:55+08:00')
    expect(openWarn).toMatchObject({ active: true, phase: 'open', locked: false, secondsToLock: 5, remainingSeconds: 305 })

    // 09:20:00–09:25:00 正式不可撤单锁定期
    const openLock = noCancelWindowCountdown('2026-12-24T09:24:00+08:00')
    expect(openLock).toMatchObject({ active: true, phase: 'open', locked: true, secondsToLock: 0, remainingSeconds: 60 })

    // 14:56:50–15:00:00 收盘不可撤单窗口
    expect(isNoCancelWindow('2026-12-24T14:56:49+08:00')).toBe(false)
    expect(isNoCancelWindow('2026-12-24T14:56:50+08:00')).toBe(true)
    const closeLock = noCancelWindowCountdown('2026-12-24T14:59:15+08:00')
    expect(closeLock).toMatchObject({ active: true, phase: 'close', locked: true, secondsToLock: 0, remainingSeconds: 45 })

    // 常规盘中
    expect(noCancelWindowCountdown('2026-12-24T10:30:00+08:00')).toMatchObject({
      active: false,
      phase: null,
      locked: false,
      remainingSeconds: 0,
    })
  })
})
