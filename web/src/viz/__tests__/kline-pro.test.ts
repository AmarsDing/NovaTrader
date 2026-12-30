import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { mount, type VueWrapper } from '@vue/test-utils'
import type { ISeriesPrimitive, Time } from 'lightweight-charts'
import {
  createKronosFanPrimitive,
  formatKronosHud,
  kronosPriceBounds,
  parseKronosCloseForecast,
  parseKronosFactorPoints,
  sanitizeFanPoints,
} from '../kline/kronos-fan'
import {
  buildEventSeriesMarkers,
  buildTimeToLogicalMap,
  createSignalOverlayPrimitive,
  resolveChangePoints,
  resolveDivergenceBands,
} from '../kline/overlays'
import {
  buildPriceFormat,
  createDrawingsPrimitive,
  distanceToSegment,
  hitTestDraggablePriceLine,
  hitTestDrawing,
  isPriceLineDraggable,
  roundToTick,
} from '../kline/drawings'
import NtKline from '../NtKline.vue'

const mocks = vi.hoisted(() => {
  const makeSeries = () => ({
    setData: vi.fn(),
    applyOptions: vi.fn(),
    update: vi.fn(),
    createPriceLine: vi.fn((options: unknown) => ({ options })),
    removePriceLine: vi.fn(),
    attachPrimitive: vi.fn(),
    detachPrimitive: vi.fn((prim: { detached?: () => void } | null) => prim?.detached?.()),
    coordinateToPrice: vi.fn((y: number) => 20 - y / 10),
    priceToCoordinate: vi.fn((value: number) => (20 - value) * 10),
  })
  const candle = makeSeries()
  const volume = makeSeries()
  const lineSeriesList: ReturnType<typeof makeSeries>[] = []
  const priceScales: Record<string, { applyOptions: ReturnType<typeof vi.fn> }> = {}
  const custom = { ...makeSeries(), setSeriesOrder: vi.fn() }
  const markers = { setMarkers: vi.fn() }
  const watermark = { applyOptions: vi.fn() }
  const fitContent = vi.fn()
  const timeScaleApplyOptions = vi.fn()
  let crosshairHandler: ((param: { time?: number | string; seriesData: Map<unknown, unknown> }) => void) | null = null
  const panes: {
    addSeries: ReturnType<typeof vi.fn>
    setStretchFactor: ReturnType<typeof vi.fn>
    paneIndex: ReturnType<typeof vi.fn>
    seriesCreated: ReturnType<typeof makeSeries>[]
  }[] = []

  return {
    makeSeries,
    candle,
    volume,
    lineSeriesList,
    priceScales,
    custom,
    markers,
    watermark,
    fitContent,
    timeScaleApplyOptions,
    panes,
    getCrosshairHandler: () => crosshairHandler,
    reset: () => {
      lineSeriesList.length = 0
      for (const k of Object.keys(priceScales)) delete priceScales[k]
      panes.length = 0
      crosshairHandler = null
    },
    defs: { CandlestickSeries: 'Candlestick', HistogramSeries: 'Histogram', LineSeries: 'Line' },
    chart: {
      applyOptions: vi.fn(),
      addSeries: vi.fn(),
      removeSeries: vi.fn(),
      addPane: vi.fn(() => {
        const seriesCreated: ReturnType<typeof makeSeries>[] = []
        const pane = {
          addSeries: vi.fn(() => {
            const s = makeSeries()
            seriesCreated.push(s)
            return s
          }),
          setStretchFactor: vi.fn(),
          paneIndex: vi.fn((): number => panes.indexOf(pane) + 1),
          seriesCreated,
        }
        panes.push(pane)
        return pane
      }),
      removePane: vi.fn((index: number) => {
        panes.splice(index - 1, 1)
      }),
      addCustomSeries: vi.fn(() => custom),
      panes: vi.fn(() => [{}]),
      priceScale: vi.fn((id: string) => {
        if (!priceScales[id]) priceScales[id] = { applyOptions: vi.fn() }
        return priceScales[id]
      }),
      timeScale: vi.fn(() => ({
        fitContent,
        applyOptions: timeScaleApplyOptions,
        options: () => ({ barSpacing: 10 }),
        coordinateToLogical: vi.fn((x: number) => Math.round(x / 10)),
        logicalToCoordinate: vi.fn((logical: number) => logical * 10),
      })),
      subscribeCrosshairMove: vi.fn((cb: (param: { time?: number | string; seriesData: Map<unknown, unknown> }) => void) => {
        crosshairHandler = cb
      }),
      setCrosshairPosition: vi.fn(),
      clearCrosshairPosition: vi.fn(),
      remove: vi.fn(),
    },
  }
})

vi.mock('lightweight-charts', () => ({
  CandlestickSeries: mocks.defs.CandlestickSeries,
  HistogramSeries: mocks.defs.HistogramSeries,
  LineSeries: mocks.defs.LineSeries,
  ColorType: { Solid: 'solid' },
  CrosshairMode: { Normal: 0, Magnet: 1, Hidden: 2, MagnetOHLC: 3 },
  LineStyle: { Solid: 0, Dotted: 1, Dashed: 2 },
  createChart: vi.fn(() => mocks.chart),
  createSeriesMarkers: vi.fn(() => mocks.markers),
  createTextWatermark: vi.fn(() => mocks.watermark),
  customSeriesDefaultOptions: {},
}))

const wrappers: VueWrapper[] = []
let styleEl: HTMLStyleElement

function makeBars(count = 15) {
  return Array.from({ length: count }, (_, i) => {
    const close = 10 + i * 0.4
    return {
      time: `2026-10-${String(i + 1).padStart(2, '0')}`,
      open: close - 0.2,
      high: close + 0.5,
      low: close - 0.5,
      close,
      volume: 1000 + i * 50,
    }
  })
}

function fakeAttach(prim: ISeriesPrimitive<Time>) {
  prim.attached?.({
    chart: {
      timeScale: () => ({
        logicalToCoordinate: (logical: number) => logical * 10,
        options: () => ({ barSpacing: 10 }),
      }),
    },
    series: { priceToCoordinate: (value: number) => (20 - value) * 10 },
    requestUpdate: () => {},
    horzScaleBehavior: {},
  } as unknown as Parameters<NonNullable<ISeriesPrimitive<Time>['attached']>>[0])
}

beforeEach(() => {
  vi.clearAllMocks()
  mocks.reset()
  mocks.chart.addSeries.mockImplementation((def: unknown) => {
    if (def === mocks.defs.LineSeries) {
      const s = mocks.makeSeries()
      mocks.lineSeriesList.push(s)
      return s
    }
    return def === mocks.defs.HistogramSeries ? mocks.volume : mocks.candle
  })
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  )
  styleEl = document.createElement('style')
  styleEl.textContent = `
    :root {
      --nt-bg-0: #111a25; --nt-bg-1: #17212e; --nt-bg-2: #1c2735; --nt-bg-3: #202d3b;
      --nt-border-1: #2a394b; --nt-border-2: #3b4c60;
      --nt-text-0: #f5f8fc; --nt-text-1: #dfe5ec; --nt-text-2: #aeb5bf; --nt-text-3: #9199a4;
      --nt-accent: #5cc3ff; --nt-accent-2: #6a9cfb; --nt-warn: #f9e77b;
      --nt-danger: #f855a2; --nt-success: #4bdbc7; --nt-info: #77c1f0;
      --nt-ai: #bc9dfb; --nt-up: #ff6561; --nt-down: #37b671;
    }
  `
  document.head.append(styleEl)
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  styleEl.remove()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('Kronos 概率扇形锥 primitive 与数据纪律', () => {
  it('sanitizeFanPoints 过滤非法点并按分位数与步数归一，formatKronosHud 缺失保留 null', () => {
    const clean = sanitizeFanPoints([
      { step: 2, p10: 14, p25: 12, p50: 13, p75: 15, p90: 11 },
      { step: 1, p10: 10, p25: 10.5, p50: 11, p75: 11.5, p90: 12 },
      { step: 3, p10: NaN, p25: 12, p50: 13, p75: 14, p90: 15 },
    ])
    expect(clean).toHaveLength(2)
    expect(clean[0].step).toBe(1)
    expect(clean[1].p10).toBe(11)
    expect(clean[1].p90).toBe(15)

    const hudMissing = formatKronosHud({ points: clean, upsideProb: null, volatilityAmp: null })
    expect(hudMissing?.upsidePctText).toBeNull()
    expect(hudMissing?.volAmpText).toBeNull()
    expect(hudMissing?.samples).toBe(30)

    const hudReady = formatKronosHud({ points: clean, upsideProb: 0.68, volatilityAmp: 1.42, samples: 30 })
    expect(hudReady?.upsidePctText).toBe('68%')
    expect(hudReady?.volAmpText).toBe('1.42x')
  })

  it('createKronosFanPrimitive 绘制分隔线、P10–P90 外带、P25–P75 内带与 P50 虚线，并参与 autoscale', () => {
    const prim = createKronosFanPrimitive(() => ({ ai: '#bc9dfb', separator: '#3b4c60' }))
    fakeAttach(prim)
    const payload = {
      anchorLogical: 5,
      anchorPrice: 12,
      points: [
        { step: 1, p10: 11.2, p25: 11.6, p50: 12.2, p75: 12.6, p90: 13.1 },
        { step: 2, p10: 10.8, p25: 11.5, p50: 12.5, p75: 13.2, p90: 14.0 },
      ],
    }
    prim.setForecast(payload)

    expect(kronosPriceBounds(payload)).toEqual({ min: 10.8, max: 14.0 })
    expect(prim.autoscaleInfo?.(0 as never, 10 as never)).toEqual({ priceRange: { minValue: 10.8, maxValue: 14.0 } })

    const fills: string[] = []
    const dashes: number[][] = []
    const ctx = {
      fillStyle: '',
      strokeStyle: '',
      lineWidth: 1,
      save: vi.fn(),
      restore: vi.fn(),
      beginPath: vi.fn(),
      closePath: vi.fn(),
      moveTo: vi.fn(),
      lineTo: vi.fn(),
      arc: vi.fn(),
      setLineDash: vi.fn((d: number[]) => dashes.push([...d])),
      fill() {
        fills.push(this.fillStyle)
      },
      stroke: vi.fn(),
    }
    const view = prim.paneViews?.()[0]
    const renderer = view?.renderer?.() as { draw: (t: unknown) => void } | null
    renderer?.draw({
      useMediaCoordinateSpace: <T>(fn: (s: { context: typeof ctx; mediaSize: { width: number; height: number } }) => T): T =>
        fn({ context: ctx, mediaSize: { width: 600, height: 300 } }),
    })

    // 两层半透明 AI 紫带 + 锚点圆
    expect(fills).toContain('rgba(188, 157, 251, 0.12)')
    expect(fills).toContain('rgba(188, 157, 251, 0.24)')
    // 包含 P50 虚线样式 [5, 4]
    expect(dashes).toContainEqual([5, 4])
  })
})

describe('事件旗标、BOCPD 变点竖线与 OFI/VPIN 背离带', () => {
  it('日终截面忽略其他模型的概率和分位，零概率保留', () => {
    expect(parseKronosCloseForecast([{ name: 'upside_prob', value: 0.4 }])).toBeNull()
    expect(parseKronosCloseForecast([{ name: 'kronos_up_prob', value: 0 }])).toMatchObject({ upsideProb: 0, points: [] })
  })

  it('buildEventSeriesMarkers / resolveChangePoints / resolveDivergenceBands 正确映射语义色与坐标', () => {
    const palette = {
      bg0: '#111',
      bg1: '#222',
      bg2: '#333',
      bg3: '#444',
      border1: '#555',
      border2: '#666',
      text0: '#fff',
      text1: '#eee',
      text2: '#ccc',
      text3: '#999',
      accent: '#5cc3ff',
      accent2: '#6a9cfb',
      warn: '#f9e77b',
      danger: '#f855a2',
      success: '#4bdbc7',
      info: '#77c1f0',
      ai: '#bc9dfb',
      up: '#ff6561',
      down: '#37b671',
    }
    const marks = buildEventSeriesMarkers(
      [
        { time: '2026-10-02', title: '央行降准落地超预期利好', kind: 'policy', sentiment: 'positive' },
        { time: '2026-10-05', title: '算力叙事扩散', kind: 'narrative' },
      ],
      '1d',
      palette,
    )
    expect(marks).toHaveLength(2)
    expect(marks[0]).toMatchObject({ color: '#5cc3ff', position: 'belowBar', shape: 'arrowUp' })
    expect(marks[0].text).toContain('政·')
    expect(marks[1]).toMatchObject({ color: '#bc9dfb', text: '叙·算力叙事扩散' })
    const grouped = buildEventSeriesMarkers([
      { time: '2026-10-02', title: '公告' },
      { time: '2026-10-02', title: '风险', kind: 'risk' },
      { time: '2026-10-05', title: '范围外' },
    ], '1d', palette, buildTimeToLogicalMap(['2026-10-02']))
    expect(grouped).toHaveLength(1)
    expect(grouped[0]).toMatchObject({ text: '警×2', color: palette.danger })

    const timeMap = buildTimeToLogicalMap(['2026-10-01', '2026-10-02', '2026-10-03', '2026-10-04'])
    const cps = resolveChangePoints([{ time: '2026-10-03', probability: 0.86 }], '1d', timeMap)
    expect(cps).toEqual([{ logical: 2, label: 'BOCPD 86%', severity: 'danger' }])

    const bands = resolveDivergenceBands(
      [{ fromTime: '2026-10-02', toTime: '2026-10-04', reason: 'ofi_negative' }],
      '1d',
      timeMap,
    )
    expect(bands).toEqual([{ fromLogical: 1, toLogical: 3, tone: 'warn', label: 'OFI背离' }])

    const prim = createSignalOverlayPrimitive(() => palette)
    fakeAttach(prim)
    prim.setOverlays({ changePoints: cps, divergenceBands: bands })

    const rectFills: string[] = []
    const texts: string[] = []
    const ctx = {
      fillStyle: '',
      strokeStyle: '',
      lineWidth: 1,
      font: '',
      textBaseline: 'top',
      save: vi.fn(),
      restore: vi.fn(),
      beginPath: vi.fn(),
      moveTo: vi.fn(),
      lineTo: vi.fn(),
      stroke: vi.fn(),
      strokeRect: vi.fn(),
      setLineDash: vi.fn(),
      measureText: (t: string) => ({ width: t.length * 6 }),
      fillRect() {
        rectFills.push(this.fillStyle)
      },
      fillText(t: string) {
        texts.push(t)
      },
    }
    const renderer = prim.paneViews?.()[0]?.renderer?.() as { draw: (t: unknown) => void } | null
    renderer?.draw({
      useMediaCoordinateSpace: <T>(fn: (s: { context: typeof ctx; mediaSize: { width: number; height: number } }) => T): T =>
        fn({ context: ctx, mediaSize: { width: 500, height: 300 } }),
    })
    expect(rectFills).toContain('rgba(249, 231, 123, 0.1)')
    expect(texts).toContain('BOCPD 86%')
  })
})

describe('轻量画线工具与可拖拽价格线纯函数', () => {
  it('roundToTick & buildPriceFormat 区分 3 位 ETF/可转债 与 2 位普通 A 股', () => {
    expect(buildPriceFormat('510300.SH')).toEqual({ type: 'price', precision: 3, minMove: 0.001 })
    expect(buildPriceFormat('113050.SH')).toEqual({ type: 'price', precision: 3, minMove: 0.001 })
    expect(buildPriceFormat('600519.SH')).toEqual({ type: 'price', precision: 2, minMove: 0.01 })
    expect(roundToTick(4.1236, '510300.SH')).toBe(4.124)
    expect(roundToTick(15.678, '600519.SH')).toBe(15.68)
  })

  it('hitTestDraggablePriceLine 仅命中止损/止盈/预警等可拖拽线，成本/挂单默认锁定', () => {
    const lines = [
      { id: 'c1', kind: 'cost' as const, price: 12 },
      { id: 'sl1', kind: 'stop_loss' as const, price: 11 },
      { id: 'al1', kind: 'alert' as const, price: 13 },
    ]
    expect(isPriceLineDraggable(lines[0])).toBe(false)
    expect(isPriceLineDraggable(lines[1])).toBe(true)

    const priceToCoord = (p: number) => (20 - p) * 10
    // y=80 对应 price=12（cost 不可拖）→ null
    expect(hitTestDraggablePriceLine(80, lines, priceToCoord)).toBeNull()
    // y=92 靠近 price=11（y=90，距离 2px <= 7px）→ 命中止损线
    expect(hitTestDraggablePriceLine(92, lines, priceToCoord)?.id).toBe('sl1')
    expect(distanceToSegment(5, 5, 0, 0, 10, 0)).toBe(5)

    // DrawingsPrimitive 绘制趋势线和拖拽预览不报错
    const prim = createDrawingsPrimitive(() => ({
      bg0: '#111', bg1: '#222', bg2: '#333', bg3: '#444', border1: '#555', border2: '#666',
      text0: '#fff', text1: '#eee', text2: '#ccc', text3: '#999', accent: '#5cc3ff', accent2: '#6a9cfb',
      warn: '#f9e77b', danger: '#f855a2', success: '#4bdbc7', info: '#77c1f0', ai: '#bc9dfb', up: '#ff6561', down: '#37b671',
    }))
    fakeAttach(prim)
    prim.setState({
      drawings: [
        { id: 'hl-1', type: 'hline', price: 12.345, label: '支撑' },
        { id: 'tl-1', type: 'trendline', fromLogical: 1, fromPrice: 10, toLogical: 5, toPrice: 13 },
      ],
      draftTrendline: null,
      dragPreview: { lineId: 'sl1', kind: 'stop_loss', price: 10.85, label: '止损线' },
      symbol: '510300.SH',
    })
    const drawnTexts: string[] = []
    const ctx = {
      fillStyle: '', strokeStyle: '', lineWidth: 1, font: '', textBaseline: 'middle',
      save: vi.fn(), restore: vi.fn(), beginPath: vi.fn(), moveTo: vi.fn(), lineTo: vi.fn(),
      arc: vi.fn(), fill: vi.fn(), stroke: vi.fn(), fillRect: vi.fn(), strokeRect: vi.fn(),
      setLineDash: vi.fn(), measureText: (t: string) => ({ width: t.length * 6 }),
      fillText: (t: string) => drawnTexts.push(t),
    }
    const renderer = prim.paneViews?.()[0]?.renderer?.() as { draw: (t: unknown) => void } | null
    renderer?.draw({
      useMediaCoordinateSpace: <T>(fn: (s: { context: typeof ctx; mediaSize: { width: number; height: number } }) => T): T =>
        fn({ context: ctx, mediaSize: { width: 500, height: 300 } }),
    })
    expect(drawnTexts.some((t) => t.includes('12.345'))).toBe(true)
    expect(drawnTexts.some((t) => t.includes('松手预填试算'))).toBe(true)
  })
})

describe('NtKline Pro 端到端集成行为', () => {
  it('支持 3 位小数 ETF priceFormat、动态工具栏切换副图与 updateLast 同步续算主/副图', async () => {
    const bars = makeBars(15)
    const wrapper = mount(NtKline, {
      props: {
        bars,
        symbol: '510300.SH',
        factors: bars.map((b, i) => ({ time: b.time, values: { ofi: i % 2 === 0 ? 10 : -5 } })),
      },
    })
    wrappers.push(wrapper)

    // ETF 3 位小数 priceFormat 传入 CandlestickSeries
    expect(mocks.chart.addSeries).toHaveBeenCalledWith(
      'Candlestick',
      expect.objectContaining({ priceFormat: { type: 'price', precision: 3, minMove: 0.001 } }),
    )

    // 点击工具条中的 KDJ 芯片，客户端即时计算并开启副图
    const kdjBtn = wrapper.findAll('.nt-kline-pill').find((b) => b.text().trim() === 'KDJ')
    expect(kdjBtn).toBeDefined()
    await kdjBtn!.trigger('click')
    expect(mocks.panes.length).toBe(1)
    const kdjSeries = mocks.panes[0].seriesCreated
    expect(kdjSeries).toHaveLength(3)

    // updateLast 同步更新主图 K 线、MA5 与激活的 KDJ 副图序列
    const api = wrapper.vm as unknown as {
      updateLast: (bar: (typeof bars)[0], patch?: Record<string, number | null>) => boolean
    }
    const nextBar = { time: '2026-10-16', open: 15.8, high: 16.5, low: 15.6, close: 16.2, volume: 2200 }
    expect(api.updateLast(nextBar)).toBe(true)
    expect(mocks.candle.update).toHaveBeenLastCalledWith(expect.objectContaining({ time: '2026-10-16', close: 16.2 }))
    expect(mocks.lineSeriesList[0].update).toHaveBeenCalled()
    expect(kdjSeries[0].update).toHaveBeenCalledWith(expect.objectContaining({ time: '2026-10-16' }))
    expect(kdjSeries[1].update).toHaveBeenCalledWith(expect.objectContaining({ time: '2026-10-16' }))
    expect(kdjSeries[2].update).toHaveBeenCalledWith(expect.objectContaining({ time: '2026-10-16' }))
  })

  it('Kronos 扇形锥开关 + 左上角 HUD 徽章（有数显概率与倍数，缺数显 NtMissing）', async () => {
    const bars = makeBars(10)
    const wrapper = mount(NtKline, {
      props: {
        bars,
        kronos: {
          upsideProb: 0.67,
          volatilityAmp: 1.35,
          samples: 30,
          points: [
            { step: 1, p10: 13.0, p25: 13.4, p50: 13.9, p75: 14.3, p90: 14.8 },
            { step: 2, p10: 12.8, p25: 13.5, p50: 14.2, p75: 14.9, p90: 15.5 },
          ],
        },
      },
    })
    wrappers.push(wrapper)

    expect(mocks.candle.attachPrimitive).toHaveBeenCalledTimes(1)
    const hud = wrapper.find('.nt-kline__kronos-hud')
    expect(hud.exists()).toBe(true)
    expect(hud.text()).toContain('上涨概率')
    expect(hud.text()).toContain('67%')
    expect(hud.text()).toContain('波动放大')
    expect(hud.text()).toContain('1.35x')
    expect(hud.find('.nt-hint').exists()).toBe(true)

    // 数据缺失时显示 NtMissing（—），绝不伪造 0% / 0.00x
    await wrapper.setProps({ kronos: { upsideProb: null, volatilityAmp: null, points: [] } })
    expect(wrapper.find('.nt-kline__kronos-hud').text()).toContain('—')
    expect(wrapper.find('.nt-kline__kronos-hud').text()).not.toContain('0%')

    // 点击 Kronos 独立开关芯片可关闭 HUD 与卸载 primitive
    const kronosBtn = wrapper.find('.nt-kline-pill--ai')
    await kronosBtn.trigger('click')
    expect(wrapper.find('.nt-kline__kronos-hud').exists()).toBe(false)
    expect(wrapper.emitted('toggle-kronos')?.[0]).toEqual([false])
  })

  it('拖拽止损线松手发出 adjust-price-line（绝不自动下单），按 Esc 取消不发出事件', async () => {
    const bars = makeBars(10)
    const wrapper = mount(NtKline, {
      props: {
        bars,
        symbol: '600519.SH',
        interactiveLines: [{ id: 'sl-1', kind: 'stop_loss', price: 11, refId: 'POS-99', title: '止损线' }],
      },
    })
    wrappers.push(wrapper)
    const zone = wrapper.element.querySelector('.nt-kline') as HTMLElement
    const fire = (type: string, x: number, y: number) =>
      zone.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX: x, clientY: y }))

    // price=11 -> y=(20-11)*10=90；拖到 y=105 -> price=20-10.5=9.5
    fire('pointerdown', 40, 90)
    fire('pointermove', 40, 105)
    fire('pointerup', 40, 105)
    await nextTick()

    const emitted = wrapper.emitted('adjust-price-line')
    expect(emitted).toHaveLength(1)
    expect(emitted?.[0]?.[0]).toEqual({
      id: 'sl-1',
      kind: 'stop_loss',
      refId: 'POS-99',
      symbol: '600519.SH',
      oldPrice: 11,
      newPrice: 9.5,
      title: '止损线',
    })

    // 拖拽中途按 Esc 取消：不发出 adjust-price-line
    fire('pointerdown', 40, 90)
    fire('pointermove', 40, 115)
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    fire('pointerup', 40, 115)
    await nextTick()
    expect(wrapper.emitted('adjust-price-line')).toHaveLength(1)
  })

  it('趋势线首点后或水平线落点前右击仅取消，不写图形或弹出价格菜单', async () => {
    const wrapper = mount(NtKline, { props: { bars: makeBars(10) } })
    wrappers.push(wrapper)
    const zone = wrapper.get('.nt-kline')
    for (const label of ['趋势线', '水平线']) {
      const tool = wrapper.get(`button[aria-label="${label}"]`)
      await tool.trigger('click')
      if (label === '趋势线') await zone.trigger('pointerdown', { button: 0, clientX: 20, clientY: 80 })
      await zone.trigger('pointerdown', { button: 2, clientX: 40, clientY: 60 })
      await zone.trigger('contextmenu', { button: 2, clientX: 40, clientY: 60 })
      expect(tool.attributes('aria-pressed')).toBe('false')
      expect(wrapper.emitted('update:drawings')).toBeUndefined()
      expect(document.querySelector('[role="menu"]')).toBeNull()
    }
  })

  it('因子与预测未返回时显示缺失状态，允许关闭等待', async () => {
    const wrapper = mount(NtKline, { props: { bars: makeBars(10), kronosEnabled: false } })
    wrappers.push(wrapper)
    for (const label of ['OFI', 'VPIN', 'Kronos']) {
      const btn = wrapper.findAll('.nt-kline-pill').find((b) => b.text() === label)!
      await btn.trigger('click')
      if (label === 'Kronos') await wrapper.setProps({ kronosEnabled: true })
      expect(btn.text()).toContain(label === 'Kronos' ? '暂无预测' : '暂无数据')
      await btn.trigger('click')
      expect(btn.attributes('aria-pressed')).toBe('false')
    }
  })

  it('画线工具可落点水平线/趋势线并发出 update:drawings，支持一键清空', async () => {
    const bars = makeBars(10)
    const wrapper = mount(NtKline, { props: { bars, symbol: '600519.SH' } })
    wrappers.push(wrapper)
    const zone = wrapper.element.querySelector('.nt-kline') as HTMLElement
    const fire = (type: string, x: number, y: number) =>
      zone.dispatchEvent(new MouseEvent(type, { bubbles: true, clientX: x, clientY: y }))

    const hlineBtn = wrapper.findAll('.nt-kline-pill').find((b) => b.text().trim() === '水平线')
    await hlineBtn!.trigger('click')
    fire('pointerdown', 30, 80) // price=12
    await nextTick()

    const updates = wrapper.emitted('update:drawings')
    expect(updates).toHaveLength(1)
    expect(updates?.[0]?.[0]).toHaveLength(1)
    expect((updates?.[0]?.[0] as { type: string; price: number }[])[0]).toMatchObject({ type: 'hline', price: 12 })

    const clearBtn = wrapper.findAll('.nt-kline-pill').find((b) => b.text().trim() === '清空')
    expect(clearBtn).toBeDefined()
    await clearBtn!.trigger('click')
    expect(wrapper.emitted('update:drawings')?.[1]?.[0]).toEqual([])
  })

  it('多图联动：双向同步 crosshairTime 且防循环回流', async () => {
    const bars = makeBars(10)
    const wrapper = mount(NtKline, { props: { bars } })
    wrappers.push(wrapper)

    // 1. 内部鼠标移动发出 crosshair 与 update:crosshairTime
    const handler = mocks.getCrosshairHandler()
    expect(handler).not.toBeNull()
    const seriesData = new Map<unknown, unknown>([[mocks.candle, { close: 11.2 }]])
    handler!({ time: '2026-10-04', seriesData })
    expect(wrapper.emitted('update:crosshairTime')?.[0]).toEqual(['2026-10-04'])
    expect(wrapper.emitted('crosshair')?.[0]).toEqual(['2026-10-04', 11.2])

    // 2. 外部传入 crosshairTime 调用 setCrosshairPosition
    await wrapper.setProps({ crosshairTime: '2026-10-05' })
    expect(mocks.chart.setCrosshairPosition).toHaveBeenCalledWith(11.6, '2026-10-05', mocks.candle)

    // 3. 外部置 null 清除十字线
    await wrapper.setProps({ crosshairTime: null })
    expect(mocks.chart.clearCrosshairPosition).toHaveBeenCalled()
  })

  it('副图芯片响应式高亮：挂载含后端指标时立即高亮，无后端指标时单击一次即开启 MACD', async () => {
    const bars = makeBars(12)
    const indicators = bars.map((b, i) => ({
      time: b.time,
      ma5: null,
      ma10: null,
      ma20: null,
      dif: 0.1 * i,
      dea: 0.05 * i,
      macd: i % 2 === 0 ? 0.2 : -0.2,
      rsi6: 50 + i,
    }))

    // 场景 A：带后端指标挂载，MACD 与 RSI6 芯片立即高亮且 aria-pressed="true"
    const wWithInd = mount(NtKline, { props: { bars, indicators } })
    wrappers.push(wWithInd)
    await nextTick()
    const macdChipA = wWithInd.findAll('.nt-kline-pill').find((b) => b.text().trim() === 'MACD')!
    const rsiChipA = wWithInd.findAll('.nt-kline-pill').find((b) => b.text().trim() === 'RSI6')!
    expect(macdChipA.classes()).toContain('is-active')
    expect(macdChipA.attributes('aria-pressed')).toBe('true')
    expect(rsiChipA.classes()).toContain('is-active')
    expect(rsiChipA.attributes('aria-pressed')).toBe('true')
    wWithInd.unmount()
    wrappers.pop()

    // 场景 B：无后端指标挂载，MACD 初始未激活，单击一次即开启副图（无需点两次）
    mocks.reset()
    const wNoInd = mount(NtKline, { props: { bars } })
    wrappers.push(wNoInd)
    await nextTick()
    const macdChipB = wNoInd.findAll('.nt-kline-pill').find((b) => b.text().trim() === 'MACD')!
    expect(macdChipB.classes()).not.toContain('is-active')
    expect(macdChipB.attributes('aria-pressed')).toBe('false')
    expect(mocks.panes).toHaveLength(0)

    await macdChipB.trigger('click')
    expect(mocks.panes).toHaveLength(1)
    expect(macdChipB.classes()).toContain('is-active')
    expect(macdChipB.attributes('aria-pressed')).toBe('true')

    // 再次单击关闭
    await macdChipB.trigger('click')
    expect(mocks.panes).toHaveLength(0)
    expect(macdChipB.classes()).not.toContain('is-active')
  })

  it('动态切换 plotConfig 能启用原本默认关闭的主/副图并按新结构重建同名副图', async () => {
    const bars = makeBars(25)
    const factors = bars.map((b, i) => ({ time: b.time, values: { ofi: i % 2 === 0 ? 15 : -8 } }))
    const wrapper = mount(NtKline, { props: { bars, factors } })
    wrappers.push(wrapper)
    await nextTick()

    const bollChip = () => wrapper.findAll('.nt-kline-pill').find((b) => b.text().trim() === 'BOLL')!
    const ofiChip = () => wrapper.findAll('.nt-kline-pill').find((b) => b.text().trim() === 'OFI')!
    expect(bollChip().attributes('aria-pressed')).toBe('false')
    expect(ofiChip().attributes('aria-pressed')).toBe('false')

    // 动态传入新 plotConfig：开启 BOLL + OFI，并修改同名 rsi 副图参数与参考线（70/30）
    await wrapper.setProps({
      plotConfig: {
        mainPlot: {
          boll: { label: 'BOLL', kind: 'band', compute: 'boll', params: { period: 20, stdDev: 2 }, color: 'accent2', visible: true },
        },
        subplots: {
          ofi: {
            label: 'OFI',
            stretchFactor: 0.22,
            visible: true,
            series: [{ id: 'ofi', column: 'ofi', type: 'histogram', color: 'up', upColor: 'up', downColor: 'down' }],
          },
          rsi: {
            label: 'RSI14',
            stretchFactor: 0.25,
            visible: true,
            compute: 'rsi',
            params: { period: 14 },
            series: [{ id: 'rsi14', column: 'rsi14', type: 'line', color: 'warn' }],
            guides: [
              { price: 70, color: 'text3', lineStyle: 'dotted' },
              { price: 30, color: 'text3', lineStyle: 'dotted' },
            ],
          },
        },
      },
    })
    await nextTick()

    expect(bollChip().attributes('aria-pressed')).toBe('true')
    expect(ofiChip().attributes('aria-pressed')).toBe('true')
    // 2 个新建副图：按配置键顺序 rsi（重建为 RSI14）居首，ofi 居次
    expect(mocks.panes).toHaveLength(2)
    const rsiPane = mocks.panes[0]
    expect(rsiPane.seriesCreated[0].createPriceLine).toHaveBeenCalledWith(expect.objectContaining({ price: 70 }))
    expect(rsiPane.seriesCreated[0].createPriceLine).toHaveBeenCalledWith(expect.objectContaining({ price: 30 }))

    // updateLast 使用最新的 managed.spec 更新重建后的 rsi14 序列
    const api = wrapper.vm as unknown as { updateLast: (bar: (typeof bars)[0]) => boolean }
    api.updateLast({ time: '2026-10-26', open: 19.8, high: 20.5, low: 19.6, close: 20.3, volume: 3000 })
    expect(rsiPane.seriesCreated[0].update).toHaveBeenCalledWith(expect.objectContaining({ time: '2026-10-26' }))
  })

  it('手动关闭 Kronos 后刷新 props.kronos 不应强行重开，且关闭时复位 rightOffset', async () => {
    const bars = makeBars(10)
    const forecast1 = {
      upsideProb: 0.65,
      volatilityAmp: 1.25,
      samples: 30,
      points: [
        { step: 1, p10: 13.0, p25: 13.4, p50: 13.9, p75: 14.3, p90: 14.8 },
        { step: 2, p10: 12.8, p25: 13.5, p50: 14.2, p75: 14.9, p90: 15.5 },
      ],
    }
    const wrapper = mount(NtKline, { props: { bars, kronos: forecast1 } })
    wrappers.push(wrapper)
    expect(mocks.timeScaleApplyOptions).toHaveBeenLastCalledWith({ rightOffset: 12 })

    // 用户手动关闭 Kronos：复位 rightOffset=0
    await wrapper.find('.nt-kline-pill--ai').trigger('click')
    expect(wrapper.find('.nt-kline__kronos-hud').exists()).toBe(false)
    expect(mocks.timeScaleApplyOptions).toHaveBeenLastCalledWith({ rightOffset: 0 })

    // 后端推来新一轮 Kronos 预测：不得违背用户意图自动重新打开
    await wrapper.setProps({
      kronos: { ...forecast1, upsideProb: 0.72 },
    })
    await nextTick()
    expect(wrapper.find('.nt-kline__kronos-hud').exists()).toBe(false)
    expect(mocks.candle.attachPrimitive).toHaveBeenCalledTimes(1)

    // 父级显式变更 kronosEnabled 可重新同步状态
    await wrapper.setProps({ kronosEnabled: false })
    await wrapper.setProps({ kronosEnabled: true })
    await nextTick()
    expect(wrapper.find('.nt-kline__kronos-hud').exists()).toBe(true)
  })

  it('拖拽止损线在画布外松手（window pointerup）或取消（window pointercancel）均正常收口', async () => {
    const bars = makeBars(10)
    const wrapper = mount(NtKline, {
      props: {
        bars,
        symbol: '600519.SH',
        interactiveLines: [{ id: 'sl-out', kind: 'stop_loss', price: 11, title: '止损线' }],
      },
    })
    wrappers.push(wrapper)
    const zone = wrapper.element.querySelector('.nt-kline') as HTMLElement

    // 在画布内按下并拖动，在 window 上松手（模拟拖出画布边界释放）
    zone.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, clientX: 40, clientY: 90 }))
    zone.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, clientX: 40, clientY: 110 }))
    window.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, clientX: 40, clientY: 110 }))
    await nextTick()

    expect(wrapper.emitted('adjust-price-line')).toHaveLength(1)
    expect(wrapper.emitted('adjust-price-line')?.[0]?.[0]).toMatchObject({ id: 'sl-out', oldPrice: 11, newPrice: 9 })

    // pointercancel 中断拖拽：不发出 adjust-price-line
    zone.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, clientX: 40, clientY: 90 }))
    zone.dispatchEvent(new MouseEvent('pointermove', { bubbles: true, clientX: 40, clientY: 120 }))
    window.dispatchEvent(new Event('pointercancel'))
    window.dispatchEvent(new MouseEvent('pointerup', { bubbles: true, clientX: 40, clientY: 120 }))
    await nextTick()
    expect(wrapper.emitted('adjust-price-line')).toHaveLength(1)
  })

  it('parseKronosFactorPoints 解析多步与单步 p10..p90 因子并过滤缺值', () => {
    const multi = parseKronosFactorPoints([
      { name: 'kronos_h2_p10', value: 11.2 },
      { name: 'kronos_h2_p25', value: 11.8 },
      { name: 'kronos_h2_p50', value: 12.5 },
      { name: 'kronos_h2_p75', value: 13.1 },
      { name: 'kronos_h2_p90', value: 13.9 },
      { name: 'kronos_h1_p10', value: 11.5 },
      { name: 'kronos_h1_p25', value: 11.9 },
      { name: 'kronos_h1_p50', value: 12.2 },
      { name: 'kronos_h1_p75', value: 12.6 },
      { name: 'kronos_h1_p90', value: 13.0 },
      { name: 'kronos_h3_p10', value: null },
    ])
    expect(multi).toHaveLength(2)
    expect(multi[0]).toMatchObject({ step: 1, p10: 11.5, p50: 12.2, p90: 13.0 })
    expect(multi[1]).toMatchObject({ step: 2, p10: 11.2, p50: 12.5, p90: 13.9 })

    const single = parseKronosFactorPoints([
      { name: 'p10', value: 9.5 },
      { name: 'p25', value: 9.8 },
      { name: 'p50', value: 10.2 },
      { name: 'p75', value: 10.6 },
      { name: 'p90', value: 11.0 },
      { name: 'horizon', value: 5 },
    ])
    expect(single).toHaveLength(1)
    expect(single[0]).toMatchObject({ step: 5, p10: 9.5, p50: 10.2, p90: 11.0 })
  })

  it('OHLCV + 指标 + 副图十字线图例实时跟随悬停并移出回落末根，且 MA5/10/20 客户端自动回补对齐芯片', async () => {
    const bars = makeBars(22)
    const wrapper = mount(NtKline, {
      props: {
        bars,
        symbol: '600519.SH',
      },
    })
    wrappers.push(wrapper)
    await nextTick()

    // 1. 蜡烛图右侧价格轴留白 scaleMargins 防止 K 线与成交量重叠
    expect(mocks.priceScales.right?.applyOptions).toHaveBeenCalledWith({
      scaleMargins: { top: 0.08, bottom: 0.22 },
    })

    // 2. 无后端 indicators 时，默认激活的 MA5/MA10/MA20 芯片立即由客户端 SMA 回补（芯片与线条零脱节）
    expect(mocks.lineSeriesList[0].setData.mock.lastCall?.[0]?.length).toBeGreaterThan(0)
    expect(mocks.lineSeriesList[1].setData.mock.lastCall?.[0]?.length).toBeGreaterThan(0)
    expect(mocks.lineSeriesList[2].setData.mock.lastCall?.[0]?.length).toBeGreaterThan(0)

    // 3. 默认显示末根 OHLCV + 激活 MA 读数
    const ohlcHud = () => wrapper.find('[data-testid="kline-ohlc-hud"]')
    const indHud = () => wrapper.find('[data-testid="kline-main-ind-hud"]')
    expect(ohlcHud().exists()).toBe(true)
    expect(ohlcHud().text()).toContain('2026-10-22')
    expect(ohlcHud().text()).toContain('量')
    expect(indHud().text()).toContain('MA5')
    expect(indHud().text()).toContain('MA10')
    expect(indHud().text()).toContain('MA20')

    // 4. 开启 MACD 副图：柱状图不显示水平价格线/末值标签，且副图数值图例出现
    const macdChip = wrapper.findAll('.nt-kline-pill').find((b) => b.text().trim() === 'MACD')!
    await macdChip.trigger('click')
    await nextTick()
    expect(mocks.panes[0].addSeries).toHaveBeenCalledWith(
      'Histogram',
      expect.objectContaining({ priceLineVisible: false, lastValueVisible: false }),
    )
    const subHud = () => wrapper.find('[data-testid="kline-sub-hud"]')
    expect(subHud().exists()).toBe(true)
    expect(subHud().text()).toContain('MACD')
    expect(subHud().text()).toContain('DIF')
    expect(subHud().text()).toContain('DEA')

    // 5. 十字线悬停历史 K 线更新 HUD，移出（time=undefined）回落最新 K 线
    const handler = mocks.getCrosshairHandler()!
    handler({ time: '2026-10-08', seriesData: new Map() })
    await nextTick()
    expect(ohlcHud().text()).toContain('2026-10-08')

    handler({ time: undefined, seriesData: new Map() })
    await nextTick()
    expect(ohlcHud().text()).toContain('2026-10-22')
  })

  it('同日连续涨跌停只标注起点，开板后再封重新标注', async () => {
    const bars = [11, 11, 11, 10.8, 11, 9, 9].map((close, i) => ({
      time: `2026-10-20 09:${30 + i}`,
      open: close, high: close, low: close, close, volume: 500,
    }))
    const wrapper = mount(NtKline, { props: { bars, symbol: '600519.SH', freq: '1m', preClose: 10 } })
    wrappers.push(wrapper)
    await nextTick()
    const marks = mocks.markers.setMarkers.mock.lastCall?.[0] as { text?: string }[]
    expect(marks.map((mark) => mark.text)).toEqual(['涨停', '涨停', '跌停'])
  })

  it('分时模式绘制 preClose 0% 虚线基准，并将 priceLines/Kronos/overlays/drawings 保留在 tsLine 上；日内 preClose 区分涨停/跌停/炸板', async () => {
    const intradayBars = [
      { time: '2026-10-20 09:30', open: 10.2, high: 11.0, low: 10.1, close: 10.8, volume: 500 }, // 触涨停回落 -> 炸
      { time: '2026-10-20 09:35', open: 10.8, high: 11.0, low: 10.7, close: 11.0, volume: 600 }, // 涨停封死
      { time: '2026-10-20 09:40', open: 9.2, high: 9.3, low: 9.0, close: 9.0, volume: 700 }, // 跌停封死
    ]
    const wrapper = mount(NtKline, {
      props: {
        bars: intradayBars,
        symbol: '600519.SH',
        freq: '5m',
        preClose: 10,
        cost: { price: 10.5, title: '持仓成本' },
        interactiveLines: [
          { id: 'c-dup', kind: 'cost', price: 10.5, title: '持仓成本' },
          { id: 'sl-1', kind: 'stop_loss', price: 9.5, title: '止损' },
        ],
        kronos: {
          upsideProb: 0.7,
          volatilityAmp: 1.2,
          points: [{ step: 1, p10: 9.8, p25: 10.2, p50: 10.6, p75: 11.0, p90: 11.4 }],
        },
        changePoints: [{ time: '2026-10-20 09:35', probability: 0.85 }],
        drawings: [{ id: 'hl-1', type: 'hline', price: 10.4, label: '支撑' }],
      },
    })
    wrappers.push(wrapper)
    await nextTick()

    // 1. 涨停（warn）与跌停（info）边框区分，炸板不加封板边框但发「炸」marker
    const candleRows = mocks.candle.setData.mock.lastCall?.[0] as { close: number; borderColor?: string }[]
    expect(candleRows[0].borderColor).toBeUndefined()
    expect(candleRows[1].borderColor).toBe('#f9e77b')
    expect(candleRows[2].borderColor).toBe('#77c1f0')
    const setMarkers = mocks.markers.setMarkers.mock.lastCall?.[0] as { text?: string }[]
    expect(setMarkers.some((m) => m.text === '炸')).toBe(true)
    expect(setMarkers.some((m) => m.text === '涨停')).toBe(true)
    expect(setMarkers.some((m) => m.text === '跌停')).toBe(true)
    expect(wrapper.find('[data-testid="kline-limit-badge"]').text()).toBe('跌停')

    // 2. interactiveLines 与 cost 同价 10.5 自动去重（共 2 条线：10.5 + 9.5，而非 3 条）
    const klineLines = mocks.candle.createPriceLine.mock.calls.map((c) => (c[0] as { price: number }).price)
    expect(klineLines.filter((p) => p === 10.5)).toHaveLength(1)
    expect(klineLines).toContain(9.5)

    // 3. 切分时模式：preClose 0% 虚线基准 + 价格线 + Kronos/overlay/drawings 全部挂在可见的 tsLine 上
    await wrapper.setProps({
      mode: 'timeshare',
      freq: '1m',
      vwap: [{ time: '2026-10-20 09:40', value: 10.15 }],
    })
    await nextTick()

    // tsLine 是新建的分时 LineSeries（位于 MA5/10/20 之后）
    const tsSeries = mocks.lineSeriesList.find((s) =>
      s.createPriceLine.mock.calls.some((c) => (c[0] as { title?: string }).title === '昨收 0%'),
    )
    expect(tsSeries).toBeDefined()
    expect(tsSeries!.createPriceLine).toHaveBeenCalledWith(
      expect.objectContaining({ price: 10, lineStyle: 2, title: '昨收 0%' }),
    )
    expect(tsSeries!.createPriceLine).toHaveBeenCalledWith(expect.objectContaining({ price: 9.5 }))
    // Kronos + signal overlay + drawings 3 个 primitive 均随主序列迁至 tsLine
    expect(tsSeries!.attachPrimitive).toHaveBeenCalledTimes(3)
    expect(wrapper.find('[data-testid="kline-ohlc-hud"]').text()).toContain('VWAP')
  })

  it('使用 distanceToSegment 点选单条趋势线/水平线并按 Delete 精准删除', async () => {
    const bars = makeBars(12)
    const initialDrawings = [
      { id: 'tl-1', type: 'trendline' as const, fromLogical: 2, fromPrice: 12, toLogical: 8, toPrice: 15 },
      { id: 'hl-2', type: 'hline' as const, price: 10, label: '底线' },
    ]
    // 纯函数命中校验
    const hitPure = hitTestDrawing(
      50,
      65,
      initialDrawings,
      (l) => l * 10,
      (p) => (20 - p) * 10,
    )
    expect(hitPure?.id).toBe('tl-1')

    const wrapper = mount(NtKline, {
      props: { bars, symbol: '600519.SH', drawings: initialDrawings },
    })
    wrappers.push(wrapper)
    const zone = wrapper.element.querySelector('.nt-kline') as HTMLElement

    // 趋势线中点：logical=5 -> x=50, price=13.5 -> y=(20-13.5)*10=65
    zone.dispatchEvent(new MouseEvent('pointerdown', { bubbles: true, clientX: 50, clientY: 65 }))
    await nextTick()
    expect(wrapper.find('[data-testid="kline-selected-drawing"]').exists()).toBe(true)

    // 按 Delete 键仅删除选中的 tl-1，保留 hl-2
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Delete' }))
    await nextTick()
    expect(wrapper.find('[data-testid="kline-selected-drawing"]').exists()).toBe(false)
    const emitted = wrapper.emitted('update:drawings')
    expect(emitted).toHaveLength(1)
    expect(emitted?.[0]?.[0]).toEqual([initialDrawings[1]])
  })
})
