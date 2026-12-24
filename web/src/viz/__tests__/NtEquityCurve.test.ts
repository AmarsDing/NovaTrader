import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import type { EquityPoint } from '@/api/backtest'
import NtEmpty from '@/ui/NtEmpty.vue'
import NtEChart from '../NtEChart.vue'
import NtEquityCurve from '../NtEquityCurve.vue'

const mockChart = vi.hoisted(() => ({
  setOption: vi.fn(),
  clear: vi.fn(),
  resize: vi.fn(),
  dispose: vi.fn(),
}))

vi.mock('echarts/core', () => ({
  use: vi.fn(),
  init: vi.fn(() => mockChart),
}))

const wrappers: VueWrapper[] = []
let styleEl: HTMLStyleElement

beforeEach(() => {
  vi.clearAllMocks()
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
  styleEl = document.createElement('style')
  styleEl.textContent = `
    :root {
      --nt-accent: #5cc3ff;
      --nt-danger: #ff4d4f;
      --nt-up: #ff6561;
      --nt-down: #37b671;
      --nt-bg-2: #1c2735;
      --nt-bg-3: #243447;
      --nt-border-1: #233142;
      --nt-border-2: #365e78;
      --nt-text-0: #f5f8fc;
      --nt-text-1: #dfe5ec;
      --nt-text-2: #aeb5bf;
      --nt-text-3: #9199a4;
    }
  `
  document.head.append(styleEl)
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  styleEl.remove()
  vi.unstubAllGlobals()
})

const POINTS_WITH_DD: EquityPoint[] = [
  { day: '2026-12-01', equity: 1.0, benchmark: 1.0, drawdown: 0 },
  { day: '2026-12-02', equity: 1.08, benchmark: 1.02, drawdown: -0.015 },
  { day: '2026-12-03', equity: 0.96, benchmark: 1.01, drawdown: -0.1111 },
  { day: '2026-12-04', equity: 1.05, benchmark: 1.03, drawdown: null },
]

describe('NtEquityCurve 策略净值与水下回撤双图', () => {
  it('points 为空时渲染 NtEmpty 缺省态且不挂载 NtEChart', () => {
    const w = mount(NtEquityCurve, { props: { points: [] } })
    wrappers.push(w)
    expect(w.findComponent(NtEmpty).exists()).toBe(true)
    expect(w.findComponent(NtEChart).exists()).toBe(false)
    expect(w.text()).toContain('报告未返回权益序列')
  })

  it('存在 drawdown 时渲染同步双网格（54% 净值 + 22% 水下回撤）、1.0 基准线、MaxDD 标注与富 tooltip', () => {
    const w = mount(NtEquityCurve, { props: { points: POINTS_WITH_DD, height: '280px' } })
    wrappers.push(w)

    const echart = w.getComponent(NtEChart)
    const opt = echart.props('option') as {
      axisPointer: { link: Array<{ xAxisIndex: string }> }
      grid: Array<{ height: string }>
      dataZoom: Array<{ type: string; xAxisIndex: number[] }>
      tooltip: { formatter: (params: unknown) => string }
      series: Array<{
        name: string
        data: Array<number | null>
        markLine?: { data: Array<{ yAxis: number }> }
        markPoint?: { data: Array<{ name: string; coord: [string, number]; value: number }> }
      }>
    }

    expect(opt.grid).toHaveLength(2)
    expect(opt.grid[0]!.height).toBe('54%')
    expect(opt.grid[1]!.height).toBe('22%')
    expect(opt.axisPointer.link).toEqual([{ xAxisIndex: 'all' }])
    expect(opt.dataZoom).toEqual([{ type: 'inside', xAxisIndex: [0, 1] }])

    expect(opt.series.map((s) => s.name)).toEqual(['策略权益', '基准', '水下回撤'])
    expect(opt.series[0]!.markLine?.data).toEqual([{ yAxis: 1 }])
    // 严格「没取到 ≠ 0」：null drawdown 保持 null
    expect(opt.series[2]!.data[3]).toBeNull()
    expect(opt.series[2]!.markPoint?.data[0]).toMatchObject({
      name: 'MaxDD',
      coord: ['2026-12-03', -11.11],
    })

    const tipPeak = opt.tooltip.formatter([{ dataIndex: 1 }])
    expect(tipPeak).toContain('2026-12-02')
    expect(tipPeak).toContain('1.080')
    expect(tipPeak).toContain('1.020')
    expect(tipPeak).toContain('+6.00%')
    expect(tipPeak).toContain('-1.50%')

    const tipMissingDd = opt.tooltip.formatter([{ dataIndex: 3 }])
    expect(tipMissingDd).toContain('水下回撤')
    expect(tipMissingDd).toContain('—')
  })

  it('全部 drawdown 为 null 时退化为单网格净值图并保留 1.0 基准线与 inside dataZoom', () => {
    const pts: EquityPoint[] = [
      { day: '2026-12-01', equity: 1.0, benchmark: null, drawdown: null },
      { day: '2026-12-02', equity: 1.04, benchmark: null, drawdown: null },
    ]
    const w = mount(NtEquityCurve, { props: { points: pts } })
    wrappers.push(w)

    const opt = w.getComponent(NtEChart).props('option') as {
      grid: Record<string, unknown>
      dataZoom: Array<{ type: string; xAxisIndex: number[] }>
      series: Array<{ name: string; markLine?: { data: Array<{ yAxis: number }> } }>
    }
    expect(Array.isArray(opt.grid)).toBe(false)
    expect(opt.dataZoom).toEqual([{ type: 'inside', xAxisIndex: [0] }])
    expect(opt.series.map((s) => s.name)).toEqual(['策略权益', '基准'])
    expect(opt.series[0]!.markLine?.data).toEqual([{ yAxis: 1 }])
  })
})
