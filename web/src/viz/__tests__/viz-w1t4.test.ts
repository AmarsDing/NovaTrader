import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { mount, shallowMount, type VueWrapper } from '@vue/test-utils'
import type { ISeriesPrimitive, Time } from 'lightweight-charts'
import type { CausalEdge, CausalNode } from '@/api/causal'
import type { EquityPoint } from '@/api/backtest'
import type { DeskTicket } from '@/view/decision-desk'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtMissing from '@/ui/NtMissing.vue'
import NtSkeleton from '@/ui/NtSkeleton.vue'
import NtAttributionWaterfall from '../NtAttributionWaterfall.vue'
import NtCarBoxplot, { type CarStudyInput } from '../NtCarBoxplot.vue'
import NtCausalGraph from '../NtCausalGraph.vue'
import NtConvictionRadar from '../NtConvictionRadar.vue'
import NtDepthBoard from '../NtDepthBoard.vue'
import NtEChart from '../NtEChart.vue'
import NtEmotionPath from '../NtEmotionPath.vue'
import NtEquityCurve, { type EquityTradePin } from '../NtEquityCurve.vue'
import NtGauge from '../NtGauge.vue'
import NtHeatmap from '../NtHeatmap.vue'
import NtKline from '../NtKline.vue'
import NtMissFunnelHistory from '../NtMissFunnelHistory.vue'
import NtPipelineTopology from '../NtPipelineTopology.vue'
import NtSectorBar from '../NtSectorBar.vue'
import NtSectorDist from '../NtSectorDist.vue'
import NtSparkline from '../NtSparkline.vue'
import { formatDragMetrics, hitTestDrawing } from '../kline/drawings'
import { createKronosFanPrimitive } from '../kline/kronos-fan'
import { createSignalOverlayPrimitive } from '../kline/overlays'

const echartHandlers = new Map<string, (params: unknown) => void>()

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
  const markersInstances: Array<{ host: unknown; setMarkers: ReturnType<typeof vi.fn> }> = []
  const watermark = { applyOptions: vi.fn() }
  const fitContent = vi.fn()
  const timeScaleApplyOptions = vi.fn()
  const panes: Array<{
    addSeries: ReturnType<typeof vi.fn>
    setStretchFactor: ReturnType<typeof vi.fn>
    paneIndex: ReturnType<typeof vi.fn>
    seriesCreated: ReturnType<typeof makeSeries>[]
  }> = []

  const echartInstance = {
    setOption: vi.fn(),
    clear: vi.fn(),
    resize: vi.fn(),
    dispose: vi.fn(),
    on: vi.fn((event: string, cb: (params: unknown) => void) => {
      echartHandlers.set(event, cb)
    }),
    getZr: () => ({
      storage: { getDisplayList: () => [] },
      refreshImmediately: vi.fn(),
    }),
  }

  return {
    makeSeries,
    candle,
    volume,
    lineSeriesList,
    priceScales,
    custom,
    markersInstances,
    watermark,
    fitContent,
    timeScaleApplyOptions,
    panes,
    echartInstance,
    reset: () => {
      lineSeriesList.length = 0
      markersInstances.length = 0
      for (const k of Object.keys(priceScales)) delete priceScales[k]
      panes.length = 0
      echartHandlers.clear()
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
        timeToCoordinate: vi.fn((t: string | number) => (typeof t === 'string' ? Number(t.slice(-2)) * 10 : null)),
      })),
      subscribeCrosshairMove: vi.fn(),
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
  createSeriesMarkers: vi.fn((host: unknown) => {
    const inst = { host, setMarkers: vi.fn() }
    mocks.markersInstances.push(inst)
    return inst
  }),
  createTextWatermark: vi.fn(() => mocks.watermark),
  customSeriesDefaultOptions: {},
}))

vi.mock('echarts/core', () => ({
  use: vi.fn(),
  init: vi.fn(() => mocks.echartInstance),
}))

const wrappers: VueWrapper[] = []
let styleEl: HTMLStyleElement
let resizeCallbacks: Array<() => void> = []

beforeEach(() => {
  vi.clearAllMocks()
  mocks.reset()
  resizeCallbacks = []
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
      constructor(cb: () => void) {
        resizeCallbacks.push(cb)
      }
      observe() {}
      disconnect() {}
    },
  )
  styleEl = document.createElement('style')
  styleEl.textContent = `
    :root {
      --nt-bg-0: #0d1520; --nt-bg-1: #141e2b; --nt-bg-2: #1a2636; --nt-bg-3: #1f2d3e;
      --nt-border-0: rgba(168, 202, 244, 0.08);
      --nt-border-1: rgba(168, 202, 244, 0.14);
      --nt-border-2: rgba(168, 202, 244, 0.24);
      --nt-chart-grid: rgba(168, 202, 244, 0.06);
      --nt-overlay-bg: rgba(24, 35, 50, 0.88);
      --nt-text-0: #f5f8fc; --nt-text-1: #dfe5ec; --nt-text-2: #aeb5bf; --nt-text-3: #9199a4;
      --nt-accent: #5cc3ff; --nt-accent-2: #6a9cfb; --nt-warn: #f9e77b;
      --nt-danger: #f855a2; --nt-success: #4bdbc7; --nt-info: #77c1f0;
      --nt-ai: #bc9dfb; --nt-up: #ff6561; --nt-down: #37b671;
      --nt-font-sans: 'Inter', sans-serif;
      --nt-font-mono: 'IBM Plex Mono', monospace;
    }
  `
  document.head.append(styleEl)
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  styleEl.remove()
  document.body.innerHTML = ''
  document.documentElement.removeAttribute('data-motion')
  document.documentElement.removeAttribute('data-visual-quality')
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

function sampleBars(count = 6) {
  return Array.from({ length: count }, (_, i) => {
    const close = 10 + i * 0.2
    return {
      time: `2026-10-20 09:${String(30 + i).padStart(2, '0')}`,
      open: close - 0.1,
      high: close + 0.15,
      low: close - 0.15,
      close,
      volume: 1000 + i * 100,
      amount: (1000 + i * 100) * close,
    }
  })
}

describe('NtKline W1-T4 增强：网格/十字线/右键菜单/分时VWAP/Esc守卫/筹码量分布', () => {
  it('使用 --nt-chart-grid 细网格、p.border1 右轴线、p.bg3 十字线标签背景与涨跌停参考带', () => {
    const w = mount(NtKline, {
      props: {
        bars: sampleBars(5),
        symbol: '600519.SH',
        freq: '1m',
        preClose: 10,
      },
    })
    wrappers.push(w)

    const themeCall = mocks.chart.applyOptions.mock.lastCall?.[0] as {
      grid: { vertLines: { color: string }; horzLines: { color: string } }
      crosshair: { vertLine: { labelBackgroundColor: string }; horzLine: { labelBackgroundColor: string } }
      rightPriceScale: { borderColor: string }
    }
    expect(themeCall.grid.vertLines.color.replace(/\s+/g, '')).toBe('rgba(168,202,244,0.06)')
    expect(themeCall.crosshair.vertLine.labelBackgroundColor).toBe('#1f2d3e')
    expect(themeCall.crosshair.horzLine.labelBackgroundColor).toBe('#1f2d3e')
    expect(themeCall.rightPriceScale.borderColor.replace(/\s+/g, '')).toBe('rgba(168,202,244,0.14)')

    // 涨停 11.00 与跌停 9.00 参考线已生成
    const levelTitles = mocks.candle.createPriceLine.mock.calls.map((c) => (c[0] as { title?: string }).title)
    expect(levelTitles).toContain('涨停')
    expect(levelTitles).toContain('跌停')
  })

  it('右键弹出按价位锚定 NtContextMenu 并与可见工具条完全镜像（买/卖/预警/尺度/磁吸/重置）', async () => {
    const w = mount(NtKline, {
      props: { bars: sampleBars(5), symbol: '600519.SH', freq: '1m' },
      attachTo: document.body,
    })
    wrappers.push(w)

    const zone = w.element.querySelector('.nt-kline') as HTMLElement
    // y=80 -> price=12.00
    zone.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 120, clientY: 80 }))
    await nextTick()
    await nextTick()

    const menu = document.body.querySelector('[role="menu"]')
    expect(menu).not.toBeNull()
    expect(menu?.textContent).toContain('限价买入 @ 12.00')
    expect(menu?.textContent).toContain('限价卖出 @ 12.00')
    expect(menu?.textContent).toContain('添加价格预警 @ 12.00')
    expect(menu?.textContent).toContain('对数坐标')

    const buyItem = Array.from(document.body.querySelectorAll<HTMLButtonElement>('[role="menuitem"]')).find((b) =>
      b.textContent?.includes('限价买入'),
    )
    buyItem!.click()
    await nextTick()
    expect(w.emitted('quick-order')?.[0]?.[0]).toEqual({ side: 'buy', price: 12, symbol: '600519.SH' })

    // 可见工具条同样支持切换坐标尺度、磁吸、重置与快捷买/卖
    await w.find('[data-testid="kline-scale-btn"]').trigger('click')
    expect(w.emitted('scale-mode-change')?.[0]).toEqual(['log'])
    expect(mocks.priceScales.right.applyOptions).toHaveBeenCalledWith({ mode: 1 })

    await w.find('[data-testid="kline-magnet-btn"]').trigger('click')
    expect(mocks.chart.applyOptions).toHaveBeenLastCalledWith({ crosshair: { mode: 0 } })

    const beforeFit = mocks.fitContent.mock.calls.length
    await w.find('[data-testid="kline-reset-btn"]').trigger('click')
    expect(mocks.fitContent.mock.calls.length).toBe(beforeFit + 1)

    await w.find('[data-testid="kline-quick-sell"]').trigger('click')
    expect(w.emitted('quick-order')?.[1]?.[0]).toMatchObject({ side: 'sell', symbol: '600519.SH' })
  })

  it('分时模式客户端回补 computeVWAP、updateLast 增量续算 VWAP 并重新绑定 markersApi 到 tsLine', async () => {
    const bars = sampleBars(4)
    const w = mount(NtKline, {
      props: {
        bars,
        symbol: '600519.SH',
        freq: '1m',
        mode: 'timeshare',
        preClose: 10,
        markers: [{ time: bars[1].time, text: '买点' }],
      },
    })
    wrappers.push(w)
    await nextTick()

    // markersApi 重新绑定到可见的 tsLine（而非隐藏的 candle）
    expect(mocks.markersInstances.length).toBeGreaterThanOrEqual(2)
    const latestMarkers = mocks.markersInstances[mocks.markersInstances.length - 1]!
    expect(latestMarkers.host).not.toBe(mocks.candle)
    expect(latestMarkers.setMarkers).toHaveBeenLastCalledWith(
      expect.arrayContaining([expect.objectContaining({ text: '买点' })]),
    )

    // 未传 props.vwap 时客户端 computeVWAP 自动回补 vwapLine
    const vwapSeries = mocks.lineSeriesList[mocks.lineSeriesList.length - 1]!
    expect(vwapSeries.setData.mock.lastCall?.[0]).toHaveLength(4)

    // updateLast 不带 factorPatch.vwap 时也能增量计算并更新 vwapLine
    const api = w.vm as unknown as { updateLast: (bar: (typeof bars)[0]) => boolean }
    expect(
      api.updateLast({
        time: '2026-10-20 09:34',
        open: 10.7,
        high: 10.9,
        low: 10.6,
        close: 10.8,
        volume: 1500,
        amount: 16200,
      }),
    ).toBe(true)
    expect(vwapSeries.update).toHaveBeenCalled()
  })

  it('Esc 守卫：存在 aria-modal="true" 或 defaultPrevented 时绝不误清画线与测量框', async () => {
    const w = mount(NtKline, {
      props: {
        bars: sampleBars(5),
        symbol: '600519.SH',
        measure: true,
        drawings: [{ id: 'hl-1', type: 'hline', price: 10.5, label: '支撑' }],
      },
      attachTo: document.body,
    })
    wrappers.push(w)

    // 激活画线工具
    const hlineBtn = w.findAll('.nt-kline-pill').find((b) => b.text().trim() === '水平线')!
    await hlineBtn.trigger('click')
    expect(hlineBtn.attributes('aria-pressed')).toBe('true')

    // 存在模态框时按 Esc 不应取消画线工具
    const modal = document.createElement('div')
    modal.setAttribute('aria-modal', 'true')
    document.body.appendChild(modal)
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    await nextTick()
    expect(hlineBtn.attributes('aria-pressed')).toBe('true')

    // 移除模态框但事件已被 defaultPrevented 同样不清空
    modal.remove()
    const prevented = new KeyboardEvent('keydown', { key: 'Escape', cancelable: true })
    prevented.preventDefault()
    window.dispatchEvent(prevented)
    await nextTick()
    expect(hlineBtn.attributes('aria-pressed')).toBe('true')

    // 正常 Esc 取消画线工具
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', cancelable: true }))
    await nextTick()
    expect(hlineBtn.attributes('aria-pressed')).toBe('false')
  })

  it('隐藏工具栏时由外部开关绘制和移除筹码峰与四条成本线，保留行情序列', async () => {
    const w = mount(NtKline, {
      props: {
        bars: sampleBars(8), symbol: '600519.SH', showToolbar: false, volumeProfileEnabled: false,
        chipBands: { peakPrice: 10.5, cost70Lo: 10.2, cost70Hi: 10.8, cost90Lo: 10.1, cost90Hi: 10.9 },
      },
    })
    wrappers.push(w)
    const summary = '[data-testid="kline-chip-summary"]'
    expect(w.find(summary).exists()).toBe(false)
    const { createPriceLine, removePriceLine, setData } = mocks.candle
    createPriceLine.mockClear()
    setData.mockClear()
    await w.setProps({ volumeProfileEnabled: true })
    expect(w.get(summary).text()).toContain('10.50')
    expect(createPriceLine.mock.calls.map(([options]) => options)).toMatchObject([
      { title: '筹码峰', price: 10.5 },
      { title: '70%下沿', price: 10.2 },
      { title: '70%上沿', price: 10.8 },
      { title: '90%下沿', price: 10.1 },
      { title: '90%上沿', price: 10.9 },
    ])
    const lines = createPriceLine.mock.results.map(result => result.value)
    await w.setProps({ volumeProfileEnabled: false })
    expect(w.find(summary).exists()).toBe(false)
    for (const line of lines) expect(removePriceLine).toHaveBeenCalledWith(line)
    expect(setData).not.toHaveBeenCalled()
    await w.setProps({ volumeProfileEnabled: true, chipBands: null })
    expect(w.find('[data-testid="kline-volume-profile"]').exists()).toBe(true)
    await w.setProps({ volumeProfileEnabled: false })
    expect(w.find('[data-testid="kline-volume-profile"]').exists()).toBe(false)
  })

  it('支持诚实标量筹码带与显式标注的「可见K线成交量分布」', async () => {
    const w = mount(NtKline, {
      props: { bars: sampleBars(8), symbol: '600519.SH', freq: '1m' },
    })
    wrappers.push(w)

    const vpBtn = w.findAll('.nt-kline-pill').find((b) => b.text().trim() === '量分布')!
    await vpBtn.trigger('click')
    await nextTick()
    expect(w.find('[data-testid="kline-volume-profile"]').exists()).toBe(true)
    expect(w.find('[data-testid="kline-volume-profile"]').text()).toContain('可见K线成交量分布')

    // 传入真实标量筹码带后，切换为诚实标量线与摘要（缺项显 —）
    await w.setProps({
      chipBands: { peakPrice: 10.5, cost70Lo: 10.2, cost70Hi: 10.8, cost90Lo: null, cost90Hi: null },
    })
    await nextTick()
    expect(w.find('[data-testid="kline-volume-profile"]').exists()).toBe(false)
    expect(w.find('[data-testid="kline-chip-summary"]').text()).toContain('10.50')
    expect(w.find('[data-testid="kline-chip-summary"]').text()).toContain('—')
  })

  it('纯函数校验：视口门控 Kronos autoscaleInfo、BOCPD tagY 错层防重叠、时间锚定趋势线与拖拽 Δ%/R:R', () => {
    // 1. Kronos autoscaleInfo 在滚动远离预测锚点时返回 null
    const kPrim = createKronosFanPrimitive(() => ({ ai: '#bc9dfb', separator: '#3b4c60' }))
    kPrim.setForecast({
      anchorLogical: 50,
      anchorPrice: 12,
      points: [{ step: 1, p10: 11, p25: 11.5, p50: 12.2, p75: 12.8, p90: 13.5 }],
    })
    expect(kPrim.autoscaleInfo?.(0 as never, 20 as never)).toBeNull()
    expect(kPrim.autoscaleInfo?.(40 as never, 55 as never)).toEqual({ priceRange: { minValue: 11, maxValue: 13.5 } })

    // 2. BOCPD 标签错层（相邻两个变点 tagY 自动分行不重叠）
    const oPrim = createSignalOverlayPrimitive(() => ({
      bg0: '#111', bg1: '#222', bg2: '#333', bg3: '#444', border1: '#555', border2: '#666',
      text0: '#fff', text1: '#eee', text2: '#ccc', text3: '#999', accent: '#5cc3ff', accent2: '#6a9cfb',
      warn: '#f9e77b', danger: '#f855a2', success: '#4bdbc7', info: '#77c1f0', ai: '#bc9dfb', up: '#ff6561', down: '#37b671',
    }))
    ;(oPrim as ISeriesPrimitive<Time>).attached?.({
      chart: { timeScale: () => ({ logicalToCoordinate: (l: number) => l * 10, options: () => ({ barSpacing: 10 }) }) },
      series: {},
      requestUpdate: () => {},
      horzScaleBehavior: {},
    } as unknown as Parameters<NonNullable<ISeriesPrimitive<Time>['attached']>>[0])
    oPrim.setOverlays({
      changePoints: [
        { logical: 10, label: 'BOCPD 85%', severity: 'danger' },
        { logical: 11, label: 'BOCPD 72%', severity: 'warn' },
      ],
      divergenceBands: [],
    })
    const drawnYs: number[] = []
    const ctx = {
      fillStyle: '', strokeStyle: '', lineWidth: 1, font: '', textBaseline: 'top',
      save: vi.fn(), restore: vi.fn(), beginPath: vi.fn(), moveTo: vi.fn(), lineTo: vi.fn(),
      stroke: vi.fn(), strokeRect: vi.fn(), fillRect: vi.fn(), setLineDash: vi.fn(),
      measureText: (t: string) => ({ width: t.length * 6 }),
      fillText: (_t: string, _x: number, y: number) => drawnYs.push(y),
    }
    const renderer = oPrim.paneViews?.()[0]?.renderer?.() as { draw: (t: unknown) => void }
    renderer.draw({
      useMediaCoordinateSpace: <T>(fn: (s: { context: typeof ctx; mediaSize: { width: number; height: number } }) => T): T =>
        fn({ context: ctx, mediaSize: { width: 500, height: 300 } }),
    })
    expect(drawnYs).toHaveLength(2)
    expect(drawnYs[1]).toBeGreaterThan(drawnYs[0])

    // 3. 时间锚定趋势线命中与拖拽 Δ%/R:R 格式
    const hit = hitTestDrawing(
      150,
      70,
      [{ id: 'tl-t', type: 'trendline', fromLogical: 0, fromPrice: 12, toLogical: 1, toPrice: 14, fromTime: '2026-10-10', toTime: '2026-10-20' }],
      (l) => l * 10,
      (p) => (20 - p) * 10,
      7,
      (t) => Number(String(t).slice(-2)) * 10,
    )
    expect(hit?.id).toBe('tl-t')

    const metrics = formatDragMetrics({
      lineId: 'sl-1',
      kind: 'stop_loss',
      price: 9.5,
      oldPrice: 9.8,
      entryPrice: 10,
      takePrice: 11.5,
      label: '止损线',
    })
    expect(metrics).toContain('Δ-5.00%')
    expect(metrics).toContain('R:R 1:3.00')
  })
})

describe('NtDepthBoard W1-T4 增强：封单情报/价格笼子/volume=null守卫/倒挂锁盘/最小量柱', () => {
  it('仅在涨停或跌停封死时渲染封单情报条（封单额/封流比/封成比），常态 0px 零渲染', () => {
    // 常态：不渲染封单条
    const normal = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        preClose: 10,
        asks: [{ price: 10.02, volume: 100 }],
        bids: [{ price: 10.01, volume: 200 }],
      },
    })
    wrappers.push(normal)
    expect(normal.find('[data-testid="depth-seal-banner"]').exists()).toBe(false)

    // 涨停封死：bid1 = 11.00, volume = 50000 手 -> 封单额 = 11 * 50000 * 100 = 55,000,000 (5500万)
    const sealed = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        preClose: 10,
        circMv: 1_100_000_000, // 11亿 -> 封流比 5.00%
        dayTurnover: null, // 缺失 -> 封成比 '—'
        asks: [],
        bids: [{ price: 11.0, volume: 50_000 }],
      },
    })
    wrappers.push(sealed)
    const banner = sealed.find('[data-testid="depth-seal-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('涨停封单')
    expect(banner.text()).toContain('5.00%')
    expect(banner.text()).toContain('—')
  })

  it('价格笼子分割线、越界降暗、volume===null 委比守卫、倒挂/锁盘警示与最小 2% 量柱', () => {
    // volume===null 绝不当 0 参与委比计算
    const nullVol = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        asks: [{ price: 10.02, volume: 100 }],
        bids: [{ price: 10.01, volume: null }],
      },
    })
    wrappers.push(nullVol)
    expect(nullVol.findAllComponents(NtMissing)).toHaveLength(2)

    // 价格笼子 + 倒挂警示 + 极小正量保持 >=2% 宽度
    const caged = mount(NtDepthBoard, {
      props: {
        symbol: '600519.SH',
        preClose: 10,
        cageUp: 10.2,
        cageDown: 9.8,
        asks: [
          { price: 10.0, volume: 1 }, // ask1 < bid1 -> 倒挂
          { price: 10.25, volume: 10_000 }, // 超过买笼上限
        ],
        bids: [
          { price: 10.05, volume: 100 },
          { price: 9.75, volume: 100 }, // 低于卖笼下限
        ],
      },
    })
    wrappers.push(caged)
    expect(caged.find('[data-testid="depth-cage-up"]').exists()).toBe(true)
    expect(caged.find('[data-testid="depth-cage-down"]').exists()).toBe(true)
    expect(caged.findAll('.nt-depth__row--out-cage')).toHaveLength(2)
    expect(caged.find('.nt-depth__spread').classes()).toContain('is-crossed')
    expect(caged.find('.nt-depth__spread').text()).toContain('倒挂')
    // 卖1 volume=1 vs max=10000 -> 宽度保底 2%
    const askBars = caged.findAll('.nt-depth__bar--ask')
    expect(askBars[1].attributes('style')).toContain('width: 2%')
  })
})

describe('全量 Viz 零「没取到=0」与机构级交互升级', () => {
  it('NtGauge: null/NaN 且 min<0 时不绘弧线也不拼单位，且无内联 transition', () => {
    const w = mount(NtGauge, { props: { value: null, min: -10, max: 100, unit: '%', label: '偏离' } })
    wrappers.push(w)
    expect(w.findAll('path')).toHaveLength(1) // 仅轨道，无着色弧
    expect(w.find('.nt-gauge__value').text()).toBe('—')
    expect(w.find('.nt-gauge__value').text()).not.toContain('%')
  })

  it('NtSectorBar / NtSectorDist: null 省略柱条不染涨色，0 染 text3，空数据用 NtEmpty', () => {
    const bar = shallowMount(NtSectorBar, {
      props: {
        rows: [
          { name: '算力', avgPct: null },
          { name: '银行', avgPct: 0 },
          { name: '半导体', avgPct: 2.1 },
        ],
      },
    })
    wrappers.push(bar)
    const opt = bar.getComponent(NtEChart).props('option') as {
      series: Array<{ data: Array<{ value: number | null; itemStyle: { color: string } }> }>
    }
    expect(opt.series[0].data[0].value).toBeNull()
    expect(opt.series[0].data[0].itemStyle.color).toBe('#9199a4')
    expect(opt.series[0].data[1].itemStyle.color).toBe('#9199a4')
    expect(opt.series[0].data[2].itemStyle.color).toBe('#ff6561')

    const emptyBar = mount(NtSectorBar, { props: { rows: [] } })
    wrappers.push(emptyBar)
    expect(emptyBar.findComponent(NtEmpty).exists()).toBe(true)

    const emptyDist = mount(NtSectorDist, { props: { rows: [] } })
    wrappers.push(emptyDist)
    expect(emptyDist.findComponent(NtEmpty).exists()).toBe(true)
  })

  it('NtSparkline: 跨 null 断点拆分折线，平直线垂直居中', () => {
    const gapped = mount(NtSparkline, { props: { values: [1, 2, null, 3, 4], width: 100, height: 20 } })
    wrappers.push(gapped)
    expect(gapped.findAll('polyline')).toHaveLength(2)

    const flat = mount(NtSparkline, { props: { values: [5, 5, 5], width: 100, height: 20 } })
    wrappers.push(flat)
    expect(flat.find('polyline').attributes('points')).toContain(',10.0')
  })

  it('NtConvictionRadar: 未评分信号放入待评分托盘（绝不画到 (60,55)）', async () => {
    const unscored: DeskTicket = {
      id: 'SIG-U1',
      book: 'SIM',
      strategyVersionId: 'v1',
      traceId: 't1',
      lane: 'pending',
      symbol: '000001.SZ',
      name: '平安银行',
      side: 'buy',
      strategy: 'demo',
      score: null,
      ruleScore: null,
      aiScore: null,
      degraded: true,
      highValue: false,
      status: 'pending',
      tradeDate: '2026-12-05',
      time: '',
      entry: null,
      entryLow: null,
      entryHigh: null,
      stop: null,
      take: null,
      atr: null,
      exitPrice: null,
      closedAt: '',
      exitKind: '',
      hasPnl: false,
      pnlPct: null,
      holdingDays: null,
      validUntil: '',
      holdDaysMax: 3,
      votes: [],
      objections: [],
      reasons: [],
      reason: '',
      evidence: [],
      risk: { requestedPct: null, allowedPct: null, rule: '', note: '' },
      closedNote: '',
    }
    const w = mount(NtConvictionRadar, { props: { tickets: [unscored], selectedId: '' } })
    wrappers.push(w)
    expect(w.findAll('.bubble')).toHaveLength(0)
    expect(w.find('.radar-unranked').exists()).toBe(true)
    expect(w.find('.radar-unranked').text()).toContain('平安银行')
    await w.find('.radar-unranked__chip').trigger('click')
    expect(w.emitted('select')?.[0]).toEqual(['SIG-U1'])
  })

  it('NtHeatmap: 对称 vmax、显式 visualMap 图例与 NtEmpty 空态', () => {
    const w = shallowMount(NtHeatmap, {
      props: {
        xLabels: ['A', 'B'],
        yLabels: ['X'],
        cells: [
          { x: 'A', y: 'X', value: 3.5 },
          { x: 'B', y: 'X', value: -1.2 },
        ],
      },
    })
    wrappers.push(w)
    const opt = w.getComponent(NtEChart).props('option') as {
      visualMap: { show: boolean; min: number; max: number }
    }
    expect(opt.visualMap.show).toBe(true)
    expect(opt.visualMap.min).toBe(-3.5)
    expect(opt.visualMap.max).toBe(3.5)

    const empty = mount(NtHeatmap, { props: { cells: [], xLabels: [], yLabels: [] } })
    wrappers.push(empty)
    expect(empty.findComponent(NtEmpty).exists()).toBe(true)
  })

  it('NtEquityCurve: 累计收益差跨量纲计算、第3同步副图与可点击成交图钉 select-trade', () => {
    const pts: EquityPoint[] = [
      { day: '2026-12-01', equity: 100_000, benchmark: 3000, drawdown: 0 },
      { day: '2026-12-02', equity: 108_000, benchmark: 3060, drawdown: -0.02 },
    ]
    const pin: EquityTradePin = { id: 'T1', day: '2026-12-02', symbol: '600519.SH', side: 'buy', label: '建仓' }
    const w = mount(NtEquityCurve, {
      props: {
        points: pts,
        scaleMode: 'absolute',
        ribbon: [
          { day: '2026-12-01', rollingSharpe: 1.2, regime: 'TREND' },
          { day: '2026-12-02', rollingSharpe: 1.45, regime: 'TREND' },
        ],
        tradePins: [pin],
      },
    })
    wrappers.push(w)

    const opt = w.getComponent(NtEChart).props('option') as {
      grid: unknown[]
      tooltip: { formatter: (params: unknown) => string }
    }
    expect(opt.grid).toHaveLength(3)
    const tip = opt.tooltip.formatter([{ dataIndex: 1 }])
    // 策略累计 +8.00%，基准累计 +2.00% -> 累计超额 +6.00%（而非错误的 3429%）
    expect(tip).toContain('+6.00%')
    expect(tip).toContain('tabular-nums')

    echartHandlers.get('click')?.({ data: { tradePin: pin } })
    expect(w.emitted('select-trade')?.[0]).toEqual([pin])
  })

  it('NtEmotionPath: loading=true 且 points 空时渲染骨架（即使 ready=true）', () => {
    const w = mount(NtEmotionPath, { props: { points: [], ready: true, loading: true } })
    wrappers.push(w)
    expect(w.findComponent(NtSkeleton).exists()).toBe(true)
  })

  it('NtCarBoxplot: 支持显式 winRateFormat 与 merge-only 动效切换', async () => {
    const study: CarStudyInput = {
      sampleN: 10,
      t1: { sampleN: 10, p25: 0.01, median: 0.02, p75: 0.03, winRate: 0.5 },
      t5: { sampleN: 10, p25: 0.01, median: 0.03, p75: 0.04, winRate: 0.6 },
      t20: { sampleN: 10, p25: 0.01, median: 0.04, p75: 0.05, winRate: 0.7 },
    }
    const w = mount(NtCarBoxplot, { props: { study, winRateFormat: 'pct' } })
    wrappers.push(w)
    await nextTick()
    expect(w.text()).toContain('1%') // 0.5 in pct mode rounds to 1%, NOT 50%

    const beforeCalls = mocks.echartInstance.setOption.mock.calls.length
    document.documentElement.dataset.motion = 'reduced'
    await new Promise<void>((r) => queueMicrotask(r))
    await nextTick()
    expect(mocks.echartInstance.setOption.mock.calls.length).toBe(beforeCalls + 1)
    expect(mocks.echartInstance.setOption.mock.lastCall).toEqual([{ animation: false }])
  })

  it('NtCausalGraph: .graph-inspector 提供可见边改写入口且动效切换不重置 roam', async () => {
    const nodes: CausalNode[] = [
      { id: 1, nodeKey: 'a', nodeType: 'event', name: 'A', aliases: [], validFrom: '', validTo: null },
      { id: 2, nodeKey: 'b', nodeType: 'sector', name: 'B', aliases: [], validFrom: '', validTo: null },
    ]
    const edges: CausalEdge[] = [
      {
        id: 11, srcNodeId: 1, dstNodeId: 2, srcKey: 'a', dstKey: 'b', srcName: 'A', dstName: 'B',
        relationType: 'boost', polarity: 1, weight: 0.8, lagDays: 1, source: 'seed', confidence: 0.9,
        validFrom: '', validTo: null, recordedAt: '',
      },
    ]
    const w = mount(NtCausalGraph, { props: { nodes, edges, rootKey: 'a' } })
    wrappers.push(w)

    expect(w.find('.graph-inspector').exists()).toBe(true)
    // 点击边在可见检查栏内显示禁用/调权按钮
    echartHandlers.get('click')?.({ dataType: 'edge', data: { rawEdge: edges[0] } })
    await nextTick()
    const disableBtn = w.findAll('.graph-inspector__btn').find((b) => b.text().includes('禁用边'))!
    await disableBtn.trigger('click')
    expect(w.emitted('disable-edge')?.[0]).toEqual([{ edge: edges[0], disabled: true }])

    // 切换 eco/reduced 仅 merge animation，不带 notMerge=true
    document.documentElement.dataset.visualQuality = 'eco'
    await new Promise<void>((r) => queueMicrotask(r))
    await nextTick()
    expect(mocks.echartInstance.setOption.mock.lastCall).toEqual([{ animation: false }])
  })

  it('NtAttributionWaterfall 支持 baseProb/finalProb 与 invalidationCond，NtMissFunnelHistory 纯 props 驱动', () => {
    const wf = mount(NtAttributionWaterfall, {
      props: {
        baseProb: 0.45,
        finalProb: 0.72,
        invalidationCond: '跌破 5 日线失效',
        vetoPassed: false,
        vetoReasons: ['R04 笼子越界'],
        drivers: [{ key: 'f1', label: '主力净流入', contribution: 0.27 }],
      },
    })
    wrappers.push(wf)
    expect(wf.text()).toContain('45.0%')
    expect(wf.text()).toContain('72.0%')
    expect(wf.text()).toContain('跌破 5 日线失效')
    expect(wf.find('.nt-shap__body').classes()).toContain('is-dimmed')

    const mf = mount(NtMissFunnelHistory, {
      props: {
        items: [{ tradeDate: '2026-12-05', total: 20, missed: 8, reasons: [{ reason: '风控拒单', count: 5 }] }],
      },
    })
    wrappers.push(mf)
    expect(mf.findComponent(NtEChart).exists()).toBe(true)
    expect(mf.text()).toContain('风控拒单 ×5')
  })

  it('NtPipelineTopology: 4 层走廊栈、GRAPH/FLOW/HEAT 切换与 select-node/collect-domain 事件', async () => {
    const w = mount(NtPipelineTopology, {
      props: {
        catalog: {
          version: 1,
          generatedAt: '',
          servicesNote: '',
          sources: [
            {
              id: 'tushare',
              registered: true,
              domains: ['snapshot'],
              feeTier: 'paid',
              feeNote: '',
              official: true,
              requires: 'token',
              via: 'go_direct',
              notes: '',
              riskNote: '',
            },
          ],
          domains: [{ name: 'snapshot', defaultChain: ['tushare'], candidates: ['tushare'] }],
        },
        sources: [
          {
            id: 'snapshot:tushare',
            name: 'tushare',
            kind: 'snapshot',
            domain: 'snapshot',
            enabled: true,
            active: true,
            status: 'closed',
            detail: '',
            latencyMs: 42,
            successRate: 0.99,
            lastAt: new Date().toISOString(),
          },
        ],
      },
    })
    wrappers.push(w)

    expect(w.find('.topo-layer-tracks').exists()).toBe(true)
    expect(w.find('.topo-layer-edges').exists()).toBe(true)
    expect(w.find('.topo-layer-packets').exists()).toBe(true)
    expect(w.findAll('.topo-packet').length).toBeGreaterThan(0)

    // 点击域节点触发 select-node 与补采按钮 collect-domain
    const domainNode = w.findAll('.node--interactive')[1]!
    await domainNode.trigger('click')
    expect(w.emitted('select-node')?.[0]?.[0]).toMatchObject({ kind: 'domain', id: 'snapshot' })
    const collectBtn = w.findAll('.topo-inspector .topo-ctl').find((b) => b.text().includes('补采该域'))!
    await collectBtn.trigger('click')
    expect(w.emitted('collect-domain')?.[0]).toEqual(['snapshot'])

    // 切换至 HEAT 视图
    const heatBtn = w.findAll('.nd-seg__btn').find((b) => b.text() === 'HEAT')!
    await heatBtn.trigger('click')
    expect(w.find('.topo-heat').exists()).toBe(true)
    expect(w.find('.topo-heat').text()).toContain('42ms')
  })
})
