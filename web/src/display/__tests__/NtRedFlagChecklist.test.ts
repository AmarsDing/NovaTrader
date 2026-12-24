import { mount } from '@vue/test-utils'
import { describe, expect, it } from 'vitest'
import NtRedFlagChecklist, { type RedFlagItem } from '../NtRedFlagChecklist.vue'

describe('NtRedFlagChecklist 盘前排雷核对清单', () => {
  it('默认补齐六大 A 股雷区项，未提供项显式标为未覆盖（绝不伪造通过）', () => {
    const partial: RedFlagItem[] = [
      { key: 'bias_rate', label: '乖离率', status: 'pass', value: '+6.2%' },
      { key: 'unlock_reduce', label: '解禁/减持', status: 'fail', value: '解禁 8.4%', veto: true },
      { key: 'broken_rate', label: '炸板率', status: 'warn', value: '34.5%' },
    ]
    const w = mount(NtRedFlagChecklist, { props: { items: partial } })

    const cells = w.findAll('.nt-rf-cell')
    expect(cells).toHaveLength(6)
    expect(w.text()).toContain('乖离率')
    expect(w.text()).toContain('解禁/减持')
    expect(w.text()).toContain('ST/监管异动')
    expect(w.text()).toContain('炸板率')
    expect(w.text()).toContain('封成比')
    expect(w.text()).toContain('量化/拉萨席位占比')

    // 汇总计数：红线 1 / 警戒 1 / 通过 1 / 缺失 3
    expect(w.text()).toContain('红线 1')
    expect(w.text()).toContain('警戒 1')
    expect(w.text()).toContain('通过 1')
    expect(w.text()).toContain('缺失 3')
    expect(w.text()).toContain('否决')
    expect(w.findAll('.nt-rf-cell.is-missing')).toHaveLength(3)
    // 每个排雷项带 NtHint 详情提示按钮而非大段说明墙，且无 button 嵌套 button、无 button[role=listitem]
    expect(w.findAll('.nt-hint').length).toBeGreaterThanOrEqual(6)
    expect(w.findAll('button button')).toHaveLength(0)
    expect(w.findAll('button[role="listitem"]')).toHaveLength(0)
  })

  it('点击排雷卡片派发 select-item', async () => {
    const items: RedFlagItem[] = [
      { key: 'seal_to_amount', label: '封成比', status: 'pass', value: '3.2%' },
    ]
    const w = mount(NtRedFlagChecklist, { props: { items, includeDefaults: false } })
    await w.find('.nt-rf-cell__trigger').trigger('click')
    expect(w.emitted('select-item')?.[0]?.[0]).toMatchObject({ key: 'seal_to_amount', status: 'pass' })
  })

  it('支持 embedded 扁平嵌入模式以避免窄舱盒套盒', () => {
    const w = mount(NtRedFlagChecklist, { props: { items: [], embedded: true } })
    expect(w.find('.nt-redflags').classes()).toContain('is-embedded')
  })
})
