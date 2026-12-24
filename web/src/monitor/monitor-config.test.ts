import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, shallowMount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import NtSchemaForm from '@/display/NtSchemaForm.vue'

const mocks = vi.hoisted(() => ({
  getConfigSchema: vi.fn(),
  getConfigSnapshot: vi.fn(),
  previewConfig: vi.fn(),
  saveConfig: vi.fn(),
  loadMonitorInput: vi.fn(),
  subscribe: vi.fn(() => vi.fn()),
  onPush: vi.fn(() => vi.fn()),
  onResync: vi.fn(() => vi.fn()),
}))

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn() }),
  useRoute: () => ({ query: {} }),
}))

vi.mock('@/api/config', () => ({
  getConfigSchema: mocks.getConfigSchema,
  getConfigSnapshot: mocks.getConfigSnapshot,
  previewConfig: mocks.previewConfig,
  saveConfig: mocks.saveConfig,
}))

vi.mock('@/ws/hub', () => ({
  isLive: () => true,
  subscribe: mocks.subscribe,
  onPush: mocks.onPush,
  onResync: mocks.onResync,
}))

vi.mock('./load-input', async (importOriginal) => {
  const actual = await importOriginal<typeof import('./load-input')>()
  return {
    ...actual,
    loadMonitorInput: mocks.loadMonitorInput,
  }
})

import MonitorView from './MonitorView.vue'
import CanvasStage from './CanvasStage.vue'
import { emptyMonitorInput } from './load-input'

let wrapper: VueWrapper | undefined

describe('MonitorView schema-driven config & invalidatesPlans blocker', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    mocks.loadMonitorInput.mockResolvedValue({
      ...emptyMonitorInput(),
      brainStats: {
        ok: true,
        tiers: [{ tier: 'large', model: 'qwen-122b', configured: true, circuitOpen: false, calls: 12 }],
      },
    })
    mocks.getConfigSchema.mockResolvedValue({
      schemaVersion: 1,
      categories: [
        {
          id: 'models',
          title: '模型',
          note: '',
          blobKey: '',
          fields: [
            {
              key: 'app.brain.large.url',
              label: '大模型地址',
              hint: 'OpenAI 兼容地址',
              kind: 'text',
              fallback: '',
              store: 'config',
              section: '智脑',
              blobKey: '',
              jsonKey: '',
              options: [],
              wide: false,
              clearable: false,
            },
            {
              key: 'app.brain.large.model',
              label: '大模型名',
              hint: '',
              kind: 'text',
              fallback: 'qwen-122b',
              store: 'config',
              section: '智脑',
              blobKey: '',
              jsonKey: '',
              options: [],
              wide: false,
              clearable: false,
            },
            {
              key: 'app.brain.large.key',
              label: '大模型密钥',
              hint: '',
              kind: 'secret',
              fallback: '',
              store: 'config',
              section: '智脑',
              blobKey: '',
              jsonKey: '',
              options: [],
              wide: false,
              clearable: false,
            },
          ],
        },
      ],
    })
    mocks.getConfigSnapshot.mockResolvedValue({
      revision: 11,
      values: { 'app.brain.large.url': 'http://127.0.0.1:8000/v1', 'app.brain.large.model': 'qwen-122b' },
      secretSet: {},
      receipts: [],
      history: [],
      createdAt: '',
      note: '',
      receiptError: '',
    })
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
  })

  it('通过 getConfigSchema() + NtSchemaForm 渲染节点配置并在 invalidatesPlans=true 时拦截保存', async () => {
    mocks.previewConfig.mockResolvedValue({
      baseRevision: 11,
      changes: [{ key: 'app.brain.large.model', before: 'qwen-122b', after: 'qwen-new', secret: false, service: 'brain', effective: '下次研判' }],
      services: ['brain'],
      knownEffects: [],
      unknownEffects: [],
      invalidatesPlans: true,
    })

    wrapper = shallowMount(MonitorView, { global: { renderStubDefaultSlot: true } })
    await flushPromises()

    // Select model:large node via CanvasStage emit
    wrapper.findComponent(CanvasStage).vm.$emit('select', 'model:large')
    await flushPromises()

    expect(mocks.getConfigSchema).toHaveBeenCalled()
    const form = wrapper.findComponent(NtSchemaForm)
    expect(form.exists()).toBe(true)
    expect(form.props('rows')).toHaveLength(3)

    // Edit model name and submit form
    form.vm.$emit('update:value', 'app.brain.large.model', 'qwen-new', { kind: 'text', key: 'app.brain.large.model' })
    await flushPromises()
    await wrapper.find('form.nt-pop__form').trigger('submit.prevent')
    await flushPromises()

    expect(mocks.previewConfig).toHaveBeenCalledWith({ 'app.brain.large.model': 'qwen-new' }, 11)
    expect(mocks.saveConfig).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('在途计划失效')
  })
})
