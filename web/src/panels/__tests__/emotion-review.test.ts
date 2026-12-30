import { flushPromises, shallowMount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { expect, it, vi } from 'vitest'
import EmotionReview from '../brain/emotion-review.panel.vue'

vi.mock('@/api/http', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/http')>(),
  request: async (path: string) => path === '/api/brain/prediction-checks' ? {
    items: [{
      signalDate: '2026-12-28',
      checkDate: '2026-12-29',
      source: 'briefing',
      partial: true,
      missing: ['bars'],
      results: [
        { symbol: 'A', hit: false, relimit: false },
        { symbol: 'B', pct: 0, hit: false, relimit: false },
        { symbol: 'C', pct: -1.5, hit: false, relimit: false },
        { symbol: 'D', pct: 3, hit: true, relimit: false },
        { symbol: 'E', pct: 10, hit: true, relimit: true },
      ],
    }],
  } : {},
}))

it('明日验证区分缺失、持平和走弱，保留收涨及涨停结果', async () => {
  setActivePinia(createPinia())
  const wrapper = shallowMount(EmotionReview, { global: { renderStubDefaultSlot: true } })
  await flushPromises()
  await wrapper.findAll('button').find((button) => button.text() === '明日验证')!.trigger('click')
  const rows = wrapper.findAll('details tbody tr').map((row) => row.findAll('td').slice(2).map((td) => td.text()))
  wrapper.unmount()
  expect(rows).toEqual([
    ['没取到', '没取到'],
    ['0.00%', '持平'],
    ['-1.50%', '走弱'],
    ['3.00%', '收涨'],
    ['10.00%', '涨停'],
  ])
})
