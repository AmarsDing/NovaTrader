import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import NtAttributionWaterfall, { type ShapDriverItem } from '../NtAttributionWaterfall.vue'

function makeDrivers(): ShapDriverItem[] {
  return [
    { key: 'd1', label: '预期差高开', contribution: 0.14, rawValue: '+3.2%', note: '竞价强于昨日烂板预期' },
    { key: 'd2', label: '封单流通比', contribution: 0.11, rawValue: '2.8%' },
    { key: 'd3', label: '板块主线凝聚', contribution: 0.08, rawValue: '0.62' },
    { key: 'd4', label: 'VPIN 毒性流', contribution: -0.09, rawValue: '0.84' },
    { key: 'd5', label: 'Kronos 概率', contribution: 0.06, rawValue: '71%' },
    { key: 'd6', label: '换手分位', contribution: -0.05, rawValue: '88%' },
    { key: 'd7', label: '外围 GRAI', contribution: -0.02, rawValue: '-0.8σ' },
    { key: 'd8', label: '情绪斜率', contribution: 0.01, rawValue: '+1.2' },
    { key: 'm1', label: 'L2 委托失衡 OFI', contribution: null, status: 'missing', note: '无 L2 盘口订阅' },
  ]
}

describe('NtAttributionWaterfall TreeSHAP 双向归因瀑布', () => {
  it('展示 Top 6 驱动因子并折叠其余项为「其他」，支持点击展开与选中因子', async () => {
    const w = mount(NtAttributionWaterfall, {
      props: {
        drivers: makeDrivers(),
        vetoPassed: true,
        baseScore: 0.5,
        finalScore: 0.74,
        roleTag: 'space_leader',
      },
    })

    expect(w.text()).toContain('空间龙')
    expect(w.text()).toContain('50.0%')
    expect(w.text()).toContain('74.0%')
    // Top 6 行 + 1 行折叠其他，且严禁 button 嵌套 button（NtHint 位于 button 外侧兄弟位）
    const mainRows = w.findAll('.nt-shap__list > .nt-shap__row-wrap .nt-shap__row:not(.nt-shap__row--sub)')
    expect(mainRows).toHaveLength(7)
    expect(w.findAll('button button')).toHaveLength(0)
    expect(w.text()).toContain('其他 (2 项)')
    // 正负双向柱条同时存在
    expect(w.findAll('.nt-shap__bar--pos').length).toBeGreaterThan(0)
    expect(w.findAll('.nt-shap__bar--neg').length).toBeGreaterThan(0)

    // 缺失数据源走虚线槽，不伪造 0 柱
    const missingSlots = w.findAll('.nt-shap__missing-slot')
    expect(missingSlots).toHaveLength(1)
    expect(missingSlots[0].text()).toContain('L2 委托失衡 OFI')
    expect(missingSlots[0].text()).toContain('未覆盖/降级近似')
    expect(missingSlots[0].text()).toContain('—')

    // 展开其他项
    await w.find('.nt-shap__row--other').trigger('click')
    expect(w.findAll('.nt-shap__row--sub')).toHaveLength(2)

    // 点击因子派发 select-driver
    await mainRows[0].trigger('click')
    expect(w.emitted('select-driver')?.[0]?.[0]).toMatchObject({ key: 'd1' })
  })

  it('vetoPassed === false 时顶部弹出 Veto 红牌横幅并压暗综合分', () => {
    const w = mount(NtAttributionWaterfall, {
      props: {
        drivers: makeDrivers(),
        vetoPassed: false,
        vetoReasons: ['高位死亡换手 (>45%)', '距严重异动停牌线 <4%'],
        baseScore: 0.5,
        finalScore: 0.88,
      },
    })

    const banner = w.find('.nt-shap__veto')
    expect(banner.exists()).toBe(true)
    expect(banner.attributes('role')).toBe('alert')
    expect(banner.text()).toContain('已否决 · 触发 2 项风险红线')
    expect(banner.text()).toContain('高位死亡换手 (>45%)')
    expect(w.find('.nt-shap__score-item--final').classes()).toContain('is-dimmed')
    expect(w.find('.nt-shap__body').classes()).toContain('is-dimmed')
  })

  it('无驱动数据时展示诚实缺失空态', () => {
    const w = mount(NtAttributionWaterfall, { props: { drivers: [] } })
    expect(w.text()).toContain('暂无 TreeSHAP 归因明细')
  })

  it('修复 prob 模式跨 1.0 缩放断崖，支持 embedded 扁平模式并展示先验+归因→综合对账脚', () => {
    const wProb = mount(NtAttributionWaterfall, {
      props: {
        embedded: true,
        scoreUnit: 'prob',
        baseScore: 0.4,
        finalScore: 0.9,
        drivers: [
          { key: 'big', label: '强主线催化', contribution: 1.2 },
          { key: 'neg', label: '高位分歧', contribution: -0.6 },
        ],
      },
    })
    expect(wProb.find('.nt-shap').classes()).toContain('is-embedded')
    // 1.2 在 prob 口径下恒乘 100 -> +120.0pp（不再因 >1 退化为 +1.2）
    expect(wProb.text()).toContain('+120.0pp')
    expect(wProb.text()).toContain('-60.0pp')
    const rec = wProb.find('.nt-shap__reconcile')
    expect(rec.exists()).toBe(true)
    expect(rec.text()).toContain('先验')
    expect(rec.text()).toContain('归因')
    expect(rec.text()).toContain('综合')
    expect(rec.text()).toContain('+60.0pp')
    expect(rec.text()).toContain('残差 -10.0pp')

    const wScore = mount(NtAttributionWaterfall, {
      props: {
        scoreUnit: 'score',
        baseScore: 80,
        finalScore: 86,
        drivers: [
          { key: 's1', label: '技术面', contribution: 0.5 },
          { key: 's2', label: '资金面', contribution: 5.5 },
        ],
      },
    })
    // score 口径下 0.5 恒按原分值展示，绝不乘 100 也不带 pp
    expect(wScore.text()).toContain('+0.5')
    expect(wScore.text()).not.toContain('pp')
    expect(wScore.find('.nt-shap__reconcile').text()).not.toContain('残差')
  })
})
