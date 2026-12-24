/** Script-side colors come from tokens.css; charts share one live theme observer. */
import { onScopeDispose, shallowRef, type ShallowRef } from 'vue'

const BASE_TOKEN_NAMES = {
  bg0: '--nt-bg-0',
  bg1: '--nt-bg-1',
  bg2: '--nt-bg-2',
  bg3: '--nt-bg-3',
  border1: '--nt-border-1',
  border2: '--nt-border-2',
  text0: '--nt-text-0',
  text1: '--nt-text-1',
  text2: '--nt-text-2',
  text3: '--nt-text-3',
  accent: '--nt-accent',
  accent2: '--nt-accent-2',
  warn: '--nt-warn',
  danger: '--nt-danger',
  success: '--nt-success',
  info: '--nt-info',
  ai: '--nt-ai',
  up: '--nt-up',
  down: '--nt-down',
} as const

const EXTENDED_TOKEN_NAMES = {
  border0: '--nt-border-0',
  chartGrid: '--nt-chart-grid',
  onUp: '--nt-on-up',
  onDown: '--nt-on-down',
  onWarn: '--nt-on-warn',
  link1: '--nt-link-1',
  link2: '--nt-link-2',
  link3: '--nt-link-3',
  link4: '--nt-link-4',
} as const

const TOKEN_NAMES = {
  ...BASE_TOKEN_NAMES,
  ...EXTENDED_TOKEN_NAMES,
} as const

export type LivePalette = { readonly [K in keyof typeof TOKEN_NAMES]: string }
/** Backwards-compatible Palette type: base tokens required, incremental Obsidian tokens optional for legacy mocks. */
export type Palette = { readonly [K in keyof typeof BASE_TOKEN_NAMES]: string } & {
  readonly [K in keyof typeof EXTENDED_TOKEN_NAMES]?: string
}

const FALLBACK_TOKENS: Partial<Record<keyof typeof TOKEN_NAMES, readonly string[]>> = {
  border0: ['--nt-border-1'],
  chartGrid: ['--nt-border-0', '--nt-border-1'],
  onUp: ['--nt-on-danger', '--nt-text-0'],
  onDown: ['--nt-on-success', '--nt-text-0'],
  onWarn: ['--nt-on-accent', '--nt-text-0'],
  link1: ['--nt-up'],
  link2: ['--nt-accent'],
  link3: ['--nt-down'],
  link4: ['--nt-ai'],
}

function resolveToken(style: CSSStyleDeclaration | null, key: keyof typeof TOKEN_NAMES): string {
  if (style) {
    const direct = style.getPropertyValue(TOKEN_NAMES[key]).trim()
    if (direct) return direct
    for (const fallbackToken of FALLBACK_TOKENS[key] ?? []) {
      const value = style.getPropertyValue(fallbackToken).trim()
      if (value) return value
    }
  }
  // Only neutral fallbacks for SSR/unloaded styles; no second theme color table.
  if (key.startsWith('bg') || key.startsWith('border') || key === 'chartGrid') return 'transparent'
  if (key.startsWith('on')) return 'currentColor'
  return '#808080'
}

function readPalette(): LivePalette {
  const style = typeof document === 'undefined' ? null : getComputedStyle(document.documentElement)
  return Object.fromEntries(
    (Object.keys(TOKEN_NAMES) as Array<keyof typeof TOKEN_NAMES>).map((key) => [key, resolveToken(style, key)]),
  ) as LivePalette
}

const currentPalette = shallowRef<LivePalette>(readPalette())
let subscribers = 0
let observer: MutationObserver | null = null

function refreshPalette() {
  const next = readPalette()
  if (Object.keys(TOKEN_NAMES).some((key) => next[key as keyof LivePalette] !== currentPalette.value[key as keyof LivePalette])) {
    currentPalette.value = next
  }
}

/** Call in setup. The last unmounted chart releases the shared DOM observer. */
export function useChartPalette(): Readonly<ShallowRef<LivePalette>> {
  refreshPalette()
  subscribers += 1
  if (!observer && typeof document !== 'undefined') {
    observer = new MutationObserver(refreshPalette)
    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['data-theme', 'data-colorvision', 'data-skin', 'data-visual-quality', 'style', 'class'],
    })
  }
  onScopeDispose(() => {
    subscribers -= 1
    if (subscribers === 0) {
      observer?.disconnect()
      observer = null
    }
  })
  return currentPalette
}

/** Compatible live getters for canvas/marker consumers; never cache a second palette. */
export const PALETTE = Object.defineProperties(
  {},
  Object.fromEntries(
    (Object.keys(TOKEN_NAMES) as Array<keyof typeof TOKEN_NAMES>).map((key) => [key, {
      enumerable: true,
      get: () => {
        // Track chart theme changes inside Vue computed consumers as well.
        const value = currentPalette.value[key]
        if (typeof document === 'undefined') return value
        return resolveToken(getComputedStyle(document.documentElement), key) || value
      },
    }]),
  ),
) as LivePalette

/** Canvas libraries require actual colors, so never append hex alpha to an rgb token. */
export function colorWithAlpha(color: string, alpha: number): string {
  const opacity = Math.max(0, Math.min(1, alpha))
  const hex = /^#([\da-f]{3}|[\da-f]{4}|[\da-f]{6}|[\da-f]{8})$/i.exec(color)
  if (hex) {
    const value = hex[1].length <= 4 ? [...hex[1]].map((digit) => digit + digit).join('') : hex[1]
    const [r, g, b] = [0, 2, 4].map((index) => parseInt(value.slice(index, index + 2), 16))
    const sourceAlpha = value.length === 8 ? parseInt(value.slice(6, 8), 16) / 255 : 1
    return `rgba(${r}, ${g}, ${b}, ${opacity * sourceAlpha})`
  }
  const rgb = /^rgba?\(\s*([\d.]+)[,\s]+([\d.]+)[,\s]+([\d.]+)(?:\s*[,/]\s*([\d.]+))?\s*\)$/i.exec(color)
  if (rgb) return `rgba(${rgb[1]}, ${rgb[2]}, ${rgb[3]}, ${opacity * Number(rgb[4] ?? 1)})`
  return color
}

export const CHART_TEXT_STYLE = {
  get color() { return PALETTE.text2 },
  /* 图表文字跟随界面字体令牌（皮肤可换字体）；样式未加载时回退系统字体。 */
  get fontFamily() {
    const fallback = "'Segoe UI', 'PingFang SC', 'Microsoft YaHei', sans-serif"
    if (typeof document === 'undefined') return fallback
    return getComputedStyle(document.documentElement).getPropertyValue('--nt-font-sans').trim() || fallback
  },
  fontSize: 11,
} as const
