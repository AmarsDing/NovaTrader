/** 影响结论的文字口径：所有组件共用，保证同一个数在不同地方说法一致。 */
import type {
  CalibrationGroup,
  EvidenceGrade,
  ImpactAssessment,
  ImpactCell,
  ImpactChain,
  ImpactDecision,
  ImpactEstimate,
} from '@/api/impact'
import type { BadgeTone } from '@/ui/NtBadge.vue'

/** 证据不足时的统一说法。 */
export const NO_EVIDENCE = '只有经验判断，没有历史数据支持幅度'

/** 带符号的 bp。负号用数学负号，和加号等宽。 */
export function fmtBp(v: number | null | undefined): string | null {
  if (v == null || !Number.isFinite(v)) return null
  const n = Math.round(v)
  if (n === 0) return '0 bp'
  return `${n > 0 ? '+' : '−'}${Math.abs(n)} bp`
}

/** bp 换算成涨跌幅，给不熟悉 bp 的人看。 */
export function bpAsPct(v: number | null | undefined): string | null {
  if (v == null || !Number.isFinite(v)) return null
  const p = Math.abs(v / 100)
  if (p < 0.005) return '0.00%'
  return `${v > 0 ? '+' : '−'}${p.toFixed(2)}%`
}

export function fmtRange(lo: number | null | undefined, hi: number | null | undefined): string | null {
  const a = fmtBp(lo)
  const b = fmtBp(hi)
  if (a === null || b === null) return null
  return `${a.replace(' bp', '')} ~ ${b}`
}

export function pct(v: number | null | undefined, digits = 0): string {
  return v == null || !Number.isFinite(v) ? '—' : `${(v * 100).toFixed(digits)}%`
}

export function dirClass(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v) || v === 0) return ''
  return v > 0 ? 'is-up' : 'is-down'
}

/** 颜色之外必须有文字：利好 / 利空 / 不明。 */
export function dirWord(d: number | null | undefined): string {
  return d == null || d === 0 ? '方向不明' : d > 0 ? '偏利好' : '偏利空'
}

export function dirMark(d: number | null | undefined): string {
  return d == null || d === 0 ? '–' : d > 0 ? '▲' : '▼'
}

export function cellWord(cell: ImpactCell): string {
  if (cell.kind !== 'state') return dirWord(cell.direction)
  return cell.direction == null || cell.direction === 0 ? '正常范围' : cell.direction > 0 ? '偏热' : '偏冷'
}

export function driverText(value: number | null, unit: string): string {
  if (value === null) return '—'
  switch (unit) {
    case 'pct':
      return `${value.toFixed(2)}%`
    case 'yi':
      return `${value.toLocaleString('zh-CN', { maximumFractionDigits: 1 })} 亿`
    case 'count':
      return `${Math.round(value)} 家`
    case 'bp':
      return fmtBp(value) ?? '—'
    default:
      return String(value)
  }
}

/** 有没有拿得出手的幅度。D 级一律不显示幅度，哪怕接口误带了数字。 */
export function hasMagnitude(est: ImpactEstimate | null | undefined, grade?: EvidenceGrade): est is ImpactEstimate {
  return est != null && grade !== 'D'
}

export function gradeTone(g: EvidenceGrade): BadgeTone {
  return g === 'A' ? 'success' : g === 'B' ? 'info' : g === 'C' ? 'warn' : 'neutral'
}

export function actionTone(d: ImpactDecision | null | undefined): BadgeTone {
  switch (d?.action) {
    case 'reduce':
      return 'danger'
    case 'block_open':
      return 'warn'
    case 'boost':
      return 'accent'
    default:
      return 'neutral'
  }
}

/** 界面上的动作名。只有提示与建议，没有任何一项会自动下单。 */
export function actionText(d: ImpactDecision | null | undefined): string {
  switch (d?.action) {
    case 'reduce':
      return '建议减仓'
    case 'block_open':
      return '建议先别买'
    case 'boost':
      return '可小幅加分'
    default:
      return '只提示'
  }
}

export interface PlainAnswer {
  key: string
  question: string
  answer: string
  detail?: string
}

function days(n: number | null): string {
  return n === null ? '若干个交易日' : `${n % 1 === 0 ? n : n.toFixed(1)} 个交易日`
}

function durationAnswer(a: ImpactAssessment): PlainAnswer {
  let answer: string
  if (a.halfLifeSource === 'uncertain' || a.halfLifeDays === null) {
    answer = '持续时间不确定'
  } else {
    answer = `大约 ${days(a.halfLifeDays)}影响减半，主要看未来 ${days(a.horizonDays)}`
  }
  const lo = a.halfLifeLo
  const hi = a.halfLifeHi
  const detail =
    a.halfLifeSource === 'prior'
      ? '半衰期是专家假设，还没有用历史走势拟合出来。'
      : lo !== null && hi !== null
        ? `用历史走势拟合，范围 ${lo.toFixed(1)}–${hi.toFixed(1)} 个交易日。`
        : undefined
  return { key: 'howlong', question: '影响多久', answer, detail }
}

function whoAnswer(chain: ImpactChain, a: ImpactAssessment): PlainAnswer {
  const stocks = chain.stocks.map((s) => s.name)
  const sectors = chain.sectors.slice(0, 4).map((s) => `${s.name}${dirMark(s.direction)}`)
  const parts = [
    stocks.length ? `个股：${stocks.slice(0, 4).join('、')}` : '',
    sectors.length ? `行业：${sectors.join('、')}` : '',
    a.scope === 'market' || a.scope === 'global' ? '大盘：沪深 300' : '',
  ].filter(Boolean)
  const held = [...chain.stocks, ...chain.sectors.flatMap((s) => s.stocks)].filter((s) => s.role === 'holding')
  const names = [...new Set(held.map((s) => s.name))]
  return {
    key: 'who',
    question: '影响谁',
    answer: parts.join('；') || '没有识别出具体标的',
    detail: names.length ? `你持有其中的 ${names.join('、')}。` : undefined,
  }
}

function sizeAnswer(a: ImpactAssessment, chain: ImpactChain): PlainAnswer {
  if (hasMagnitude(a.remaining, a.grade)) {
    const r = a.remaining
    const range = fmtRange(r.predLo80, r.predHi80)
    const total = a.magnitudeBp !== null ? `同类事件从公布前算起平均 ${fmtBp(a.magnitudeBp)}；` : ''
    const done = a.realizedShare !== null ? `已经走掉约 ${pct(a.realizedShare)}。` : ''
    return {
      key: 'size',
      question: '影响多大',
      answer: `预计还剩 ${fmtBp(r.meanBp)}（约 ${bpAsPct(r.meanBp)}）`,
      detail: `${total}${range ? `单次实际走势十次里有八次落在 ${range}。` : ''}${done}`,
    }
  }
  const measured = chain.sectors.filter((s) => s.remaining !== null)
  if (measured.length) {
    return {
      key: 'size',
      question: '影响多大',
      answer: `对整个市场没有单一幅度；${measured.map((s) => `${s.name} ${fmtBp(s.remaining!.meanBp)}`).join('、')}`,
      detail: '行业幅度是相对沪深 300 的超额收益，其余行业没有历史样本。',
    }
  }
  return { key: 'size', question: '影响多大', answer: NO_EVIDENCE, detail: '样本够了之后这里会自动换成实测幅度和区间。' }
}

function evidenceAnswer(a: ImpactAssessment): PlainAnswer {
  if (a.grade === 'D') {
    return {
      key: 'evidence',
      question: '证据多强',
      answer: `很弱：${NO_EVIDENCE}`,
      detail: [a.literature && `外部研究（只供参考，不参与计算）：${a.literature}。`, a.missing.length && `缺：${a.missing.join('、')}。`].filter(Boolean).join(' ') || undefined,
    }
  }
  const word = { A: '较强', B: '一般', C: '偏弱' }[a.grade]
  const bits = [
    a.nEvents !== null && a.nDates !== null ? `${a.nEvents} 起同类事件，分布在 ${a.nDates} 个不同日期` : '',
    a.upRatio !== null && a.nEvents ? `其中 ${pct(a.upRatio)} 走向与预期一致` : '',
    a.borrowed ? '本类样本不够，借用了上级类别的平均' : '',
  ].filter(Boolean)
  return {
    key: 'evidence',
    question: '证据多强',
    answer: `${word}（${a.gradeLabel}）`,
    detail: `${bits.join('；')}${bits.length ? '。' : ''}${a.missing.length ? `缺：${a.missing.join('、')}。` : ''}` || undefined,
  }
}

function wrongAnswer(a: ImpactAssessment): PlainAnswer {
  const base = { key: 'wrong', question: '怎样算看错' }
  if (a.direction === null) {
    return { ...base, answer: '没有给出方向，所以没有对错可言', detail: '只当作信息看。' }
  }
  const span = days(a.horizonDays)
  if (hasMagnitude(a.remaining, a.grade)) {
    const range = fmtRange(a.remaining.predLo80, a.remaining.predHi80)
    if (range) {
      return {
        ...base,
        answer: `${span}后，累计超额收益落在 ${range} 之外，就算看错`,
        detail: '按设计十次里会错两次；到期自动对账，成绩计入「预测成绩单」。',
      }
    }
  }
  return {
    ...base,
    answer: `${span}后相对沪深 300 ${a.direction > 0 ? '跑输' : '跑赢'}，就与这个经验判断相反`,
    detail: '没有幅度，不进入成绩单。消息被官方否认或撤回时立即作废。',
  }
}

/** 用普通话回答八个问题。 */
export function plainAnswers(chain: ImpactChain): PlainAnswer[] {
  const a = chain.assessment
  if (!a) return []
  const d = a.decision
  return [
    whoAnswer(chain, a),
    { key: 'kind', question: '影响哪类', answer: `${a.typeName || '未归类消息'} · ${a.scopeLabel || '范围不明'}`, detail: a.affects ? `通常受影响：${a.affects}。` : undefined },
    { key: 'why', question: '为什么', answer: a.mechanism || '机制未知', detail: a.directionSource === 'measured' ? '方向有历史数据支持。' : a.direction === null ? '没有判断出方向。' : '方向来自消息字面，尚未被历史数据证实。' },
    sizeAnswer(a, chain),
    durationAnswer(a),
    evidenceAnswer(a),
    {
      key: 'do',
      question: '建议做什么',
      answer: actionText(d),
      detail: [d?.reasons.join('；'), d?.needConfirm ? '需要你自己确认' : '', '系统不会自动下单'].filter(Boolean).join('。') + '。',
    },
    wrongAnswer(a),
  ]
}

/** 成绩单的一句话结论。 */
export function calibrationVerdict(g: CalibrationGroup | null): { text: string; tone: BadgeTone } {
  if (!g || g.n === 0) return { text: '还没有成绩', tone: 'neutral' }
  if (!g.ready) return { text: '样本不足，暂不评价', tone: 'neutral' }
  if (g.demote) return { text: '不合格，已退回只提示', tone: 'danger' }
  if (g.passed) return { text: '合格', tone: 'success' }
  return { text: '目前合格，样本仍在积累', tone: 'info' }
}
