import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, expect, it, vi } from 'vitest'

const http = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/api/http', async (orig) => ({ ...(await orig<object>()), request: http.request }))

import { checkOrder, getRiskLimits } from '@/api/risk'
import RiskChain from '@/panels/risk/risk-chain.panel.vue'

const results = [
  { rule: 'R02', name: '行情新鲜', pass: true, note: '' },
  { rule: 'R03', name: '可交易', pass: true, note: '未核对（缺数据）：公司行动、严重异动' },
  { rule: 'R17', name: '危机流动性降仓', pass: true, note: '未核对（缺数据）：危机流动性指标' },
]
const items = [
  { key: 'risk.max_portfolio_cvar', name: '组合日度 CVaR(95%)', unit: '%', limit: 0.025, used: -1, ratio: -1, note: '未核对（缺数据）' },
  { key: 'risk.max_cancel_ratio', name: '当日撤单率', unit: '%', limit: 0.4, used: 0.25, ratio: 0.625, note: 'R14 撤单率（撤 5 / 报 20）' },
]

beforeEach(() => {
  setActivePinia(createPinia())
  http.request.mockImplementation(async (url: string) =>
    url.includes('/check') ? { approved: true, results } : url.includes('limits') ? { items } : {},
  )
})

it('放行但缺数据的规则标成未核对，核对过的仍是通过', async () => {
  const { hits } = await checkOrder({ symbol: '600519.SH' })
  expect(hits.map((h) => [h.code, h.pass, h.unchecked])).toEqual([
    ['R02', true, false],
    ['R03', true, true],
    ['R17', true, true],
  ])
  const cancel = (await getRiskLimits('SIM')).find((i) => i.key === 'risk.max_cancel_ratio')
  expect([cancel?.used, cancel?.limit]).toEqual([0.25, 0.4])
})

it('规则链面板：R19 没有收益数据时写未核对，撤单率有读数', async () => {
  const w = mount(RiskChain, { attachTo: document.body, props: { params: {} } as never })
  await flushPromises()
  const r19 = w.findAll('.chain__step').find((n) => n.text().includes('R19'))
  expect(r19?.text()).toContain('未核对')
  expect(w.text()).toContain('当日撤单率')
  expect(w.text()).toContain('25.00%')
  w.unmount()
})
