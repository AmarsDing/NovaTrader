// @vitest-environment node
import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

const css = readFileSync(resolve(process.cwd(), 'src/theme/tokens.css'), 'utf8')
const skinCss = readFileSync(resolve(process.cwd(), 'src/theme/skin-obsidian.css'), 'utf8')

type Color = [number, number, number, number]

function block(source: string, selector: string): string {
  const head = source.indexOf(`${selector} {`)
  if (head < 0) throw new Error(`missing selector block: ${selector}`)
  const open = source.indexOf('{', head)
  return source.slice(open, source.indexOf('\n}', open))
}

function tokens(text: string): Record<string, string> {
  return Object.fromEntries([...text.matchAll(/(--nt-[\w-]+):\s*([^;]+);/g)].map((match) => [match[1], match[2].trim()]))
}

function color(value: string, vars?: Record<string, string>): Color {
  const trimmed = value.trim()
  const ref = /^var\((--nt-[\w-]+)\)$/.exec(trimmed)
  if (ref && vars) {
    const resolved = vars[ref[1]]
    if (!resolved) throw new Error(`unresolved token: ${ref[1]}`)
    return color(resolved, vars)
  }
  if (/^#[\da-f]{6}$/i.test(trimmed)) {
    return [1, 3, 5].map((index) => parseInt(trimmed.slice(index, index + 2), 16)).concat(1) as Color
  }
  const values = [...trimmed.matchAll(/[\d.]+/g)].map((match) => Number(match[0]))
  if (values.length === 4) return values as Color
  if (values.length === 3) return [values[0], values[1], values[2], 1]
  throw new Error(`unsupported color: ${value}`)
}

function over(front: Color, back: Color): Color {
  return [0, 1, 2].map((index) => front[index] * front[3] + back[index] * (1 - front[3])).concat(1) as Color
}

function mix(a: Color, pctA: number, b: Color): Color {
  return [0, 1, 2].map((index) => a[index] * pctA + b[index] * (1 - pctA)).concat(1) as Color
}

function luminance(value: Color): number {
  const linear = value.slice(0, 3).map((item) => {
    const c = item / 255
    return c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return linear[0] * 0.2126 + linear[1] * 0.7152 + linear[2] * 0.0722
}

function contrast(front: Color, back: Color): number {
  const [low, high] = [luminance(front), luminance(back)].sort((a, b) => a - b)
  return (high + 0.05) / (low + 0.05)
}

const dark = tokens(css.split(':root {')[1].split('\n}')[0])
const light = { ...dark, ...tokens(css.split(":root[data-theme='light'] {")[1].split('\n}')[0]) }

describe('玻璃合成背景的文字对比', () => {
  for (const [theme, values] of Object.entries({ dark, light })) {
    const c = (name: string) => color(values[`--nt-${name}`])
    const space = over(c('space-blue'), over(c('space-cyan'), c('bg-0')))
    const glass = over(c('glass-bg'), space)
    const sheen = (background: Color) => over(c('glass-sheen-color'), background)
    const surfaces: Record<string, Color> = {
      space,
      glass: sheen(glass),
      raised: sheen(over(c('glass-raised'), glass)),
      data: sheen(over(c('data-bg'), glass)),
      dataRaised: over(c('data-raised'), glass),
      selectedTicket: over([...c('accent').slice(0, 3), 0.08] as Color, sheen(glass)),
    }
    for (const name of ['accent', 'accent-2', 'warn', 'danger', 'info', 'success', 'text-2', 'text-3']) {
      surfaces[`canvas:${name}`] = sheen(over(
        [...c(name).slice(0, 3), Number(values['--nt-canvas-tint-alpha'])] as Color, c('bg-2'),
      ))
    }
    for (const name of ['bg-0', 'bg-1', 'bg-2', 'bg-3']) surfaces[name] = c(name)

    it(`${theme}：普通文字在空间/玻璃/数据/标题/选中合成层均≥4.5`, () => {
      for (const [surface, background] of Object.entries(surfaces)) {
        for (const text of ['text-0', 'text-1', 'text-2', 'text-3']) {
          expect(contrast(c(text), background), `${theme}/${surface}/${text}`).toBeGreaterThanOrEqual(4.5)
        }
      }
    })

    it(`${theme}：语义小字在数据底层均≥4.5；亮色额外覆盖bg3`, () => {
      for (const text of ['accent', 'accent-2', 'warn', 'danger', 'info', 'up', 'down']) {
        for (const background of theme === 'light' ? ['bg-0', 'bg-1', 'bg-2', 'bg-3'] : ['bg-0', 'bg-1', 'bg-2']) {
          expect(contrast(c(text), c(background)), `${theme}/${background}/${text}`).toBeGreaterThanOrEqual(4.5)
        }
      }
    })
  }
})

const OBSIDIAN_ROOT = tokens(block(skinCss, ':root'))
const OBSIDIAN_LIGHT_INC = tokens(block(skinCss, ":root[data-theme='light']"))
const OBSIDIAN_DARK_BASE = tokens(block(skinCss, ":root[data-skin='obsidian']"))
const OBSIDIAN_LIGHT_BASE = tokens(block(skinCss, ":root[data-skin='obsidian'][data-theme='light']"))
const OBSIDIAN_DARK_SAFE = tokens(block(skinCss, ":root[data-skin='obsidian'][data-colorvision='safe']"))
const OBSIDIAN_LIGHT_SAFE = tokens(block(skinCss, ":root[data-skin='obsidian'][data-theme='light'][data-colorvision='safe']"))
const OBSIDIAN_ECO = tokens(block(skinCss, ":root[data-skin='obsidian'][data-visual-quality='eco']"))
const OBSIDIAN_LIGHT_ECO = tokens(block(skinCss, ":root[data-skin='obsidian'][data-theme='light'][data-visual-quality='eco']"))

const obsidianSlices = {
  dark: {
    vars: { ...dark, ...OBSIDIAN_ROOT, ...OBSIDIAN_DARK_BASE },
    ecoVars: { ...dark, ...OBSIDIAN_ROOT, ...OBSIDIAN_DARK_BASE, ...OBSIDIAN_ECO },
    isLight: false,
  },
  darkSafe: {
    vars: { ...dark, ...OBSIDIAN_ROOT, ...OBSIDIAN_DARK_BASE, ...OBSIDIAN_DARK_SAFE },
    ecoVars: { ...dark, ...OBSIDIAN_ROOT, ...OBSIDIAN_DARK_BASE, ...OBSIDIAN_DARK_SAFE, ...OBSIDIAN_ECO },
    isLight: false,
  },
  light: {
    vars: { ...light, ...OBSIDIAN_ROOT, ...OBSIDIAN_LIGHT_INC, ...OBSIDIAN_DARK_BASE, ...OBSIDIAN_LIGHT_BASE },
    ecoVars: {
      ...light, ...OBSIDIAN_ROOT, ...OBSIDIAN_LIGHT_INC,
      ...OBSIDIAN_DARK_BASE, ...OBSIDIAN_LIGHT_BASE, ...OBSIDIAN_ECO, ...OBSIDIAN_LIGHT_ECO,
    },
    isLight: true,
  },
  lightSafe: {
    vars: {
      ...light, ...OBSIDIAN_ROOT, ...OBSIDIAN_LIGHT_INC,
      ...OBSIDIAN_DARK_BASE, ...OBSIDIAN_LIGHT_BASE, ...OBSIDIAN_LIGHT_SAFE,
    },
    ecoVars: {
      ...light, ...OBSIDIAN_ROOT, ...OBSIDIAN_LIGHT_INC,
      ...OBSIDIAN_DARK_BASE, ...OBSIDIAN_LIGHT_BASE, ...OBSIDIAN_LIGHT_SAFE, ...OBSIDIAN_ECO, ...OBSIDIAN_LIGHT_ECO,
    },
    isLight: true,
  },
} as const

describe('曜石皮肤：四切片全合成面与交互对比度', () => {
  for (const [slice, { vars, ecoVars, isLight }] of Object.entries(obsidianSlices)) {
    const c = (name: string, bag: Record<string, string> = vars) => color(bag[`--nt-${name}`], bag)
    const surfaces: Record<string, Color> = {
      'bg-0': c('bg-0'),
      'bg-1': c('bg-1'),
      'bg-2': c('bg-2'),
      'bg-3': c('bg-3'),
      'data-bg': c('data-bg'),
      'data-raised': c('data-raised'),
      'data-inset': c('data-inset'),
      'overlay-full@bg-0': over(c('overlay-bg'), c('bg-0')),
      'overlay-full@bg-1': over(c('overlay-bg'), c('bg-1')),
      'overlay-eco': c('overlay-bg', ecoVars),
      selectedRow: mix(c('accent'), 0.07, c('bg-2')),
    }

    it(`${slice}：文字四级在全部合成面（含数据面/浮层 full+eco/选中行）均 ≥ 4.5`, () => {
      for (const [surface, bg] of Object.entries(surfaces)) {
        for (const text of ['text-0', 'text-1', 'text-2', 'text-3']) {
          expect(contrast(c(text), bg), `${slice}/${surface}/${text}`).toBeGreaterThanOrEqual(4.5)
        }
      }
      if (isLight) {
        expect(luminance(surfaces['overlay-eco']), `${slice} 亮色节能浮层不可暗于白卡 bg-1`).toBeGreaterThanOrEqual(
          luminance(surfaces['bg-1']),
        )
      }
    })

    it(`${slice}：12% 柔底 .nd-tag / NtBadge（78%/22% 合成前景）在七层面上均 ≥ 4.5`, () => {
      const text1 = c('text-1')
      for (const sem of ['accent', 'success', 'warn', 'danger', 'ai', 'up', 'down']) {
        const semColor = c(sem)
        const fg = mix(semColor, 0.78, text1)
        const softLayer: Color = [semColor[0], semColor[1], semColor[2], 0.12]
        for (const bgKey of ['bg-0', 'bg-1', 'bg-2', 'bg-3', 'data-bg', 'data-raised', 'data-inset']) {
          const bg = over(softLayer, surfaces[bgKey])
          expect(contrast(fg, bg), `${slice}/tag:${sem}@${bgKey}`).toBeGreaterThanOrEqual(4.5)
        }
      }
    })

    it(`${slice}：实色语义前景（on-*）、FDC3 四通道与 300ms 跳动峰值前景均 ≥ 4.5`, () => {
      for (const [fg, bg] of [
        ['on-accent', 'accent'],
        ['on-danger', 'danger'],
        ['on-success', 'success'],
        ['on-up', 'up'],
        ['on-down', 'down'],
        ['on-warn', 'warn'],
      ] as const) {
        expect(contrast(c(fg), c(bg)), `${slice}/${fg}@${bg}`).toBeGreaterThanOrEqual(4.5)
      }
      for (const link of ['link-1', 'link-2', 'link-3', 'link-4']) {
        for (const bgKey of ['bg-0', 'bg-1', 'bg-2', 'bg-3', 'data-bg']) {
          expect(contrast(c(link), surfaces[bgKey]), `${slice}/${link}@${bgKey}`).toBeGreaterThanOrEqual(4.5)
        }
      }
      for (const dir of ['up', 'down'] as const) {
        const dirColor = c(dir)
        const peak = over([dirColor[0], dirColor[1], dirColor[2], 0.18], surfaces['bg-3'])
        expect(contrast(c('text-0'), peak), `${slice}/tickFlash:${dir}@bg-3`).toBeGreaterThanOrEqual(4.5)
      }
    })
  }
})
