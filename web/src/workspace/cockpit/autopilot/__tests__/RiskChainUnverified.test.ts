import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, expect, it } from 'vitest'
import type { PlaybookPosture } from '@/api/deep'
import { pendingExposure } from '@/view/risk-scenario'
import AutoRiskChain from '../../AutoRiskChain.vue'

beforeEach(() => setActivePinia(createPinia()))

function posture(status: string): PlaybookPosture {
  const pb = (code: string) => ({ id: code, code, status, reasons: [], triggeredSymbols: [] })
  return { activeCrisisTier: 0, effectivePosCap: null, playbooks: [pb('PB4'), pb('PB5')] } as unknown as PlaybookPosture
}
const mountWith = (status: string) =>
  mount(AutoRiskChain, {
    props: { limits: [], limitsReady: true, rejects: [], rejectsReady: true, trend: null, pending: pendingExposure([], null, undefined), playbookPosture: posture(status) },
  })

it('公司行动与危机档缺数据时不写「安全」「常态」', () => {
  const text = mountWith('degraded_unverified').html()
  expect(text).toContain('缺数据未核')
  expect(text).toContain('危机档未核')
  expect(text).not.toContain('均安全')
  expect(text).not.toContain('Lv0 常态')
})

it('后端明确待命时照常显示', () => {
  const text = mountWith('standby').html()
  expect(text).toContain('Lv0 常态')
  expect(text).not.toContain('缺数据未核')
})
