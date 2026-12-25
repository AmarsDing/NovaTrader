import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'

const { request } = vi.hoisted(() => ({ request: vi.fn() }))
vi.mock('@/api/http', () => ({ request }))
vi.mock('@/viz/NtEChart.vue', () => ({ default: { name: 'NtEChart', props: ['option', 'height'], template: '<div class="chart" />' } }))

import { getHoldingShock } from '@/api/causal'
import { getImpactCalibration, getImpactChain, getImpactToday } from '@/api/impact'
import { PALETTE } from '@/theme/tokens'
import EventImpactDrawer from '../EventImpactDrawer.vue'
import ImpactScorecard from '../ImpactScorecard.vue'
import ImpactTargetsCard from '../ImpactTargetsCard.vue'
import MarketImpactBar from '../MarketImpactBar.vue'
import { decayFanOption } from '../decay-fan-option'
import { bpAsPct, calibrationVerdict, fmtBp, fmtRange, hasMagnitude, NO_EVIDENCE, plainAnswers } from '../impact-text'

const decision = (action: string, extra = {}) => ({ action, action_label: action, reasons: ['官方确认的硬风险'], position_scale: 0.5, need_confirm: true, ...extra })
const estimate = { mean_bp: -41.4, se_bp: 20, lo80_bp: -70, hi80_bp: -12, pred_lo80_bp: -412, pred_hi80_bp: 330, prob_positive: 0.44, parts: [] }

const measured = {
  type_name: '资本运作', scope: 'stock', scope_label: '个股', targets: [], mechanism: '股票供求与内部人信号', affects: '个股；占流通比例越高影响越大',
  direction: -1, direction_source: 'measured', magnitude_bp: -120, magnitude_80: [-160, -80], remaining: estimate, horizon_days: 10,
  half_life_days: 3.2, half_life_lo: 2, half_life_hi: 5, half_life_source: 'measured', realized_share: 0.4, evidence_grade: 'A', evidence_label: '样本充足',
  borrowed: false, n_events: 160, n_dates: 100, up_ratio: 0.63, decision: decision('reduce'), missing: [], note: '',
}
const prior = {
  ...measured, scope: 'global', scope_label: '全球与跨市场', type_name: '关税制裁', direction_source: 'text', magnitude_bp: null, magnitude_80: null, remaining: null,
  half_life_days: 10, half_life_lo: null, half_life_hi: null, half_life_source: 'prior', evidence_grade: 'D', evidence_label: '先验、无幅度', n_events: 0, n_dates: 0,
  decision: decision('notify', { reasons: ['幅度尚未用历史数据验证'], need_confirm: false }), missing: ['同类历史样本（独立日期不足 10 天）'], literature: '跨国样本约 −0.7 个百分点',
}
const curve = {
  symbol: '600000.SH', name: '浦发银行', now_day: 1.5, horizon: 20, note: '',
  points: [1, 5, 10].map((day) => ({ day, mean_bp: -20 * day, lo50_bp: -20 * day - 50, hi50_bp: -20 * day + 50, lo80_bp: -20 * day - 120, hi80_bp: -20 * day + 120, n_dates: 100 })),
  actual: [{ day: 1, date: '2026-12-23', car_bp: -35 }, { day: 2, date: '2026-12-24', car_bp: null }],
}
const chainRaw = (assessment: unknown, extra = {}) => ({
  profile_id: 9, title: '控股股东拟减持', at: '2026-12-22T18:00:00+08:00', assessment, stocks: [{ symbol: '600000.SH', name: '浦发银行', role: 'holding' }], sectors: [], hidden: 0, curve, ...extra,
})
const cell = (key: string, extra = {}) => ({
  key, label: key, kind: 'forecast', direction: null, headline: `${key} 说明`, mean_bp: null, lo80_bp: null, hi80_bp: null, target: '沪深 300', grade: 'D', grade_label: '先验、无幅度',
  valid_until: null, valid_label: '', stale: false, drivers: [], events: [], event_count: 0, missing: [], ...extra,
})

beforeEach(() => {
  request.mockReset()
  document.body.innerHTML = ''
})

describe('影响口径文字', () => {
  it('bp 带正负号，缺失返回 null 而不是 0', () => {
    expect(fmtBp(-81.6)).toBe('−82 bp')
    expect(fmtBp(12)).toBe('+12 bp')
    expect(fmtBp(null)).toBeNull()
    expect(bpAsPct(-82)).toBe('−0.82%')
    expect(fmtRange(-412, 330)).toBe('−412 ~ +330 bp')
    expect(fmtRange(null, 330)).toBeNull()
  })

  it('有实测：八个问题都有答案，幅度带区间，说清楚怎样算看错', async () => {
    request.mockResolvedValue(chainRaw(measured))
    const a = plainAnswers(await getImpactChain(9))
    expect(a.map((x) => x.question)).toEqual(['影响谁', '影响哪类', '为什么', '影响多大', '影响多久', '证据多强', '建议做什么', '怎样算看错'])
    const by = Object.fromEntries(a.map((x) => [x.key, x]))
    expect(by.who!.detail).toContain('你持有其中的 浦发银行')
    expect(by.size!.answer).toBe('预计还剩 −41 bp（约 −0.41%）')
    expect(by.size!.detail).toContain('−412 ~ +330 bp')
    expect(by.do!.answer).toBe('建议减仓')
    expect(by.do!.detail).toContain('系统不会自动下单')
    expect(by.wrong!.answer).toContain('−412 ~ +330 bp 之外，就算看错')
  })

  it('证据不足：明确写只有经验判断，任何一处都不出现幅度数字', async () => {
    request.mockResolvedValue(chainRaw(prior, { stocks: [], curve: null }))
    const a = plainAnswers(await getImpactChain(9))
    const by = Object.fromEntries(a.map((x) => [x.key, x]))
    expect(by.size!.answer).toBe(NO_EVIDENCE)
    expect(by.evidence!.answer).toContain(NO_EVIDENCE)
    expect(by.wrong!.detail).toContain('不进入成绩单')
    expect(a.map((x) => x.answer).join('')).not.toMatch(/bp/)
    // 接口误带了幅度也不显示
    expect(hasMagnitude({ meanBp: 5, lo80: 0, hi80: 0, predLo80: 0, predHi80: 0, probPositive: 0.5 }, 'D')).toBe(false)
  })
})

describe('MarketImpactBar', () => {
  it('五格：有样本给 bp 与区间，没样本写先验，资金情绪只写状态；点开列消息', async () => {
    request.mockResolvedValue({
      session: '2026-12-25', pending: true,
      cells: [
        cell('overseas', { label: '外围', direction: -1, mean_bp: -38, lo80_bp: -81, hi80_bp: 5, grade: 'B', valid_label: '开盘即兑现，不能延续到下午' }),
        cell('policy', { label: '政策', direction: 1, events: [{ profile_id: 7, title: '降准 50 个基点', taxonomy: '货币政策', direction: 1 }], event_count: 3 }),
        cell('geo', { label: '地缘' }),
        cell('funds', { label: '资金', kind: 'state', direction: 1, drivers: [{ name: '融资净买入', value: 32.5, unit: 'yi', note: '' }], data_date: '2026-12-23' }),
        cell('mood', { label: '情绪', kind: 'state', drivers: [{ name: '上涨家数占比', value: null, unit: 'pct', note: '' }] }),
      ],
      sectors: [], holdings: [],
    })
    const w = mount(MarketImpactBar, { props: { today: await getImpactToday({ book: 'sim' }) } })
    expect(request).toHaveBeenCalledWith('/api/intel/impact/today', expect.objectContaining({ query: expect.objectContaining({ book: 'paper' }) }))
    const text = (k: string) => w.get(`[data-testid="impact-cell-${k}"]`).text()
    expect(text('overseas')).toContain('−38 bp')
    expect(text('overseas')).toContain('−81 ~ +5 bp')
    expect(text('overseas')).toContain('偏利空')
    expect(text('policy')).toContain('先验、无幅度')
    expect(text('funds')).toContain('偏热')
    expect(text('funds')).toContain('32.5 亿')
    expect(text('mood')).toContain('—')
    expect(w.text()).toContain('系数计算中')

    await w.get('[data-testid="impact-cell-policy"]').trigger('click')
    expect(w.get('#mib-detail').text()).toContain('共 3 条')
    await w.get('.mib__event').trigger('click')
    expect(w.emitted('select-event')![0]![0]).toMatchObject({ profileId: 7 })
  })

  it('加载中、失败、旧数据三种状态分得清', async () => {
    const w = mount(MarketImpactBar, { props: { today: null, loading: true } })
    expect(w.findAll('.mib__cell')).toHaveLength(0)
    await w.setProps({ loading: false, error: '后端离线' })
    expect(w.text()).toContain('今日影响没取到')
    expect(w.text()).toContain('后端离线')
  })
})

describe('ImpactTargetsCard', () => {
  it('行业有样本的显示 bp，专家假设的不显示；持仓给出建议', async () => {
    request.mockResolvedValue({
      cells: [],
      sectors: [
        { key: 'a', name: '消费电子', direction: -1, estimate, grade: 'B', verified: true, events: [{ profile_id: 3, title: '加征关税', direction: -1 }] },
        { key: 'b', name: '种植业', direction: 1, estimate: null, grade: 'D', events: [] },
      ],
      holdings: [{ symbol: '002475.SZ', name: '立讯精密', direction: -1, events: [], impact: { estimate: null, decision: decision('block_open'), measured: 0, prior_only: 1 }, exposures: [{ exposure_type: 'us_revenue', value: 0.42, source: '年报' }] }],
    })
    const w = mount(ImpactTargetsCard, { props: { today: await getImpactToday() } })
    const items = w.findAll('.itc__item')
    expect(items[0]!.text()).toContain('−41 bp')
    expect(items[1]!.text()).toContain('先验、无幅度')
    expect(items[2]!.text()).toContain('建议先别买')
    expect(w.text()).toContain('对美收入 42%')
  })
})

describe('ImpactScorecard', () => {
  const group = { key: 'all', label: '全部预测', n: 0, n_dates: 0, coverage80: 0, coverage_lo: 0, coverage_hi: 0, hit_rate: 0, brier: 0, ready: false, passed: false, demote: false, reasons: ['还没有到期的预测'], pending: 4, voided: 0 }

  it('没有对账时显示「—」而不是 0%', async () => {
    request.mockResolvedValue({ overall: group, groups: [], recent: [], tampered: 0, note: '' })
    const w = mount(ImpactScorecard, { props: { report: await getImpactCalibration() } })
    expect(w.findAll('dd.mono').map((x) => x.text())).toEqual(['—', '—', '0'])
    expect(w.text()).toContain('等待到期 4 条')
    expect(w.text()).not.toContain('0%，')
  })

  it('样本不足不评价，不合格写明已降级', () => {
    const base = { ...group, nDates: 12, coverage80: 0.9, coverageLo: null, coverageHi: null, hitRate: 0.8, n: 12 }
    expect(calibrationVerdict(base).text).toBe('样本不足，暂不评价')
    expect(calibrationVerdict({ ...base, ready: true, demote: true })).toEqual({ text: '不合格，已退回只提示', tone: 'danger' })
    expect(calibrationVerdict({ ...base, ready: true, passed: true }).tone).toBe('success')
  })
})

describe('EventDecayFan 配置', () => {
  it('区间按下沿加宽度堆叠，负数也能对齐；停牌断开；标出现在', async () => {
    request.mockResolvedValue(chainRaw(measured))
    const c = (await getImpactChain(9)).curve!
    const opt = decayFanOption(c, PALETTE)!
    const s = Object.fromEntries((opt.series as Record<string, unknown>[]).map((x) => [x.id, x])) as Record<string, { data: [number, number | null][]; stackStrategy?: string; markLine?: { data: { xAxis: number }[] } }>
    expect(s['b80-lo']!.stackStrategy).toBe('all')
    expect(s['b80-lo']!.data[2]).toEqual([5, -220])
    expect(s['b80-w']!.data[2]).toEqual([5, 240])
    expect(s.actual!.data).toEqual([[0, 0], [1, -35], [2, null]])
    expect(s.actual!.markLine!.data[0]!.xAxis).toBe(1.5)
    const bare = decayFanOption({ ...c, points: [] }, PALETTE)!
    expect((bare.series as unknown[]).length).toBe(1)
    expect(decayFanOption({ ...c, points: [], actual: [] }, PALETTE)).toBeNull()
  })
})

describe('EventImpactDrawer', () => {
  it('打开即取数，证据不足时顶部写明；行业虚线为专家假设；可点到个股', async () => {
    request.mockResolvedValue(
      chainRaw(prior, {
        stocks: [],
        curve: null,
        sectors: [
          { kind: 'sector', code: 'x', name: '消费电子', direction: -1, path: '关税 反向→消费电子', verified: false, remaining: null, hops: 1, stocks: [{ symbol: '002475.SZ', name: '立讯精密', role: 'holding' }] },
          { kind: 'sector', code: 'y', name: '军工', direction: 1, path: '', verified: true, remaining: estimate, hops: 1, stocks: [] },
        ],
      }),
    )
    const w = mount(EventImpactDrawer, { props: { open: true, eventId: 9 }, attachTo: document.body })
    await flushPromises()
    const root = document.querySelector('.eid')!
    expect(root.querySelector('.eid__prior')!.textContent).toContain(NO_EVIDENCE)
    expect(root.querySelectorAll('.eid__qa-row')).toHaveLength(8)
    expect(root.querySelectorAll('.ecv__branch.is-dashed')).toHaveLength(1)
    expect(root.querySelector('.ecv__branch.is-solid')!.textContent).toContain('−41 bp')
    ;(root.querySelector('.ecv__stock.is-held') as HTMLButtonElement).click()
    expect(w.emitted('inspect-symbol')![0]).toEqual(['002475.SZ'])
    w.unmount()
  })

  it('失败可重试，切换事件时丢弃上一条的迟到结果', async () => {
    request.mockRejectedValueOnce(new Error('超时'))
    const w = mount(EventImpactDrawer, { props: { open: true, eventId: 1 }, attachTo: document.body })
    await flushPromises()
    expect(document.querySelector('.eid')!.textContent).toContain('没取到')
    let late: (v: unknown) => void = () => {}
    request.mockImplementationOnce(() => new Promise((r) => (late = r)))
    await w.setProps({ eventId: 2 })
    request.mockResolvedValueOnce(chainRaw(measured, { title: '第三条' }))
    await w.setProps({ eventId: 3 })
    await flushPromises()
    late(chainRaw(measured, { title: '第二条' }))
    await flushPromises()
    expect(document.querySelector('.eid__title')!.textContent).toBe('第三条')
    w.unmount()
  })
})

describe('持仓冲击接口', () => {
  it('账本名换成后端口径，返回值换回界面口径；转载比例保留', async () => {
    request.mockResolvedValue({ book: 'paper', items: [{ symbol: '1', book: 'paper', drivers: [{ counted_weight: 0 }, { counted_weight: 1 }], impact: { decision: decision('reduce'), estimate } }] })
    const r = await getHoldingShock({ book: 'sim' })
    expect(request.mock.calls[0]![1].query.book).toBe('paper')
    expect(r.book).toBe('sim')
    expect(r.items[0]!.book).toBe('sim')
    expect(r.items[0]!.drivers.map((d) => d.countedWeight)).toEqual([0, 1])
    expect(r.items[0]!.impact!.estimate!.meanBp).toBe(-41.4)
    await getHoldingShock()
    expect(request.mock.calls[1]![1].query.book).toBe('all')
  })
})
