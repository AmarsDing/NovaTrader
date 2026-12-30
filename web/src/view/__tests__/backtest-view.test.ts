/**
 * BacktestView 结果页六步骨架（W8b；R-UI-20/23/44）合同测试：
 * - 六步固定顺序（结论→信任条→假设→曲线→交易明细→原始参数），data-step 键序锁定；
 * - 结论 7 KPI（批次 A6 起含盈亏比）+ 警告行归入结论段；假设固定 8 格、未声明槽灰显保位；原始参数 mono 展开；
 * - 详情读口独立降级：getTask 挂 → 信任条 12 槽全缺位 + 参数段缺位徽注，报告本体五步照常（缺步灰显）。
 */
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import BacktestView from '../BacktestView.vue'
import NtTrustBar from '@/display/NtTrustBar.vue'
import type { BacktestReport, BacktestTask, BacktestTaskDetail, BacktestTrade } from '@/api/backtest'

const task: BacktestTask = {
  id: '1',
  name: '回归 A',
  kind: 'single',
  strategy: 'breakout_ref',
  freq: '1d',
  status: 'succeeded',
  progress: 100,
  message: '',
  start: '2026-01-01',
  end: '2026-06-01',
  totalReturn: 0.12,
  maxDrawdown: -0.03,
  winRate: 0.6,
  hasReport: true,
}

const report: BacktestReport = {
  metrics: { totalReturn: 0.12, annualReturn: 0.3, maxDrawdown: -0.03, sharpe: 1.5, winRate: 0.6, profitFactor: 1.8, rounds: 5 },
  equity: [{ day: '2026-01-02', equity: 1, benchmark: 1, drawdown: 0 }],
  warnings: ['样本内只有 5 笔成交'],
  assumptions: ['佣金按万 2.5 双边', '滑点按 10bps'],
}

const trustBar = {
  barsTotal: 120,
  tradingDays: 100,
  tradeCount: 5,
  windowStart: '2026-01-01',
  windowEnd: '2026-06-01',
  costModel: 'fee+slippage',
  feeBps: 2.5,
  slippageBps: 10,
  blindVerified: true,
  pboVerified: false,
  datasetManifestId: 'm-1',
  datasetHash: 'h-1',
}

const detail: BacktestTaskDetail = {
  ...task,
  trustBar,
  config: { strategy: 'breakout_ref', initial_cash: 100000 },
}

const api = vi.hoisted(() => ({
  listTasks: vi.fn(async () => [task]),
  listStrategies: vi.fn(async () => []),
  createTask: vi.fn(async () => ({})),
  getReport: vi.fn(async () => report),
  listTrades: vi.fn(async (): Promise<BacktestTrade[]> => []),
  getTask: vi.fn(async () => detail),
}))

vi.mock('@/api/backtest', () => api)

const mountOptions = {
  global: {
    stubs: { NtEquityCurve: true, ResearchJobs: true },
  },
}

async function openReport() {
  const wrapper = mount(BacktestView, mountOptions)
  await flushPromises()
  const btn = wrapper.findAll('button').find((b) => b.text() === '报告')
  expect(btn).toBeTruthy()
  await btn!.trigger('click')
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  api.listTasks.mockResolvedValue([task])
  api.listStrategies.mockResolvedValue([])
  api.getReport.mockResolvedValue(report)
  api.listTrades.mockResolvedValue([])
  api.getTask.mockResolvedValue(detail)
})

describe('六步骨架（步骤序固定）', () => {
  it('data-step 键序锁定：conclusion→trust→assumptions→curve→trades→params', async () => {
    const wrapper = await openReport()
    expect(wrapper.findAll('[data-step]').map((el) => el.attributes('data-step'))).toEqual([
      'conclusion',
      'trust',
      'assumptions',
      'curve',
      'trades',
      'params',
    ])
    wrapper.unmount()
  })

  it('结论段 7 KPI 全出（含盈亏比）、警告行归入结论段；信任条判据位按详情渲染', async () => {
    const wrapper = await openReport()
    const conclusion = wrapper.find('[data-step="conclusion"]')
    expect(conclusion.findAll('.nt-stat')).toHaveLength(7)
    // 批次 A6：盈亏比卡（profitFactor 1.8 → 1.80，口径注脚「总盈利 / 总亏损」）
    expect(conclusion.text()).toContain('盈亏比')
    expect(conclusion.text()).toContain('1.80')
    expect(conclusion.text()).toContain('样本内只有 5 笔成交')
    const trust = wrapper.findComponent(NtTrustBar)
    expect(trust.props('bar')).toEqual(trustBar)
    expect(wrapper.find('[data-step="trust"]').text()).toContain('已验证')
    expect(wrapper.find('[data-step="trust"]').text()).toContain('未验证') // pboVerified=false 灰显
    wrapper.unmount()
  })

  it.each([
    [-4.4089202572845325, '-4.41'],
    [0, '0.00'],
    [null, '—'],
  ] as const)('结论卡夏普 %s 与对比表统一显示为 %s', async (sharpe, expected) => {
    api.getReport.mockResolvedValue({ ...report, metrics: { ...report.metrics, sharpe } })
    const wrapper = await openReport()
    const card = wrapper.findAll('[data-step="conclusion"] .nt-stat').find((el) => el.get('.nt-stat__k').text() === '夏普')
    expect(card?.get('.nt-stat__v').text()).toBe(expected)
    wrapper.unmount()
  })

  it('假设固定 8 格：声明填两格、六槽灰显「未声明」；原始参数 mono 原文展开', async () => {
    const wrapper = await openReport()
    const cells = wrapper.findAll('[data-step="assumptions"] [data-slot]')
    expect(cells).toHaveLength(8)
    expect(cells[0].text()).toBe('佣金按万 2.5 双边')
    expect(cells[1].text()).toBe('滑点按 10bps')
    expect(cells[2].text()).toBe('未声明')
    expect(cells.filter((c) => c.text() === '未声明')).toHaveLength(6)
    const pre = wrapper.find('[data-step="params"] pre')
    expect(pre.exists()).toBe(true)
    expect(pre.text()).toContain('initial_cash')
    wrapper.unmount()
  })
})

describe('详情读口独立降级（缺步灰显，不拖死报告）', () => {
  it('getTask 挂 → 信任条 12 槽全缺位+参数段缺位徽注，结论/曲线/明细照常', async () => {
    api.getTask.mockRejectedValue(new Error('详情读口断开'))
    const wrapper = await openReport()
    const trust = wrapper.find('[data-step="trust"]')
    expect(trust.findAll('.nt-missing-inline')).toHaveLength(12)
    expect(trust.findAll('.nt-trust__pass')).toHaveLength(0)
    expect(wrapper.find('[data-step="params"]').text()).toContain('未声明')
    // 报告本体五步照常：KPI 在、警告在、假设格在
    expect(wrapper.find('[data-step="conclusion"]').text()).toContain('样本内只有 5 笔成交')
    expect(wrapper.findAll('[data-step="assumptions"] [data-slot]')).toHaveLength(8)
    expect(wrapper.find('[data-step="trades"]').exists()).toBe(true)
    wrapper.unmount()
  })
})

describe('Wave 2 · Monte Carlo、Walk-Forward 创建、运行对比与出场分布', () => {
  it('Step ② 渲染真实 Monte Carlo 分位数，Step ⑤ 切换「出场分布」按文本归类并显式含「未归类」桶', async () => {
    api.getReport.mockResolvedValue({
      ...report,
      monteCarlo: {
        runs: 500, block: 5, method: 'stationary_bootstrap',
        returnP2_5: -0.04, returnP5: -0.015, returnP50: 0.11, returnP95: 0.28, returnP97_5: 0.32,
        drawdownP2_5: 0.01, drawdownP5: 0.02, drawdownP50: 0.05, drawdownP95: 0.11, drawdownP97_5: 0.13, drawdownP99: 0.15,
        drawdownCVaR95: 0.125, lossProb: 0.14, ddThreshold: 0.1, ddBreach: 0.16,
      },
    })
    api.listTrades.mockResolvedValue([
      { seq: 1, symbol: '600519.SH', side: 'sell', time: '2026-02-01', price: 100, quantity: 100, amount: 10000, pnl: -300, reason: '触发移动止损' },
      { seq: 2, symbol: '000001.SZ', side: 'sell', time: '2026-02-03', price: 12, quantity: 100, amount: 1200, pnl: 200, reason: '目标价止盈' },
      { seq: 3, symbol: '300750.SZ', side: 'sell', time: '2026-02-05', price: 200, quantity: 100, amount: 20000, pnl: 50, reason: '其他备注' },
    ])

    const wrapper = await openReport()
    const mc = wrapper.find('[data-testid="bt-monte-carlo"]')
    expect(mc.exists()).toBe(true)
    expect(mc.text()).toContain('500 次')
    expect(mc.text()).toContain('+11.0%')
    expect(mc.text()).toContain('-12.50%')
    expect(mc.text()).toContain('14.0%')

    // 切换至 Step ⑤「出场分布」
    const exitTabBtn = wrapper.findAll('[data-step="trades"] button').find((b) => b.text() === '出场分布')!
    await exitTabBtn.trigger('click')
    const exitBox = wrapper.find('[data-testid="bt-exit-dist"]')
    expect(exitBox.text()).toContain('止损出场')
    expect(exitBox.text()).toContain('止盈出场')
    expect(exitBox.text()).toContain('未归类')
    wrapper.unmount()
  })

  it('支持创建 walkforward 任务与 2 组运行对比抽屉', async () => {
    const task2: BacktestTask = { ...task, id: '2', name: '回归 B', kind: 'walkforward', totalReturn: 0.18 }
    api.listTasks.mockResolvedValue([task, task2])
    const wrapper = mount(BacktestView, {
      global: { stubs: { NtEquityCurve: true, NtEChart: true, ResearchJobs: true, Teleport: true } },
    })
    await flushPromises()

    // 切至 WF 创建并提交
    const wfSeg = wrapper.findAll('.bt-kind-bar button').find((b) => b.text().includes('滚动前推'))!
    await wfSeg.trigger('click')
    const inputs = wrapper.findAll('form input')
    await inputs[1].setValue('breakout_ref')
    await inputs[2].setValue('2026-01-01')
    await inputs[3].setValue('2026-06-01')
    const submitBtn = wrapper.findAll('form button').find((b) => b.text().includes('建立 WF 任务'))!
    await submitBtn.trigger('click')
    await flushPromises()
    expect(api.createTask).toHaveBeenCalledWith({
      kind: 'walkforward',
      name: 'WF breakout_ref 2026-01-01',
      config: { strategy: 'breakout_ref', freq: '1d', start: '2026-01-01', end: '2026-06-01' },
      search: { method: 'random', train_days: 120, test_days: 40, purge_days: 3, embargo_days: 2 },
    })

    // 勾选 2 组任务打开对比抽屉
    const pickBtns = wrapper.findAll('table button').filter((b) => b.text() === '选')
    await pickBtns[0].trigger('click')
    await pickBtns[1].trigger('click')
    const cmpBtn = wrapper.find('[data-testid="bt-compare-btn"]')
    expect(cmpBtn.attributes('disabled')).toBeUndefined()
    await cmpBtn.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="bt-compare-drawer"]').text()).toContain('回归 A')
    expect(wrapper.find('[data-testid="bt-compare-drawer"]').text()).toContain('回归 B')
    wrapper.unmount()
  })

  it('单次不携带搜索设置，切回 WF 后按 search 提交短窗并保留 0 天禁入', async () => {
    const wrapper = mount(BacktestView, mountOptions)
    await flushPromises()
    const choose = (name: string) => wrapper.findAll('.bt-kind-bar button').find((b) => b.text().includes(name))!.trigger('click')
    await choose('滚动前推')
    await wrapper.get('input[placeholder="breakout_ref"]').setValue('breakout_ref')
    const dates = wrapper.findAll('input[placeholder="YYYY-MM-DD"]')
    await dates[0].setValue('2026-12-16')
    await dates[1].setValue('2026-12-28')
    const numbers = wrapper.findAll('form input[type="number"]')
    for (const [i, value] of ['1000000', '4', '2', '1', '0'].entries()) await numbers[i].setValue(value)
    const config = { strategy: 'breakout_ref', freq: '1d', start: '2026-12-16', end: '2026-12-28', initial_cash: 1000000 }
    await choose('单次回测')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(api.createTask).toHaveBeenCalledWith({ kind: 'single', name: 'breakout_ref 2026-12-16', config })
    await choose('滚动前推')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(api.createTask).toHaveBeenLastCalledWith({
      kind: 'walkforward', name: 'WF breakout_ref 2026-12-16', config,
      search: { method: 'random', train_days: 4, test_days: 2, purge_days: 1, embargo_days: 0 },
    })
    wrapper.unmount()
  })

  it.each([
    ['120', '0', '训练窗和测试窗'],
    ['40', '1.5', '训练窗和测试窗'],
    ['3', '-1', '隔离和禁入'],
    ['2', '', '隔离和禁入'],
  ])('WF 天数无效时不创建任务（默认 %s，输入 %s）', async (placeholder, value, message) => {
    const wrapper = mount(BacktestView, mountOptions)
    await flushPromises()
    await wrapper.findAll('.bt-kind-bar button').find((b) => b.text().includes('滚动前推'))!.trigger('click')
    await wrapper.get('input[placeholder="breakout_ref"]').setValue('breakout_ref')
    const dates = wrapper.findAll('input[placeholder="YYYY-MM-DD"]')
    await dates[0].setValue('2026-12-16')
    await dates[1].setValue('2026-12-28')
    await wrapper.get(`input[placeholder="${placeholder}"]`).setValue(value)
    await wrapper.get('form').trigger('submit')
    expect(wrapper.get('[role="alert"]').text()).toContain(message)
    expect(api.createTask).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})
