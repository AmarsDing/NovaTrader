/**
 * G6 桌面包定义锁定：四桌结构完整性 + Shift+N 热键匹配 + 全表快照。
 * 桌变更必须显式更新快照进评审（防静默改键位/面板编排）。
 */
import { describe, expect, it } from 'vitest'
import { DEFAULT_LAYOUT, DESKS, deskByHotkey, getDesk, matchDeskHotkey, validateDesks } from '../desks'

function keyEvent(init: KeyboardEventInit): KeyboardEvent {
  return new KeyboardEvent('keydown', init)
}

describe('桌定义完整性', () => {
  it('validateDesks 自证无问题', () => {
    expect(validateDesks()).toEqual([])
  })

  it('四桌齐：盘前/竞价/打板/复盘，热键 1..4', () => {
    expect(DESKS.map((d) => [d.hotkey, d.id])).toEqual([
      [1, 'preopen'],
      [2, 'auction'],
      [3, 'trading'],
      [4, 'review'],
    ])
  })

  it('竞价桌移除硬编码 000001 并纳入盘中异动面板；复盘桌纳入情绪复盘面板', () => {
    const auction = getDesk('auction')
    const market = auction?.panels.find((p) => p.id === 'market')
    expect(market?.params).toBeUndefined()
    expect(auction?.panels.map((p) => p.id)).toContain('intraday-alerts')

    const review = getDesk('review')
    expect(review?.panels.map((p) => p.id)).toContain('emotion-review')

    expect(DESKS.map((d) => d.shortTitle)).toEqual(['盘前', '竞价', '盘中', '盘后'])
  })

  it('打板桌底条为下单条、右列挂行情侧栏（贸易动线落位；桌不开 popout）', () => {
    const trading = getDesk('trading')
    const ids = trading?.panels.map((p) => p.id)
    expect(ids).toContain('trade-bar')
    expect(ids).toContain('quote-sidebar')
    for (const desk of DESKS) {
      for (const p of desk.panels) {
        expect(['right', 'below', 'within', undefined]).toContain(p.direction)
      }
    }
  })

  it('DESKS 全表快照', () => {
    expect(DESKS).toMatchSnapshot()
  })

  it('FE-C6 默认屏瘦身锁定：恰为 决策台/行情/信号/下单条 四件且全可见（梯队/情报/侧栏/交易走 Ctrl+K 按需唤出）', () => {
    expect(DEFAULT_LAYOUT.map((s) => s.id)).toEqual(['overview', 'market', 'signals', 'trade-bar'])
    // 四件各有独立落位（无 within 页签互埋）——瘦身的目的就是一屏看全，藏回页签等于没瘦。
    expect(DEFAULT_LAYOUT.filter((s) => s.direction === 'within')).toEqual([])
  })
})

describe('matchDeskHotkey 热键判定', () => {
  it('Shift+Digit1..4 命中对应桌', () => {
    expect(matchDeskHotkey(keyEvent({ code: 'Digit1', shiftKey: true }))?.id).toBe('preopen')
    expect(matchDeskHotkey(keyEvent({ code: 'Digit2', shiftKey: true }))?.id).toBe('auction')
    expect(matchDeskHotkey(keyEvent({ code: 'Digit4', shiftKey: true }))?.id).toBe('review')
  })

  it('event.code 判定与键面字符无关（Shift+2 在部分布局产出 @）', () => {
    expect(matchDeskHotkey(keyEvent({ code: 'Digit2', key: '@', shiftKey: true }))?.id).toBe('auction')
  })

  it('未占用数字返回 null（Shift+5..9 留给后续桌/面板切换）', () => {
    expect(matchDeskHotkey(keyEvent({ code: 'Digit5', shiftKey: true }))).toBeNull()
    expect(matchDeskHotkey(keyEvent({ code: 'Digit9', shiftKey: true }))).toBeNull()
  })

  it('无 Shift / 带 Ctrl / 带 Alt 均不命中', () => {
    expect(matchDeskHotkey(keyEvent({ code: 'Digit1' }))).toBeNull()
    expect(matchDeskHotkey(keyEvent({ code: 'Digit1', shiftKey: true, ctrlKey: true }))).toBeNull()
    expect(matchDeskHotkey(keyEvent({ code: 'Digit1', shiftKey: true, altKey: true }))).toBeNull()
  })

  it('小键盘数字不命中（Numpad1 是不同工作键）', () => {
    expect(matchDeskHotkey(keyEvent({ code: 'Numpad1', shiftKey: true }))).toBeNull()
  })

  it('deskByHotkey / getDesk 反查', () => {
    expect(deskByHotkey(3)?.id).toBe('trading')
    expect(getDesk('nope')).toBeUndefined()
    expect(deskByHotkey(8)).toBeUndefined()
  })
})
