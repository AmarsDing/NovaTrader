import { describe, expect, it } from 'vitest'
import type { Bar } from '@/api/market'
import { apiFreqOf, createBarAggregator, resampleBars } from '../bar-resample'

function minBar(hm: string, close: number, volume = 1000, day = '2026-10-12'): Bar {
  return {
    time: `${day}T${hm}:00+08:00`,
    open: close - 0.05,
    high: close + 0.1,
    low: close - 0.1,
    close,
    volume,
    amount: close * volume,
  }
}

describe('bar-resample 多周期与分时均价线', () => {
  it('正确映射前端周期到后端基础周期', () => {
    expect(apiFreqOf('ts')).toBe('1m')
    expect(apiFreqOf('5m')).toBe('1m')
    expect(apiFreqOf('60m')).toBe('1m')
    expect(apiFreqOf('1d')).toBe('1d')
    expect(apiFreqOf('1w')).toBe('1d')
  })

  it('分时模式只截取最近一个交易日并产出 VWAP 均价线', () => {
    const input = [
      minBar('14:59', 9.8, 1000, '2026-10-11'),
      minBar('09:30', 10.0, 1000, '2026-10-12'),
      minBar('09:31', 10.2, 3000, '2026-10-12'),
    ]
    const out = resampleBars(input, 'ts')
    expect(out.bars).toHaveLength(2)
    expect(out.vwap).toHaveLength(2)
    expect(out.vwap[0]!.value).toBe(10)
    // (10*1000 + 10.2*3000) / 4000 = 10.15
    expect(out.vwap[1]!.value).toBe(10.15)
  })

  it('5 分钟聚合保留首开、最高、最低、末收与累计量额', () => {
    const input = [
      minBar('09:30', 10.0, 1000),
      minBar('09:31', 10.4, 2000),
      minBar('09:32', 10.2, 1500),
      minBar('09:35', 10.5, 3000),
    ]
    const out = resampleBars(input, '5m')
    expect(out.bars).toHaveLength(2)
    expect(out.bars[0]!.open).toBeCloseTo(9.95, 2)
    expect(out.bars[0]!.high).toBeCloseTo(10.5, 2)
    expect(out.bars[0]!.close).toBe(10.2)
    expect(out.bars[0]!.volume).toBe(4500)
  })

  it('周线按 ISO 周聚合日线', () => {
    const daily: Bar[] = [
      { time: '2026-10-12', open: 10, high: 10.5, low: 9.8, close: 10.2, volume: 100, amount: 1000 },
      { time: '2026-10-13', open: 10.2, high: 11.0, low: 10.1, close: 10.8, volume: 200, amount: 2100 },
      { time: '2026-10-19', open: 10.9, high: 11.2, low: 10.7, close: 11.1, volume: 150, amount: 1650 },
    ]
    const out = resampleBars(daily, '1w')
    expect(out.bars).toHaveLength(2)
    expect(out.bars[0]!.open).toBe(10)
    expect(out.bars[0]!.high).toBe(11)
    expect(out.bars[0]!.close).toBe(10.8)
    expect(out.bars[0]!.volume).toBe(300)
  })

  it('UTC 时间戳按上海日历日归并，不发生跨日漂移', () => {
    // 2026-10-11T16:30:00Z = 2026-10-12 00:30+08:00，与 2026-10-12T01:30:00Z (09:30+08:00) 属同一上海交易日
    const input: Bar[] = [
      { time: '2026-10-11T06:59:00Z', open: 9.8, high: 9.9, low: 9.7, close: 9.8, volume: 500, amount: 4900 },
      { time: '2026-10-11T16:30:00Z', open: 10.0, high: 10.1, low: 9.9, close: 10.0, volume: 1000, amount: 10000 },
      { time: '2026-10-12T01:30:00Z', open: 10.1, high: 10.3, low: 10.0, close: 10.2, volume: 1000, amount: 10200 },
    ]
    const out = resampleBars(input, 'ts')
    expect(out.bars).toHaveLength(2)
    expect(out.vwap[1]!.value).toBe(10.1)
  })

  it('60 分钟聚合遵循 A 股四时段（09:30/10:30/13:00/14:00），不产生 09:30-09:59 残桶', () => {
    const input = [
      minBar('09:30', 10.0, 100),
      minBar('10:15', 10.2, 200),
      minBar('10:30', 10.3, 300),
      minBar('11:29', 10.5, 400),
      minBar('13:00', 10.6, 500),
      minBar('14:00', 10.8, 600),
      minBar('14:59', 10.9, 700),
    ]
    const out = resampleBars(input, '60m')
    expect(out.bars).toHaveLength(4)
    expect(out.bars[0]!.volume).toBe(300) // 09:30 + 10:15
    expect(out.bars[1]!.volume).toBe(700) // 10:30 + 11:29
    expect(out.bars[2]!.volume).toBe(500) // 13:00
    expect(out.bars[3]!.volume).toBe(1300) // 14:00 + 14:59
  })
})

describe('createBarAggregator 增量流式原地聚合（零全量数组克隆）', () => {
  it('ts 模式：流式计算 VWAP、原地更新同分钟 bar 不重复累加量额、跨日自动重置', () => {
    const agg = createBarAggregator('ts')
    const snap0 = agg.snapshot()
    const barsRef = snap0.bars
    const vwapRef = snap0.vwap

    const r1 = agg.push(minBar('09:30', 10.0, 1000, '2026-10-12'))
    expect(r1.action).toBe('append')
    expect(r1.bars).toBe(barsRef)
    expect(r1.vwap).toBe(vwapRef)
    expect(r1.vwapPoint?.value).toBe(10)

    const r2 = agg.push(minBar('09:31', 10.2, 1000, '2026-10-12'))
    expect(r2.action).toBe('append')
    expect(r2.bars).toBe(barsRef)
    expect(r2.vwapPoint?.value).toBe(10.1)

    // 同一分钟 09:31 实时 tick 刷新（量从 1000 增至 3000）：原地更新且不重复累加旧 1000
    const r2Live = agg.push(minBar('09:31', 10.2, 3000, '2026-10-12'))
    expect(r2Live.action).toBe('update')
    expect(r2Live.bars).toBe(barsRef)
    expect(r2Live.bars).toHaveLength(2)
    expect(r2Live.bars[1]!.volume).toBe(3000)
    // (10*1000 + 10.2*3000) / 4000 = 10.15
    expect(r2Live.vwapPoint?.value).toBe(10.15)
    expect(r2Live.vwap).toHaveLength(2)

    // 跨日 2026-10-13：清空旧日数组原地重置
    const rNextDay = agg.push(minBar('09:30', 10.5, 500, '2026-10-13'))
    expect(rNextDay.action).toBe('reset')
    expect(rNextDay.bars).toBe(barsRef)
    expect(rNextDay.bars).toHaveLength(1)
    expect(rNextDay.vwap).toHaveLength(1)
    expect(rNextDay.vwap[0]!.value).toBe(10.5)
  })

  it('5m / 15m / 30m / 60m / 1w 增量结果与 resampleBars 完全等价且数组引用不变', () => {
    const minutes: Bar[] = [
      minBar('09:30', 10.0, 1000, '2026-10-12'),
      minBar('09:31', 10.4, 2000, '2026-10-12'),
      minBar('09:34', 10.2, 1500, '2026-10-12'),
      minBar('09:35', 10.5, 3000, '2026-10-12'),
      minBar('09:46', 10.7, 1200, '2026-10-12'),
      minBar('10:05', 10.6, 800, '2026-10-12'),
      minBar('10:30', 10.9, 900, '2026-10-12'),
      minBar('13:00', 11.0, 1100, '2026-10-12'),
      minBar('14:05', 11.2, 700, '2026-10-12'),
      minBar('09:30', 11.3, 600, '2026-10-13'),
      minBar('09:30', 11.6, 500, '2026-10-19'),
    ]

    for (const freq of ['5m', '15m', '30m', '60m', '1w'] as const) {
      const agg = createBarAggregator(freq)
      const barsRef = agg.snapshot().bars
      for (const b of minutes) {
        const res = agg.push(b)
        expect(res.bars, `freq=${freq} 不应克隆数组`).toBe(barsRef)
      }
      const expected = resampleBars(minutes, freq)
      expect(agg.snapshot().bars, `freq=${freq} 增量应与批处理完全一致`).toEqual(expected.bars)
    }
  })

  it('5m 桶内同一分钟反复更新不重复累加成交量，乱序旧 bar 被忽略', () => {
    const agg = createBarAggregator('5m')
    agg.seed([
      minBar('09:30', 10.0, 1000),
      minBar('09:31', 10.2, 2000),
    ])
    const barsRef = agg.snapshot().bars
    expect(barsRef).toHaveLength(1)
    expect(barsRef[0]!.volume).toBe(3000)

    // 09:31 再次刷新（总量到 2500，高价抬升）
    const live = agg.push(minBar('09:31', 10.5, 2500))
    expect(live.action).toBe('update')
    expect(live.bars).toBe(barsRef)
    expect(live.bars[0]!.volume).toBe(3500)
    expect(live.bars[0]!.high).toBeCloseTo(10.6, 2)
    expect(live.bars[0]!.close).toBe(10.5)

    // 乱序到达的旧 09:30 bar 被忽略
    const stale = agg.push(minBar('09:30', 9.5, 500))
    expect(stale.action).toBe('ignore')
    expect(barsRef[0]!.volume).toBe(3500)
  })
})
