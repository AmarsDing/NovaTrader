import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, expect, it, vi } from 'vitest'

const http = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/api/http', async (orig) => ({ ...(await orig<object>()), request: http.request }))

import { checkOrder, getRiskLimits } from '@/api/risk'
import RiskChain from '@/panels/risk/risk-chain.panel.vue'
import { stagePanelParams } from '@/workspace/panel-bus'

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
  http.request.mockReset()
  http.request.mockImplementation(async (url: string) =>
    url.includes('/check') ? { approved: true, results } : url.includes('limits') ? { items } : {},
  )
})

async function mountPreview() {
  stagePanelParams('risk-chain', { book: 'SIM', symbol: '600519.SH', side: 'BUY', price: 1532.68, qty: 100 })
  const w = mount(RiskChain, { attachTo: document.body, props: { params: {} } as never })
  await flushPromises()
  expect(http.request.mock.calls.some(([, opts]) => opts?.method === 'POST')).toBe(false)
  return w
}

it('预填后仅在点击预检时调用干跑接口，显示拦截规则、原因和缺数据项', async () => {
  const w = await mountPreview()
  http.request.mockResolvedValueOnce({
    approved: false,
    block_rule: 'R04',
    reason: '超出价格笼子',
    results: [...results.slice(0, 2), { rule: 'R04', pass: false, note: '价格超限' }],
  })
  await w.get('.form button.nt-btn').trigger('click')
  await flushPromises()
  expect(http.request.mock.calls.filter(([, opts]) => opts?.method === 'POST')).toEqual([
    ['/api/risk/preview', { method: 'POST', json: expect.objectContaining({
      account_type: 'SIM', symbol: '600519.SH', side: 'buy', price: 1532.68, volume: 100, source: 'manual',
    }) }],
  ])
  expect(w.text()).toContain('预检拦截')
  expect(w.text()).toContain('拦截 R04')
  expect(w.text()).toContain('超出价格笼子')
  expect(w.text()).toContain('1/3 通过')
  expect(w.text()).toContain('1 条缺数据未核对')
  expect(w.get('.chain__step.blocked').text()).toContain('R04')
  w.unmount()
})

it('修改数量后清空先前的试算结果，忽略旧参数的迟到回执', async () => {
  const w = await mountPreview()
  const qty = w.get('input[placeholder="数量"]')
  const submit = w.get('.form button.nt-btn')
  await qty.setValue('300')
  http.request.mockResolvedValueOnce({ approved: true, adjusted: true, volume: 200, results })
  await submit.trigger('click')
  await flushPromises()
  expect(w.text()).toContain('预检通过')
  expect(w.text()).toContain('缩量至 200 股')
  await qty.setValue('400')
  expect(w.text()).not.toContain('预检通过')
  let resolve!: (value: unknown) => void
  http.request.mockReturnValueOnce(new Promise((done) => { resolve = done }))
  await submit.trigger('click')
  await qty.setValue('500')
  resolve({ approved: true, results })
  await flushPromises()
  expect(w.text()).not.toContain('预检通过')
  expect(http.request.mock.calls.some(([url]) => url === '/api/risk/check')).toBe(false)
  w.unmount()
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
