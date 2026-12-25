// @vitest-environment node
/**
 * 可读性守护（面向大众的底线，与 contrast-audit / skin-obsidian 的令牌对比度门禁互补）：
 * 1. 任何文字不小于 11px：CSS、SVG 属性、ECharts fontSize、canvas ctx.font 四种写法都扫；
 * 2. 盘口、表格这类读数不许靠整行降透明度表达状态。令牌达标不等于上屏达标：
 *    涨红在数据面上是 6:1，压到 0.42 透明只剩 2:1。
 */
import { readdirSync, readFileSync, statSync } from 'node:fs'
import { dirname, extname, join, relative, sep } from 'node:path'
import { fileURLToPath } from 'node:url'
import { describe, expect, it } from 'vitest'

const SRC = join(dirname(fileURLToPath(import.meta.url)), '../..')
const MIN_PX = 11
const SKIP_DIR = new Set(['__tests__', 'dev'])
const SKIP_FILE = new Set(['theme/dockview-core.css'])

function* walk(dir: string): Generator<string> {
  for (const name of readdirSync(dir)) {
    const full = join(dir, name)
    if (statSync(full).isDirectory()) {
      if (!SKIP_DIR.has(name)) yield* walk(full)
    } else if (['.vue', '.ts', '.css'].includes(extname(name)) && !name.endsWith('.test.ts')) yield full
  }
}
const files = [...walk(SRC)].map((full) => ({
  rel: relative(SRC, full).split(sep).join('/'),
  text: readFileSync(full, 'utf8'),
}))

/** 四种写法各取出 px 数值。 */
const PATTERNS: RegExp[] = [
  /font-size:\s*(\d+(?:\.\d+)?)px/g,
  /font-size="(\d+(?:\.\d+)?)(?:px)?"/g,
  /fontSize:\s*(\d+(?:\.\d+)?)/g,
  /\.font\s*=\s*[`'"][^`'"\n]*?(\d+(?:\.\d+)?)px/g,
]

describe('可读性守护', () => {
  it('全站没有小于 11px 的文字（含图表与画布）', () => {
    const bad: string[] = []
    for (const { rel, text } of files) {
      if (SKIP_FILE.has(rel)) continue
      for (const re of PATTERNS) {
        for (const m of text.matchAll(re)) {
          if (Number(m[1]) < MIN_PX) bad.push(`${rel}:${text.slice(0, m.index).split('\n').length} ${m[0]}`)
        }
      }
    }
    expect(bad).toEqual([])
  })

  it('盘口档位不用透明度压文字', () => {
    const depth = files.find((f) => f.rel === 'viz/NtDepthBoard.vue')!.text
    for (const m of depth.matchAll(/([^{}]*(?:__price|__slot|__row--(?:syn|out-cage)|__side-tag)[^{}]*)\{([^}]*)\}/g)) {
      if (/__bar\b/.test(m[1])) continue
      expect(m[2], m[1].trim()).not.toMatch(/(?<![-\w])opacity:\s*0?\.\d/)
    }
  })
})
