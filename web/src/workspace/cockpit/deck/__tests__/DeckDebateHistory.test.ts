import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { getBrainCheckpoint, listBrainCheckpoints, normalizeRunCheckpoint } from '@/api/sse-client'
import { mapDebatePayloadToBundle } from '../../copilot/types'
import DeckDebateHistory from '../DeckDebateHistory.vue'

vi.mock('@/api/sse-client', async importOriginal => ({
  ...(await importOriginal<typeof import('@/api/sse-client')>()),
  getBrainCheckpoint: vi.fn(),
  listBrainCheckpoints: vi.fn(),
}))

const list = vi.mocked(listBrainCheckpoints)
const detail = vi.mocked(getBrainCheckpoint)
const record = (threadId: string, symbol = '000881.SZ') => normalizeRunCheckpoint({
  thread_id: threadId, mode: 'deep', kind: 'analyze', symbol, status: 'done', updated_at: '2026-12-29T15:28:35Z',
  completed_stages: [{ stage: 'debate', status: 'ok', output: {
    debate: {
      bull_thesis: [{ point: '多方原文' + threadId, evidence: ['F:close'] }],
      bear_premortem: [{ failure_mode: '空方原文' }],
      judge_summary: '裁决原文',
      invalidation_redline: '收盘跌破MA10的6.5元与均价6.5元，并失守MA5的6.45元',
      citations: [{ evidence_id: 'F:close', quote_span: '收盘价原文' }],
    },
  } }],
})
const cp = record('one')
const other = record('two', '000001.SZ')
const toggle = '[data-testid="debate-history"]'

afterEach(() => vi.resetAllMocks())

describe('已完成深度研判只读回看', () => {
  it('过滤未完成、问答与非深度记录，原样回看三栏，手动返回原上下文', async () => {
    list.mockResolvedValue([
      { ...cp, kind: 'ask' }, { ...cp, status: 'running' }, { ...cp, mode: 'fast' },
      { ...cp, completedStages: [] }, cp,
    ])
    detail.mockResolvedValue(cp)
    const w = mount(DeckDebateHistory, { slots: { default: '当前空票', actions: '唤起智脑' } })
    expect(w.text()).toContain('当前空票')
    expect(list).not.toHaveBeenCalled()
    await w.get(toggle).trigger('click')
    await flushPromises()
    expect(list).toHaveBeenCalledWith(5, 'recent')
    expect(detail).toHaveBeenCalledWith(cp.threadId)
    expect(w.findAll('option')).toHaveLength(1)
    expect(w.get('option').text()).toContain('000881.SZ · 2026-12-29 23:28:35')
    expect(w.text()).toContain('历史研判 · 只读')
    expect(w.text()).toContain('多方原文one')
    expect(w.text()).not.toContain('唤起智脑')
    expect(w.text()).not.toContain('当前空票')
    const tabs = w.findAll('.nt-tabs__item')
    await tabs[1]!.trigger('click')
    expect(w.text()).toContain('空方原文')
    await tabs[2]!.trigger('click')
    expect(w.text()).toContain('裁决原文')
    expect(w.get('.nt-debate__redline-price').text()).toContain('6.50')
    await w.get(toggle).trigger('click')
    expect(w.text()).toContain('当前空票')
    expect(w.text()).not.toContain('裁决原文')
    w.unmount()
  })

  it('切换时清除旧正文，拒绝乱序响应和会话标的不一致的详情', async () => {
    let finish!: (value: typeof cp) => void
    list.mockResolvedValue([cp, other])
    detail.mockReturnValueOnce(new Promise(resolve => { finish = resolve }))
      .mockResolvedValueOnce(other)
      .mockResolvedValueOnce({ ...cp, symbol: other.symbol })
    const w = mount(DeckDebateHistory)
    await w.get(toggle).trigger('click')
    await flushPromises()
    await w.get('select').setValue('two')
    await flushPromises()
    finish(cp)
    await flushPromises()
    expect(w.text()).toContain('多方原文two')
    expect(w.text()).not.toContain('多方原文one')
    await w.get('select').setValue('one')
    await flushPromises()
    expect(w.get('[role="alert"]').text()).toContain('记录已变更')
    expect(w.find('.nt-debate').exists()).toBe(false)
    w.unmount()
  })

  it('保留错误、重试和真实空态，不借用票据或发起新分析', async () => {
    list.mockRejectedValueOnce(new Error('查询失败')).mockResolvedValueOnce([])
    const w = mount(DeckDebateHistory)
    await w.get(toggle).trigger('click')
    await flushPromises()
    await w.get('[role="alert"] button').trigger('click')
    await flushPromises()
    expect(w.get('[role="status"]').text()).toContain('没有已完成')
    expect(detail).not.toHaveBeenCalled()
    w.unmount()
  })

  it.each([
    ['跌破 1475.00 元即证伪', 1475],
    ['收盘跌破MA10的6.5元，跌破布林中轨6.11元', 6.5],
    ['跌破20日均线6.11元', 6.11],
    ['止损价为12.30', 12.3],
    ['跌破MA10，且量比低于1', null],
    ['跌破20日均线', null],
    ['日涨幅低于1.5%', null],
    ['成交额低于1亿元', null],
  ])('证伪条件按价格单位提取，%s', (redline, price) => {
    const result = mapDebatePayloadToBundle({ invalidation_redline: redline }, '000881.SZ')
    expect(result?.judge?.invalidationPrice).toBe(price)
  })
})
