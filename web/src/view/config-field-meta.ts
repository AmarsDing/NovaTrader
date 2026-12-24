/**
 * 配置字段元数据旁挂层（§9.1 字段卡配套 + W2-TE 生效范围校准）。
 * 精准区分：
 * - 'immediate'：访问与安全即时读键（app.auth.*，≤5s）；
 * - 'on-restart'：行情预热加载键（market.sentiment.rules / market.sector.weights 及其内层键）
 *   及 config.yaml 启动项（端口/DB/NATS/账号/扫描节拍/初始资金/回测准入/ntmcp）；
 * - 'on-save'：其余版本化配置键（保存后由目标服务热加载回执确认）。
 */

const KNOWN_DEFAULTS: Record<string, unknown> = {
  'app.ds.tushare.qps': '2',
  'app.ds.tushare.timeout_sec': '15',
  'app.ds.eastmoney.qps': '4',
  'app.ds.eastmoney.timeout_sec': '10',
  'app.ds.sina.qps': '8',
  'app.ds.sina.timeout_sec': '5',
  'app.ds.tencent.qps': '8',
  'app.ds.tencent.timeout_sec': '5',
  'app.ds.cninfo.qps': '2',
  'app.ds.cninfo.timeout_sec': '15',
  'app.ds.tdx_tcp.timeout_sec': '8',
  'app.ds.akshare.timeout_sec': '30',
}

/** 字段默认值：未收录返回 undefined（字段卡据此不渲染「已修改」徽注，不编造默认）。 */
export function defaultOf(key: string): unknown {
  return KNOWN_DEFAULTS[key]
}

export const DANGER_KEYS: string[] = []

const ON_RESTART_EXACT = new Set([
  'market.sentiment.rules',
  'market.sector.weights',
  'strategy.scan_interval',
  'strategy.buy_cutoff',
  'trade.initial_cash',
  'trade.paper_days_required',
  'backtest.admission',
  'admin.users',
  'NT_AUTH_KEY',
  'NT_CONFIG_KEY',
])

const ON_RESTART_PREFIXES = [
  'market.sentiment.rules.',
  'market.sector.weights.',
  'server.',
  'http.',
  'grpc.',
  'postgres.',
  'redis.',
  'nats.',
  'db.',
  'database.',
  'admin.users.',
  'backtest.admission.',
  'ntmcp.',
  'app.ntmcp.',
]

/** 生效范围判定：访问与安全即时生效；情绪/板块权重及启动项需重启生效；其余保存后生效。 */
export function effectiveScopeOf(key: string): 'immediate' | 'on-save' | 'on-restart' {
  const clean = key.trim()
  if (ON_RESTART_EXACT.has(clean) || ON_RESTART_PREFIXES.some((prefix) => clean.startsWith(prefix))) {
    return 'on-restart'
  }
  if (clean.startsWith('app.auth.')) return 'immediate'
  return 'on-save'
}
