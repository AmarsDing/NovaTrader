import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const m = vi.hoisted(() => ({
  timeline: vi.fn(),
  hotWords: vi.fn(),
  listSectors: vi.fn(),
  calibrateEventImpact: vi.fn(),
  analyzeEventImpact: vi.fn(),
  openPanel: vi.fn(),
}))

vi.mock('@/api/intel', () => ({
  timeline: m.timeline,
  hotWords: m.hotWords,
  lagMinutes: () => null,
  SOURCE_TIER_LABEL: { A: '法定披露', B: '媒体研报', C: '快讯社交' },
}))
vi.mock('@/api/market', () => ({
  listSectors: m.listSectors,
}))
vi.mock('@/api/causal', () => ({
  calibrateEventImpact: m.calibrateEventImpact,
  analyzeEventImpact: m.analyzeEventImpact,
}))
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ isViewer: () => false, operatorName: 'trader1' }),
}))
vi.mock('@/workspace/inject', () => ({
  getWorkbench: () => ({ openPanel: m.openPanel }),
}))

import IntelView from '@/view/IntelView.vue'
import { useAiRequestStore } from '@/stores/ai-request'
import { resetReachabilityState } from '@/utils/offline-guard'

describe('IntelView 虚拟滚动表格与右键上下文菜单', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    resetReachabilityState()
    vi.resetAllMocks()
    m.hotWords.mockResolvedValue([
      { type: 'stock', target: '600519.SH', count: 12, prevCount: 5, score: 88, series: [2, 4, 6] },
    ])
    m.listSectors.mockResolvedValue([])
    m.timeline.mockResolvedValue({
      sentiment: 0.42,
      items: [
        {
          id: '301',
          title: '贵州茅台发布三季度产能扩建公告',
          time: '2026-12-24T02:15:00Z',
          sentiment: 0.65,
          importance: 4,
          source: '上交所公告',
          kind: 'announcement',
          tier: 'A',
          url: 'https://example.com/notice/301',
        },
        {
          id: 'non-numeric-draft',
          title: '未入库临时快讯条目',
          time: '2026-12-24T02:10:00Z',
          sentiment: 0.1,
          importance: 2,
          source: '快讯',
          kind: 'news',
          tier: 'C',
        },
      ],
    })
    m.calibrateEventImpact.mockResolvedValue({ id: 301, humanVerified: true })
  })

  it('以虚拟滚动 NtTable 渲染消息流，右键呼出 NtContextMenu 支持打开 K 线、问智脑与校准事件', async () => {
    const w = mount(IntelView, {
      global: {
        stubs: {
          Teleport: true,
        },
      },
    })
    await flushPromises()

    // 点击热词加载 600519.SH 时间线
    await w.find('.iv-words__row button, .iv-words__row .sym, .iv-words__row [role="button"]').trigger('click')
    await flushPromises()

    expect(m.timeline).toHaveBeenCalledWith('600519.SH')
    expect(w.find('.nt-table--virtual').exists()).toBe(true)
    expect(w.text()).toContain('贵州茅台发布三季度产能扩建公告')

    // 右键消息行弹出 NtContextMenu
    const row = w.find('.iv-stream-panel tbody tr')
    await row.trigger('contextmenu', { clientX: 120, clientY: 160 })
    await flushPromises()

    const menuItems = w.findAll('.nt-ctx__item')
    const labels = menuItems.map((el) => el.text())
    expect(labels.some((t) => t.includes('打开 K 线'))).toBe(true)
    expect(labels.some((t) => t.includes('问智脑'))).toBe(true)
    expect(labels.some((t) => t.includes('校准：标为已定价'))).toBe(true)

    // 点击「问智脑」写入 aiRequest store
    const aiBtn = menuItems.find((el) => el.text().includes('问智脑'))!
    await aiBtn.trigger('click')
    await flushPromises()
    const aiStore = useAiRequestStore()
    expect(aiStore.current?.task).toBe('event')
    expect(aiStore.current?.symbol).toBe('600519.SH')
    expect(aiStore.current?.context).toContain('贵州茅台发布三季度产能扩建公告')

    // 再次右键并执行一键校准
    await row.trigger('contextmenu', { clientX: 120, clientY: 160 })
    await flushPromises()
    const calBtn = w.findAll('.nt-ctx__item').find((el) => el.text().includes('校准：升级红警'))!
    await calBtn.trigger('click')
    await flushPromises()

    expect(m.calibrateEventImpact).toHaveBeenCalledWith(
      301,
      expect.objectContaining({
        act_or_threat: 'ACT',
        initial_magnitude: 90,
        actor: 'trader1',
      }),
      { idType: 'news' },
    )

    // 双击行打开 K 线面板
    await row.trigger('dblclick')
    expect(m.openPanel).toHaveBeenCalledWith('market', { symbol: '600519.SH' })

    // 非数字 ID 的临时消息行：右键菜单中校准项处于禁用态，绝不调用无 cluster_id 的 analyze 接口
    const rows = w.findAll('.iv-stream-panel tbody tr')
    await rows[1]!.trigger('contextmenu', { clientX: 140, clientY: 200 })
    await flushPromises()
    const disabledCal = w.findAll('.nt-ctx__item').find((el) => el.text().includes('校准：标为已定价'))!
    expect(disabledCal.attributes('disabled')).toBeDefined()
    expect(m.analyzeEventImpact).not.toHaveBeenCalled()
  })

  it('后端离线时热词与板块/外围均立即收敛为结构化离线空态', async () => {
    const netErr = new TypeError('Failed to fetch')
    m.hotWords.mockRejectedValue(netErr)
    m.listSectors.mockRejectedValue(netErr)

    const w = mount(IntelView, {
      global: { stubs: { Teleport: true } },
    })
    await flushPromises()

    expect(w.findAll('.nt-offline-state').length).toBeGreaterThanOrEqual(2)
    expect(w.text()).toContain('暂无数据 · 离线')
    expect(w.text()).not.toContain('板块未返回')
  })
})
