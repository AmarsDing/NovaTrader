import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { resetReachabilityState } from '@/utils/offline-guard'

const mocks = vi.hoisted(() => ({
  opsStatus: vi.fn(),
  getOpsReadiness: vi.fn(),
  getOpsDb: vi.fn(),
  getOpsNats: vi.fn(),
  getOpsGpu: vi.fn(),
  runBackup: vi.fn(),
  routerPush: vi.fn(),
  role: 'owner' as 'owner' | 'viewer',
}))

vi.mock('@/api/ops', () => ({
  BACKUP_CONFIRM: 'BACKUP',
  opsStatus: mocks.opsStatus,
  getOpsReadiness: mocks.getOpsReadiness,
  getOpsDb: mocks.getOpsDb,
  getOpsNats: mocks.getOpsNats,
  getOpsGpu: mocks.getOpsGpu,
  runBackup: mocks.runBackup,
}))

vi.mock('@/router', () => ({
  router: { push: mocks.routerPush },
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { id: 'u1', name: 'admin', role: mocks.role },
    isViewer: () => mocks.role === 'viewer',
  }),
}))

import OpsView from '../OpsView.vue'

function setupMocks() {
  mocks.opsStatus.mockResolvedValue({
    services: [{ name: 'datahub', status: 'ok', detail: 'running' }],
    sources: [{ name: 'tushare', status: 'ok', detail: 'healthy' }],
    models: [{ name: 'large', status: 'ok', latency: '420ms', detail: 'vllm' }],
    resources: [{ name: 'disk', status: 'warn', detail: '82%' }],
  })
  mocks.getOpsReadiness.mockResolvedValue({
    asOf: '2026-12-24T10:00:00Z',
    ready: true,
    gates: [{ gate: 'datahub_sources', state: 'ok' }, { gate: 'risk_engine', state: 'ok' }],
    blockers: [],
  })
  mocks.getOpsDb.mockResolvedValue({
    pool: { maxOpen: 40, open: 10, inUse: 4, idle: 6, waitCount: 0, waitMs: 0, usedPct: 25 },
    sizeBytes: 512 * 1024 * 1024,
    sizePretty: '512 MB',
    maxConnections: 100,
    connections: { total: 10, active: 3, idle: 7, idleInTx: 0 },
    slowAvailable: true,
    slowNote: '',
    slowTop: [],
    note: '',
  })
  mocks.getOpsNats.mockResolvedValue({
    connected: true,
    note: '',
    inMsgs: 100,
    outMsgs: 98,
    reconnects: 0,
    stream: { name: 'NT', messages: 120, bytes: 4096 },
    consumers: [{ durable: 'brain', subject: 'market.*', missing: false, pending: 2, ackPending: 0, deliveredSeq: 118, lag: 2 }],
    lagTotal: 2,
    pendingTotal: 2,
  })
  mocks.getOpsGpu.mockResolvedValue({
    gpus: [{ name: 'DGX Spark GB10', memUsedMiB: 24576, memTotalMiB: 131072, utilPct: 45, tempC: 71, powerW: 210 }],
    gpuAvailable: true,
    gpuNote: '',
    brainInFlight: 1,
    brainQueued: 0,
    brainTokensPerHour: 15000,
    brainCallsToday: 20,
  })
}

describe('OpsView Obsidian 终端与四路基础设施遥测', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    resetReachabilityState()
    mocks.role = 'owner'
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('接入 readiness/db/nats/gpu KPI 条，清除内部开发注释，Owner 可触发备份确认', async () => {
    setupMocks()
    const w = mount(OpsView)
    await flushPromises()

    expect(w.find('[data-testid="kpi-readiness"]').text()).toContain('2/ 2')
    expect(w.find('[data-testid="kpi-db"]').text()).toContain('512 MB')
    expect(w.find('[data-testid="kpi-nats"]').text()).toContain('2 积压')
    expect(w.find('[data-testid="kpi-gpu"]').text()).toContain('24.0/128 GiB')
    expect(w.find('[data-testid="kpi-gpu"]').text()).toContain('71°C')

    // Zero internal developer caveat prose
    expect(w.text()).not.toContain('FR-11-08')
    expect(w.text()).not.toContain('重启不了同级进程')

    // Owner role can click backup trigger
    const trigger = w.find('[data-testid="ops-backup-trigger"]')
    expect(trigger.attributes('disabled')).toBeUndefined()
    await trigger.trigger('click')
    expect(w.text()).toContain('输入 BACKUP 确认')
    w.unmount()
  })

  it('非 Owner 角色锁定写盘恢复按钮，且接口失败时 KPI 严格显 —（没取到 ≠ 0）', async () => {
    mocks.role = 'viewer'
    const err = new Error('gateway down')
    mocks.opsStatus.mockRejectedValue(err)
    mocks.getOpsReadiness.mockRejectedValue(err)
    mocks.getOpsDb.mockRejectedValue(err)
    mocks.getOpsNats.mockRejectedValue(err)
    mocks.getOpsGpu.mockRejectedValue(err)

    const w = mount(OpsView)
    await flushPromises()

    const trigger = w.find('[data-testid="ops-backup-trigger"]')
    expect(trigger.attributes('disabled')).toBeDefined()
    expect(w.text()).toContain('需 Owner 权限')

    for (const id of ['kpi-nodes', 'kpi-readiness', 'kpi-db', 'kpi-nats', 'kpi-gpu']) {
      expect(w.find(`[data-testid="${id}"] .ops-kpi__v`).text()).toBe('—')
    }
    w.unmount()
  })
})

describe('运维页接口报错', () => {
  it('节点状态 500 时写没取到，不写暂无节点', async () => {
    resetReachabilityState()
    setActivePinia(createPinia())
    setupMocks()
    mocks.opsStatus.mockRejectedValue(Object.assign(new Error('HTTP 500'), { status: 500 }))
    const w = mount(OpsView)
    await flushPromises()
    expect(w.text()).toContain('节点状态没取到')
    expect(w.text()).not.toContain('暂无节点记录')
    w.unmount()
  })
})
