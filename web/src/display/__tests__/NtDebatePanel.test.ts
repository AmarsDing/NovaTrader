import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import NtDebatePanel, { type DebateBundle } from '../NtDebatePanel.vue'
import NtDebateSplitBar from '../NtDebateSplitBar.vue'

const SAMPLE_DEBATE: DebateBundle = {
  bull: {
    thesis: '算力光模块 1.6T 放量催化，换手充分且封成比健康。',
    points: ['海外云厂资本开支上修 +28%', '板块前三成交凝聚度达 0.64'],
    confidence: 0.82,
    citations: [
      { id: 'E1', label: '巨潮公告 · 业绩预告', source: 'T1', verified: true },
      { id: 'E2', label: '龙虎榜机构净买 1.8 亿', source: 'LHB', verified: true },
    ],
  },
  bear: {
    thesis: '若次日竞价低开且板块中军炸板，高位获利盘踩踏风险大。',
    points: ['短期 5 日乖离率偏高 (+13.6%)', '若美股科技隔夜回调可能触发外溢'],
    confidence: 0.46,
    citations: [{ id: 'R1', label: '历史相似事件 T+5 下分位 -3.4%', source: 'CAR' }],
  },
  judge: {
    verdict: '审慎偏多 · 控仓试错',
    summary: '催化逻辑扎实但乖离偏高，按规则价位分批介入，严守证伪红线。',
    conviction: 0.74,
    actionBias: 'bullish',
    invalidationPrice: 151.2,
    invalidationCondition: '跌破 151.20 元（5日均线兼前平台颈线）或龙头封单骤降超 70% 即逻辑证伪。',
    symbol: '300308.SZ',
    validatorPassed: true,
    validatorNote: 'Dexter 确定性校验：文中价格、乖离率与市场快照 100% 一致。',
    citations: [{ id: 'V1', label: '风控规则 R01–R16 通过', source: 'RISK', verified: true }],
  },
}

describe('NtDebatePanel 红蓝对抗 3-Tab 面板', () => {
  it('支持三页签切换、证据胶囊点击与高亮证伪红线', async () => {
    const w = mount(NtDebatePanel, {
      props: {
        bull: SAMPLE_DEBATE.bull,
        bear: SAMPLE_DEBATE.bear,
        judge: SAMPLE_DEBATE.judge,
      },
    })

    const tabs = w.findAll('[role="tab"]')
    expect(tabs.map((t) => t.text())).toEqual(['多方逻辑 Bull', '空方事前验尸 Pre-Mortem', '裁决与证伪红线 Judge'])
    expect(w.text()).toContain('Validator 验真通过')
    expect(w.text()).toContain('算力光模块 1.6T 放量催化')
    expect(w.text()).toContain('82%')

    // 点击多方证据胶囊
    await w.find('.nt-cite-chip').trigger('click')
    expect(w.emitted('select-citation')?.[0]?.[0]).toMatchObject({ id: 'E1' })

    // 切换至空方事前验尸
    await tabs[1].trigger('click')
    expect(w.text()).toContain('若次日竞价低开且板块中军炸板')
    expect(w.text()).toContain('46%')

    // 切换至裁决与证伪红线
    await tabs[2].trigger('click')
    expect(w.text()).toContain('审慎偏多 · 控仓试错')
    expect(w.text()).toContain('破位价 151.20')
    expect(w.text()).toContain('跌破 151.20 元')
  })

  it('缺少辩论数据时展示诚实缺失态而非编造内容', () => {
    const w = mount(NtDebatePanel, { props: { bull: null, bear: null, judge: null } })
    expect(w.text()).toContain('尚未产出多方逻辑')
  })
})

describe('NtDebateSplitBar 点击展开红蓝对抗增强', () => {
  it('传入 debate 时默认折叠，点击展开按钮或拔河条展开 NtDebatePanel', async () => {
    const w = mount(NtDebateSplitBar, {
      props: {
        votes: [
          { key: 'technical', label: '技术面', score: 88, against: false, comment: '突破' },
          { key: 'news', label: '消息面', score: 82, against: false, comment: '利好' },
        ],
        objections: [],
        degraded: false,
        debate: SAMPLE_DEBATE,
      },
    })

    expect(w.findComponent(NtDebatePanel).exists()).toBe(false)
    await w.find('.debate-expand-btn').trigger('click')
    expect(w.emitted('toggle-expand')?.[0]).toEqual([true])
    const panel = w.findComponent(NtDebatePanel)
    expect(panel.exists()).toBe(true)
    expect(panel.classes()).toContain('is-embedded')

    // 点击拔河条再次收起
    await w.find('.split-row').trigger('click')
    expect(w.emitted('toggle-expand')?.[1]).toEqual([false])
    expect(w.findComponent(NtDebatePanel).exists()).toBe(false)
  })
})
