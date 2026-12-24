// @vitest-environment node
/**
 * 曜石皮肤（theme/skin-obsidian.css）门禁：皮肤换的是全部颜色取值，所以对比度、色觉、
 * 涨跌亮度平衡三类守护要在皮肤合成后的发布值上重跑一遍，口径与 tokens.css 的 G4 守护一致。
 * 与 G4 的两处差异（都在对应用例里写了理由）：
 * - 对比度不设「登记在案的低对比集合」：新皮肤没有存量债，全部配对直接硬卡 4.5，含选中层 bg-3；
 * - 色觉安全档相对默认档只要求「不劣化」，不要求 ×1.3：曜石默认档在三类二色觉下已 ≥0.25，
 *   起点比 Aether 默认档高得多，再乘 1.3 物理上放不下。
 */
import { readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'
import { THEME_VARS } from './css-vars'
import { relativeLuminance, wcagContrast, WCAG_AA_NORMAL } from '@/utils/contrast'
import { DICHROMACY_TYPES, hexToSrgb, minDichromacyDistance, OKLAB_DISTINCT, oklabDistance, oklabDistanceUnder } from '@/utils/color-vision'

const HERE = dirname(fileURLToPath(import.meta.url))
const skinCss = readFileSync(join(HERE, '../skin-obsidian.css'), 'utf8')
const tokensCss = readFileSync(join(HERE, '../tokens.css'), 'utf8')
const deckCss = readFileSync(join(HERE, '../../style/deck.css'), 'utf8')

function body(css: string, selector: string): string {
  const head = css.indexOf(`${selector} {`)
  if (head < 0) throw new Error(`缺少样式块 ${selector}`)
  const open = css.indexOf('{', head)
  return css.slice(open, css.indexOf('\n}', open))
}
function hexVars(css: string, selector: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const m of body(css, selector).matchAll(/--([\w-]+)\s*:\s*(#[0-9a-fA-F]{3,8})\b/g)) out[m[1]] = m[2].toLowerCase()
  return out
}
function rawVars(css: string, selector: string): Record<string, string> {
  const out: Record<string, string> = {}
  for (const m of body(css, selector).matchAll(/--([\w-]+)\s*:\s*([^;]+);/g)) out[m[1]] = m[2].trim()
  return out
}
function names(css: string, selector: string): string[] {
  return [...body(css, selector).matchAll(/(--nt-[\w-]+)\s*:/g)].map((m) => m[1])
}

type Rgb = [number, number, number]
function linearChannel(c255: number): number {
  const c = c255 / 255
  return c <= 0.04045 ? c / 12.92 : Math.pow((c + 0.055) / 1.055, 2.4)
}
function luminanceRgb([r, g, b]: Rgb): number {
  return 0.2126 * linearChannel(r) + 0.7152 * linearChannel(g) + 0.0722 * linearChannel(b)
}
function contrastRgb(a: Rgb, b: Rgb): number {
  const la = luminanceRgb(a)
  const lb = luminanceRgb(b)
  return (Math.max(la, lb) + 0.05) / (Math.min(la, lb) + 0.05)
}
function alphaOver(fg: Rgb, alpha: number, bg: Rgb): Rgb {
  return [
    fg[0] * alpha + bg[0] * (1 - alpha),
    fg[1] * alpha + bg[1] * (1 - alpha),
    fg[2] * alpha + bg[2] * (1 - alpha),
  ]
}
function srgbMix(a: Rgb, weightA: number, b: Rgb): Rgb {
  return [
    a[0] * weightA + b[0] * (1 - weightA),
    a[1] * weightA + b[1] * (1 - weightA),
    a[2] * weightA + b[2] * (1 - weightA),
  ]
}
function parseRgba(value: string): [Rgb, number] {
  const m = /rgba?\(\s*([\d.]+)\s*,\s*([\d.]+)\s*,\s*([\d.]+)(?:\s*,\s*([\d.]+))?\s*\)/i.exec(value)
  if (!m) throw new Error(`不是合法 rgba 颜色: ${value}`)
  return [[Number(m[1]), Number(m[2]), Number(m[3])], m[4] === undefined ? 1 : Number(m[4])]
}

const SKIN = ":root[data-skin='obsidian']"
const SEL = {
  dark: SKIN,
  light: `${SKIN}[data-theme='light']`,
  darkSafe: `${SKIN}[data-colorvision='safe']`,
  lightSafe: `${SKIN}[data-theme='light'][data-colorvision='safe']`,
  compact: `${SKIN}[data-density='compact']`,
  eco: `${SKIN}[data-visual-quality='eco']`,
  lightEco: `${SKIN}[data-theme='light'][data-visual-quality='eco']`,
  reduced: `${SKIN}[data-motion='reduced']`,
}

/* 按层叠顺序合成四个主题切片的最终 hex 值（皮肤块在 tokens.css 之后引入，同权重后者胜）。 */
const dark = { ...THEME_VARS.dark, ...hexVars(skinCss, SEL.dark) }
const light = { ...THEME_VARS.light, ...hexVars(skinCss, SEL.dark), ...hexVars(skinCss, SEL.light) }
const darkSafe = { ...dark, ...hexVars(skinCss, SEL.darkSafe) }
const lightSafe = { ...light, ...hexVars(skinCss, SEL.lightSafe) }
const THEMES = [
  ['暗色/默认', dark],
  ['暗色/色觉安全', darkSafe],
  ['亮色/默认', light],
  ['亮色/色觉安全', lightSafe],
] as const
const v = (vars: Record<string, string>, key: string) => {
  const value = vars[`nt-${key}`]
  if (!value) throw new Error(`缺少令牌 --nt-${key}`)
  return value
}

describe('曜石皮肤：结构', () => {
  it('八个样式块齐全（暗、亮、两档色觉安全、紧凑、节能、亮色节能、减少动态）', () => {
    for (const selector of Object.values(SEL)) expect(() => body(skinCss, selector)).not.toThrow()
  })

  it('皮肤块里的令牌名要么在 tokens.css 里已有，要么在本文件的增量段登记过', () => {
    const known = new Set([...tokensCss.matchAll(/(--nt-[\w-]+)\s*:/g)].map((m) => m[1]))
    for (const name of names(skinCss, ':root')) known.add(name)
    for (const selector of Object.values(SEL)) {
      for (const name of names(skinCss, selector)) expect(known.has(name), `${selector} 出现未登记令牌 ${name}`).toBe(true)
    }
  })

  it('组件取值块只覆盖增量段登记过的组件令牌，且每个都有 Aether 默认值', () => {
    const base = new Set(names(skinCss, ':root'))
    const comp = names(skinCss, "html[data-skin='obsidian']")
    expect(comp.length).toBeGreaterThan(0)
    for (const name of comp) expect(base.has(name), `${name} 没有在增量段给 Aether 默认值`).toBe(true)
  })

  it('浮层默认配方沿用 Aether 分层玻璃，节能档关掉浮层模糊且亮色节能浮层不沉降', () => {
    expect(body(skinCss, ':root')).toMatch(/--nt-overlay-filter:\s*var\(--nt-glass-filter\)/)
    expect(body(skinCss, SEL.eco)).toMatch(/--nt-overlay-filter:\s*none/)
    expect(body(skinCss, SEL.lightEco)).toMatch(/--nt-overlay-bg:\s*(?:var\(--nt-bg-1\)|#ffffff)/i)
  })

  it('亮色块重述暗色块的每个颜色令牌（否则亮主题会漏出暗色值）', () => {
    /* 与明暗无关、两个主题共用同一取值的令牌 */
    const shared = new Set([
      '--nt-glass-blur', '--nt-glass-filter', '--nt-glass-sheen', '--nt-glow-soft', '--nt-space-blue', '--nt-grid-opacity',
      '--nt-overlay-filter', '--nt-font-sans', '--nt-font-mono', '--nt-font-display',
      '--nt-fs-hero', '--nt-fs-num-lg', '--nt-fs-title', '--nt-fs-panel', '--nt-fs-body', '--nt-fs-caption', '--nt-fs-micro',
    ])
    const inLight = new Set(names(skinCss, SEL.light))
    const missing = names(skinCss, SEL.dark).filter((name) => !shared.has(name) && !inLight.has(name))
    expect(missing).toEqual([])
  })

  it('两档色觉安全块都显式覆盖 up/down/danger/success/link-1..4，且涨红与风险玫、跌蓝与正常态各自解耦', () => {
    for (const vars of [hexVars(skinCss, SEL.darkSafe), hexVars(skinCss, SEL.lightSafe)]) {
      for (const key of ['up', 'down', 'danger', 'success', 'link-1', 'link-2', 'link-3', 'link-4']) {
        expect(vars[`nt-${key}`], `缺少 --nt-${key}`).toBeTruthy()
      }
      expect(vars['nt-danger']).not.toBe(vars['nt-up'])
      expect(vars['nt-success']).not.toBe(vars['nt-down'])
    }
  })

  it('紧凑块重述整套字号、节能与减少动态块同时清零全部过渡时长并关闭光晕', () => {
    const compact = new Set(names(skinCss, SEL.compact))
    for (const key of ['display', 'hero', 'num-lg', 'title', 'panel', 'body', 'caption', 'micro']) expect(compact.has(`--nt-fs-${key}`)).toBe(true)
    const eco = body(skinCss, SEL.eco)
    for (const key of ['glow-accent', 'glow-ai', 'glow-danger', 'glow-warn']) expect(eco).toMatch(new RegExp(`--nt-${key}:\\s*0 0 0 0`))
    expect(eco).toMatch(/--nt-overlay-filter:\s*none/)
    for (const selector of [SEL.eco, SEL.reduced]) {
      const block = body(skinCss, selector)
      expect(block, `${selector} --nt-dur-1`).toMatch(/--nt-dur-1:\s*0ms/)
      expect(block, `${selector} --nt-dur-2`).toMatch(/--nt-dur-2:\s*0ms/)
      expect(block, `${selector} --nt-dur-3`).toMatch(/--nt-dur-3:\s*0ms/)
    }
  })

  it('字号全部是整数像素', () => {
    for (const selector of [SEL.dark, SEL.compact]) {
      for (const m of body(skinCss, selector).matchAll(/--nt-fs-[\w-]+:\s*([\d.]+)px/g)) expect(Number.isInteger(Number(m[1])), m[0]).toBe(true)
    }
  })

  it('glow-warn 与 warn 同源', () => {
    for (const [selector, vars] of [[SEL.dark, dark], [SEL.light, light]] as const) {
      const m = /--nt-glow-warn\s*:[^;]*\(\s*(\d+)\s*,\s*(\d+)\s*,\s*(\d+)/.exec(body(skinCss, selector))
      expect(m, `${selector} 必须声明 --nt-glow-warn`).toBeTruthy()
      expect([Number(m![1]), Number(m![2]), Number(m![3])]).toEqual(hexToSrgb(v(vars, 'warn')))
    }
  })
})

describe('曜石皮肤：对比度（全部硬卡 AA 4.5，含数据面、选中层与 12% 柔底合成标签）', () => {
  const BGS = ['bg-0', 'bg-1', 'bg-2', 'bg-3', 'data-bg', 'data-raised', 'data-inset']
  for (const [name, vars] of THEMES) {
    it(`${name}：文字四级、语义色与 FDC3 四通道在七层底面上均 ≥ 4.5`, () => {
      for (const fg of [
        'text-0', 'text-1', 'text-2', 'text-3', 'accent', 'accent-2',
        'up', 'down', 'warn', 'danger', 'success', 'info', 'ai',
        'link-1', 'link-2', 'link-3', 'link-4',
      ]) {
        for (const bg of BGS) {
          expect(wcagContrast(v(vars, fg), v(vars, bg)), `${name} ${fg}@${bg}`).toBeGreaterThanOrEqual(WCAG_AA_NORMAL)
        }
      }
    })

    it(`${name}：实色语义按钮前景（on-accent/danger/success/up/down/warn）均 ≥ 4.5`, () => {
      for (const [fg, bg] of [
        ['on-accent', 'accent'],
        ['on-danger', 'danger'],
        ['on-success', 'success'],
        ['on-up', 'up'],
        ['on-down', 'down'],
        ['on-warn', 'warn'],
      ] as const) {
        expect(wcagContrast(v(vars, fg), v(vars, bg)), `${name} ${fg}@${bg}`).toBeGreaterThanOrEqual(WCAG_AA_NORMAL)
      }
    })

    it(`${name}：12% 柔底标签（78% 语义色 + 22% text-1）在七层底面上均 ≥ 4.5`, () => {
      const text1 = hexToSrgb(v(vars, 'text-1'))
      for (const sem of ['accent', 'success', 'warn', 'danger', 'ai', 'up', 'down']) {
        const semRgb = hexToSrgb(v(vars, sem))
        const fg = srgbMix(semRgb, 0.78, text1)
        for (const bgKey of BGS) {
          const bg = alphaOver(semRgb, 0.12, hexToSrgb(v(vars, bgKey)))
          expect(contrastRgb(fg, bg), `${name} soft:${sem}@${bgKey}`).toBeGreaterThanOrEqual(WCAG_AA_NORMAL)
        }
      }
    })

    it(`${name}：涨跌感知亮度比 ≤ 1.15（谁也不比谁更抢眼）`, () => {
      const [a, b] = [relativeLuminance(v(vars, 'up')), relativeLuminance(v(vars, 'down'))]
      expect(Math.max(a, b) / Math.min(a, b)).toBeLessThanOrEqual(1.15)
    })
  }

  it('deck.css 的 .nd-tag--* 前景全部采用 78%/22% color-mix 配方', () => {
    for (const [cls, token] of [
      ['accent', '--nt-accent'],
      ['ok', '--nt-success'],
      ['warn', '--nt-warn'],
      ['danger', '--nt-danger'],
      ['ai', '--nt-ai'],
      ['up', '--nt-up'],
      ['down', '--nt-down'],
    ]) {
      expect(deckCss, `.nd-tag--${cls}`).toMatch(
        new RegExp(`\\.nd-tag--${cls}\\s*\\{[^}]*color:\\s*color-mix\\(in srgb,\\s*var\\(${token}\\)\\s*78%,\\s*var\\(--nt-text-1\\)\\)`),
      )
    }
  })

  it('交互输入框边界 --nt-field-border 独立于 14% 结构发丝线且非文本对比度 ≥ 2.4:1', () => {
    for (const [name, selector, vars] of [['暗色', SEL.dark, dark], ['亮色', SEL.light, light]] as const) {
      const raw = rawVars(skinCss, selector)['nt-field-border']
      expect(raw, `${name} 缺少 --nt-field-border`).toBeTruthy()
      const [rgb, alpha] = parseRgba(raw)
      for (const bgKey of ['bg-0', 'bg-1', 'data-bg']) {
        const bgRgb = hexToSrgb(v(vars, bgKey))
        const composite = alphaOver(rgb, alpha, bgRgb)
        expect(contrastRgb(composite, bgRgb), `${name} field-border@${bgKey}`).toBeGreaterThanOrEqual(2.4)
      }
    }
  })
})

describe('曜石皮肤：色觉可辨度', () => {
  for (const [name, vars] of THEMES) {
    it(`${name}：涨/跌、风险/正常 正常视觉 ≥ 0.25，三类二色觉 ≥ ${OKLAB_DISTINCT}`, () => {
      for (const [a, b] of [['up', 'down'], ['danger', 'success']] as const) {
        expect(oklabDistance(v(vars, a), v(vars, b)), `${name} ${a}/${b}`).toBeGreaterThanOrEqual(0.25)
        for (const type of DICHROMACY_TYPES) {
          expect(oklabDistanceUnder(v(vars, a), v(vars, b), type), `${name} ${a}/${b} ${type}`).toBeGreaterThanOrEqual(OKLAB_DISTINCT)
        }
      }
    })
  }

  /* 预警色对涨、跌、风险、正常的最小二色觉距离。地板按定稿实测值留余量钉住：
     暗 涨 0.090 / 跌 0.267 / 风险 0.091 / 正常 0.190；亮 涨 0.160 / 跌 0.138 / 风险 0.136 / 正常 0.153。 */
  const FLOORS = { dark: { up: 0.085, down: 0.2, danger: 0.085, success: 0.085 }, light: { up: 0.13, down: 0.13, danger: 0.13, success: 0.13 } }
  for (const [name, vars] of THEMES) {
    const floor = name.startsWith('亮色') ? FLOORS.light : FLOORS.dark
    it(`${name}：预警色与涨、跌、风险、正常在二色觉下不混`, () => {
      for (const key of ['up', 'down', 'danger', 'success'] as const) {
        expect(minDichromacyDistance(v(vars, key), v(vars, 'warn')), `${name} ${key}/warn`).toBeGreaterThanOrEqual(floor[key])
      }
    })
  }

  for (const [name, base, safe] of [['暗色', dark, darkSafe], ['亮色', light, lightSafe]] as const) {
    it(`${name}：色觉安全档的涨跌可辨度在三类二色觉下都不低于默认档`, () => {
      for (const type of DICHROMACY_TYPES) {
        expect(oklabDistanceUnder(v(safe, 'up'), v(safe, 'down'), type), `${name} ${type}`).toBeGreaterThanOrEqual(
          oklabDistanceUnder(v(base, 'up'), v(base, 'down'), type),
        )
      }
    })
  }

  it('四档切片风险色与涨红全部解耦（正常视觉 ≥ 0.10，二色觉最小距离 ≥ 0.05）', () => {
    for (const [name, vars] of THEMES) {
      expect(minDichromacyDistance(v(vars, 'up'), v(vars, 'danger')), `${name} up/danger cvd`).toBeGreaterThanOrEqual(0.05)
      expect(oklabDistance(v(vars, 'up'), v(vars, 'danger')), `${name} up/danger okd`).toBeGreaterThanOrEqual(0.1)
    }
  })

  it('色觉安全档跌蓝与正常态也可区分（正常视觉 ≥ 0.15，二色觉最小距离 ≥ 0.05）', () => {
    for (const [name, vars] of [['暗色/色觉安全', darkSafe], ['亮色/色觉安全', lightSafe]] as const) {
      expect(oklabDistance(v(vars, 'down'), v(vars, 'success')), `${name} down/success okd`).toBeGreaterThanOrEqual(0.15)
      expect(minDichromacyDistance(v(vars, 'down'), v(vars, 'success')), `${name} down/success cvd`).toBeGreaterThanOrEqual(0.05)
    }
  })

  it('FDC3 四通道 link-1..4 在四档切片下两两可辨且不与 --nt-warn 撞色', () => {
    const keys = ['link-1', 'link-2', 'link-3', 'link-4'] as const
    for (const [name, vars] of THEMES) {
      for (const key of keys) {
        expect(minDichromacyDistance(v(vars, key), v(vars, 'warn')), `${name} ${key}/warn`).toBeGreaterThanOrEqual(0.07)
      }
      for (let i = 0; i < keys.length; i++) {
        for (let j = i + 1; j < keys.length; j++) {
          const [a, b] = [keys[i], keys[j]]
          expect(oklabDistance(v(vars, a), v(vars, b)), `${name} ${a}/${b} okd`).toBeGreaterThanOrEqual(0.15)
          expect(minDichromacyDistance(v(vars, a), v(vars, b)), `${name} ${a}/${b} cvd`).toBeGreaterThanOrEqual(0.08)
        }
      }
    }
  })

  it('操作色不落在跌绿旁边（换掉冰青的原因）', () => {
    for (const vars of [dark, light]) expect(oklabDistance(v(vars, 'accent'), v(vars, 'down'))).toBeGreaterThanOrEqual(0.2)
  })
})

describe('曜石皮肤：V2 机构终端精工与零裸色实用类', () => {
  const utilitySection = skinCss.slice(skinCss.indexOf('机构终端基础排版与精工实用类'))

  it('画布与面板/数据面在暗色与亮色下均有清晰层级分离', () => {
    expect(v(dark, 'bg-0')).not.toBe(v(dark, 'bg-1'))
    expect(v(dark, 'bg-1')).not.toBe(v(dark, 'data-bg'))
    expect(v(light, 'bg-0')).toBe('#e7ecf2')
    expect(v(light, 'data-bg')).toBe('#f7f9fc')
    expect(v(light, 'data-raised')).toBe('#ffffff')
    expect(v(light, 'data-inset')).toBe('#eef2f6')
    expect(v(light, 'bg-1')).toBe('#ffffff')
    expect(v(light, 'bg-2')).toBe('#f0f4f8')
    expect(v(light, 'bg-3')).toBe('#e1e7ef')
    expect(v(light, 'bg-1')).not.toBe(v(light, 'data-bg'))
    expect(body(skinCss, ':root')).toMatch(/--nt-border:\s*var\(--nt-border-1\)/)
  })

  it('提供曜石定制滑块 .nt-slider（≥20px 无障碍热区、border-box 4px 轨道、12px 滑块头、焦点环）', () => {
    expect(body(skinCss, ':root')).toMatch(/--nt-slider-track-h:\s*4px/)
    expect(body(skinCss, ':root')).toMatch(/--nt-slider-thumb-size:\s*12px/)
    expect(utilitySection).toContain('.nt-slider')
    expect(utilitySection).toMatch(/\.nt-slider\s*\{[\s\S]*?height:\s*20px/)
    expect(utilitySection).toMatch(/\.nt-slider\s*\{[\s\S]*?box-sizing:\s*border-box/)
    expect(utilitySection).toContain('::-webkit-slider-runnable-track')
    expect(utilitySection).toContain('::-webkit-slider-thumb')
    expect(utilitySection).toContain('::-moz-range-track')
    expect(utilitySection).toContain('::-moz-range-thumb')
    expect(utilitySection).toContain(':focus-visible')
    expect(utilitySection).toContain('var(--nt-accent)')
  })

  it('提供紧凑金融卡片标题栏 .nt-card-head（32–36px）与离线空态 .nt-offline-state', () => {
    expect(body(skinCss, ':root')).toMatch(/--nt-topbar-h:\s*44px/)
    expect(body(skinCss, ":root[data-density='compact']")).toMatch(/--nt-topbar-h:\s*40px/)
    expect(body(skinCss, SEL.dark)).toMatch(/--nt-edge-light:\s*0 0 0 0 transparent/)
    expect(body(skinCss, SEL.light)).toMatch(/--nt-edge-light:\s*0 0 0 0 transparent/)
    expect(body(skinCss, ':root')).toMatch(/--nt-card-head-h:\s*34px/)
    expect(body(skinCss, ":root[data-density='compact']")).toMatch(/--nt-card-head-h:\s*32px/)
    expect(utilitySection).toContain('.nt-card-head')
    expect(utilitySection).toContain('tabular-nums')
    expect(utilitySection).toContain('.nt-offline-state')
    expect(utilitySection).toMatch(/::-webkit-slider-thumb[\s\S]*?margin-top:\s*-4px/)
    expect(utilitySection).toMatch(/\.nt-offline-state\s*\{[\s\S]*?border:\s*1px solid var\(--nt-border-1\)/)
    expect(utilitySection).toMatch(/\.nt-offline-state\s*\{[\s\S]*?border-left:\s*2px solid var\(--nt-warn\)/)
    expect(utilitySection).not.toMatch(/\.nt-offline-state\s*\{[^}]*dashed/)
  })

  it('机构终端实用类段严格禁止裸色字面量（全部走 --nt-* 语义令牌）', () => {
    const rawColors = utilitySection.match(/#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(/g) ?? []
    expect(rawColors).toEqual([])
  })

  it('禁止在同一 CSS 规则选择器列表中混写 ::-webkit-* 与 ::-moz-*（防 Chromium/WebView2 整块丢弃）', () => {
    const stripped = skinCss.replace(/\/\*[\s\S]*?\*\//g, '')
    const mixed: string[] = []
    for (const match of stripped.matchAll(/([^{}]+)\{[^{}]*\}/g)) {
      const selectorList = match[1].trim()
      if (/::-webkit-/.test(selectorList) && /::-moz-/.test(selectorList)) {
        mixed.push(selectorList)
      }
    }
    expect(mixed).toEqual([])
  })
})
