/**
 * W1-T2 后端 API 适配器合同测试：
 * - strategy.getDriverAttributions：真实 TreeSHAP 驱动归因接口 + null-safe 归一化；
 * - risk：R00–R19 统一目录（含 R18 HHI 0.15/0.25 与 R19 CVaR 0.025）+ getRiskLimits -1 哨兵安全转 null；
 * - backtest.listTrades：保留可选 decisionId / signalId；
 * - causal.listNarratives：保留可选 profileId / clusterId；
 * - market.getQuote：回填 peTtm / pb / circMv / totalMv / freeFloatMv 到 securityStore 且不破坏 basicsLoaded；
 * - 全 7 个 API 模块（strategy / risk / backtest / trade / intel / causal / market）透传 signal / timeoutMs。
 */
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it, vi } from 'vitest'

vi.mock('@/api/http', () => ({
  request: vi.fn(),
}))

import { request } from '@/api/http'
import { listTrades, getTask } from '@/api/backtest'
import { listNarratives } from '@/api/causal'
import { hotWords } from '@/api/intel'
import { fetchSecurityBasics, getQuote } from '@/api/market'
import {
  getRiskLimits,
  getRiskRuleMeta,
  getRiskState,
  RISK_DEFAULTS,
  RISK_RULE_CATALOG,
} from '@/api/risk'
import { getDriverAttributions } from '@/api/strategy'
import { getAccount } from '@/api/trade'
import { useSecurityStore } from '@/stores/security'

const requestMock = vi.mocked(request)

beforeEach(() => {
  requestMock.mockReset()
  localStorage.clear()
  setActivePinia(createPinia())
})

describe('strategy.getDriverAttributions', () => {
  it('规范化 TreeSHAP 归因、缺失因子 value 保留 null 并透传 signal/timeoutMs', async () => {
    const ctrl = new AbortController()
    requestMock.mockResolvedValueOnce({
      symbol: '600519.SH',
      latest: {
        id: 101,
        symbol: '600519.SH',
        ts: '2026-12-24T09:35:00Z',
        strategy: 'first_board_weak2strong',
        regime_stage: 'warm',
        veto_passed: true,
        veto_reasons: [],
        base_prob: 0.72,
        final_prob: 0.81,
        role_tag: 'space_leader',
        invalidation_cond: '跌破日内均线 VWAP 且 OFI 翻负',
        shap_drivers: [
          { feature: 'ofi_z', label: '五档 OFI', value: 2.31, contribution: 0.06, direction: 'positive' },
          { feature: 'vpin_pct', label: 'VPIN(缺失)', value: null, contribution: 0, direction: 'neutral' },
        ],
      },
      items: [
        {
          id: 101,
          symbol: '600519.SH',
          ts: '2026-12-24T09:35:00Z',
          strategy: 'first_board_weak2strong',
          regime_stage: 'warm',
          veto_passed: true,
          veto_reasons: [],
          base_prob: 0.72,
          final_prob: 0.81,
          role_tag: 'space_leader',
          invalidation_cond: '跌破日内均线 VWAP 且 OFI 翻负',
          shap_drivers: [
            { feature: 'ofi_z', label: '五档 OFI', value: 2.31, contribution: 0.06, direction: 'positive' },
            { feature: 'vpin_pct', label: 'VPIN(缺失)', value: null, contribution: 0, direction: 'neutral' },
          ],
        },
      ],
    })

    const res = await getDriverAttributions('600519.SH', 5, { signal: ctrl.signal, timeoutMs: 3500 })
    expect(requestMock).toHaveBeenCalledWith('/api/strategy/attributions/600519.SH', {
      query: { limit: 5 },
      signal: ctrl.signal,
      timeoutMs: 3500,
    })
    expect(res.symbol).toBe('600519.SH')
    expect(res.latest?.baseProb).toBe(0.72)
    expect(res.latest?.finalProb).toBe(0.81)
    expect(res.latest?.roleTag).toBe('space_leader')
    expect(res.latest?.shapDrivers[0]).toMatchObject({ feature: 'ofi_z', value: 2.31, contribution: 0.06 })
    expect(res.latest?.shapDrivers[1]).toMatchObject({ feature: 'vpin_pct', value: null, direction: 'neutral' })
  })
})

describe('risk R00–R19 目录与 -1 哨兵转 null', () => {
  it('统一覆盖 R00–R19 全部 20 条规则，且 R18/R19 默认阈值与后端 params.go 一致', () => {
    expect(RISK_RULE_CATALOG).toHaveLength(20)
    expect(RISK_RULE_CATALOG.map((r) => r.code)).toEqual([
      'R00', 'R01', 'R02', 'R03', 'R04', 'R05', 'R06', 'R07', 'R08', 'R09',
      'R10', 'R11', 'R12', 'R13', 'R14', 'R15', 'R16', 'R17', 'R18', 'R19',
    ])
    expect(RISK_DEFAULTS.maxStockHhi).toBe(0.15)
    expect(RISK_DEFAULTS.maxSectorHhi).toBe(0.25)
    expect(RISK_DEFAULTS.maxPortfolioCvar).toBe(0.025)
    expect(getRiskRuleMeta('r18')?.defaults).toEqual({ maxStockHhi: 0.15, maxSectorHhi: 0.25 })
    expect(getRiskRuleMeta('R19')?.defaults).toEqual({ maxPortfolioCvar: 0.025 })
  })

  it('getRiskLimits 将后端 -1 哨兵安全转为 null，但保留当日亏损盈利日的负值 used', async () => {
    const ctrl = new AbortController()
    requestMock.mockResolvedValueOnce({
      items: [
        { key: 'risk.max_stock_hhi', name: '个股集中度 HHI', unit: 'HHI', limit: 0.15, used: -1, ratio: -1, note: 'R18' },
        { key: 'risk.max_portfolio_cvar', name: '组合 CVaR', unit: '%', limit: -1, used: -1, ratio: -1, note: 'R19' },
        { key: 'risk.daily_loss_pct', name: '当日亏损', unit: '%', limit: 0.02, used: -0.012, ratio: -1, note: 'R15' },
        { key: 'risk.max_daily_buys', name: '当日开仓笔数', unit: '笔', limit: 10, used: 0, ratio: 0, note: 'R10' },
      ],
    })
    const items = await getRiskLimits('SIM', { signal: ctrl.signal, timeoutMs: 3000 })
    expect(requestMock).toHaveBeenCalledWith('/api/risk/limits', {
      query: { account_type: 'SIM' },
      signal: ctrl.signal,
      timeoutMs: 3000,
    })
    expect(items[0]).toMatchObject({ key: 'risk.max_stock_hhi', limit: 0.15, used: null, ratio: null })
    expect(items[1]).toMatchObject({ key: 'risk.max_portfolio_cvar', limit: null, used: null, ratio: null })
    // 盈利日（-1.2%）保留负值，仅 ratio=-1 转 null
    expect(items[2]).toMatchObject({ key: 'risk.daily_loss_pct', limit: 0.02, used: -0.012, ratio: null })
    // 真值 0 原样保留，不被当成缺失
    expect(items[3]).toMatchObject({ key: 'risk.max_daily_buys', limit: 10, used: 0, ratio: 0 })
  })
})

describe('backtest / causal / market / trade / intel W1-T2 扩展与 AbortSignal 透传', () => {
  it('backtest.listTrades 保留 decisionId 与 signalId（若后端返回），并透传 signal', async () => {
    const ctrl = new AbortController()
    requestMock.mockResolvedValueOnce({
      trades: [
        { seq: 1, symbol: '600519.SH', side: 'buy', time: '2026-12-24', price: 1500, quantity: 100, decision_id: 'dec-7', signal_id: 42 },
        { seq: 2, symbol: '600519.SH', side: 'sell', time: '2026-12-25', price: 1550, quantity: 100 },
      ],
    })
    const trades = await listTrades('task-1', { signal: ctrl.signal })
    expect(requestMock).toHaveBeenCalledWith('/api/backtest/tasks/task-1/trades', {
      query: { limit: 1000 },
      signal: ctrl.signal,
    })
    expect(trades[0]).toMatchObject({ decisionId: 'dec-7', signalId: '42' })
    expect(trades[1]).not.toHaveProperty('decisionId')
    expect(trades[1]).not.toHaveProperty('signalId')
  })

  it('causal.listNarratives 保留 profileId 与 clusterId（若存在）并透传 signal/timeoutMs', async () => {
    const ctrl = new AbortController()
    requestMock.mockResolvedValueOnce({
      total: 1,
      narratives: [
        {
          id: 9,
          thread_key: 'ai-chip',
          title: '国产算力突破',
          taxonomy_code: 'TECH',
          lifecycle_stage: 'accelerating',
          profile_id: 301,
          cluster_id: 'clu-88',
        },
      ],
    })
    const res = await listNarratives({ stage: 'accelerating', signal: ctrl.signal, timeoutMs: 4000 })
    expect(requestMock).toHaveBeenCalledWith('/api/intel/narratives', {
      query: { stage: 'accelerating', taxonomy: undefined, active_only: undefined, as_of: undefined, limit: undefined },
      signal: ctrl.signal,
      timeoutMs: 4000,
    })
    expect(res.narratives[0]).toMatchObject({ profileId: '301', clusterId: 'clu-88' })
  })

  it('market.getQuote 回填 peTtm/pb/circMv/totalMv/freeFloatMv 到 securityStore 且不污染 basicsLoaded', async () => {
    const sec = useSecurityStore()
    requestMock.mockResolvedValueOnce({
      symbol: '600519.SH',
      name: '贵州茅台',
      market: 'SH',
      last: 1500,
      pe_ttm: 22.8,
      pb: 7.9,
      circ_mv: 1_880_000_000_000,
      total_mv: 1_880_000_000_000,
      free_float_mv: 820_000_000_000,
      found: true,
    })
    const q = await getQuote('600519.SH')
    expect(q.freeFloatMv).toBe(820_000_000_000)
    const entry = sec.get('600519.SH')
    expect(entry).toMatchObject({
      name: '贵州茅台',
      peTtm: 22.8,
      pb: 7.9,
      circMv: 1_880_000_000_000,
      totalMv: 1_880_000_000_000,
      freeFloatMv: 820_000_000_000,
      basicsLoaded: false,
    })

    // fetchSecurityBasics 返回的数据带 basicsLoaded: true，且后续 getQuote 不会把 basicsLoaded 覆盖回 false
    requestMock.mockResolvedValueOnce({
      list: [{ code: '600519.SH', name: '贵州茅台', industry: '白酒', pe_ttm: 22.5, pb: 7.8 }],
    })
    const basics = await fetchSecurityBasics(['600519.SH'])
    expect(basics[0]?.basicsLoaded).toBe(true)
    sec.put(basics)
    expect(sec.get('600519.SH')?.basicsLoaded).toBe(true)

    requestMock.mockResolvedValueOnce({ symbol: '600519.SH', name: '贵州茅台', pe_ttm: 23.1, found: true })
    await getQuote('600519.SH')
    expect(sec.get('600519.SH')?.basicsLoaded).toBe(true)
    expect(sec.get('600519.SH')?.peTtm).toBe(23.1)
  })

  it('risk / backtest / trade / intel 均正确透传 AbortSignal 与 timeoutMs', async () => {
    const ctrl = new AbortController()
    requestMock.mockResolvedValue({})

    await getRiskState({ signal: ctrl.signal, timeoutMs: 2000 })
    expect(requestMock).toHaveBeenLastCalledWith('/api/risk/state', { signal: ctrl.signal, timeoutMs: 2000 })

    await getTask('t-9', { signal: ctrl.signal })
    expect(requestMock).toHaveBeenLastCalledWith('/api/backtest/tasks/t-9', { signal: ctrl.signal })

    await getAccount('SIM', { signal: ctrl.signal, timeoutMs: 2500 })
    expect(requestMock).toHaveBeenLastCalledWith('/api/trade/account', {
      query: { account: 'SIM' },
      signal: ctrl.signal,
      timeoutMs: 2500,
    })

    await hotWords(4, { signal: ctrl.signal, timeoutMs: 3000 })
    expect(requestMock).toHaveBeenLastCalledWith('/api/intel/hotwords', {
      query: { limit: 20, buckets: 4 },
      signal: ctrl.signal,
      timeoutMs: 3000,
    })
  })
})
