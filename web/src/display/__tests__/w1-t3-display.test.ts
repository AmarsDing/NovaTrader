/**
 * W1-T3 Display 基件精修与解耦测试：
 * - NtPriceRuler：买/卖方向数学一致性 + 倒挂止损不编造正 R + 边缘错位；
 * - NtRiskBudget：ratio=0 严格 0% 宽度（不画 2% 假绿条）；
 * - NtTrustBar：缺失值抑制悬空单位；
 * - NtLadderTiers：openCount 展示 + 炸板空心琥珀「炸」徽标；
 * - NtStatCard：hairline 三段解剖；
 * - NtSchemaForm：cards 双列铺满（非 wide 字段不独占整行）+ NtHint + 不可翻明文 NtSecretText；
 * - NtDebateSplitBar：CRO 否决覆盖 + disagreementScore；
 * - NtIndexStrip / NtSignalTimeline / F10HoverCard：零 API 直连，纯 props / shell-bridge 驱动。
 */
import { mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import NtPriceRuler from '../NtPriceRuler.vue'
import NtRiskBudget from '../NtRiskBudget.vue'
import NtTrustBar from '../NtTrustBar.vue'
import NtLadderTiers from '../NtLadderTiers.vue'
import NtStatCard from '../NtStatCard.vue'
import NtSchemaForm from '../NtSchemaForm.vue'
import NtDebateSplitBar from '../NtDebateSplitBar.vue'
import NtIndexStrip from '../NtIndexStrip.vue'
import NtSignalTimeline from '../NtSignalTimeline.vue'
import F10HoverCard from '../F10HoverCard.vue'
import NtHint from '@/ui/NtHint.vue'
import NtSecretText from '@/ui/NtSecretText.vue'
import { registerShellBridge, resetShellBridge } from '@/ui/shell-bridge'

afterEach(() => {
  resetShellBridge()
  document.body.innerHTML = ''
})

describe('NtPriceRuler 方向数学与标签防重叠', () => {
  it('卖方（sell）方向正确计算风险距与收益距，买方倒挂止损不编造正盈亏比', () => {
    const sell = mount(NtPriceRuler, {
      props: {
        entryLow: 99,
        entryHigh: 101,
        entry: 100,
        currentPrice: 100,
        stop: 105,
        take: 85,
        atr: 2,
        side: 'sell',
      },
    })
    expect(sell.text()).toContain('3.00R')
    expect(sell.text()).toContain('+5.0%')

    // 买方止损高于现价（倒挂）：拒绝给出正 R
    const inverted = mount(NtPriceRuler, {
      props: {
        entryLow: 99,
        entryHigh: 101,
        entry: 100,
        currentPrice: 100,
        stop: 105,
        take: 115,
        atr: 2,
        side: 'buy',
      },
    })
    expect(inverted.text()).toContain('盈亏比 —')
  })
})

describe('NtRiskBudget 0% 宽度底线', () => {
  it('ratio=0 严格 0% 宽度，不画 2% 假条；正小数保底 2%', () => {
    const w = mount(NtRiskBudget, {
      props: {
        rows: [
          { key: 'a', name: '单股', usedText: '0%', limitText: '20%', leftText: '剩 20%', ratio: 0, tone: 'ok', note: '' },
          { key: 'b', name: '总仓', usedText: '1%', limitText: '100%', leftText: '剩 99%', ratio: 0.01, tone: 'ok', note: '' },
        ],
      },
    })
    const bars = w.findAll('.budget__bar > i')
    expect(bars[0].attributes('style')).toContain('width: 0%')
    expect(bars[1].attributes('style')).toContain('width: 2%')
  })
})

describe('NtTrustBar 缺位单位抑制', () => {
  it('有值槽显单位，缺失槽不悬空渲染单位', () => {
    const w = mount(NtTrustBar, {
      props: {
        bar: {
          barsTotal: null,
          tradingDays: 60,
          tradeCount: 0,
          windowStart: '',
          windowEnd: '',
          costModel: '',
          feeBps: null,
          slippageBps: 5,
          blindVerified: false,
          pboVerified: false,
          datasetManifestId: '',
          datasetHash: '',
        },
      },
    })
    expect(w.find('[data-slot="barsTotal"] .nt-trust__unit').exists()).toBe(false)
    expect(w.find('[data-slot="tradingDays"] .nt-trust__unit').text()).toBe('天')
    expect(w.find('[data-slot="feeBps"] .nt-trust__unit').exists()).toBe(false)
    expect(w.find('[data-slot="slippageBps"] .nt-trust__unit').text()).toBe('bps')
  })
})

describe('NtLadderTiers openCount 与空心琥珀炸板标', () => {
  it('渲染开板次数与空心琥珀「炸」徽标', () => {
    const w = mount(NtLadderTiers, {
      props: {
        tiers: [
          {
            height: 3,
            stocks: [
              { symbol: '600519.SH', name: '贵州茅台', sealAmount: 1.2e8, openCount: 2, status: 'BROKEN', firstSealAt: '2026-12-24T09:35:00+08:00' },
            ],
          },
        ],
      },
    })
    expect(w.find('.nt-ladder__broken-badge').text()).toBe('炸')
    expect(w.find('.nt-ladder__open-cnt').text()).toBe('开2')
  })
})

describe('NtStatCard 与 NtSchemaForm 精修', () => {
  it('NtStatCard hairline 变体渲染三段解剖与 NtHint', () => {
    const w = mount(NtStatCard, {
      props: { label: '夏普比率', value: '2.14', sub: '年化 252 日', hint: '扣费净值计算', variant: 'hairline', tone: 'success' },
    })
    expect(w.classes()).toContain('nt-stat--hairline')
    expect(w.findComponent(NtHint).props('text')).toBe('扣费净值计算')
    expect(w.find('.nt-stat__v').classes()).toContain('success')
  })

  it('NtSchemaForm cards 布局下普通字段不独占整行，密文槽不可翻明文', () => {
    const w = mount(NtSchemaForm, {
      props: {
        layout: 'cards',
        rows: [
          { id: 'a', field: { key: 'a', label: '参数A', kind: 'number', section: 'S', hint: '说明A' }, value: '10' },
          { id: 'b', field: { key: 'b', label: '参数B', kind: 'text', section: 'S' }, value: 'x' },
          { id: 'c', field: { key: 'c', label: '密钥', kind: 'secret', section: 'S', hint: '说明C' }, value: '', secretState: 'set', secretTail: '9z8y' },
        ],
      },
    })
    const fieldEls = w.findAll('.nt-schema-form__field')
    expect(fieldEls[0].classes()).not.toContain('wide')
    expect(fieldEls[1].classes()).not.toContain('wide')
    expect(fieldEls[2].classes()).toContain('wide')
    expect(w.findComponent(NtSecretText).props('revealable')).toBe(false)
    expect(w.findAllComponents(NtHint)).toHaveLength(2)
  })
})

describe('NtDebateSplitBar CRO 否决与分歧度', () => {
  it('croVeto 触发否决横幅并弱化评分条，同时展示分歧度', () => {
    const w = mount(NtDebateSplitBar, {
      props: {
        votes: [{ key: 'technical', label: '技术面', score: 85, against: false, comment: '突破' }],
        objections: [],
        degraded: false,
        croVeto: true,
        croVetoReason: '触发 R18 行业集中度硬拦截',
        disagreementScore: 0.45,
      },
    })
    expect(w.find('.debate-status.danger').text()).toContain('CRO 一票否决')
    expect(w.find('.debate-veto-banner').text()).toContain('触发 R18 行业集中度硬拦截')
    expect(w.find('.debate-disagree').text()).toBe('分歧 45%')
    expect(w.find('.debate-disagree').classes()).toContain('is-high')
    expect(w.find('.split-row').classes()).toContain('is-dimmed')
  })
})

describe('NtIndexStrip / NtSignalTimeline / F10HoverCard 零 API 直连解耦', () => {
  it('NtIndexStrip 通过 shell-bridge.fetchIndexSnapshot 拉取指数快照', async () => {
    registerShellBridge({
      fetchIndexSnapshot: async () => ({
        asOf: '2026-12-24 10:00:00',
        indices: [{ code: '000001.SH', name: '上证指数', last: 3400.5, pctChg: 0.85, found: true, stale: false, source: 'rt' }],
      }),
    })
    const w = mount(NtIndexStrip, { props: { refreshMs: 0 } })
    await vi.waitFor(() => expect(w.text()).toContain('3400.50'))
    expect(w.text()).toContain('+0.85%')
  })

  it('NtSignalTimeline 展开时经 shell-bridge.fetchSignalEvents 拉取事件流', async () => {
    registerShellBridge({
      fetchSignalEvents: async () => [
        { fromStatus: 'PENDING', toStatus: 'APPROVED', at: '2026-12-24T09:31:00+08:00', actor: 'risk', reason: '通过' },
      ],
    })
    const w = mount(NtSignalTimeline, {
      props: { signalId: 'sig-1', time: '2026-12-24T09:30:00+08:00', closedAt: '', status: 'APPROVED' },
    })
    await w.find('.tl-toggle').trigger('click')
    await vi.waitFor(() => expect(w.text()).toContain('PENDING → APPROVED'))
  })

  it('F10HoverCard 经 shell-bridge 解析基本面与公告，点击无外链公告走 openPanel', async () => {
    const openPanel = vi.fn()
    registerShellBridge({
      resolveSymbol: () => ({
        code: '600519.SH',
        name: '贵州茅台',
        hasName: true,
        industry: '白酒',
        circMv: 2.1e12,
        peTtm: 24.5,
        pb: 8.2,
      }),
      fetchSymbolHoverContext: async () => ({
        announcements: [{ id: 'a1', title: '年度分红预案公告', time: '2026-12-24T08:30:00+08:00', kind: 'announcement', source: '巨潮' }],
      }),
      openPanel,
    })

    const w = mount(F10HoverCard, {
      props: { code: '600519.SH', rect: { x: 100, y: 100, width: 80, height: 20 } },
      attachTo: document.body,
    })
    await nextTick()
    await vi.waitFor(() => expect(document.body.textContent).toContain('年度分红预案公告'))
    expect(document.body.textContent).toContain('白酒')
    expect(document.body.textContent).toContain('24.5')

    document.querySelector<HTMLButtonElement>('.f10-hover__row')!.click()
    await nextTick()
    expect(openPanel).toHaveBeenCalledWith('intel', { symbol: '600519.SH', highlight: 'a1' })
    expect(w.emitted('close')).toHaveLength(1)
    w.unmount()
  })
})
