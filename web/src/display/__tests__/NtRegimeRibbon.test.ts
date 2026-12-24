import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import { describe, expect, it } from 'vitest'
import NtRegimeRibbon from '../NtRegimeRibbon.vue'

describe('NtRegimeRibbon 全局单行双脉冲顶栏', () => {
  it('完整渲染左中右三段脉冲指标，支持跨资产背离弹层、L0–L3 切换与宏观总仓滑块', async () => {
    const w = mount(NtRegimeRibbon, {
      attachTo: document.body,
      props: {
        stage: 'warm',
        overlayState: 'risk_off',
        emotionTemp: 72,
        delta5: 6.4,
        styleScissors: 0.018,
        graiZscore: -1.85,
        cnOffshoreZscore: -1.1,
        crossAssetAlerts: [
          {
            code: 'DECOUPLE',
            title: '美股涨 · A50 跌',
            severity: 'critical',
            implication: '外资风险偏好与内盘背离，收紧追高仓位',
            evidence: { a50: -1.4 },
          },
        ],
        autonomyLevel: 'L2',
        macroMaxPos: 0.65,
        ready: true,
        stale: false,
        offline: false,
      },
    })

    // 左段：A股情绪前缀章 + 内盘五态 + 温度 + Δ5 + 剪刀差
    expect(w.find('.nt-ribbon__zone-tag').text()).toBe('A股情绪')
    expect(w.text()).toContain('升温期')
    expect(w.text()).toContain('72°')
    expect(w.text()).toContain('▲+6.4')
    expect(w.text()).toContain('+1.8%')

    // 中段：外围 GRAI + 离岸 CNH/A50 + 跨资产背离告警弹层
    expect(w.text()).toContain('外围')
    expect(w.text()).toContain('GRAI -1.85σ')
    expect(w.text()).toContain('离岸 CNH/A50')
    expect(w.text()).toContain('-1.10σ')
    const alertChip = w.find('.nt-ribbon__alert-chip')
    expect(alertChip.exists()).toBe(true)
    expect(alertChip.classes()).toContain('is-critical')
    expect(w.find('[role="dialog"]').exists()).toBe(false)

    await alertChip.trigger('click')
    expect(w.find('[role="dialog"]').exists()).toBe(true)
    expect(w.text()).toContain('美股涨 · A50 跌')

    // 点击告警项向外派发 select-alert
    await w.find('.nt-ribbon__pop-item').trigger('click')
    expect(w.emitted('select-alert')?.[0]?.[0]).toMatchObject({ code: 'DECOUPLE' })

    // Esc 关闭弹层并回焦至触发按钮
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await nextTick()
    expect(w.find('[role="dialog"]').exists()).toBe(false)
    expect(document.activeElement).toBe(alertChip.element)

    // 右段：L0-L3 自主协同切换
    const lvBtns = w.findAll('.nt-ribbon__lv')
    expect(lvBtns).toHaveLength(4)
    expect(lvBtns[2].classes()).toContain('on') // L2
    await lvBtns[1].trigger('click')
    expect(w.emitted('update:autonomyLevel')?.[0]).toEqual(['L1'])
    expect(w.emitted('change-autonomy')?.[0]).toEqual(['L1'])

    // 宏观总仓滑块（曜石 .nt-slider + 对齐百分比胶囊）
    expect(w.find('.nt-ribbon__pos-pill').text()).toBe('65%')
    const slider = w.find<HTMLInputElement>('.nt-ribbon__slider')
    expect(slider.classes()).toContain('nt-slider')
    await slider.setValue('40')
    expect(w.emitted('update:macroMaxPos')?.[0]).toEqual([0.4])
    expect(w.emitted('change-macro-pos')?.[0]).toEqual([0.4])
    w.unmount()
  })

  it('在线无背离告警时中段仍均衡呈现外围 GRAI / 离岸 CNH/A50 / 跨资产背离正常', () => {
    const w = mount(NtRegimeRibbon, {
      props: {
        stage: 'recover',
        emotionTemp: 46,
        delta5: 1.5,
        styleScissors: -0.008,
        graiZscore: 0.42,
        cnOffshoreZscore: 0.65,
        crossAssetAlerts: [],
        autonomyLevel: 'L1',
        macroMaxPos: 0.5,
        ready: true,
        offline: false,
      },
    })

    expect(w.find('.nt-ribbon__zone-tag').text()).toBe('A股情绪')
    expect(w.text()).toContain('GRAI +0.42σ')
    expect(w.text()).toContain('离岸 CNH/A50')
    expect(w.text()).toContain('+0.65σ')
    expect(w.find('.nt-ribbon__div-status').text()).toContain('跨资产背离')
    expect(w.find('.nt-ribbon__div-status').text()).toContain('正常')
    expect(w.find('.nt-ribbon__alert-chip').exists()).toBe(false)
    w.unmount()
  })

  it('离线或陈旧时渲染 NtMissing（—），不伪造 0 或活跃情绪阶段', () => {
    const w = mount(NtRegimeRibbon, {
      attachTo: document.body,
      props: {
        stage: '',
        emotionTemp: null,
        delta5: null,
        styleScissors: null,
        graiZscore: null,
        crossAssetAlerts: [],
        autonomyLevel: null,
        macroMaxPos: null,
        offline: true,
        stale: true,
        ready: false,
      },
    })

    expect(w.find('.nt-ribbon__zone-tag').text()).toBe('A股情绪')
    expect(w.find('.nt-ribbon__stale').text()).toContain('—·离线')
    expect(w.text()).toContain('GRAI —')
    expect(w.text()).toContain('离岸 CNH/A50')
    expect(w.find('.nt-ribbon__div-status').text()).toContain('跨资产背离')
    expect(w.find('.nt-ribbon__pos-pill').text()).toBe('—')
    expect(w.find('.nt-ribbon__alert-chip').exists()).toBe(false)
    const slider = w.find<HTMLInputElement>('.nt-ribbon__slider')
    expect(slider.element.disabled).toBe(true)
    expect(slider.element.value).toBe('0')
    expect(slider.attributes('style')).toContain('--nt-slider-pct: 0%')
    w.unmount()
  })

  it('在线切离线或宏观仓位缺失时滑块值与轨道填充同步归零，避免滑块停在旧值或 50%', async () => {
    const w = mount(NtRegimeRibbon, {
      props: {
        stage: 'warm',
        macroMaxPos: 0.7,
        ready: true,
        offline: false,
      },
    })

    const slider = w.find<HTMLInputElement>('.nt-ribbon__slider')
    expect(slider.element.value).toBe('70')
    expect(slider.attributes('style')).toContain('--nt-slider-pct: 70%')

    await w.setProps({ offline: true, ready: false })
    expect(slider.element.value).toBe('0')
    expect(slider.attributes('style')).toContain('--nt-slider-pct: 0%')

    await w.setProps({ offline: false, ready: true, macroMaxPos: null, suggestedMaxPos: null })
    expect(slider.element.value).toBe('0')
    expect(slider.attributes('style')).toContain('--nt-slider-pct: 0%')
    w.unmount()
  })
})
