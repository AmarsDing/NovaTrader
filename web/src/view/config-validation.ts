import { coerceField, fieldId, type ConfigCategory, type ConfigField } from './config-catalog'

// 与 pkg/params/validate.go 和 pkg/risk/params.go 的字段范围一致。未知字段交给服务端判定。
const ranges = new Map<string, [number, number]>()
function range(prefix: string, fields: string, min: number, max = Infinity) {
  for (const key of fields.split(' ')) ranges.set(prefix + key, [min, max])
}
range('m06.', 'min_list_days rule_top_n ai_top_n max_daily_signals fb.no_limit_days', 0, 10000)
range('m06.', 'signal_ttl_minutes buy_cooldown_minutes sell_cooldown_minutes', 1, 10080)
range('m06.', 'atr_period pd.lookback fb.hold_days pd.hold_days', 1, 1000)
range('m06.', 'min_amount fb.big_amount', 0, 1e14)
range('m06.', 'rule_weight ai_weight select_score high_score stage_coef.ICE stage_coef.RECOVER stage_coef.WARM stage_coef.HOT stage_coef.FADE stop_atr take_atr entry_band_atr fb.amount_ratio pd.strong_gain pd.shrink_max', 0, 100)
range('m06.', 'factor_prior max_stop_pct sell_slip_pct position_per_stock normal_position_factor fb.gap_min fb.gap_max fb.strength_min pd.dd_min pd.dd_max pd.dd_ideal pd.ma_band pd.rebound_min pd.floor_pct', 0, 1)
range('risk.', 'max_single_pct max_total_pct max_sector_pct max_participation daily_loss_pct index_drop_pct burst_rate_max trail_start_pct trail_drawdown_pct reject_alert_rate', 0, 1)
range('risk.', 'min_list_days', 0, 250)
range('risk.', 'bad_news_sentiment', -1, 0)
range('risk.', 'max_daily_buys', 0, 1000)
range('risk.', 'min_turnover', 0, 1e12)
range('risk.', 'max_orders_per_sec', 1, 299)
range('risk.', 'max_orders_per_day', 1, 19999)
range('risk.', 'risk_level', 0, 3)
range('risk.', 'stop_pct', 0, 0.5)
range('risk.', 'index_plunge_5m', -0.2, 0)
range('risk.', 'time_stop_days', 1, 60)
range('risk.', 'time_stop_min_gain', -1, 1)
range('risk.', 'exit_slip_ticks', 0, 50)
range('risk.', 'market_down_sec account_max_age_sec', 5, 600)
range('risk.', 'quote_max_delay_ms', 100, 60000)
range('risk.', 'reject_alert_window_sec', 60, 3600)
range('risk.', 'reject_alert_min', 0, 10000)
range('risk.', 'reject_alert_cooldown_sec', 60, 86400)
range('market.sentiment.rules.', 'ice_max_up ice_min_down hot_min_up hot_min_height warm_min_up surge_pct', 0)
range('market.sentiment.rules.', 'surge_minutes', 1, 240)
range('market.sentiment.rules.', 'fade_min_broken_rate hot_max_broken_rate warm_max_broken_rate risk1_broken_rate', 0, 1)
range('market.sector.weights.', 'pct limit breadth overseas leader_min_amount', 0)
range('market.sector.weights.', 'min_members', 1, 10000)

function bounds(id: string): [number, number] | undefined {
  if (id.startsWith('app.agent.w.')) return [0, 10]
  if (id.startsWith('app.ds.')) {
    if (id.endsWith('.qps')) return [1, 50]
    if (id.endsWith('.quota')) return [0, 100000]
    if (id.endsWith('.timeout_sec')) return [1, 120]
  }
  return ranges.get(id)
}

function fieldError(field: ConfigField, id: string, raw: string): string {
  const text = raw.trim()
  if (!text && field.clearable) return ''
  if (field.kind === 'secret') return raw && !text ? '请填写内容或留空保留原值' : ''
  if (!text) return '请填写内容'
  if (field.kind === 'number' || field.kind === 'int') {
    let value: number
    try { value = Number(coerceField(field.kind, text)) }
    catch (err) { return (err as Error).message }
    const limits = bounds(id)
    if (limits && (value < limits[0] || value > limits[1])) {
      return Number.isFinite(limits[1]) ? `允许范围为 ${limits[0]}–${limits[1]}` : `不能小于 ${limits[0]}`
    }
  }
  if (field.kind === 'json') {
    try {
      const obj = JSON.parse(text)
      if (!obj || typeof obj !== 'object' || Array.isArray(obj)) return '请填写 JSON 对象'
      if (id.startsWith('risk.') && Object.values(obj).some(v => typeof v !== 'number' || v < 0 || v > 1)) return '系数应在 0–1 之间'
    } catch { return 'JSON 格式不对' }
  }
  if (/\.(url|endpoint|pyworker)$/.test(id)) {
    try {
      const url = new URL(text)
      if (/^https?:\/\/[^/\s]/i.test(text) && !/[\s\\]/.test(text) && url.hostname && !url.username && !url.password && !url.search && !url.hash) return ''
    } catch { /* 统一提示，避免错误回显输入内容 */ }
    return '请填写不含凭据、查询串或锚点的完整 HTTP 或 HTTPS 地址'
  }
  return ''
}

const pairs = [
  ['m06.select_score', 'm06.high_score'],
  ['m06.fb.gap_min', 'm06.fb.gap_max'],
  ['m06.pd.dd_min', 'm06.pd.dd_max'],
  ['market.sentiment.rules.risk3_index_pct', 'market.sentiment.rules.risk2_index_pct'],
  ['market.sentiment.rules.risk2_index_pct', 'market.sentiment.rules.risk1_index_pct'],
  ['market.sentiment.rules.risk3_index_5m', 'market.sentiment.rules.risk2_index_5m'],
]

export function validateDraft(category: ConfigCategory, draft: Record<string, string>, base: Record<string, string>) {
  const errors: Record<string, string> = {}
  const labels: Record<string, string> = {}
  for (const field of category.fields) {
    const id = fieldId(category.blobKey, field)
    labels[id] = field.label
    if (draft[id] === base[id]) continue
    const message = fieldError(field, id, draft[id] ?? '')
    if (message) errors[id] = `${field.label}：${message}`
  }
  for (const [lo, hi] of pairs) {
    if (!labels[lo] || !labels[hi] || errors[lo] || errors[hi]) continue
    if (Number(draft[lo]) > Number(draft[hi])) {
      const id = draft[lo] !== base[lo] ? lo : hi
      if (draft[id] !== base[id]) errors[id] = `${labels[lo]}不能大于${labels[hi]}`
    }
  }
  return errors
}

export function passwordError(password: string) {
  if (!password) return ''
  const size = Array.from(password).length
  if (size < 8 || size > 128) return '新口令需 8–128 个字符'
  if (new TextEncoder().encode(password).length > 72) return '新口令最多 72 字节'
  return ''
}
