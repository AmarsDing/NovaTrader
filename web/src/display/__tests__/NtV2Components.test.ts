import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import NtRegimeRibbon from '../NtRegimeRibbon.vue'
import NtDebateSplitBar from '../NtDebateSplitBar.vue'
import NtPriceRuler from '../NtPriceRuler.vue'
import NtRiskGateStrip from '../NtRiskGateStrip.vue'
import { hotWordLabel, intelKindLabel } from '@/utils/format'

describe('V2 情报中文词典归一', () => {
  it('将英文热词和情报类型映射为中文业务标签，个股代码原样透传', () => {
    expect(hotWordLabel('earnings', 'tag')).toBe('业绩公告 / 预告')
    expect(hotWordLabel('holding_increase', 'tag')).toBe('股东增持')
    expect(hotWordLabel('buyback', 'tag')).toBe('股份回购')
    expect(hotWordLabel('600519.SH', 'stock')).toBe('600519.SH')
    expect(intelKindLabel('announcement')).toBe('权威公告')
    expect(intelKindLabel('rumor')).toBe('市场传闻')
  })
})

describe('NtRegimeRibbon 情绪气候仪', () => {
  it('正常态高亮当前阶段并显示建议仓位与涨跌广度', () => {
    const w = mount(NtRegimeRibbon, {
      props: {
        phase: 'WARM',
        positionScale: 0.65,
        up: 3400,
        down: 1400,
        brokenRate: 0.184,
        stale: false,
        asOf: '2026-12-05T10:24:00+08:00',
        ready: true,
        buysToday: 2,
        buyLimit: '5',
        rejectedCount: 1,
        killActive: false,
        usedPct: 28,
      },
    })
    expect(w.text()).toContain('65%')
    expect(w.text()).toContain('▲3400')
    expect(w.text()).toContain('▼1400')
    expect(w.find('.orbital__step.active').text()).toContain('升温')
  })

  it('无快照时严守没取到≠0，不激活任何情绪阶段', () => {
    const w = mount(NtRegimeRibbon, {
      props: {
        phase: '',
        positionScale: null,
        up: null,
        down: null,
        brokenRate: null,
        stale: true,
        asOf: '',
        ready: false,
        buysToday: null,
        buyLimit: null,
        rejectedCount: null,
        killActive: false,
        usedPct: null,
      },
    })
    expect(w.find('.orbital__step.active').exists()).toBe(false)
    expect(w.text()).toContain('无当日快照')
    expect(w.text()).toContain('—')
  })
})

describe('NtDebateSplitBar 投委会多空分裂条', () => {
  it('展示规则与 AI 分轨标签，并在点击维度时触发 point-dim', async () => {
    const w = mount(NtDebateSplitBar, {
      props: {
        votes: [
          { key: 'technical', label: '技术面', score: 90, against: false, comment: '突破前高' },
          { key: 'news', label: '消息面', score: 85, against: false, comment: '业绩超预期' },
          { key: 'capital', label: '资金面', score: 42, against: true, comment: '大单分歧' },
          { key: 'external', label: '外围', score: 80, against: false, comment: '偏多' },
        ],
        objections: ['资金面低于中立线 50'],
        degraded: false,
      },
    })
    expect(w.text()).toContain('[规则]')
    expect(w.text()).toContain('[AI]')
    expect(w.text()).toContain('存在 1 项异议')
    await w.findAll('.dim-item')[2].trigger('click')
    expect(w.emitted('point-dim')?.[0]).toEqual(['capital'])
  })
})

describe('NtPriceRuler 规则定价与 R 倍数标尺', () => {
  it('三腿齐全时正确计算盈亏比 R 并渲染标尺', () => {
    const w = mount(NtPriceRuler, {
      props: {
        entryLow: 156,
        entryHigh: 159,
        entry: 158,
        currentPrice: 158,
        stop: 150,
        take: 182,
        atr: 5.2,
        side: 'buy',
      },
    })
    expect(w.text()).toContain('3.00R')
    expect(w.find('.ruler-track-wrap').exists()).toBe(true)
  })

  it('价格腿缺失时显示占位提示不虚构标尺', () => {
    const w = mount(NtPriceRuler, {
      props: {
        entryLow: null,
        entryHigh: null,
        entry: null,
        currentPrice: null,
        stop: null,
        take: null,
        atr: null,
        side: 'buy',
      },
    })
    expect(w.text()).toContain('盈亏比 —')
    expect(w.find('.ruler-empty').exists()).toBe(true)
  })
})

describe('NtRiskGateStrip 5道风控硬闸门灯带', () => {
  it('默认优先高亮阻断灯，点击处理按钮向外透传 panel id', async () => {
    const w = mount(NtRiskGateStrip, {
      props: {
        gates: [
          { id: 'cap', name: '情绪仓位', status: 'ok', detail: '通过' },
          { id: 'kill', name: '熔断状态', status: 'block', detail: '已触发急停', panel: 'risk-chain' },
        ],
      },
    })
    expect(w.text()).toContain('已触发急停')
    await w.find('.gate-link').trigger('click')
    expect(w.emitted('inspect')?.[0]).toEqual(['risk-chain'])
  })
})
