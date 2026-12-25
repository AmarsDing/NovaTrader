import { mount } from '@vue/test-utils'
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

import NtAiLabel, { AI_DISCLOSURE } from '../NtAiLabel.vue'

describe('NtAiLabel', () => {
  it('写明 AI 生成，并能读到模型与生成时间', () => {
    const label = mount(NtAiLabel, { props: { model: 'qwen', time: '15:55' } }).get('[data-testid="ai-label"]')
    expect(label.text()).toBe('AI 生成')
    expect(label.attributes('aria-label')).toBe(`${AI_DISCLOSURE}。模型：qwen。生成时间：15:55。`)
  })

  it('文案与后端一致', () => {
    const go = readFileSync('../backend/app/brain/internal/biz/report_contract.go', 'utf8')
    expect(go).toContain(`const AIDisclosure = "${AI_DISCLOSURE}"`)
  })
})
