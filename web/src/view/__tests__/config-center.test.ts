import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, shallowMount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import ConfigCenter from '../ConfigCenter.vue'
import ConfigRevisionPanel from '../ConfigRevisionPanel.vue'
import { effectiveScopeOf } from '../config-field-meta'
import NtSchemaForm from '@/display/NtSchemaForm.vue'
import NtButton from '@/ui/NtButton.vue'
import NtErrorGuide from '@/ui/NtErrorGuide.vue'
const m = vi.hoisted(() => ({ get: vi.fn(), save: vi.fn(), preview: vi.fn(), rollback: vi.fn(), schema: vi.fn() }))
const settingsState = vi.hoisted(() => ({ theme: 'dark' as 'dark' | 'light', density: 'normal', visualQuality: 'full', colorVision: 'default', sound: false, systemReducedMotion: false }))
vi.mock('@/api/config', () => ({
  getConfigSnapshot: m.get,
  saveConfig: m.save,
  previewConfig: m.preview,
  rollbackConfig: m.rollback,
  getConfigSchema: m.schema,
}))
vi.mock('@/api/ops', () => ({ opsStatus: async () => ({ sources: [] }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isViewer: () => false, operatorName: 'owner' }) }))
vi.mock('@/stores/risk', () => ({ useRiskStore: () => ({ params: {}, refresh: async () => true, mode: 'L1', switchMode: vi.fn() }) }))
vi.mock('@/stores/settings', () => ({ useSettingsStore: () => settingsState }))
vi.mock('@/utils/tauri', () => ({ inTauri: () => false }))
vi.mock('@/ws/hub', () => ({ restartLink: vi.fn() }))
let w: VueWrapper | undefined
const snapshot = (revision = 7) => ({ revision, values: { 'm06.select_score': '75' }, secretSet: {}, receipts: [], history: [], createdAt: '', note: '', receiptError: '' })
const preview = (invalidatesPlans = false) => ({ baseRevision: 7, changes: [{ key: 'm06.select_score', before: '75', after: '80', secret: false, service: 'strategy', effective: '下次扫描' }], knownEffects: [], unknownEffects: ['收益未测'], services: ['strategy'], invalidatesPlans })
const schema = () => ({
  schemaVersion: 1 as const,
  categories: [{
    id: 'score',
    title: '评分与信号',
    note: '融合权重和信号节拍。下次扫描读取。',
    blobKey: '',
    fields: [{
      key: 'm06.select_score', label: '入选分', hint: '综合分达到即入选', kind: 'number' as const,
      fallback: '75', store: 'config' as const, section: '融合', blobKey: '', jsonKey: '',
      options: [], wide: false, clearable: false,
    }],
  }],
})
beforeEach(() => {
  setActivePinia(createPinia())
  vi.resetAllMocks()
  m.get.mockResolvedValue(snapshot())
  m.preview.mockResolvedValue(preview())
  m.save.mockResolvedValue(snapshot(8))
  m.schema.mockResolvedValue(schema())
})
afterEach(() => { w?.unmount(); w = undefined })
async function open() {
  w = shallowMount(ConfigCenter, { global: { renderStubDefaultSlot: true } }); await flushPromises()
  await w.findAll('nav button').find(b => b.text() === '评分与信号')!.trigger('click')
}
async function edit(value: string) {
  w!.findComponent(NtSchemaForm).vm.$emit('update:value', 'm06.select_score', value, { kind: 'number', key: 'm06.select_score' })
  await flushPromises()
}
async function action() { w!.findAllComponents(NtButton).find(c => /预览本类|确认保存/.test(c.text()))!.vm.$emit('click'); await flushPromises() }
describe('configuration save workflow', () => {
  it('previews frozen edits then saves with the exact read revision; never labels save as loaded', async () => {
    await open(); await edit('80'); await action()
    expect(m.save).not.toHaveBeenCalled(); expect(m.preview).toHaveBeenCalledWith({ 'm06.select_score': '80' }, 7)
    await action(); expect(m.save).toHaveBeenCalledWith({ 'm06.select_score': '80' }, 7)
    expect(w!.text()).toContain('已保存版本 #8，请查看目标服务加载回执')
  })
  it('FE-N5：preview 报 invalidatesPlans 时统一拦下，不进入确认保存', async () => {
    m.preview.mockResolvedValue(preview(true))
    await open(); await edit('80'); await action()
    expect(m.preview).toHaveBeenCalledWith({ 'm06.select_score': '80' }, 7)
    expect(m.save).not.toHaveBeenCalled()
    expect(w!.findComponent(NtErrorGuide).props('error')).toContain('在途计划失效')
    // 再点也不应直接保存（impact 未落，重走 preview）
    await action(); expect(m.save).not.toHaveBeenCalled()
  })
  it('preserves a draft when a newer revision is observed; cannot silently relabel it', async () => {
    await open(); await edit('80'); m.get.mockResolvedValueOnce(snapshot(9))
    w!.findComponent(ConfigRevisionPanel).vm.$emit('refresh'); await flushPromises()
    expect(w!.text()).toContain('保存版本已改变'); await action()
    expect(m.preview).toHaveBeenCalledWith({ 'm06.select_score': '80' }, 7)
  })
  it('does not accept a late preview after the user edits the draft again', async () => {
    await open(); await edit('80')
    let resolve!: (value: ReturnType<typeof preview>) => void
    m.preview.mockReturnValueOnce(new Promise(r => { resolve = r }))
    await action(); await edit('81'); resolve(preview()); await flushPromises()
    expect(w!.findComponent(ConfigRevisionPanel).props('preview')).toBeNull()
    await action(); expect(m.save).not.toHaveBeenCalled(); expect(m.preview).toHaveBeenLastCalledWith({ 'm06.select_score': '81' }, 7)
  })
})

describe('configuration schema wiring (W7b)', () => {
  it('loads schema before rendering category nav and wires NtSchemaForm', async () => {
    await open()
    expect(m.schema).toHaveBeenCalled()
    const form = w!.findComponent(NtSchemaForm)
    expect(form.exists()).toBe(true)
    expect(form.props('schemaError')).toBe('')
    expect(form.props('rows')).toEqual(expect.arrayContaining([
      expect.objectContaining({ id: 'm06.select_score', value: '75' }),
    ]))
  })
  it('surfaces R-UI-38 banner when schema is unreachable and hides schema categories', async () => {
    m.schema.mockRejectedValueOnce(new Error('网关 502'))
    w = shallowMount(ConfigCenter, { global: { renderStubDefaultSlot: true } })
    await flushPromises()
    expect(w.find('[data-testid="schema-error"]').text()).toContain('网关 502')
    expect(w.findAll('nav button').some(b => b.text() === '评分与信号')).toBe(false)
    expect(w.findComponent(NtSchemaForm).exists()).toBe(false)
  })
})

describe('appearance theme copy consistency', () => {
  it('shows matching obsidian copy in dark mode and light mode without contradiction', async () => {
    const prevSkin = document.documentElement.dataset.skin
    document.documentElement.dataset.skin = 'obsidian'
    try {
      settingsState.theme = 'dark'
      w = shallowMount(ConfigCenter, { global: { renderStubDefaultSlot: true } })
      await flushPromises()
      expect(w.find('.material-preview').text()).toContain('曜石 · 夜航墨蓝（暗色专业终端）')
      expect(w.find('.material-preview').text()).not.toContain('晨曦精简')
      w.unmount()

      settingsState.theme = 'light'
      w = shallowMount(ConfigCenter, { global: { renderStubDefaultSlot: true } })
      await flushPromises()
      expect(w.find('.material-preview').text()).toContain('曜石 · 晨曦精简（亮色高对比）')
      expect(w.find('.material-preview').text()).not.toContain('夜航墨蓝')
    } finally {
      settingsState.theme = 'dark'
      if (prevSkin === undefined) delete document.documentElement.dataset.skin
      else document.documentElement.dataset.skin = prevSkin
    }
  })

  it('外观页采用响应式双栏网格且移除常驻 .nt-note / .quality-note 说明墙', async () => {
    w = shallowMount(ConfigCenter, { global: { renderStubDefaultSlot: true } })
    await flushPromises()
    expect(w.find('.look-grid').exists()).toBe(true)
    expect(w.find('.quality-note').exists()).toBe(false)
    expect(w.findAll('.nt-note')).toHaveLength(0)
  })
})

describe('ConfigRevisionPanel 密文掩码、激活版高亮与取消预览/放弃草稿', () => {
  it('高亮 ConfigVersion.active，密文 diff 严格掩码为 ••• 绝不泄露原始前后值，支持取消预览与放弃草稿', async () => {
    const rev = shallowMount(ConfigRevisionPanel, {
      props: {
        dirty: true,
        snapshot: {
          revision: 9,
          values: {},
          secretSet: { 'app.ds.tushare.token': true },
          receipts: [],
          history: [
            { revision: 9, createdAt: '2026-12-24 10:00', active: true },
            { revision: 8, createdAt: '2026-12-23 10:00', active: false },
          ],
          createdAt: '2026-12-24 10:00',
          note: '',
          receiptError: '',
        },
        preview: {
          baseRevision: 9,
          changes: [
            {
              key: 'app.ds.tushare.token',
              before: 'SECRET_OLD_VALUE_1234',
              after: 'SECRET_NEW_VALUE_9999',
              secret: true,
              service: 'datahub',
              effective: '保存后生效',
            },
            {
              key: 'm06.select_score',
              before: '75',
              after: '82',
              secret: false,
              service: 'strategy',
              effective: '下次扫描',
            },
          ],
          services: ['datahub', 'strategy'],
          knownEffects: [],
          unknownEffects: [],
          invalidatesPlans: false,
        },
      },
      global: { renderStubDefaultSlot: true },
    })

    // Active revision highlighted
    expect(rev.find('.history--active').exists()).toBe(true)
    expect(rev.find('.history--active').text()).toContain('当前生效')

    // Secret diff strictly masked as '•••' (never leaks raw before/after)
    const text = rev.text()
    expect(text).toContain('•••')
    expect(text).not.toContain('SECRET_OLD_VALUE_1234')
    expect(text).not.toContain('SECRET_NEW_VALUE_9999')
    // Non-secret inline diff shown clearly
    expect(text).toContain('− 75')
    expect(text).toContain('+ 82')

    // Cancel preview & discard draft actions
    const cancelBtn = rev.findAllComponents(NtButton).find((b) => b.text() === '取消预览')
    const discardBtn = rev.findAllComponents(NtButton).find((b) => b.text() === '放弃草稿')
    expect(cancelBtn).toBeDefined()
    expect(discardBtn).toBeDefined()
    cancelBtn!.vm.$emit('click')
    discardBtn!.vm.$emit('click')
    expect(rev.emitted('cancelPreview')).toBeTruthy()
    expect(rev.emitted('discardDraft')).toBeTruthy()
    rev.unmount()
  })
})

describe('effectiveScopeOf 生效范围判定', () => {
  it('market.sentiment.rules / market.sector.weights 与启动项准确返回 on-restart', () => {
    expect(effectiveScopeOf('market.sentiment.rules')).toBe('on-restart')
    expect(effectiveScopeOf('market.sentiment.rules.ice_max_up')).toBe('on-restart')
    expect(effectiveScopeOf('market.sector.weights')).toBe('on-restart')
    expect(effectiveScopeOf('market.sector.weights.pct')).toBe('on-restart')
    expect(effectiveScopeOf('postgres.dsn')).toBe('on-restart')
    expect(effectiveScopeOf('nats.url')).toBe('on-restart')
    expect(effectiveScopeOf('strategy.scan_interval')).toBe('on-restart')
    expect(effectiveScopeOf('trade.initial_cash')).toBe('on-restart')
    expect(effectiveScopeOf('app.auth.allowed_origins')).toBe('immediate')
    expect(effectiveScopeOf('m06.select_score')).toBe('on-save')
  })
})
