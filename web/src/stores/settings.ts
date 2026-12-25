/**
 * 界面偏好：主题（亮/暗）与密度（标准/紧凑）。
 * 持久化 localStorage，applyAll() 把值写到 <html> 的 data 属性，CSS 令牌据此切换（P2 接入）。
 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref } from 'vue'
import { termTipsEnabled } from '@/ui/term-tips'
import { reduceVisualMotion, VISUAL_DOCUMENT_EVENT, visualQualityOf, type VisualQuality } from '@/theme/visual-quality'

export type ThemeName = 'dark' | 'light'
export type DensityName = 'normal' | 'compact'
export type ColorVisionName = 'default' | 'safe'

/** 首次访问（localStorage 无偏好或偏好损坏）默认启用暗色曜石 Obsidian 皮肤。 */
export const DEFAULT_THEME: ThemeName = 'dark'
export const DEFAULT_SKIN = 'obsidian'

const KEY = 'nt.settings.v1'

export function resolveThemeName(value: unknown): ThemeName {
  return value === 'light' ? 'light' : DEFAULT_THEME
}

export const useSettingsStore = defineStore('settings', () => {
  const theme = ref<ThemeName>(DEFAULT_THEME)
  const density = ref<DensityName>('normal')
  /** 色觉安全：涨/跌与成败色换为朱红/钴蓝暖冷对（G4，红绿盲可辨）。 */
  const colorVision = ref<ColorVisionName>('default')
  const visualQuality = ref<VisualQuality>('full')
  const systemReducedMotion = ref(false)
  const pageVisible = ref(true)
  const reducedMotion = computed(() => reduceVisualMotion(visualQuality.value, systemReducedMotion.value))
  let stopVisualEnvironment: (() => void) | undefined
  const visualDocuments = new Map<Document, () => void>()
  /** 极端预警声（AlertCenter 未确认期间循环响）；默认开。 */
  const sound = ref(true)
  /** 术语小提示（NtTerm 虚下划线 + 大白话解释）；默认开，老手可关。 */
  const termTips = termTipsEnabled

  function resetToDefaults() {
    theme.value = DEFAULT_THEME
    density.value = 'normal'
    colorVision.value = 'default'
    sound.value = true
    termTips.value = true
    visualQuality.value = 'full'
  }

  function load() {
    try {
      const raw = localStorage.getItem(KEY)
      if (!raw) {
        resetToDefaults()
        return
      }
      const data = JSON.parse(raw) as { theme?: unknown; density?: unknown; colorVision?: unknown; sound?: unknown; visualQuality?: unknown; termTips?: unknown }
      theme.value = resolveThemeName(data?.theme)
      density.value = data?.density === 'compact' ? 'compact' : 'normal'
      colorVision.value = data?.colorVision === 'safe' ? 'safe' : 'default'
      sound.value = typeof data?.sound === 'boolean' ? data.sound : true
      visualQuality.value = visualQualityOf(data?.visualQuality)
      termTips.value = data?.termTips !== false
    } catch {
      // 损坏偏好直接回暗色曜石默认。
      resetToDefaults()
    }
  }

  function persist() {
    try {
      localStorage.setItem(KEY, JSON.stringify({
        theme: theme.value, density: density.value, colorVision: colorVision.value, sound: sound.value, visualQuality: visualQuality.value,
        termTips: termTips.value,
      }))
    } catch {
      /* 忽略 */
    }
  }

  function applyDocument(target: Document) {
    const root = target.documentElement
    if (!root.dataset.skin) root.dataset.skin = DEFAULT_SKIN
    root.dataset.theme = theme.value
    root.dataset.density = density.value
    // 属性名必须是 data-colorvision（tokens.css 与 tokens.ts 都按这个名字匹配；驼峰写法会变成 data-color-vision）。
    root.dataset.colorvision = colorVision.value
    root.dataset.visualQuality = visualQuality.value
    root.dataset.motion = reducedMotion.value ? 'reduced' : 'full'
    root.dataset.pageVisibility = target.visibilityState !== 'hidden' ? 'visible' : 'hidden'
  }

  function applyAll() {
    applyDocument(document)
    for (const target of visualDocuments.keys()) applyDocument(target)
    document.dispatchEvent(new Event(VISUAL_DOCUMENT_EVENT))
  }

  /** Owned same-origin popout only. It receives appearance attributes, never account or execution state. */
  function attachVisualDocument(target: Document): () => void {
    if (target === document) return () => {}
    visualDocuments.get(target)?.()
    const sync = () => applyDocument(target)
    target.addEventListener('visibilitychange', sync)
    let active = true
    const detach = () => {
      if (!active) return
      active = false
      target.removeEventListener('visibilitychange', sync)
      visualDocuments.delete(target)
      document.dispatchEvent(new Event(VISUAL_DOCUMENT_EVENT))
    }
    visualDocuments.set(target, detach)
    applyAll()
    return detach
  }

  function setTheme(value: ThemeName) {
    if (theme.value === value) return
    const docs = [document, ...visualDocuments.keys()]
    for (const doc of docs) doc.documentElement.dataset.themeSwitching = '1'
    theme.value = value
    persist()
    applyAll()
    // 强制同步样式重算后于下一帧恢复常规交互过渡，消除暗→亮切换瞬间按钮背景残影
    void document.documentElement.offsetHeight
    const clear = () => {
      for (const doc of docs) delete doc.documentElement.dataset.themeSwitching
    }
    if (typeof requestAnimationFrame === 'function') requestAnimationFrame(clear)
    else clear()
  }

  function setDensity(value: DensityName) {
    density.value = value
    persist()
    applyAll()
  }

  function setColorVision(value: ColorVisionName) {
    colorVision.value = value
    persist()
    applyAll()
  }

  function setSound(value: boolean) {
    sound.value = value
    persist()
  }

  function setTermTips(value: boolean) {
    termTips.value = value
    persist()
  }

  function setVisualQuality(value: VisualQuality) {
    visualQuality.value = visualQualityOf(value)
    persist()
    applyAll()
  }

  function watchVisualEnvironment() {
    stopVisualEnvironment?.()
    const media = window.matchMedia?.('(prefers-reduced-motion: reduce)')
    const sync = () => {
      systemReducedMotion.value = media?.matches === true
      pageVisible.value = document.visibilityState !== 'hidden'
      applyAll()
    }
    const syncStorage = (event: StorageEvent) => {
      if (event.key !== KEY || event.storageArea !== localStorage) return
      load()
      sync()
    }
    media?.addEventListener('change', sync)
    document.addEventListener('visibilitychange', sync)
    window.addEventListener('storage', syncStorage)
    stopVisualEnvironment = () => {
      media?.removeEventListener('change', sync)
      document.removeEventListener('visibilitychange', sync)
      window.removeEventListener('storage', syncStorage)
    }
    sync()
  }

  function init() {
    load()
    watchVisualEnvironment()
  }

  onScopeDispose(() => {
    stopVisualEnvironment?.()
    for (const detach of visualDocuments.values()) detach()
  })

  return {
    theme, density, colorVision, sound, termTips, visualQuality, systemReducedMotion, pageVisible, reducedMotion,
    init, load, applyAll, setTheme, setDensity, setColorVision, setSound, setTermTips, setVisualQuality, attachVisualDocument,
  }
})
