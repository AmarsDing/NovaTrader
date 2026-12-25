import { afterEach, describe, expect, it, vi } from 'vitest'

import { DEFAULT_LAYOUT, PUBLIC_LAYOUT } from '@/workspace/desks'
import { getPanel, listPanels } from '@/workspace/panel-registry'

import { applyProduct, can, CAPABILITIES, isPublicResearch, product, refreshProduct } from '../product'

const mocks = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/api/http', async (importOriginal) => ({ ...(await importOriginal<object>()), request: mocks.request }))

const open = Object.fromEntries(CAPABILITIES.map((c) => [c, true]))

describe('产品模式能力位', () => {
  afterEach(() => {
    applyProduct({ mode: 'self_use', capabilities: open })
  })

  it('自用模式：默认屏与全部面板不变', () => {
    expect(isPublicResearch.value).toBe(false)
    expect(DEFAULT_LAYOUT.every((p) => getPanel(p.id))).toBe(true)
    expect(CAPABILITIES.every(can)).toBe(true)
  })

  it('公开研究模式：信号、交易、风控、智脑面板都打不开，行情照常', () => {
    applyProduct({ mode: 'public_research', notice: 'n', capabilities: open })
    expect(CAPABILITIES.some(can)).toBe(false)
    for (const id of ['signals', 'trade', 'trade-bar', 'overview', 'risk-chain', 'screener', 'watchlist', 'morning-briefing', 'brain-monitor', 'signals#2']) {
      expect(getPanel(id), id).toBeUndefined()
    }
    expect(PUBLIC_LAYOUT.every((p) => getPanel(p.id))).toBe(true)
    expect(listPanels().some((p) => p.id === 'trade')).toBe(false)
    expect(product.notice).toBe('n')
  })

  it.each([
    ['模式不认识', { mode: 'demo', capabilities: open }],
    ['没有模式', { capabilities: open }],
    ['空回执', null],
  ])('%s 时按更严格处理', (_name, raw) => {
    applyProduct(raw)
    expect(isPublicResearch.value).toBe(true)
    expect(can('trading')).toBe(false)
  })

  it('自用模式下缺失的能力位按关闭处理', () => {
    applyProduct({ mode: 'self_use', capabilities: { trading: 'yes' } })
    expect(can('trading')).toBe(false)
    expect(can('stock_signals')).toBe(false)
  })

  it('读取失败保持现状，不把自用界面藏起来', async () => {
    mocks.request.mockRejectedValueOnce(new Error('offline'))
    await refreshProduct()
    expect(can('trading')).toBe(true)
  })
})
