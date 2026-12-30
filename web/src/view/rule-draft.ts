import { RULE_FIELDS, type RuleDef, type RuleExpr } from './rule-text'

// 与 backend/pkg/rules/decl/decl.go 的 v1 表达式保持一致，试扫端仍做最终校验。
const fields = new Set([...Object.keys(RULE_FIELDS), ...`
  promo_12 promo_23 promo_high prev_tier_red_rate prev_tier_avg_ret ladder_has_gap
  sector_limit_count is_sector_leader first_seal_minute prev_open_count seal_to_float_mv
  chip_resistance_dist lhb_quant_ratio lhb_lasa_ratio reg_next_up_headroom auction_withdraw_ratio
  auction_to_prev_amt auction_unmatched_buy_mv gap_surprise ofi_z vpin_pct sector_crowding_pct
  novelty_score lockup_ratio leader_broken prev_one_word vwap kronos_up_prob kronos_vol_amp
  chan_bi_dir chan_pivot_pos chan_beichi_score chan_buy_point wave_stage wave_ret_ratio
`.trim().split(/\s+/)])
const validName = (name: unknown): name is string => typeof name === 'string' && /^[a-z][a-z0-9_]{1,31}$/.test(name)
function knownKeys(obj: unknown, keys: string) {
  return !!obj && typeof obj === 'object' && !Array.isArray(obj) && Object.keys(obj).every(k => keys.split(' ').includes(k))
}

type Draft = RuleDef & {
  params?: Array<{ name: string; min?: number; max?: number; default?: number }>
  entry?: { price?: RuleExpr }
}

export function parseRuleDraft(code: string): RuleDef | null {
  if (!code || new TextEncoder().encode(code).length > 256 * 1024) return null
  try {
    const rule = JSON.parse(code) as Draft
    if (!knownKeys(rule, 'version name title hold_days params filter score entry') || rule.version !== 1 ||
      !validName(rule.name) || typeof (rule.title ?? '') !== 'string' || !Number.isInteger(rule.hold_days) ||
      rule.hold_days! < 1 || rule.hold_days! > 15) return null
    const params = new Set<string>()
    if (rule.params !== undefined && (!Array.isArray(rule.params) || rule.params.length > 32)) return null
    for (const param of rule.params ?? []) {
      if (!knownKeys(param, 'name min max default') || !validName(param.name) || params.has(param.name)) return null
      const { min = 0, max = 0, default: value = 0 } = param
      if (![min, max, value].every(Number.isFinite) || min > value || max < value) return null
      params.add(param.name)
    }
    let nodes = 0
    function valid(expr: RuleExpr | undefined, bool: boolean, depth = 0): boolean {
      if (!expr || ++nodes > 512 || depth > 24 || !knownKeys(expr, 'op args name num bool')) return false
      const { op, args = [] } = expr
      if (!Array.isArray(args) || typeof op !== 'string') return false
      const children = (n: number, logical = false) =>
        args.length === n && args.every(a => valid(a, logical, depth + 1))
      if (bool) {
        if (op === 'bool') return !args.length && typeof expr.bool === 'boolean'
        if (op === 'and' || op === 'or') return args.length >= 2 && children(args.length, true)
        if (op === 'not') return children(1, true)
        return ['gt', 'gte', 'lt', 'lte', 'eq', 'neq'].includes(op) && children(2)
      }
      if (op === 'field' || op === 'param') return !args.length && (op === 'field' ? fields : params).has(expr.name ?? '')
      if (op === 'num') return !args.length && Number.isFinite(expr.num)
      if (op === 'abs') return children(1)
      if (op === 'clamp') return children(3)
      if (['add', 'sub', 'mul', 'div', 'min', 'max'].includes(op)) return children(2)
      if (['ma_close', 'ma_amount', 'high_n', 'low_n', 'ema_close', 'rsi_n', 'atr_n', 'limit_up_count_n'].includes(op)) {
        const n = args[0]?.num ?? 0
        return children(1) && args[0]?.op === 'num' && Number.isInteger(n) && n >= 1 && n <= 250
      }
      return false
    }
    if (!valid(rule.filter, true)) return null
    if (rule.score !== undefined) {
      if (!knownKeys(rule.score, 'base adds') || !Number.isFinite(rule.score.base ?? 0)) return null
      const adds = rule.score.adds ?? []
      if (!Array.isArray(adds) || adds.length > 16) return null
      for (const add of adds) {
        if (!knownKeys(add, 'when num cap') || (add.when != null && !valid(add.when, true)) ||
          !valid(add.num, false) || !Number.isFinite(add.cap ?? 0) || (add.cap ?? 0) < 0) return null
      }
    }
    if (rule.entry !== undefined && (!knownKeys(rule.entry, 'price') ||
      (rule.entry.price != null && !valid(rule.entry.price, false)))) return null
    return rule
  } catch {
    return null
  }
}
