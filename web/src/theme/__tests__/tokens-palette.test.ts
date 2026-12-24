import { describe, expect, it, afterEach } from 'vitest'
import { effectScope } from 'vue'
import { PALETTE, useChartPalette } from '../tokens'

describe('tokens.ts 调色板桥接（含增量语义与 FDC3 通道令牌）', () => {
  afterEach(() => {
    const root = document.documentElement
    for (const token of [
      '--nt-chart-grid', '--nt-border-0', '--nt-border-1',
      '--nt-on-up', '--nt-on-down', '--nt-on-warn',
      '--nt-on-danger', '--nt-on-success', '--nt-on-accent',
      '--nt-link-1', '--nt-link-2', '--nt-link-3', '--nt-link-4',
      '--nt-up', '--nt-accent', '--nt-down', '--nt-ai',
    ]) {
      root.style.removeProperty(token)
    }
  })

  it('读取 --nt-chart-grid、--nt-border-0、--nt-on-up/down/warn 与 --nt-link-1..4', () => {
    const root = document.documentElement
    root.style.setProperty('--nt-chart-grid', 'var(--test-grid)')
    root.style.setProperty('--nt-border-0', 'var(--test-border0)')
    root.style.setProperty('--nt-on-up', 'var(--test-on-up)')
    root.style.setProperty('--nt-on-down', 'var(--test-on-down)')
    root.style.setProperty('--nt-on-warn', 'var(--test-on-warn)')
    root.style.setProperty('--nt-link-1', 'var(--test-l1)')
    root.style.setProperty('--nt-link-2', 'var(--test-l2)')
    root.style.setProperty('--nt-link-3', 'var(--test-l3)')
    root.style.setProperty('--nt-link-4', 'var(--test-l4)')

    const scope = effectScope()
    const palette = scope.run(() => useChartPalette())!
    expect(palette.value.chartGrid).toBe('var(--test-grid)')
    expect(palette.value.border0).toBe('var(--test-border0)')
    expect(palette.value.onUp).toBe('var(--test-on-up)')
    expect(palette.value.onDown).toBe('var(--test-on-down)')
    expect(palette.value.onWarn).toBe('var(--test-on-warn)')
    expect(palette.value.link1).toBe('var(--test-l1)')
    expect(palette.value.link2).toBe('var(--test-l2)')
    expect(palette.value.link3).toBe('var(--test-l3)')
    expect(palette.value.link4).toBe('var(--test-l4)')

    expect(PALETTE.chartGrid).toBe('var(--test-grid)')
    expect(PALETTE.border0).toBe('var(--test-border0)')
    expect(PALETTE.onUp).toBe('var(--test-on-up)')
    expect(PALETTE.onDown).toBe('var(--test-on-down)')
    expect(PALETTE.onWarn).toBe('var(--test-on-warn)')
    expect(PALETTE.link1).toBe('var(--test-l1)')
    expect(PALETTE.link2).toBe('var(--test-l2)')
    expect(PALETTE.link3).toBe('var(--test-l3)')
    expect(PALETTE.link4).toBe('var(--test-l4)')
    scope.stop()
  })

  it('皮肤增量令牌未加载时按语义链干净回退，缺失时返回中性默认值', () => {
    const root = document.documentElement
    root.style.setProperty('--nt-border-1', 'var(--aether-b1)')
    root.style.setProperty('--nt-on-danger', 'var(--aether-on-danger)')
    root.style.setProperty('--nt-on-success', 'var(--aether-on-success)')
    root.style.setProperty('--nt-on-accent', 'var(--aether-on-accent)')
    root.style.setProperty('--nt-up', 'var(--aether-up)')
    root.style.setProperty('--nt-accent', 'var(--aether-accent)')
    root.style.setProperty('--nt-down', 'var(--aether-down)')
    root.style.setProperty('--nt-ai', 'var(--aether-ai)')

    const scope = effectScope()
    const palette = scope.run(() => useChartPalette())!
    expect(palette.value.border0).toBe('var(--aether-b1)')
    expect(palette.value.chartGrid).toBe('var(--aether-b1)')
    expect(palette.value.onUp).toBe('var(--aether-on-danger)')
    expect(palette.value.onDown).toBe('var(--aether-on-success)')
    expect(palette.value.onWarn).toBe('var(--aether-on-accent)')
    expect(palette.value.link1).toBe('var(--aether-up)')
    expect(palette.value.link2).toBe('var(--aether-accent)')
    expect(palette.value.link3).toBe('var(--aether-down)')
    expect(palette.value.link4).toBe('var(--aether-ai)')
    scope.stop()

    root.style.removeProperty('--nt-border-1')
    root.style.removeProperty('--nt-on-danger')
    expect(PALETTE.chartGrid).toBe('transparent')
    expect(PALETTE.border0).toBe('transparent')
    expect(PALETTE.onUp).toBe('currentColor')
  })
})
