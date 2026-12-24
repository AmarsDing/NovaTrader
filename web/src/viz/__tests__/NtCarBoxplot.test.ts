import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { mount, type VueWrapper } from '@vue/test-utils'
import * as echarts from 'echarts/core'
import NtCarBoxplot, { type CarStudyInput } from '../NtCarBoxplot.vue'

const mockChart = vi.hoisted(() => ({
  setOption: vi.fn(),
  clear: vi.fn(),
  resize: vi.fn(),
  dispose: vi.fn(),
  on: vi.fn(),
}))

vi.mock('echarts/core', () => ({
  use: vi.fn(),
  init: vi.fn(() => mockChart),
}))

const wrappers: VueWrapper[] = []

beforeEach(() => {
  vi.clearAllMocks()
  vi.stubGlobal('ResizeObserver', class { observe() {} disconnect() {} })
})

afterEach(() => {
  wrappers.splice(0).forEach((w) => w.unmount())
  vi.unstubAllGlobals()
})

const VALID_STUDY: CarStudyInput = {
  sampleN: 12,
  insufficientSample: false,
  note: '',
  t1: { sampleN: 12, p25: 0.008, median: 0.024, p75: 0.045, winRate: 0.75 },
  t5: { sampleN: 12, p25: 0.012, median: 0.056, p75: 0.098, winRate: 0.67 },
  t20: { sampleN: 10, p25: -0.025, median: -0.011, p75: 0.015, winRate: 0.4 },
}

describe('NtCarBoxplot 历史事件 CAR 箱线图', () => {
  it('样本充足时渲染 T+1/T+5/T+20 中位数与胜率 KPI 并绘制 ECharts 箱线图', async () => {
    const w = mount(NtCarBoxplot, { props: { study: VALID_STUDY } })
    wrappers.push(w)

    expect(w.text()).toContain('样本 N=12')
    expect(w.text()).toContain('+2.40%')
    expect(w.text()).toContain('75%')
    expect(w.text()).toContain('+5.60%')
    expect(w.text()).toContain('-1.10%')
    expect(w.find('.nt-car__guard').exists()).toBe(false)
    expect(mockChart.setOption).toHaveBeenCalledTimes(1)

    const option = mockChart.setOption.mock.lastCall?.[0] as {
      xAxis: { data: string[] }
      series: { type: string; data: { value: number[] }[] }[]
    }
    expect(option.xAxis.data).toEqual(['T+1', 'T+5', 'T+20'])
    expect(option.series[0].type).toBe('boxplot')
    expect(option.series[0].data).toHaveLength(3)

    // 点击 T+5 KPI 卡片向外发射 select-horizon
    await w.findAll('.nt-car__kpi')[1].trigger('click')
    expect(w.emitted('select-horizon')?.[0]).toEqual(['t5'])
  })

  it('当 sampleN < 3 时强制展示「历史样本不足 (N<3)」守卫，不绘制误导性箱线图', () => {
    const smallSample: CarStudyInput = {
      sampleN: 2,
      insufficientSample: true,
      note: '仅命中 2 次历史同源事件',
      t1: { sampleN: 2, insufficientSample: true, p25: null, median: null, p75: null, winRate: null },
      t5: { sampleN: 2, insufficientSample: true, p25: null, median: null, p75: null, winRate: null },
      t20: { sampleN: 1, insufficientSample: true, p25: null, median: null, p75: null, winRate: null },
    }
    const w = mount(NtCarBoxplot, { props: { study: smallSample } })
    wrappers.push(w)

    expect(w.find('.nt-car__guard').exists()).toBe(true)
    expect(w.text()).toContain('历史样本不足 (N<3)')
    expect(w.text()).toContain('仅命中 2 次历史同源事件')
    expect(w.find('.nt-car__canvas').exists()).toBe(false)
    expect(mockChart.setOption).not.toHaveBeenCalled()
  })

  it('study 为 null 时触发守卫并显示缺失占位', () => {
    const w = mount(NtCarBoxplot, { props: { study: null } })
    wrappers.push(w)
    expect(w.text()).toContain('历史样本不足 (N<3)')
    expect(w.text()).toContain('—')
  })

  it('未传 min/max 时盒须收敛为 [p25, p75] 且 tooltip 显示 —，绝不虚构须线；KPI button 不带 role=listitem', () => {
    const w = mount(NtCarBoxplot, { props: { study: VALID_STUDY } })
    wrappers.push(w)

    expect(w.findAll('button[role="listitem"]')).toHaveLength(0)

    const opt = mockChart.setOption.mock.lastCall?.[0] as {
      tooltip: { formatter: (params: unknown) => string }
      series: { data: { value: number[]; hasMin: boolean; hasMax: boolean }[] }[]
    }
    const t1Box = opt.series[0].data[0]
    // p25=0.8%, median=2.4%, p75=4.5% -> 无 min/max 时 low=0.8, high=4.5
    expect(t1Box.value).toEqual([0.8, 0.8, 2.4, 4.5, 4.5])
    expect(t1Box.hasMin).toBe(false)
    expect(t1Box.hasMax).toBe(false)

    const tip = opt.tooltip.formatter({ name: 'T+1', value: t1Box.value, data: t1Box })
    expect(tip).toContain('上须：—')
    expect(tip).toContain('下须：—')
    expect(tip).toContain('中位数：+2.40%')
  })

  it('loading: true -> false 与 false -> true -> false 正确初始化、释放并重建箱线图', async () => {
    const initSpy = vi.mocked(echarts.init)
    const w = mount(NtCarBoxplot, { props: { study: VALID_STUDY, loading: true } })
    wrappers.push(w)
    expect(initSpy).not.toHaveBeenCalled()

    await w.setProps({ loading: false })
    await nextTick()
    expect(initSpy).toHaveBeenCalledTimes(1)
    expect(mockChart.setOption).toHaveBeenCalledTimes(1)

    await w.setProps({ loading: true })
    await nextTick()
    expect(mockChart.dispose).toHaveBeenCalledTimes(1)

    await w.setProps({ loading: false })
    await nextTick()
    expect(initSpy).toHaveBeenCalledTimes(2)
    expect(mockChart.setOption).toHaveBeenCalledTimes(2)
  })

  it('支持 height=100%、真实 min/max 须线、0% 基准线与显著性徽标', () => {
    const richStudy: CarStudyInput = {
      ...VALID_STUDY,
      pValue: 0.012,
      t1: { ...VALID_STUDY.t1, min: -0.015, max: 0.082 },
    }
    const w = mount(NtCarBoxplot, { props: { study: richStudy, height: '100%' } })
    wrappers.push(w)

    expect(w.find('.nt-car').classes()).toContain('is-fill-height')
    expect(w.text()).toContain('p=0.012 *')

    const opt = mockChart.setOption.mock.lastCall?.[0] as {
      tooltip: { formatter: (params: unknown) => string }
      series: {
        data: { value: number[]; hasMin: boolean; hasMax: boolean }[]
        markLine?: { data: Array<{ yAxis: number }>; label?: { formatter: string } }
      }[]
    }
    const t1Box = opt.series[0]!.data[0]!
    expect(t1Box.value).toEqual([-1.5, 0.8, 2.4, 4.5, 8.2])
    expect(t1Box.hasMin).toBe(true)
    expect(t1Box.hasMax).toBe(true)
    expect(opt.series[0]!.markLine?.data).toEqual([{ yAxis: 0 }])
    expect(opt.series[0]!.markLine?.label?.formatter).toBe('0%')

    const tip = opt.tooltip.formatter({ name: 'T+1', value: t1Box.value, data: t1Box })
    expect(tip).toContain('上须：+8.20%')
    expect(tip).toContain('下须：-1.50%')
  })
})
