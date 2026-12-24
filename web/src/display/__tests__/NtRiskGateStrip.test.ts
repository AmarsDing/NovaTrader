import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import NtRiskGateStrip, { type RiskGateLamp } from '../NtRiskGateStrip.vue'

function makeFiveGates(overrides: Partial<Record<string, Partial<RiskGateLamp>>> = {}): RiskGateLamp[] {
  const base: RiskGateLamp[] = [
    { id: 'cap', name: '情绪仓位', status: 'ok', detail: '当前情绪建议上限 70%', panel: 'market-board' },
    { id: 'single', name: '单股上限', status: 'unknown', detail: '选择标的查看单股仓位上限', panel: 'risk-chain' },
    { id: 'buys', name: '日内买次', status: 'ok', detail: '今日已买 1 次 / 上限 5 次', panel: 'risk-chain' },
    { id: 'kill', name: '熔断状态', status: 'ok', detail: '模式 L1 · 熔断器待命中', panel: 'risk-chain' },
    { id: 'channel', name: '通道准入', status: 'warn', detail: 'SIM 模拟撮合畅通（实盘准入累计 1/20 日）', panel: 'trade' },
  ]
  return base.map((g) => ({ ...g, ...(overrides[g.id] ?? {}) }))
}

describe('NtRiskGateStrip compact viewport fit', () => {
  it('renders crisp 2-char labels in compact mode and collapses warn/ok detail bar by default until clicked', async () => {
    const w = mount(NtRiskGateStrip, {
      props: { gates: makeFiveGates(), compact: true },
    })

    const labels = w.findAll('.lamp__name').map((el) => el.text())
    expect(labels).toEqual(['情绪', '单股', '买次', '熔断', '准入'])

    // SIM channel warning does not permanently expand the detail strip at 1440x900
    expect(w.find('.gate-detail').exists()).toBe(false)

    // Clicking the 5th lamp expands full name + detail + action link
    const lamps = w.findAll('.lamp')
    await lamps[4]!.trigger('click')
    expect(w.find('.gate-detail').exists()).toBe(true)
    expect(w.find('.gate-detail').text()).toContain('通道准入：SIM 模拟撮合畅通')
    await w.find('.gate-link').trigger('click')
    expect(w.emitted('inspect')?.[0]).toEqual(['trade'])

    // Clicking the active lamp again collapses the detail strip
    await lamps[4]!.trigger('click')
    expect(w.find('.gate-detail').exists()).toBe(false)
  })

  it('auto-expands detail on hard block (Fail-Closed) and still allows collapsing by clicking active lamp', async () => {
    const w = mount(NtRiskGateStrip, {
      props: {
        gates: makeFiveGates({ kill: { status: 'block', detail: 'Kill Switch 已触发' } }),
        compact: true,
      },
    })

    expect(w.find('.gate-detail').exists()).toBe(true)
    expect(w.find('.gate-detail').text()).toContain('Kill Switch 已触发')

    await w.findAll('.lamp')[3]!.trigger('click')
    expect(w.find('.gate-detail').exists()).toBe(false)
  })

  it('renders full 4-char labels when compact is false', () => {
    const w = mount(NtRiskGateStrip, {
      props: { gates: makeFiveGates(), compact: false },
    })
    expect(w.findAll('.lamp__name').map((el) => el.text())).toEqual([
      '情绪仓位',
      '单股上限',
      '日内买次',
      '熔断状态',
      '通道准入',
    ])
    expect(w.find('.gate-detail').exists()).toBe(true)
  })
})
