import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'
import HoldingShockCard from '../HoldingShockCard.vue'
import LhbSeatEcologyCard from '../LhbSeatEcologyCard.vue'
import NarrativeRadarPanel from '../NarrativeRadarPanel.vue'
import PolicySemanticDiffCard from '../PolicySemanticDiffCard.vue'

beforeEach(() => setActivePinia(createPinia()))

describe('接口报错时写「没取到」，不写「暂无」', () => {
  const cases = [
    { name: '叙事雷达', comp: NarrativeRadarPanel, props: { items: [] }, failed: '叙事线程没取到', empty: '暂无活跃叙事线程', event: 'refresh' },
    { name: '政策比对', comp: PolicySemanticDiffCard, props: { diffs: [] }, failed: '政策比对没取到', empty: '暂无政策语义比对', event: 'retry' },
    { name: '龙虎榜席位', comp: LhbSeatEcologyCard, props: { items: [] }, failed: '龙虎榜席位没取到', empty: '暂无龙虎榜四维席位画像', event: 'refresh' },
    { name: '持仓冲击', comp: HoldingShockCard, props: { report: null }, failed: '持仓冲击没取到', empty: '当前账户尚无持仓记录', event: 'refresh' },
  ]
  for (const c of cases) {
    it(c.name, async () => {
      const w = mount(c.comp as never, { props: { ...c.props, failed: true } as never })
      expect(w.text()).toContain(c.failed)
      expect(w.text()).not.toContain(c.empty)
      const retry = w.findAll('.nt-empty-box button').find((b) => b.text() === '重试')
      await retry!.trigger('click')
      expect(w.emitted(c.event)).toHaveLength(1)
      await w.setProps({ failed: false } as never)
      expect(w.text()).toContain(c.empty)
    })
  }
})
