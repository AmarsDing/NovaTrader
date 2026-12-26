import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const request = vi.hoisted(() => vi.fn())
vi.mock('@/api/http', async (importOriginal) => ({ ...(await importOriginal<object>()), request }))

import PanoFactorShadow from '@/workspace/panorama/PanoFactorShadow.vue'
import { applyProduct } from '@/utils/product'
import FactorShadowCard from '../FactorShadowCard.vue'

const variant = (over: object) => ({
  variant: 'champion', label: '原方案', desc: '同口径', status: 'collecting', conclusion: '还在收集，不能下结论（已结算 12 / 60 个交易日）。',
  settled_days: 12, pending_days: 15, ic_mean: 0.0372, ic_t: null, ic_positive: 0.5, low_excess: -0.0074, low_t: null, avg_samples: 2035.9,
  last_scored: '2026-12-24', last_settled: '2026-12-03', notes: [], points: [{ day: '2026-12-02', ic: 0.1, low_excess: -0.01 }, { day: '2026-12-03', ic: null, low_excess: null }],
  ...over,
})
const board = {
  what: '它只做记录，不参与选股，也不影响下单。', headline: '历史样本外评测：扣费后没有显著跑赢等权市场。', verdict: '95% 区间 −17.1% 至 +24.0%，不显著。',
  weight_id: 'daily_composite_v1', required_days: 60, settle_days: 15,
  variants: [variant({}), variant({ variant: 'challenger_neutral', label: '中性化对照', settled_days: 0, pending_days: 0, ic_mean: null, ic_positive: null, low_excess: null, avg_samples: null, points: [], conclusion: '还没有打过分。' })],
}
const selfUse = { mode: 'self_use', capabilities: { stock_signals: true, price_targets: true, price_prediction: true, trading: true, ai_analysis: true } }

beforeEach(() => {
  request.mockReset()
  applyProduct(selfUse)
})
afterEach(() => applyProduct(selfUse))

describe('影子评分卡', () => {
  it('写明用途、样本外结论，未满 60 日时说不能下结论', async () => {
    request.mockResolvedValue(board)
    const w = mount(FactorShadowCard)
    await flushPromises()
    const text = w.text()
    expect(text).toContain('不影响下单')
    expect(text).toContain('扣费后没有显著跑赢等权市场')
    expect(text).toContain('收集中')
    expect(text).toContain('12 / 60')
    expect(text).toContain('-0.74%')
    expect(w.get('[data-testid="shadow-conclusion-champion"]').text()).toContain('不能下结论')
    // 对照版没有数据：占位符，不是 0
    const low = w.findAll('tbody tr').find((r) => r.text().includes('最低一档比全池'))!
    expect(low.findAll('td')[1]!.text()).toBe('—')
  })

  it('读取失败时说没有返回，不显示空成绩', async () => {
    request.mockRejectedValue(new Error('boom'))
    const w = mount(FactorShadowCard)
    await flushPromises()
    expect(w.get('[role="alert"]').text()).toContain('没有返回')
    expect(w.find('table').exists()).toBe(false)
  })

  it('服务端给了不认识的状态，按收集中处理', async () => {
    request.mockResolvedValue({ ...board, variants: [variant({ status: 'great' })] })
    const w = mount(FactorShadowCard)
    await flushPromises()
    expect(w.text()).toContain('收集中')
  })
})

describe('个股影子评分', () => {
  const stock = { status: 'ok', day: '2026-12-24', bucket: 1, buckets: 10, lowest: true, headline: '结论', text: '处于最低一档，历史上偏弱，仅供参考。不影响选股和下单。', contrib: [{ key: 'illiq', label: '非流动性', value: -0.35 }] }

  it('显示档位与仅供参考，展开后看得到因子贡献', async () => {
    request.mockResolvedValue(stock)
    const w = mount(PanoFactorShadow, { props: { code: '600519.SH' } })
    await flushPromises()
    expect(w.text()).toContain('第 1 / 10 档')
    expect(w.text()).toContain('历史上偏弱，仅供参考')
    await w.get('button.nd-link').trigger('click')
    expect(w.text()).toContain('-0.35')
  })

  it('不在评分范围内时没有档位', async () => {
    request.mockResolvedValue({ status: 'unscored', day: '2026-12-24', bucket: 0, buckets: 10, text: '不在评分范围内', contrib: [] })
    const w = mount(PanoFactorShadow, { props: { code: '830799.BJ' } })
    await flushPromises()
    expect(w.text()).toContain('不在评分范围内')
    expect(w.text()).not.toContain('档')
  })

  it('公开研究模式下不请求也不显示', async () => {
    applyProduct({ mode: 'public_research', capabilities: {} })
    const w = mount(PanoFactorShadow, { props: { code: '600519.SH' } })
    await flushPromises()
    expect(request).not.toHaveBeenCalled()
    expect(w.find('[data-testid="stock-factor-shadow"]').exists()).toBe(false)
  })
})
