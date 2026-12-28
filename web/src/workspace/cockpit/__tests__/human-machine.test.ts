import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const request = vi.hoisted(() => vi.fn())
vi.mock('@/api/http', async (orig) => ({ ...(await orig<Record<string, unknown>>()), request }))

import NotifyTierPrefs from '@/panels/notify/NotifyTierPrefs.vue'
import NotifyTierBar from '@/panels/notify/NotifyTierBar.vue'
import SignalCasePanel from '@/workspace/cockpit/SignalCasePanel.vue'
import InterventionLedger from '@/workspace/cockpit/review/InterventionLedger.vue'
import { useNotifyStore } from '@/stores/notify'
import { useAlertsStore } from '@/stores/alerts'
import { levelOf } from '@/ui/alert-levels'
import { deskNotify } from '@/utils/notify'

beforeEach(() => {
  setActivePinia(createPinia())
  request.mockReset()
})

const row = { id: 1, at: '2026-10-12T02:00:00Z', symbol: '600519.SH', action: 'veto', reason_code: 'macro_risk', machine_price: 10, machine_volume: 1000, decided_volume: 0, status: 'settled', status_text: '已结算', result: { net: -900, machine: { pnl: 900 }, actual: { pnl: 0 }, nothing: { pnl: 0 } } }

describe('干预账本', () => {
  const ledger = (extra: Record<string, unknown>) => (url: string) =>
    Promise.resolve(url.endsWith('/ledger') ? { verdict: 'insufficient', verdict_text: '已结算 1 次，不足 30 次，只展示记录，不下结论', machine: 900, actual: 0, nothing: 0, net: -900, rows: [row], ...extra } : { level: 'L1' })

  it('少于 30 次只列记录，不显示净贡献', async () => {
    request.mockImplementation(ledger({}))
    const w = mount(InterventionLedger)
    await flushPromises()
    expect(w.text()).toContain('不下结论')
    expect(w.text()).not.toContain('干预净贡献')
    expect(w.text()).toContain('10 × 1000 → 不下单')
  })

  it('有结论时显示净贡献和区间', async () => {
    request.mockImplementation(ledger({ verdict: 'worse', verdict_text: '少赚', net_low: -1500, net_high: -300 }))
    const w = mount(InterventionLedger)
    await flushPromises()
    expect(w.text()).toContain('干预净贡献')
    expect(w.get('[data-testid="ledger-verdict"]').text()).toContain('-1,500 元 到 -300 元')
  })

  it('没有样本时三条线是缺失，不是 0', async () => {
    request.mockImplementation(ledger({ machine: null, actual: null, nothing: null, net: null, rows: [] }))
    const w = mount(InterventionLedger)
    await flushPromises()
    expect(w.findAll('.iled__lines dd').map((d) => d.text())).toEqual(['—', '—', '—'])
  })
})

describe('正反证据', () => {
  it('没有反方证据时明说没有找到', async () => {
    request.mockResolvedValue({ support: [{ text: '策略规则得分 86 分', source: 'signal.rule_score' }], oppose: [], oppose_note: '没有找到反对的证据。不等于没有风险', wrong_if: ['价格跌到止损价 9.50'], win_rate: { text: '最近 40 笔胜率 48%；同期随便买一只上涨的占 52%' }, missing: ['实时行情'] })
    const w = mount(SignalCasePanel, { props: { signalId: '7' } })
    await flushPromises()
    for (const t of ['没有找到反对的证据', '止损价 9.50', '同期随便买', '没有查到：实时行情']) expect(w.text()).toContain(t)
  })
})

describe('提醒分级', () => {
  it('级别以后端为准，只有必须处理才弹窗', async () => {
    expect(levelOf({ tier: 'today', level: 'critical' })).toBe('L2')
    expect(levelOf({ tier: 'must', level: 'high' })).toBe('L3')
    const brief = { what: '成交', holding: '无', size: '无', confidence: '确定', action: '核对' }
    expect(await deskNotify('成交', '', '', { tier: 'today', dedupKey: 'fill:1', brief })).toBe(false)
    expect(useAlertsStore().toasts).toHaveLength(0)
    expect(useNotifyStore().feed[0]?.brief?.action).toBe('核对')
    expect(await deskNotify('持仓急跌', '', '', { tier: 'must', level: 'high', dedupKey: 'market:x' })).toBe(true)
    expect(useAlertsStore().toasts.length).toBeGreaterThan(0)
  })

  it('降级只在用户点确认后提交', async () => {
    const hint = { kind: 'fill', label: '成交回报', from: 'today', to: 'fyi', ignored: 20 }
    request.mockResolvedValue({ daily_cap: 12, pushed_today: 3, queued: 5, hints: [hint] })
    const w = mount(NotifyTierBar)
    await flushPromises()
    expect(w.get('[data-testid="tier-hint"]').text()).toContain('从「今天要看」降为「顺带知道」')
    expect(request).toHaveBeenCalledTimes(1)
    await w.get('[data-testid="tier-hint"] button').trigger('click')
    expect(request).toHaveBeenLastCalledWith('/api/notify/tiering', { method: 'POST', json: expect.objectContaining({ kind: 'fill', tier: 'fyi' }) })
  })
  it('设置里能把交易信号改回必须处理，也能恢复默认', async () => {
    const base = { daily_cap: 12, pushed_today: 0, queued: 0, hints: [] }
    request.mockResolvedValueOnce({ ...base, overrides: [] }).mockResolvedValueOnce({ ...base, overrides: [{ kind: 'signal', tier: 'must' }] }).mockResolvedValueOnce({ ...base, overrides: [] })
    const w = mount(NotifyTierPrefs)
    await flushPromises()
    const select = () => w.get('[data-testid="tier-pref-signal"] select')
    expect((select().element as HTMLSelectElement).value).toBe('default')
    await select().setValue('must')
    await flushPromises()
    expect(request).toHaveBeenLastCalledWith('/api/notify/tiering', { method: 'POST', json: expect.objectContaining({ kind: 'signal', tier: 'must' }) })
    expect((select().element as HTMLSelectElement).value).toBe('must')
    await select().setValue('default')
    await flushPromises()
    expect(request).toHaveBeenLastCalledWith('/api/notify/tiering', { method: 'POST', json: expect.objectContaining({ kind: 'signal', tier: 'default' }) })
  })

  it('读不到当前级别时不显示成默认值', async () => {
    request.mockRejectedValueOnce(new Error('HTTP 500'))
    const w = mount(NotifyTierPrefs)
    await flushPromises()
    expect(w.text()).toContain('当前设置没取到')
    expect(w.find('select').exists()).toBe(false)
  })
})
