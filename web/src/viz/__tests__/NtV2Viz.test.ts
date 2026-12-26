import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import NtConvictionRadar from '../NtConvictionRadar.vue'
import NtIntelPriceTrack from '../NtIntelPriceTrack.vue'
import NtPipelineTopology from '../NtPipelineTopology.vue'
import { datahubDomainLabel } from '@/utils/format'
import type { DeskTicket } from '@/view/decision-desk'

function sampleTicket(overrides: Partial<DeskTicket> = {}): DeskTicket {
  return {
    id: 'SIG-1',
    book: 'SIM',
    strategyVersionId: 'v1',
    traceId: 't1',
    lane: 'pending',
    symbol: '300308.SZ',
    name: '中际旭创',
    side: 'buy',
    strategy: 'first_board_weak2strong',
    score: 89,
    ruleScore: 84,
    aiScore: 91,
    degraded: false,
    highValue: true,
    status: 'approved',
    tradeDate: '2026-12-05',
    time: '2026-12-05T10:00:00+08:00',
    entry: 158,
    entryLow: 156.5,
    entryHigh: 159.2,
    stop: 151,
    take: 175.8,
    atr: 5.4,
    exitPrice: null,
    closedAt: '',
    exitKind: '',
    hasPnl: false,
    pnlPct: null,
    holdingDays: null,
    validUntil: '2026-12-05T14:50:00+08:00',
    holdDaysMax: 3,
    votes: [
      { key: 'technical', label: '技术面', score: 92, against: false, comment: '' },
      { key: 'news', label: '消息面', score: 90, against: false, comment: '' },
      { key: 'capital', label: '资金面', score: 88, against: false, comment: '' },
      { key: 'external', label: '外围', score: 86, against: false, comment: '' },
    ],
    objections: [],
    reasons: ['1.6T 交付提速'],
    reason: '1.6T 交付提速',
    evidence: ['E1'],
    risk: { requestedPct: 0.14, allowedPct: 0.2, rule: '', note: '通过' },
    closedNote: '',
    ...overrides,
  }
}

describe('NtConvictionRadar 催化×信念共振雷达', () => {
  it('空列表时展示诚实空态不编造气泡', () => {
    const w = mount(NtConvictionRadar, { props: { tickets: [], selectedId: '' } })
    expect(w.find('.radar-empty').exists()).toBe(true)
    expect(w.findAll('.bubble')).toHaveLength(0)
  })

  it('有信号时绘制气泡并支持点击选中', async () => {
    const w = mount(NtConvictionRadar, {
      props: { tickets: [sampleTicket()], selectedId: 'SIG-1' },
    })
    const bubbles = w.findAll('.bubble')
    expect(bubbles).toHaveLength(1)
    expect(w.text()).toContain('中际旭创')
    await bubbles[0].trigger('click')
    expect(w.emitted('select')?.[0]).toEqual(['SIG-1'])
  })
})

describe('NtIntelPriceTrack 事件-价格共振追踪轴', () => {
  it('叠加行情曲线与情报锚点并计算事件后涨跌', () => {
    const w = mount(NtIntelPriceTrack, {
      props: {
        symbol: '300308.SZ',
        bars: [
          { time: '2026-12-01', open: 148, high: 151, low: 147, close: 150, volume: 1000, amount: 150000 },
          { time: '2026-12-02', open: 150, high: 156, low: 149, close: 155, volume: 1200, amount: 186000 },
          { time: '2026-12-03', open: 155, high: 162, low: 154, close: 160, volume: 1400, amount: 224000 },
        ],
        intel: [
          {
            id: 'N1',
            title: '业绩预告超预期',
            time: '2026-12-01T09:00:00+08:00',
            sentiment: 0.8,
            importance: 5,
            source: '巨潮资讯',
            kind: 'earnings',
          },
        ],
      },
    })
    expect(w.findAll('.anchor')).toHaveLength(1)
    expect(w.text()).toContain('业绩预告超预期')
    expect(w.text()).toContain('+6.67%')
  })
})

describe('NtPipelineTopology 多源数据管线拓扑', () => {
  it('基于真实 SourceCatalog 渲染源/域/引擎三列节点', () => {
    const w = mount(NtPipelineTopology, {
      props: {
        catalog: {
          version: 1,
          generatedAt: '',
          servicesNote: '',
          sources: [
            {
              id: 'eastmoney',
              registered: true,
              domains: ['quote'],
              feeTier: 'free',
              feeNote: '',
              official: false,
              requires: 'none',
              via: 'go_direct',
              notes: '',
              riskNote: '',
            },
          ],
          domains: [{ name: 'quote', defaultChain: ['eastmoney'], candidates: ['eastmoney'] }],
        },
        sources: [
          {
            id: 'eastmoney:quote',
            name: 'eastmoney',
            kind: 'quote',
            domain: 'quote',
            enabled: true,
            status: 'closed',
            detail: '',
            successRate: 1,
            latencyMs: 80,
            lastAt: '2026-12-05T10:00:00+08:00',
          },
        ],
      },
    })
    expect(w.text()).toContain('eastmoney')
    expect(w.text()).toContain('实时行情盘口')
    expect(w.findAll('.edge.active').length).toBeGreaterThan(0)
  })

  it('全量 DataHub 25 个数据域均映射为中文业务名', () => {
    const domains = [
      'security', 'daily_bar', 'adj_factor', 'minute_bar', 'snapshot', 'limit_pool',
      'money_flow', 'lhb', 'unlock', 'block_trade', 'margin', 'margin_mkt', 'hsgt_top10',
      'sector', 'sector_quote', 'finance', 'flash', 'news', 'announcement', 'report',
      'guba', 'overseas', 'macro', 'hot_rank', 'daily_basic',
    ]
    for (const d of domains) {
      const label = datahubDomainLabel(d)
      expect(label).not.toBe(d)
      expect(label).not.toBe('—')
    }
    expect(datahubDomainLabel('announcement')).toBe('公司公告')
    expect(datahubDomainLabel('block_trade')).toBe('大宗交易')
    expect(datahubDomainLabel('finance')).toBe('财务数据')
  })

  it('按运行态动态着色边（serving / standby / half_open / tripped）并支持 hubOffline 紧凑离线态', () => {
    const wOffline = mount(NtPipelineTopology, {
      props: { catalog: null, sources: [], hubOffline: true, offlineReason: '连接超时' },
    })
    expect(wOffline.find('.topo-empty-state.is-compact').exists()).toBe(true)
    expect(wOffline.text()).toContain('DATAHUB OFFLINE')
    expect(wOffline.text()).toContain('连接超时')

    const w = mount(NtPipelineTopology, {
      props: {
        catalog: {
          version: 1,
          generatedAt: '',
          servicesNote: '',
          sources: ['primary_src', 'standby_src', 'half_src', 'tripped_src'].map((id) => ({
            id,
            registered: true,
            domains: ['snapshot'],
            feeTier: 'free' as const,
            feeNote: '',
            official: false,
            requires: 'none' as const,
            via: 'go_direct',
            notes: '',
            riskNote: '',
          })),
          domains: [
            {
              name: 'snapshot',
              defaultChain: ['primary_src', 'standby_src', 'half_src', 'tripped_src'],
              candidates: ['primary_src', 'standby_src', 'half_src', 'tripped_src'],
            },
          ],
        },
        sources: [
          {
            id: 'snapshot:primary_src',
            name: 'primary_src',
            kind: 'snapshot',
            domain: 'snapshot',
            enabled: true,
            active: true,
            status: 'closed',
            detail: '',
            lastAt: new Date().toISOString(),
          },
          {
            id: 'snapshot:standby_src',
            name: 'standby_src',
            kind: 'snapshot',
            domain: 'snapshot',
            enabled: true,
            active: false,
            status: 'closed',
            detail: '',
            lastAt: new Date().toISOString(),
          },
          {
            id: 'snapshot:half_src',
            name: 'half_src',
            kind: 'snapshot',
            domain: 'snapshot',
            enabled: true,
            status: 'half_open',
            detail: '',
            lastAt: new Date().toISOString(),
          },
          {
            id: 'snapshot:tripped_src',
            name: 'tripped_src',
            kind: 'snapshot',
            domain: 'snapshot',
            enabled: true,
            status: 'open',
            detail: 'circuit open',
            lastAt: new Date().toISOString(),
          },
        ],
      },
    })

    const edgeStates = w.findAll('path.edge:not(.edge--eng)').map((el) => el.attributes('data-edge-state'))
    expect(edgeStates).toEqual(['serving', 'standby', 'half_open', 'tripped'])
    // snapshot 在 IMPACT_MAP 中覆盖 market / brain / risk 三引擎
    expect(w.findAll('path.edge--eng')).toHaveLength(3)
  })
})
