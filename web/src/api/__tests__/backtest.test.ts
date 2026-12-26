/**
 * backtest API 适配层（W8b；R-UI-20/23 数据纪律）合同测试：
 * - normalizeTrustBar：camel/snake 双口径归一；契约零值折缺（0=未统计/未声明 → null），
 *   tradeCount 保留 0（0 笔=样本不足结论位，是有信息的事实）；缺包/错形 → 全缺位对象；
 * - getTask：详情读口带信任条与原始参数；trust_bar 缺包合成全缺位（前端不整段另设分支）；
 * - getReport：assumptions/warnings 清单归一（非数组 → 空清单，不伪造）。
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { getReport, getTask, listTrades, normalizeTrustBar } from '../backtest'

vi.mock('@/api/http', () => ({ request: vi.fn() }))

async function mockedRequest() {
  const mod = await import('@/api/http')
  return mod.request as unknown as ReturnType<typeof vi.fn>
}

beforeEach(async () => {
  ;(await mockedRequest()).mockReset()
})

describe('normalizeTrustBar（契约零值折缺）', () => {
  it('snake_case 全字段行归一为 camel 类型', () => {
    const bar = normalizeTrustBar({
      bars_total: 120,
      trading_days: 100,
      trade_count: 42,
      window_start: '2026-01-01',
      window_end: '2026-06-01',
      cost_model: 'fee+slippage',
      fee_bps: 2.5,
      slippage_bps: 10,
      blind_verified: true,
      pbo_verified: false,
      dataset_manifest_id: 'm-1',
      dataset_hash: 'h-1',
    })
    expect(bar).toEqual({
      barsTotal: 120,
      tradingDays: 100,
      tradeCount: 42,
      windowStart: '2026-01-01',
      windowEnd: '2026-06-01',
      costModel: 'fee+slippage',
      feeBps: 2.5,
      slippageBps: 10,
      blindVerified: true,
      pboVerified: false,
      datasetManifestId: 'm-1',
      datasetHash: 'h-1',
    })
  })

  it('0=未统计/未声明折 null；tradeCount 的 0 保留（样本不足结论位）', () => {
    const bar = normalizeTrustBar({
      barsTotal: 0,
      tradingDays: 0,
      tradeCount: 0,
      feeBps: 0,
      slippageBps: 0,
      windowStart: '',
      costModel: '',
      blindVerified: false,
      pboVerified: false,
      datasetManifestId: '',
      datasetHash: '',
    })
    expect(bar.barsTotal).toBeNull()
    expect(bar.tradingDays).toBeNull()
    expect(bar.tradeCount).toBe(0)
    expect(bar.feeBps).toBeNull()
    expect(bar.slippageBps).toBeNull()
    expect(bar.windowStart).toBe('')
    expect(bar.blindVerified).toBe(false)
  })

  it('整条缺包/错形 → 全缺位对象（零值=未验证，绝不渲染已验证）', () => {
    const bar = normalizeTrustBar(undefined)
    expect(bar.blindVerified).toBe(false)
    expect(bar.pboVerified).toBe(false)
    expect(bar.barsTotal).toBeNull()
    expect(bar.feeBps).toBeNull()
    expect(bar.costModel).toBe('')
    expect(bar.datasetManifestId).toBe('')
  })
})

describe('getTask 详情读口', () => {
  it('返回任务基座 + trustBar + config 原始参数', async () => {
    const req = await mockedRequest()
    req.mockResolvedValue({
      id: 7,
      name: '回归 A',
      strategy: 'breakout_ref',
      freq: '1d',
      status: 'succeeded',
      start_date: '2026-01-01',
      end_date: '2026-06-01',
      trust_bar: { bars_total: 60, trade_count: 12, blind_verified: true, dataset_manifest_id: 'm-1' },
      config: { strategy: 'breakout_ref', initial_cash: 100000 },
      summary: { total_return: 0.12, has_report: true },
    })
    const detail = await getTask('7')
    expect(req).toHaveBeenCalledWith('/api/backtest/tasks/7')
    expect(detail.name).toBe('回归 A')
    expect(detail.totalReturn).toBe(0.12)
    expect(detail.trustBar.barsTotal).toBe(60)
    expect(detail.trustBar.blindVerified).toBe(true)
    expect(detail.config).toEqual({ strategy: 'breakout_ref', initial_cash: 100000 })
  })

  it('trust_bar 缺包合成全缺位；config 缺省为 null（缺步灰显不崩）', async () => {
    const req = await mockedRequest()
    req.mockResolvedValue({ id: 8, name: '无判据任务', status: 'failed' })
    const detail = await getTask('8')
    expect(detail.trustBar.blindVerified).toBe(false)
    expect(detail.trustBar.barsTotal).toBeNull()
    expect(detail.config).toBeNull()
  })
})

describe('getReport 假设/警告清单', () => {
  it('assumptions/warnings 原样归一为字符串数组', async () => {
    const req = await mockedRequest()
    req.mockResolvedValue({
      report: {
        metrics: { total_return: 0.05 },
        equity: [],
        warnings: ['样本内只有 3 笔成交'],
        assumptions: ['佣金按万 2.5 双边', '滑点按 10bps'],
      },
    })
    const rep = await getReport('9')
    expect(rep.assumptions).toEqual(['佣金按万 2.5 双边', '滑点按 10bps'])
    expect(rep.warnings).toEqual(['样本内只有 3 笔成交'])
  })

  it('assumptions 缺省/非数组 → 空清单（前端 8 格灰显，不伪造条目）', async () => {
    const req = await mockedRequest()
    req.mockResolvedValue({ report: { metrics: {}, warnings: null } })
    const rep = await getReport('9')
    expect(rep.assumptions).toEqual([])
    expect(rep.warnings).toEqual([])
    expect(rep.brinsonAttribution).toBeUndefined()
    expect(rep.monteCarlo).toBeUndefined()
    expect(rep.walkForward).toBeUndefined()
  })

  it('Wave 2A 扩展：归一 brinsonAttribution / monteCarlo / walkForward 并严守缺数不为 0', async () => {
    const req = await mockedRequest()
    req.mockResolvedValue({
      report: {
        metrics: { total_return: 0.24, sharpe: 1.65 },
        equity: [],
        warnings: [],
        assumptions: [],
        brinson: {
          portfolio_return: 0.14,
          benchmark_return: 0.06,
          excess_return: 0.08,
          allocation: 0.025,
          selection: 0.05,
          interaction: 0.005,
          residual: 0,
          sectors: [
            {
              sector: '电子',
              portfolio_weight: 0.4,
              benchmark_weight: 0.25,
              active_weight: 0.15,
              portfolio_return: 0.2,
              benchmark_return: 0.1,
              allocation: 0.006,
              selection: 0.025,
              interaction: 0.015,
              total_effect: 0.046,
            },
          ],
        },
        monte_carlo: {
          runs: 2000,
          block: 5,
          method: 'stationary_circular_block_bootstrap',
          return_p2_5: -0.08,
          return_p50: 0.18,
          return_p97_5: 0.42,
          drawdown_p2_5: 0.03,
          drawdown_p50: 0.09,
          drawdown_p97_5: 0.19,
          drawdown_p99: 0.23,
          drawdown_cvar95: 0.21,
          loss_prob: 0.12,
        },
        walk_forward: {
          purge_days: 5,
          embargo_days: 3,
          mean_is_sharpe: 1.9,
          sharpe_decay: 0.78,
          stitched_dsr: 0.96,
          combined: { sharpe: 1.48, total_return: 0.21 },
          flags: [],
          windows: [
            {
              train_start: '2024-01-02',
              train_end: '2024-06-28',
              test_start: '2024-07-08',
              test_end: '2024-09-30',
              purge_days: 5,
              embargo_days: 3,
              robustness: 0.82,
              pbo: null,
            },
          ],
        },
      },
    })

    const rep = await getReport('10')
    expect(rep.brinsonAttribution?.excessReturn).toBe(0.08)
    expect(rep.brinsonAttribution?.sectors[0].sector).toBe('电子')
    expect(rep.brinsonAttribution?.sectors[0].totalEffect).toBe(0.046)
    expect(rep.monteCarlo).toMatchObject({
      runs: 2000,
      drawdownP2_5: 0.03,
      drawdownP97_5: 0.19,
      drawdownP99: 0.23,
      drawdownCVaR95: 0.21,
      drawdownP95: null,
    })
    expect(rep.walkForward).toMatchObject({
      purgeDays: 5,
      embargoDays: 3,
      oosSharpeRatio: 1.48,
      meanIsSharpe: 1.9,
      sharpeDecay: 0.78,
      stitchedDsr: 0.96,
    })
    expect(rep.walkForward?.windows[0].pbo).toBeNull()
  })
})

describe('listTrades 盈亏口径与分页', () => {
  it('只有清仓腿带盈亏：买入、部分卖出、除权入账的 0 还原为缺', async () => {
    ;(await mockedRequest()).mockResolvedValue({
      trades: [
        { seq: 1, symbol: 'A', side: 'buy', pnl: 0 },
        { seq: 2, symbol: 'A', side: 'dividend', pnl: 0 },
        { seq: 3, symbol: 'A', side: 'sell', pnl: 0 },
        { seq: 4, symbol: 'A', side: 'sell', pnl: 120 },
        { seq: 5, symbol: 'B', side: 'delist', pnl: -5000 },
      ],
    })
    const rows = await listTrades('1')
    expect(rows.map((r) => r.pnl)).toEqual([null, null, null, 120, -5000])
    const { aggregateSymbolStats, classifyExitReasons } = await import('@/view/backtest-symbol-stats')
    expect(aggregateSymbolStats(rows)[0]).toMatchObject({ symbol: 'A', winRate: 1, avgPnl: 120 })
    expect(classifyExitReasons(rows).reduce((n, b) => n + b.count, 0)).toBe(3)
  })

  it('超过一页继续取，不再停在前 200 笔', async () => {
    const req = await mockedRequest()
    const page = (n: number) => ({ trades: Array.from({ length: n }, (_, i) => ({ seq: i, symbol: 'A', side: 'buy' })) })
    req.mockResolvedValueOnce(page(1000)).mockResolvedValueOnce(page(3))
    expect(await listTrades('1')).toHaveLength(1003)
    expect(req.mock.calls[1]![1]).toMatchObject({ query: { limit: 1000, offset: 1000 } })
  })
})
