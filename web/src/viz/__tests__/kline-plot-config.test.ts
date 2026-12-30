import { describe, expect, it } from 'vitest'
import {
  computeBoll,
  computeEMA,
  computeKDJ,
  computeMACD,
  computeRSI,
  computeSMA,
  computeVolumeRatio,
  computeVWAP,
  evaluateMainPlot,
  evaluateMainPlotLast,
  evaluateSubplot,
  evaluateSubplotLast,
  normalizePlotConfig,
  type NormalizedBarRow,
  type PlotConfig,
} from '../kline/plot-config'

function makeBars(closes: number[]): NormalizedBarRow[] {
  return closes.map((close, idx) => ({
    time: `2026-10-${String(idx + 1).padStart(2, '0')}`,
    open: close - 0.3,
    high: close + 0.8,
    low: close - 0.7,
    close,
    volume: 1000 + idx * 100,
    amount: (1000 + idx * 100) * close,
  }))
}

describe('kline/plot-config 纯计算与声明式配置', () => {
  it('normalizePlotConfig 保留默认配置并合并自定义策略因子列', () => {
    const custom: PlotConfig = {
      mainPlot: {
        strategy_alpha: { label: 'Alpha线', kind: 'line', column: 'alpha_ma', color: 'ai', visible: true },
      },
      subplots: {
        custom_sig: {
          label: '筹码动量',
          stretchFactor: 0.2,
          visible: true,
          series: [{ id: 'mom', column: 'chip_mom', type: 'histogram', color: 'up', upColor: 'up', downColor: 'down' }],
        },
      },
    }
    const norm = normalizePlotConfig(custom)
    expect(norm.mainPlot.map((s) => s.id)).toContain('ma5')
    expect(norm.mainPlot.map((s) => s.id)).toContain('boll')
    expect(norm.mainPlot.map((s) => s.id)).toContain('strategy_alpha')
    expect(norm.subplots.map((s) => s.id)).toContain('macd')
    expect(norm.subplots.map((s) => s.id)).toContain('ofi')
    expect(norm.subplots.map((s) => s.id)).toContain('vpin')
    expect(norm.subplots.map((s) => s.id)).toContain('custom_sig')
  })

  it('SMA / EMA / BOLL / VWAP 严格遵守预热期返回 null（不伪造 0）', () => {
    const closes = [10, 11, 12, 13, 14, 15]
    const sma5 = computeSMA(closes, 5)
    expect(sma5.slice(0, 4)).toEqual([null, null, null, null])
    expect(sma5[4]).toBeCloseTo(12, 6)
    expect(sma5[5]).toBeCloseTo(13, 6)

    const ema3 = computeEMA(closes, 3)
    expect(ema3[0]).toBe(10)
    expect(ema3[1]).toBeCloseTo(10.5, 6)

    const boll = computeBoll(closes, 5, 2)
    expect(boll.mid[3]).toBeNull()
    expect(boll.mid[4]).toBeCloseTo(12, 6)
    expect(boll.upper[4]!).toBeGreaterThan(boll.mid[4]!)
    expect(boll.lower[4]!).toBeLessThan(boll.mid[4]!)

    const bars = makeBars(closes)
    const vwap = computeVWAP(bars)
    expect(vwap[0]).toBeCloseTo(10, 6)
    expect(vwap[5]!).toBeGreaterThan(12)
  })

  it('日线 VWAP 缺指标时按当日成交额和量回补，增量更新不带入历史累计值', () => {
    const bars = makeBars([10, 15, 20, 31])
    bars[1].amount = null
    bars[2].volume = 0
    bars[3].amount = 39000
    const spec = normalizePlotConfig().mainPlot.find((s) => s.id === 'vwap')!
    expect(computeVWAP(bars, '1d')).toEqual([10, null, null, 30])
    expect(evaluateMainPlot(spec, bars, new Map(), new Map(), true, '1d').main).toEqual([
      { time: bars[0].time, value: 10 },
      { time: bars[3].time, value: 30 },
    ])
    expect(evaluateMainPlotLast(spec, bars, undefined, '1d').main).toBe(30)
    expect(evaluateMainPlotLast(spec, bars, { vwap: 30.1 }, '1d').main).toBe(30.1)
  })

  it('跨日分钟 VWAP 从首笔成交重算，午休不清零，周线仍保留窗口口径', () => {
    const bars = makeBars([10, 20, 30, 40])
    const seconds = [14 * 3600, 86400 + 34200, 86400 + 34800, 86400 + 46800]
    bars.forEach((b, i) => { b.time = seconds[i] })
    bars[1].volume = 0
    const vwap = normalizePlotConfig().mainPlot.find((s) => s.id === 'vwap')!
    const expected = (30 * 1200 + 40 * 1300) / 2500
    expect(computeVWAP(bars, '5m')).toEqual([10, null, 30, expected])
    expect(evaluateMainPlotLast(vwap, bars, undefined, '60m').main).toBe(expected)
    expect(computeVWAP(bars, '1w')).toEqual(computeVWAP(bars))
  })

  it('日线 BOLL 缺指标时按样本标准差回补，增量与整图一致', () => {
    const bars = makeBars([10, 11, 12])
    const boll = { ...normalizePlotConfig().mainPlot.find((s) => s.id === 'boll')!, params: { period: 3, stdDev: 2 } }
    const data = evaluateMainPlot(boll, bars, new Map(), new Map(), true, '1d')
    expect(data.upper[0].value).toBe(13)
    expect(data.lower[0].value).toBe(9)
    expect(evaluateMainPlotLast(boll, bars, undefined, '1d')).toEqual({ upper: 13, mid: 11, lower: 9 })
  })

  it('MACD / RSI / KDJ / 量比在有效窗口输出数值且无数据时返 null', () => {
    const closes = Array.from({ length: 30 }, (_, i) => 10 + Math.sin(i / 3) * 2 + i * 0.2)
    const bars = makeBars(closes)

    const macd = computeMACD(closes)
    expect(macd.dif[29]).not.toBeNull()
    expect(macd.dea[29]).not.toBeNull()
    expect(macd.macd[29]).toBeCloseTo((macd.dif[29]! - macd.dea[29]!) * 2, 6)

    const rsi = computeRSI(closes, 6)
    expect(rsi[5]).toBeNull()
    expect(rsi[6]!).toBeGreaterThanOrEqual(0)
    expect(rsi[6]!).toBeLessThanOrEqual(100)

    const kdj = computeKDJ(bars, 9, 3, 3)
    expect(kdj.k[7]).toBeNull()
    expect(kdj.k[8]).not.toBeNull()
    expect(kdj.j[8]).toBeCloseTo(3 * kdj.k[8]! - 2 * kdj.d[8]!, 6)

    const vr = computeVolumeRatio(bars, 5)
    expect(vr[4]).toBeNull()
    expect(vr[5]!).toBeGreaterThan(1)
  })

  it('evaluateMainPlot & evaluateSubplot 支持任意自定义因子列并透传缺失', () => {
    const bars = makeBars([10, 11, 12, 13, 14, 15])
    const factorByTime = new Map<string | number, Record<string, number | null | undefined>>([
      ['2026-10-01', { custom_ma: 9.9, ofi: 120, vpin: 0.45 }],
      ['2026-10-02', { custom_ma: null, ofi: -80, vpin: 0.92 }],
      ['2026-10-03', { custom_ma: 11.5, ofi: 55, vpin: null }],
    ])

    const norm = normalizePlotConfig({
      mainPlot: { custom_ma: { label: '自定义', kind: 'line', column: 'custom_ma', color: 'ai', visible: true } },
    })
    const customMain = norm.mainPlot.find((s) => s.id === 'custom_ma')!
    const mainRes = evaluateMainPlot(customMain, bars, new Map(), factorByTime, false)
    // null 点跳过，不伪造 0
    expect(mainRes.main).toEqual([
      { time: '2026-10-01', value: 9.9 },
      { time: '2026-10-03', value: 11.5 },
    ])

    const ofiSpec = norm.subplots.find((s) => s.id === 'ofi')!
    const subRes = evaluateSubplot(ofiSpec, bars, new Map(), factorByTime, false)
    expect(subRes.hasData).toBe(true)
    expect(subRes.seriesData.ofi).toHaveLength(3)
    expect(subRes.seriesData.ofi[1]).toEqual({ time: '2026-10-02', value: -80 })
  })

  it('evaluateMainPlotLast & evaluateSubplotLast 增量续算主图与副图末点', () => {
    const bars = makeBars(Array.from({ length: 25 }, (_, i) => 10 + i * 0.5))
    const norm = normalizePlotConfig(null)
    const bollSpec = norm.mainPlot.find((s) => s.id === 'boll')!
    const bollLast = evaluateMainPlotLast(bollSpec, bars)
    expect(bollLast.mid).not.toBeNull()
    expect(bollLast.upper!).toBeGreaterThan(bollLast.mid!)

    const macdSpec = norm.subplots.find((s) => s.id === 'macd')!
    const macdLast = evaluateSubplotLast(macdSpec, bars)
    expect(macdLast.dif).not.toBeNull()
    expect(macdLast.dea).not.toBeNull()
    expect(macdLast.macd).not.toBeNull()

    // 显式 factorPatch 优先于客户端估算（支持 OFI/VPIN/后端实时因子推送）
    const vpinSpec = norm.subplots.find((s) => s.id === 'vpin')!
    expect(evaluateSubplotLast(vpinSpec, bars, { vpin: 0.94 })).toEqual({ vpin: 0.94 })
    expect(evaluateSubplotLast(vpinSpec, bars)).toEqual({})
  })

  it('严守「没取到 != 0」：bar.close 为 null 时绝不伪造 0 混入 MA/EMA/BOLL/MACD/RSI 计算', () => {
    const barsWithNull: NormalizedBarRow[] = [
      { time: '2026-10-01', open: 10, high: 11, low: 9, close: 10, volume: 100 },
      { time: '2026-10-02', open: 10, high: 11, low: 9, close: 11, volume: 100 },
      { time: '2026-10-03', open: null, high: null, low: null, close: null, volume: null },
      { time: '2026-10-04', open: 12, high: 13, low: 11, close: 12, volume: 100 },
      { time: '2026-10-05', open: 13, high: 14, low: 12, close: 13, volume: 100 },
      { time: '2026-10-06', open: 14, high: 15, low: 13, close: 14, volume: 100 },
      { time: '2026-10-07', open: 15, high: 16, low: 14, close: 15, volume: 100 },
    ]
    const closes = barsWithNull.map((r) => r.close)
    const sma3 = computeSMA(closes, 3)
    // 含 null 窗口（索引 2/3/4）必须返回 null，不可把 null 当 0 算均值；后续连续 3 根有效值（12/13/14）恢复精确值 13
    expect(sma3[2]).toBeNull()
    expect(sma3[3]).toBeNull()
    expect(sma3[4]).toBeNull()
    expect(sma3[5]).toBeCloseTo(13, 6)

    const ema3 = computeEMA(closes, 3)
    expect(ema3[2]).toBeNull()
    expect(ema3[3]!).toBeGreaterThan(10)

    const boll3 = computeBoll(closes, 3, 2)
    expect(boll3.mid[4]).toBeNull()
    expect(boll3.mid[5]).toBeCloseTo(13, 6)

    const macd = computeMACD(closes, 3, 5, 2)
    expect(macd.dif[2]).toBeNull()
    expect(macd.macd[2]).toBeNull()

    const rsi = computeRSI(closes, 3)
    expect(rsi[2]).toBeNull()

    // evaluateMainPlotLast 在尾窗含 null close 时返回 null，不伪造 0
    const norm = normalizePlotConfig(null)
    const ma5Spec = norm.mainPlot.find((s) => s.id === 'ma5')!
    expect(evaluateMainPlotLast(ma5Spec, barsWithNull.slice(0, 6))).toEqual({ main: null })

    // evaluateMainPlot 过滤 null 输出点，绝不输出 0
    const ma3Spec = { id: 'ma3', label: 'MA3', kind: 'line' as const, compute: 'ma' as const, params: { period: 3 }, color: 'accent' as const }
    const evaluated = evaluateMainPlot(ma3Spec, barsWithNull, new Map(), new Map(), true)
    expect(evaluated.main.every((pt) => pt.value >= 12)).toBe(true)
    expect(evaluated.main.map((pt) => pt.time)).toEqual(['2026-10-06', '2026-10-07'])
  })
})
