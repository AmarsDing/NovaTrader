/**
 * 持仓的监管风险汇总（业务深度方案 6.2 验收：持仓股有减持公告或接近异常波动标准时，告警按钮有计数）。
 * 输入是每只持仓的监管风险（N-06）和近 30 天的情报（按事件分类），输出要提醒的条目。
 */
import type { RegRisk } from '@/api/market'
import type { IntelItem } from '@/api/intel'

export const REG_EVENT_LABEL: Record<string, string> = {
  holding_decrease: '减持',
  unlock: '解禁',
  penalty: '处罚',
  delisting_risk: '退市风险',
  suspension: '停牌',
}

export interface HoldingRiskFlag {
  symbol: string
  /** 一条提醒一句话，严重的在前 */
  reasons: string[]
  /** danger：已达异常波动、风险警示、处罚或退市风险；warn：接近异常波动或有减持、解禁、停牌公告 */
  level: 'danger' | 'warn'
}

function signed(v: number | null | undefined): string {
  if (v == null) return '—'
  return `${v > 0 ? '+' : ''}${v.toFixed(1)}`
}

export function holdingRiskFlags(symbol: string, risk: RegRisk | null, notices: IntelItem[]): HoldingRiskFlag | null {
  const danger: string[] = []
  const warn: string[] = []
  if (risk) {
    if (risk.st) danger.push('风险警示（ST）')
    const bound = `±${risk.threshold ?? '—'}`
    if (risk.status === 'severe') danger.push(`严重异常波动（10 日偏离 ${signed(risk.dev10)}）`)
    else if (risk.status === 'abnormal') danger.push(`已达异常波动（3 日偏离 ${signed(risk.dev3)} / ${bound}）`)
    else if (risk.status === 'near') warn.push(`接近异常波动（3 日偏离 ${signed(risk.dev3)} / ${bound}）`)
    if (risk.nextUp != null && Number.isFinite(risk.nextUp)) {
      if (risk.nextUp < 4) danger.push(`距严重异动停牌余量 ${risk.nextUp.toFixed(1)}%（<4% 红线）`)
      else if (risk.nextUp < 8) warn.push(`距严重异动停牌余量 ${risk.nextUp.toFixed(1)}%`)
    }
  }
  const kinds = new Set(notices.map((n) => n.eventType || '').filter((k) => REG_EVENT_LABEL[k]))
  for (const k of kinds) {
    const label = REG_EVENT_LABEL[k]!
    if (k === 'delisting_risk' || k === 'penalty') danger.push(`近 30 天有${label}公告`)
    else warn.push(`近 30 天有${label}公告`)
  }
  if (!danger.length && !warn.length) return null
  return { symbol, reasons: [...danger, ...warn], level: danger.length ? 'danger' : 'warn' }
}
