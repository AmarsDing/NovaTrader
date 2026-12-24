import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { HitlTicket } from '@/api/hitl'
import type { DeskTicket } from '@/view/decision-desk'
import DeckEvidenceDock, { HITL_REASON_TAGS } from '../DeckEvidenceDock.vue'

const mock = vi.hoisted(() => ({
  listHitlPending: vi.fn(),
  decideHitlTicket: vi.fn(),
  toast: { success: vi.fn(), warn: vi.fn(), info: vi.fn(), error: vi.fn() },
}))

vi.mock('@/api/hitl', () => ({
  listHitlPending: mock.listHitlPending,
  decideHitlTicket: mock.decideHitlTicket,
}))
vi.mock('@/ui/useToast', () => ({ useToast: () => mock.toast }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isViewer: () => false, operatorName: 'trader1' }) }))

function sampleDeskTicket(): DeskTicket {
  return {
    id: 'sig-1',
    book: 'SIM',
    strategyVersionId: 'v2',
    traceId: 'tr-1',
    lane: 'pending',
    symbol: '600519.SH',
    name: '贵州茅台',
    side: 'buy',
    strategy: 'firstboard',
    score: 84,
    ruleScore: 80,
    aiScore: 88,
    degraded: false,
    highValue: true,
    status: 'approved',
    tradeDate: '2026-12-24',
    time: '2026-12-24T09:35:00+08:00',
    entry: 1500,
    entryLow: 1495,
    entryHigh: 1505,
    stop: 1450,
    take: 1620,
    atr: 25,
    exitPrice: null,
    closedAt: '',
    exitKind: '',
    hasPnl: false,
    pnlPct: null,
    holdingDays: null,
    validUntil: '2026-12-24T10:30:00+08:00',
    holdDaysMax: 3,
    votes: [
      { key: 'technical', label: '技术面', score: 86, against: false, comment: '首板缩量放量突破' },
      { key: 'news', label: '消息面', score: 82, against: false, comment: '板块催化共振' },
      { key: 'capital', label: '资金面', score: null, against: false, comment: '' },
      { key: 'external', label: '外围（情绪）', score: 42, against: true, comment: '外围美元偏强' },
    ],
    objections: ['外围（情绪） 42 分，反对'],
    reasons: ['早盘封板强势', '主线板块涨幅居前'],
    reason: '早盘封板强势；主线板块涨幅居前',
    evidence: ['首封 09:35', '成交额 12.4 亿'],
    risk: { requestedPct: 0.12, allowedPct: 0.1, rule: '', note: '以风控实检为准' },
    closedNote: '',
  }
}

function sampleHitlTicket(nowMs: number): HitlTicket {
  return {
    id: 'hitl-42',
    signalId: 'sig-1',
    shadowDecisionId: 9,
    clientOrderId: 'ord-42',
    account: 'SIM',
    symbol: '600519.SH',
    side: 'buy',
    price: 1500,
    originalVolume: 200,
    decidedVolume: null,
    strategy: 'firstboard',
    autonomyLevel: 'L2',
    status: 'pending',
    triggers: [{ code: 'G2', name: '四维分歧超限', detail: '外围与技术面分歧 > 40', value: 44, threshold: 40 }],
    createdAt: new Date(nowMs - 60_000).toISOString(),
    expiresAt: new Date(nowMs + 120_000).toISOString(),
    remainingSeconds: 120,
    decidedBy: '',
    decisionAction: '',
    reasonCode: '',
    note: '',
    decidedAt: null,
  }
}

let wrapper: VueWrapper | undefined

beforeEach(() => {
  setActivePinia(createPinia())
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-12-24T10:00:00+08:00'))
  vi.resetAllMocks()
  mock.listHitlPending.mockResolvedValue([sampleHitlTicket(Date.now())])
  mock.decideHitlTicket.mockImplementation(async (id: string, req: { action: string; reason_code: string }) => ({
    ...sampleHitlTicket(Date.now()),
    id,
    status: req.action === 'approve' ? 'approved' : req.action === 'halve' ? 'halved' : 'vetoed',
    decisionAction: req.action,
    reasonCode: req.reason_code,
  }))
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
  vi.useRealTimers()
})

describe('DeckEvidenceDock', () => {
  it('renders 归因与排雷 (SHAP waterfall + RedFlagChecklist) with missing-not-zero discipline', async () => {
    wrapper = mount(DeckEvidenceDock, {
      props: { ticket: sampleDeskTicket(), symbol: '600519.SH', nowMs: Date.now() },
    })
    await flushPromises()
    expect(wrapper.text()).toContain('因子归因瀑布')
    expect(wrapper.text()).toContain('排雷核对清单')
    // Missing capital dimension shown as missing slot rather than 0
    expect(wrapper.text()).toContain('未覆盖/降级近似')
    // Badge shows 1 pending HITL ticket
    expect(wrapper.find('.edock__badge').text()).toBe('1')
  })

  it('switches to 红蓝对抗 tab and displays Bull / Pre-Mortem / Judge invalidation redline', async () => {
    wrapper = mount(DeckEvidenceDock, {
      props: { ticket: sampleDeskTicket(), symbol: '600519.SH', nowMs: Date.now() },
    })
    await flushPromises()
    const tabs = wrapper.findAll('.edock__tab')
    await tabs[1]!.trigger('click')
    expect(wrapper.text()).toContain('多方核心论点')
    // Switch to Judge tab inside NtDebatePanel
    const debateTabs = wrapper.findAll('.nt-tabs__item')
    await debateTabs[2]!.trigger('click')
    expect(wrapper.text()).toContain('证伪红线')
    expect(wrapper.text()).toContain('1,450.00')
  })

  it('switches to HITL 裁决票 tab, shows 180s countdown + 5 reason tags, and submits decision via api/hitl', async () => {
    wrapper = mount(DeckEvidenceDock, {
      props: { ticket: sampleDeskTicket(), symbol: '600519.SH', nowMs: Date.now() },
    })
    await flushPromises()
    const tabs = wrapper.findAll('.edock__tab')
    await tabs[2]!.trigger('click')

    // 120s remaining -> 02:00 countdown
    expect(wrapper.find('.hitl-timer__val').text()).toBe('02:00')
    const reasonButtons = wrapper.findAll('.hitl-tag')
    expect(reasonButtons).toHaveLength(HITL_REASON_TAGS.length)
    expect(reasonButtons).toHaveLength(5)

    // Pick 4th reason tag (thesis_confirmed) and click 减半仓 (halve)
    await reasonButtons[3]!.trigger('click')
    const halveBtn = wrapper.findAll('.hitl-actions button')[1]!
    await halveBtn.trigger('click')
    await flushPromises()

    expect(mock.decideHitlTicket).toHaveBeenCalledWith('hitl-42', {
      action: 'halve',
      actor: 'trader1',
      reason_code: 'thesis_confirmed',
      note: undefined,
    })
    expect(wrapper.emitted('hitl-decided')).toHaveLength(1)
  })

  it('supports hideHeader + controlled activeTab + embedded child mode + emits live hitl-status countdown', async () => {
    wrapper = mount(DeckEvidenceDock, {
      props: {
        ticket: sampleDeskTicket(),
        symbol: '600519.SH',
        nowMs: Date.now(),
        activeTab: 'attribution',
        hideHeader: true,
      },
    })
    await flushPromises()

    // Header hidden when hosted inside CommandDeck unified right column
    expect(wrapper.find('.edock__head').exists()).toBe(false)
    // Embedded flat mode passed down to avoid box-in-box borders
    expect(wrapper.find('.nt-shap').classes()).toContain('is-embedded')
    expect(wrapper.find('.nt-redflags').classes()).toContain('is-embedded')

    // Emits live HITL count & 120s countdown for CommandDeck right-column tab badge
    const statusEvents = wrapper.emitted('hitl-status')
    expect(statusEvents).toBeTruthy()
    const latest = statusEvents![statusEvents!.length - 1]![0] as Record<string, unknown>
    expect(latest).toMatchObject({
      count: 1,
      remainingSec: 120,
      tone: 'accent',
      expired: false,
    })

    // Switching controlled activeTab prop switches view immediately
    await wrapper.setProps({ activeTab: 'hitl' })
    expect(wrapper.find('.hitl-timer__val').text()).toBe('02:00')
  })
})
