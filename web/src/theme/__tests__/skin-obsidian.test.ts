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
function names(css: string, selector: string): string[] {
  return [...body(css, selector).matchAll(/(--nt-[\w-]+)\s*:/g)].map((m) => m[1])
}

const SKIN = ":root[data-skin='obsidian']"
const SEL = {
  dark: SKIN,
  light: `${SKIN}[data-theme='light']`,
  darkSafe: `${SKIN}[data-colorvision='safe']`,
  lightSafe: `${SKIN}[data-theme='light'][data-colorvision='safe']`,
  compact: `${SKIN}[data-density='compact']`,
  eco: `${SKIN}[data-visual-quality='eco']`,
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
  it('六个样式块齐全（暗、亮、两档色觉安全、紧凑、节能）', () => {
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

  it('浮层默认配方沿用 Aether 分层玻璃，节能档关掉浮层模糊', () => {
    expect(body(skinCss, ':root')).toMatch(/--nt-overlay-filter:\s*var\(--nt-glass-filter\)/)
    expect(body(skinCss, SEL.eco)).toMatch(/--nt-overlay-filter:\s*none/)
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

  it('两档色觉安全块都显式覆盖 up/down/danger/success，且风险并入涨、正常并入跌', () => {
    for (const vars of [hexVars(skinCss, SEL.darkSafe), hexVars(skinCss, SEL.lightSafe)]) {
      for (const key of ['up', 'down', 'danger', 'success']) expect(vars[`nt-${key}`]).toBeTruthy()
      expect(vars['nt-danger']).toBe(vars['nt-up'])
      expect(vars['nt-success']).toBe(vars['nt-down'])
    }
  })

  it('紧凑块重述整套字号、节能块关掉全部光晕（tokens.css 的同名块会被皮肤默认块盖掉）', () => {
    const compact = new Set(names(skinCss, SEL.compact))
    for (const key of ['hero', 'num-lg', 'title', 'panel', 'body', 'caption', 'micro']) expect(compact.has(`--nt-fs-${key}`)).toBe(true)
    const eco = body(skinCss, SEL.eco)
    for (const key of ['glow-accent', 'glow-ai', 'glow-danger', 'glow-warn']) expect(eco).toMatch(new RegExp(`--nt-${key}:\\s*0 0 0 0`))
    expect(eco).toMatch(/--nt-overlay-filter:\s*none/)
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

describe('曜石皮肤：对比度（全部硬卡 AA 4.5，含选中层）', () => {
  const BGS = ['bg-0', 'bg-1', 'bg-2', 'bg-3']
  for (const [name, vars] of THEMES) {
    it(`${name}：文字四级与语义色在四层底上均 ≥ 4.5`, () => {
      for (const fg of ['text-0', 'text-1', 'text-2', 'text-3', 'accent', 'up', 'down', 'warn', 'danger', 'success', 'info', 'ai']) {
        for (const bg of BGS) {
          expect(wcagContrast(v(vars, fg), v(vars, bg)), `${name} ${fg}@${bg}`).toBeGreaterThanOrEqual(WCAG_AA_NORMAL)
        }
      }
    })

    it(`${name}：实色主操作上的文字 ≥ 4.5`, () => {
      expect(wcagContrast(v(vars, 'on-accent'), v(vars, 'accent'))).toBeGreaterThanOrEqual(WCAG_AA_NORMAL)
      expect(wcagContrast(v(vars, 'on-danger'), v(vars, 'danger'))).toBeGreaterThanOrEqual(WCAG_AA_NORMAL)
    })

    it(`${name}：涨跌感知亮度比 ≤ 1.15（谁也不比谁更抢眼）`, () => {
      const [a, b] = [relativeLuminance(v(vars, 'up')), relativeLuminance(v(vars, 'down'))]
      expect(Math.max(a, b) / Math.min(a, b)).toBeLessThanOrEqual(1.15)
    })
  }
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

  it('默认档风险色与涨红分开（Aether 两者贴色，二色觉最小距离不到 0.01；曜石钉 ≥ 0.05）', () => {
    for (const vars of [dark, light]) {
      expect(minDichromacyDistance(v(vars, 'up'), v(vars, 'danger'))).toBeGreaterThanOrEqual(0.05)
      expect(oklabDistance(v(vars, 'up'), v(vars, 'danger'))).toBeGreaterThanOrEqual(0.1)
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
    expect(v(light, 'bg-0')).not.toBe(v(light, 'bg-1'))
    expect(v(light, 'bg-0')).not.toBe(v(light, 'data-bg'))
    expect(body(skinCss, ':root')).toMatch(/--nt-border:\s*var\(--nt-border-1\)/)
  })

  it('提供曜石定制滑块 .nt-slider（4px 轨道、--nt-accent 填充、12px 滑块头、焦点环）', () => {
    expect(body(skinCss, ':root')).toMatch(/--nt-slider-track-h:\s*4px/)
    expect(body(skinCss, ':root')).toMatch(/--nt-slider-thumb-size:\s*12px/)
    expect(utilitySection).toContain('.nt-slider')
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
