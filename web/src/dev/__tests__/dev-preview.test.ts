import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, it } from 'vitest'
import ThemePreview from '../ThemePreview.vue'

const HERE = dirname(fileURLToPath(import.meta.url))
const gallerySource = readFileSync(join(HERE, '../GalleryView.vue'), 'utf8')
const previewSource = readFileSync(join(HERE, '../ThemePreview.vue'), 'utf8')

describe('GalleryView.vue 静态内联样式清零守护', () => {
  it('模板内零静态 style="..." 属性（仅允许动态 :style 数据绑定）', () => {
    const template = gallerySource.match(/<template>([\s\S]*?)<\/template>/)?.[1] ?? ''
    const staticInlineStyles = template.match(/\sstyle="/g) ?? []
    expect(staticInlineStyles).toEqual([])
  })
})

describe('ThemePreview.vue 曜石四切片与设计系统陈列', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    delete document.documentElement.dataset.skin
    delete document.documentElement.dataset.theme
    delete document.documentElement.dataset.colorvision
    delete document.documentElement.dataset.density
    delete document.documentElement.dataset.visualQuality
    delete document.documentElement.dataset.motion
  })

  it('源码零裸色字面量且零静态内联样式', () => {
    const rawColors = previewSource.match(/#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(/g) ?? []
    expect(rawColors).toEqual([])
    const template = previewSource.match(/<template>([\s\S]*?)<\/template>/)?.[1] ?? ''
    expect(template.match(/\sstyle="/g) ?? []).toEqual([])
  })

  it('挂载即启用 obsidian 皮肤并可一键切换四切片（暗/亮晨雾/暗安全/亮安全）', async () => {
    const wrapper = mount(ThemePreview)
    expect(document.documentElement.dataset.skin).toBe('obsidian')

    const slices: Array<{ id: string; theme: string; colorvision: string }> = [
      { id: 'dark', theme: 'dark', colorvision: 'default' },
      { id: 'light', theme: 'light', colorvision: 'default' },
      { id: 'dark-safe', theme: 'dark', colorvision: 'safe' },
      { id: 'light-safe', theme: 'light', colorvision: 'safe' },
    ]
    for (const s of slices) {
      const btn = wrapper.get(`[data-slice-id="${s.id}"]`)
      await btn.trigger('click')
      expect(document.documentElement.dataset.theme).toBe(s.theme)
      expect(document.documentElement.dataset.colorvision).toBe(s.colorvision)
      expect(btn.attributes('aria-pressed')).toBe('true')
    }
    wrapper.unmount()
  })

  it('支持切换 compact 密度与 eco / reduced 动态模式', async () => {
    const wrapper = mount(ThemePreview)
    const radios = wrapper.findAll('[role="radio"]')

    const compactBtn = radios.find((el) => el.text().includes('compact'))
    expect(compactBtn).toBeDefined()
    await compactBtn!.trigger('click')
    expect(document.documentElement.dataset.density).toBe('compact')

    const ecoBtn = radios.find((el) => el.text().includes('eco'))
    expect(ecoBtn).toBeDefined()
    await ecoBtn!.trigger('click')
    expect(document.documentElement.dataset.visualQuality).toBe('eco')
    expect(document.documentElement.dataset.motion).toBe('reduced')

    const reducedBtn = radios.find((el) => el.text().includes('reduced'))
    expect(reducedBtn).toBeDefined()
    await reducedBtn!.trigger('click')
    expect(document.documentElement.dataset.visualQuality).toBe('reduced')
    expect(document.documentElement.dataset.motion).toBe('reduced')

    wrapper.unmount()
  })

  it('完整呈现复合徽标（.nd-tag--* / NtBadge）、300ms 跳动峰值与 FDC3 四通道标识（G / 1–4 / ∅）', () => {
    const wrapper = mount(ThemePreview)

    for (const cls of ['nd-tag--accent', 'nd-tag--ok', 'nd-tag--warn', 'nd-tag--danger', 'nd-tag--ai', 'nd-tag--up', 'nd-tag--down']) {
      expect(wrapper.find(`.${cls}`).exists(), `缺少 .${cls}`).toBe(true)
    }
    for (const tone of ['neutral', 'accent', 'success', 'warn', 'danger', 'ai', 'up', 'down']) {
      expect(wrapper.find(`.nt-badge--${tone}`).exists(), `缺少 .nt-badge--${tone}`).toBe(true)
    }

    for (const peak of ['up-bg1', 'down-bg1', 'up-bg3', 'down-bg3']) {
      expect(wrapper.find(`.tp-flash-peak--${peak}`).exists(), `缺少跳动峰值 .tp-flash-peak--${peak}`).toBe(true)
    }

    const glyphs = wrapper.findAll('.tp-fdc3-glyph').map((el) => el.text().trim())
    expect(glyphs).toEqual(['G', '1', '2', '3', '4', '∅'])
    const text = wrapper.text()
    for (const token of ['--nt-link-1', '--nt-link-2', '--nt-link-3', '--nt-link-4']) {
      expect(text).toContain(token)
    }

    wrapper.unmount()
  })
})
