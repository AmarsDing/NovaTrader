package params

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/url"
	"server/pkg/market"
	"server/pkg/risk"
	"server/pkg/rules"
	"strconv"
	"strings"
	"time"
)

func Secret(key string) bool {
	if strings.HasSuffix(key, ".token") || strings.HasSuffix(key, ".key") || key == "app.notify.webhook" || key == "app.notify.secret" {
		return true
	}
	// 配置中心口令哈希与指标抓取令牌同样按密钥对待：落库加密、列表只回「已设置」、不回明文。
	// 注意 app.auth.metrics_token 以 "_token" 结尾，不匹配上面的 ".token"，必须显式登记。
	if _, kind, _, ok := AuthKey(key); ok && (kind == "password_hash" || kind == "metrics_token") {
		return true
	}
	return false
}

// EndpointSecrets 把「服务地址」键对到会随请求发往该地址的密钥键。
var EndpointSecrets = map[string]string{
	"app.brain.large.url": "app.brain.large.key",
	"app.brain.small.url": "app.brain.small.key",
	"app.intel.url":       "app.intel.key",
	"app.kb.endpoint":     "app.kb.key",
}

// --- 访问与安全键族（app.auth.*，配置中心 P2） --------------------------------
// 语义：
//   - app.auth.metrics_token            Prometheus 抓取令牌（secret）
//   - app.auth.allowed_origins          浏览器跨域白名单，逗号分隔的 origin
//   - app.auth.<user>.password_hash     账号口令 bcrypt（secret，落库加密）
//   - app.auth.<user>.pwd_epoch         口令版本号，改密自增；旧令牌据此失效
//
// 读取顺序恒为 界面 > 环境变量 > 配置文件；env 仅兜底，不再需要改 .env 才能换口令。

const authPrefix = "app.auth."

// AuthKey 判定 app.auth.* 键：kind ∈ {metrics_token, allowed_origins, password_hash, pwd_epoch}。
func AuthKey(key string) (name, kind string, user string, ok bool) {
	rest, found := strings.CutPrefix(key, authPrefix)
	if !found {
		return "", "", "", false
	}
	switch rest {
	case "metrics_token":
		return key, "metrics_token", "", true
	case "allowed_origins":
		return key, "allowed_origins", "", true
	}
	for _, suffix := range []string{".password_hash", ".pwd_epoch"} {
		if raw, cut := strings.CutSuffix(rest, suffix); cut {
			if !validUserName(raw) {
				return "", "", "", false
			}
			return key, strings.TrimPrefix(suffix, "."), raw, true
		}
	}
	return "", "", "", false
}

func validUserName(name string) bool {
	if len(name) < 1 || len(name) > 32 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

// checkAuthValue 校验 app.auth.* 的值。错误文案不带提交值（口令哈希也算凭据）。
func checkAuthValue(key, value string) error {
	_, kind, _, ok := AuthKey(key)
	if !ok {
		return fmt.Errorf("未登记的参数键")
	}
	switch kind {
	case "metrics_token":
		if len(value) > 256 || strings.ContainsAny(value, " \t\r\n") {
			return fmt.Errorf("%s: 令牌不能含空白且不超过256字符", key)
		}
	case "allowed_origins":
		for _, item := range splitOrigins(value) {
			u, err := url.Parse(item)
			if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
				return fmt.Errorf("%s: 每项需为 scheme://host[:port]（不带路径/凭据/查询串）", key)
			}
		}
	case "password_hash":
		if len(value) != 60 || !(strings.HasPrefix(value, "$2a$") || strings.HasPrefix(value, "$2b$") || strings.HasPrefix(value, "$2y$")) {
			return fmt.Errorf("%s: 需为 bcrypt 哈希，口令请走改密接口", key)
		}
	case "pwd_epoch":
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n < 0 || n > 1<<31 {
			return fmt.Errorf("%s: 口令版本号需为非负整数", key)
		}
	}
	return nil
}

// splitOrigins 与网关同口径：逗号/分号/空白分隔，逐项去尾斜杠。
func splitOrigins(raw string) []string {
	f := func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\t' || r == ' ' }
	var out []string
	for _, item := range strings.FieldsFunc(strings.TrimSpace(raw), f) {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, strings.TrimRight(item, "/"))
		}
	}
	return out
}

// --- M13-T15 演练回执键（risk.drill.<name>.receipt） ---------------------------
// 设计见 doc/开发文档/M13-全自动交易闭环/设计文档.md §T15：准入表「风控六项演练/
// 东财联调」两项由硬编码 Unknown 改为读演练回执。回执走 strategy_config 现有
// 版本化写口（人工演练完成后经配置页留痕），backtest 准入表读取如实呈现。
// 同源纪律：pkg/risk/params.go 的 FromConfig 跳过 drill 键（引擎参数族不含回执，
// 否则 unknown-param 会让 ReloadConfig 标 failed、trade 预览 Policy.Known=false）。

// DrillKeyPrefix 是演练回执键前缀；完整键形 risk.drill.<name>.receipt。
const DrillKeyPrefix = "risk.drill."

// DrillReceipt 是回执值：at（RFC3339 时间）、operator（操作人）、result（pass/fail）、
// evidence_hash（证据哈希/归档编号）。strictObject 禁额外字段。
type DrillReceipt struct {
	At           time.Time `json:"at"`
	Operator     string    `json:"operator"`
	Result       string    `json:"result"`
	EvidenceHash string    `json:"evidence_hash"`
}

// DrillReceiptKey 判定 risk.drill.<name>.receipt 并返回 drill 名。
// name 需匹配 [a-z][a-z0-9_]{0,31}（与准入表项 Key 同源，如 risk_drill、broker）。
func DrillReceiptKey(key string) (string, bool) {
	rest, ok := strings.CutPrefix(key, DrillKeyPrefix)
	if !ok {
		return "", false
	}
	name, ok := strings.CutSuffix(rest, ".receipt")
	if !ok || len(name) < 1 || len(name) > 32 || name[0] < 'a' || name[0] > 'z' {
		return "", false
	}
	for i := 1; i < len(name); i++ {
		c := name[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return "", false
		}
	}
	return name, true
}

// ParseDrillReceipt 解析并校验回执；供 backtest 准入表（写口已校验，读口防脏数据）。
func ParseDrillReceipt(raw string) (DrillReceipt, error) {
	var r DrillReceipt
	if err := strictObject(raw, &r); err != nil {
		return r, fmt.Errorf("演练回执需为单对象合法JSON")
	}
	if r.At.IsZero() {
		return r, fmt.Errorf("演练回执缺 at")
	}
	if strings.TrimSpace(r.Operator) == "" || len(r.Operator) > 64 {
		return r, fmt.Errorf("演练回执 operator 需为1到64字符")
	}
	if r.Result != "pass" && r.Result != "fail" {
		return r, fmt.Errorf("演练回执 result 需为 pass/fail")
	}
	if strings.TrimSpace(r.EvidenceHash) == "" || len(r.EvidenceHash) > 128 {
		return r, fmt.Errorf("演练回执 evidence_hash 需为1到128字符")
	}
	return r, nil
}

func checkDrillReceipt(key, raw string) error {
	if _, err := ParseDrillReceipt(raw); err != nil {
		return fmt.Errorf("%s: %w", key, err)
	}
	return nil
}
func Target(key string) (service, effective string) {
	switch {
	case strings.HasPrefix(key, "risk."):
		return "risk", "服务轮询后原子安装；最长约3秒，加载回执为准"
	case strings.HasPrefix(key, "m06."):
		return "strategy", "下一次扫描加载"
	case strings.HasPrefix(key, "market."):
		return "market", "下一次行情预热；盘中保留已加载版本"
	case strings.HasPrefix(key, "app.ds."), strings.HasPrefix(key, "app.domain."):
		return "datahub", "下一次采集读取；配置缓存最长5秒"
	case strings.HasPrefix(key, "app.brain.") || strings.HasPrefix(key, "app.agent."):
		return "brain", "下一次研判读取；配置缓存最长5秒"
	case strings.HasPrefix(key, "app.intel.") || strings.HasPrefix(key, "app.kb."):
		return "intel", "下一次处理读取；配置缓存最长5秒"
	case strings.HasPrefix(key, "app.trade."):
		return "trade", "下一次信号消费读取；配置缓存最长5秒"
	case strings.HasPrefix(key, "app.notify."):
		return "notify", "下一次通知读取；配置缓存最长5秒"
	case strings.HasPrefix(key, "app.alert."):
		return "admin", "前端经 /api/config 快照读取；下一次拉取生效"
	case strings.HasPrefix(key, "app.auth."):
		return "admin", "下一次请求读取；配置缓存最长5秒"
	default:
		return "unknown", "加载点未登记"
	}
}

// --- 数据源自助配置键族（运行期盖写） ----------------------------------------
// 同步纪律：以下三张静态表与 app/datahub/internal/biz/model.go 的 Source*/Domain*
// 常量及 source.go 的 Supports 真值表同源；params 不能 import biz（biz→appcfg→params
// 成环），故在此静态登记。新增源/域时 model.go、本表、一致性测试三处必须同改；
// app/datahub/internal/data/params_conformance_test.go 是唯一的漂移哨兵。

// dsSourceNames 数据源白名单：13 个既有源 + 本批装配落地的 sina7x24、baostock（W5/W9）。
var dsSourceNames = []string{
	"tdx_local", "tdx_file", "tdx_tcp", "akshare", "tushare", "eastmoney", "sina", "tencent",
	"cninfo", "tavily", "rss", "tdx_http_archive", "openbb_fred",
	"sina7x24", "baostock",
}

// dsDomainNames 数据域白名单：biz/model.go 的 25 个 Domain* 常量（含本批落地的
// block_trade、guba）。params 不能 import biz（见头部环注解），故保持字符串字面量；
// app/datahub/internal/data/params_conformance_test.go 已收紧为与 biz 常量纯等值比对。
var dsDomainNames = []string{
	"security", "daily_bar", "adj_factor", "minute_bar", "snapshot", "limit_pool", "money_flow",
	"lhb", "unlock", "margin", "margin_mkt", "hsgt_top10", "sector", "sector_quote", "finance",
	"flash", "news", "announcement", "report", "overseas", "macro", "hot_rank",
	"block_trade", "guba", "daily_basic",
}

// dsCapability 源 → 声明支持的数据域，按接口实现逐源对齐 biz.Supports：
// money_flow 取 MoneyFlowSource 或 IntradayFlowSource；guba 与其余 intel 四域同取
// IntelSource（接口能力口径，不代表源对每类 kind 都有真实内容）。
var dsCapability = map[string][]string{
	"tdx_local":        {"security", "daily_bar", "minute_bar", "snapshot"},
	"tdx_file":         {"daily_bar", "minute_bar", "sector"},
	"tdx_tcp":          {"adj_factor", "daily_bar", "minute_bar", "security", "snapshot"},
	"akshare":          {"limit_pool", "macro", "minute_bar", "overseas"},
	"tushare":          {"adj_factor", "daily_bar", "daily_basic", "finance", "hsgt_top10", "lhb", "margin", "margin_mkt", "money_flow", "security"},
	"eastmoney":        {"announcement", "block_trade", "daily_bar", "daily_basic", "finance", "flash", "guba", "hot_rank", "hsgt_top10", "lhb", "limit_pool", "margin", "money_flow", "news", "report", "sector", "sector_quote", "security", "snapshot", "unlock"},
	"sina":             {"snapshot", "security", "daily_bar", "minute_bar"},
	"tencent":          {"snapshot"},
	"cninfo":           {"announcement", "flash", "guba", "news", "report"},
	"tavily":           {"announcement", "flash", "guba", "news", "report"},
	"rss":              {"announcement", "flash", "guba", "news", "report"},
	"tdx_http_archive": {"daily_bar"},
	"openbb_fred":      {"macro"},
	"sina7x24":         {"announcement", "flash", "guba", "news", "report"},
	"baostock":         {"daily_bar", "finance"},
}

var dsSourceSet = func() map[string]bool {
	m := make(map[string]bool, len(dsSourceNames))
	for _, s := range dsSourceNames {
		m[s] = true
	}
	return m
}()

// SupportsDataSource 判断 source 是否声明支持 domain，供降级链校验与一致性测试使用。
func SupportsDataSource(domain, source string) bool {
	for _, d := range dsCapability[source] {
		if d == domain {
			return true
		}
	}
	return false
}

// DataSourceNames 返回数据源白名单副本，供跨包一致性测试比对。
func DataSourceNames() []string { return append([]string(nil), dsSourceNames...) }

// DataDomainNames 返回数据域白名单副本，供跨包一致性测试比对。
func DataDomainNames() []string { return append([]string(nil), dsDomainNames...) }

type numberRule struct {
	min, max float64
	integer  bool
}

var numericRules = func() map[string]numberRule {
	m := map[string]numberRule{}
	add := func(keys string, min, max float64, integer bool) {
		for _, k := range strings.Fields(keys) {
			m["m06."+k] = numberRule{min, max, integer}
		}
	}
	add("min_list_days fb.no_limit_days", 0, 10000, true)
	add("enable_extended_templates ai_down_only", 0, 1, true)
	add("rule_top_n ai_top_n max_daily_signals", 0, 10000, true)
	add("signal_ttl_minutes buy_cooldown_minutes sell_cooldown_minutes ai_rescore_minutes", 1, 10080, true)
	add("ai_max_daily_per_symbol", 1, 1000, true)
	add("atr_period pd.lookback fb.hold_days pd.hold_days lr.min_streak lr.max_streak lr.hold_days as.hold_days vb.lookback vb.hold_days", 1, 1000, true)
	// B9 形态前置窗口（pkg/rules/shape.go）：近窗/基线根数下限 1。
	add("shape.recent shape.base", 1, 250, true)
	add("min_amount fb.big_amount", 0, 1e14, false)
	add("rule_weight ai_weight stage_coef.ICE stage_coef.RECOVER stage_coef.WARM stage_coef.HOT stage_coef.FADE stop_atr take_atr entry_band_atr fb.amount_ratio pd.strong_gain pd.shrink_max lr.amount_ratio as.vol_ratio_min vb.amount_ratio", 0, 100, false)
	add("select_score high_score", 0, 100, false)
	add("lr.gap_min as.min_gap_surprise", -0.3, 0.3, false)
	// 规则包读取但此前漏登记的键：写入会被拒，直接改库则整组 m06 参数校验失败、全部回落默认值。
	add("overlay_coef.NORMAL overlay_coef.RISK_OFF overlay_coef.CRISIS_SHOCK", 0, 2, false)
	add("factor_alpha_scale fb.max_prev_open_count", 0, 100, false)
	add("as.max_withdraw_ratio as.min_auction_to_prev_amt fb.min_resistance_dist lr.max_lasa_ratio lr.max_quant_ratio lr.min_reg_headroom lr.seat_penalty_threshold target_daily_vol", 0, 1, false)
	// shape.band 0 = 扫描层关停形态前置（语义见 pkg/rules 与 scan.go 闸段注释）。
	add("factor_prior max_stop_pct sell_slip_pct position_per_stock normal_position_factor fb.gap_min fb.gap_max fb.strength_min pd.dd_min pd.dd_max pd.dd_ideal pd.ma_band pd.rebound_min pd.floor_pct shape.band lr.gap_max lr.strength_min as.prev_gain_min as.gap_min as.gap_max vb.min_gain vb.max_gain", 0, 1, false)
	return m
}()
var appAllowed = func() map[string]string {
	m := map[string]string{}
	add := func(kind, keys string) {
		for _, k := range strings.Fields(keys) {
			m["app."+k] = kind
		}
	}
	add("bool", "ds.tushare.on ds.tavily.on ds.tdx_local.on ds.tdx_file.on ds.tdx_tcp.on ds.akshare.on ds.eastmoney.on ds.sina.on ds.tencent.on ds.cninfo.on ds.rss.on intel.enabled ds.openbb_fred.on ds.tdx_http_archive.on ds.sina7x24.on ds.baostock.on")
	// LLM 底座治理（M13-T06）：关闭 JSON 模式以适配不支持 response_format 的模型网关。
	add("bool", "brain.large.disable_json_mode brain.small.disable_json_mode intel.disable_json_mode")
	// M13-T09：brain 研判是否接 M04 知识库案例检索（关闭则跳过 kb 段，不标 kb_missing）。
	add("bool", "brain.kb.enabled")
	// 每档模型的每日令牌上限（0=不限）与模型知识截止日（YYYY-MM-DD，用于标注历史回放的事后知识风险）。
	add("quota", "brain.large.daily_token_budget brain.small.daily_token_budget")
	add("text", "brain.model_cutoff")
	// M13-T02 全自动消费闸门三键（trade 读面：score_min 0..100 / templates 白名单 / 降级治理开关）。
	add("bool", "trade.auto.allow_degraded")
	add("score0100", "trade.auto.score_min")
	add("templates", "trade.auto.templates")
	// M13-T05：app.trade.live.enabled（LIVE 放行总闸留痕）刻意不登记——配置页
	// 泛化 PATCH/回滚遇到该键一律以「未登记的参数键」拒绝；唯一写口是 trade
	// 准入流 GrantLive/RevokeLive（admin 网关先写 audit_log 后转发，先留痕后生效）。
	// Target 的前缀映射仍让它在配置回执目标集显示为 trade（只读展示）。
	add("text", "ds.tushare.token ds.tavily.token ds.tavily.feeds ds.rss.feeds ds.eastmoney.margin_reports ds.openbb_fred.key brain.large.model brain.large.key brain.small.model brain.small.key intel.key intel.small intel.large kb.model kb.key notify.webhook notify.secret")
	add("url", "ds.pyworker brain.large.url brain.small.url intel.url kb.endpoint")
	add("tier", "agent.technical agent.capital agent.news agent.external agent.synthesis agent.briefing agent.explain agent.ask")
	add("weight", "agent.w.technical agent.w.news agent.w.capital agent.w.external")
	add("provider", "kb.provider")
	// 告警汇聚与静默（M12 §8.3，存储级后端化）：面板级 toast 配置持久化走
	// strategy_config——消费侧仍是前端 toast 层，引擎行为与通知历史不变；
	// localStorage 保留为即时读缓存与离线回退。服务端不加表不加列（一次性引擎
	// 无按规则冷却的消费者，躺列即冗余）。
	add("quietcooldown", "alert.quiet.cooldown_ms")
	add("quietwindows", "alert.quiet.windows")
	// 数据源键族：源级 qps/quota(0=不限)/timeout_sec 与域级降级链 sources。
	for _, s := range dsSourceNames {
		m["app.ds."+s+".qps"] = "qps"
		m["app.ds."+s+".quota"] = "quota"
		m["app.ds."+s+".timeout_sec"] = "timeout_sec"
	}
	for _, d := range dsDomainNames {
		m["app.domain."+d+".sources"] = "sourcesjson"
	}
	return m
}()

// ValidatePatch accepts only the existing product catalogue. It returns canonical
// values and never includes submitted values in errors (they may be secrets).
func ValidatePatch(current, patch map[string]string) (map[string]string, error) {
	if len(patch) == 0 || len(patch) > 256 {
		return nil, fmt.Errorf("一次需提交1到256项")
	}
	out := map[string]string{}
	rp, _ := risk.FromConfig(current)
	for raw, value := range patch {
		key := strings.TrimSpace(raw)
		value = strings.TrimSpace(value)
		if len(value) > 8192 {
			return nil, fmt.Errorf("%s: 值过长", key)
		}
		if number, err := strconv.ParseFloat(value, 64); err == nil && (math.IsNaN(number) || math.IsInf(number, 0)) {
			return nil, fmt.Errorf("参数不得为非有限数值")
		}
		if _, exists := out[key]; exists {
			return nil, fmt.Errorf("重复参数键")
		}
		if value == "" {
			_, a := numericRules[key]
			_, b := appAllowed[key]
			_, _, _, authOK := AuthKey(key)
			defaults := risk.Defaults()
			_, c := defaults.Get(strings.TrimPrefix(key, "risk."))
			_, drill := DrillReceiptKey(key)
			if a || b || authOK || key == market.RulesKey || key == market.SectorWeightsKey || (strings.HasPrefix(key, "risk.") && c) || drill {
				out[key] = ""
				continue
			}
			return nil, fmt.Errorf("未登记的参数键")
		}
		switch {
		case strings.HasPrefix(key, DrillKeyPrefix):
			// M13-T15 演练回执键：先按键模式拒非法名，再按回执合同校验值。
			if _, ok := DrillReceiptKey(key); !ok {
				return nil, fmt.Errorf("演练键需为 risk.drill.<小写字母开头-小写数字下划线>.receipt")
			}
			if err := checkDrillReceipt(key, value); err != nil {
				return nil, err
			}
		case strings.HasPrefix(key, "risk."):
			if key == "risk.live_admitted" && value == "true" && current[key] != "true" {
				return nil, fmt.Errorf("实盘准入只能通过准入流程开启")
			}
			if key == "risk.blacklist" && len(risk.InvalidBlacklist(value)) > 0 {
				return nil, fmt.Errorf("%s: 有认不出的证券代码，请用 600519.SH 或 600519 的写法", key)
			}
			if err := rp.Set(strings.TrimPrefix(key, "risk."), value); err != nil {
				return nil, fmt.Errorf("%s: 风控类型或范围无效", key)
			}
		case strings.HasPrefix(key, "m06."):
			rule, ok := numericRules[key]
			n, err := strconv.ParseFloat(value, 64)
			if !ok || err != nil || math.IsInf(n, 0) || math.IsNaN(n) || n < rule.min || n > rule.max || (rule.integer && math.Trunc(n) != n) {
				return nil, fmt.Errorf("%s: 不在登记类型或范围内", key)
			}
		case key == market.RulesKey:
			r := market.DefaultRules()
			if err := strictObject(value, &r); err != nil {
				return nil, fmt.Errorf("情绪参数字段或类型无效")
			}
			if r.IceMaxUp < 0 || r.IceMinDown < 0 || r.HotMinUp < 0 || r.HotMinHeight < 0 || r.WarmMinUp < 0 || r.SurgeMinutes < 1 || r.SurgeMinutes > 240 || r.SurgePct < 0 || r.Risk3IndexPct > r.Risk2IndexPct || r.Risk2IndexPct > r.Risk1IndexPct || r.Risk3Index5m > r.Risk2Index5m {
				return nil, fmt.Errorf("情绪参数范围或风险度顺序无效")
			}
			for _, n := range []float64{r.FadeMinBrokenRate, r.HotMaxBrokenRate, r.WarmMaxBrokenRate, r.Risk1BrokenRate} {
				if n < 0 || n > 1 {
					return nil, fmt.Errorf("炸板率需在0到1")
				}
			}
			for p, v := range r.Phases {
				if !strings.Contains(" ICE FADE HOT WARM RECOVER ", " "+string(p)+" ") || v.ScoreCoef < 0 || v.ScoreCoef > 10 || v.PositionScale < 0 || v.PositionScale > 1 {
					return nil, fmt.Errorf("情绪阶段系数无效")
				}
			}
		case key == market.SectorWeightsKey:
			r := market.DefaultSectorWeights()
			if err := strictObject(value, &r); err != nil {
				return nil, fmt.Errorf("板块参数字段或类型无效")
			}
			if r.Pct < 0 || r.Limit < 0 || r.Breadth < 0 || r.Overseas < 0 || r.MinMembers < 1 || r.MinMembers > 10000 || r.LeaderMinAmount < 0 {
				return nil, fmt.Errorf("板块参数超出范围")
			}
		case strings.HasPrefix(key, "app.auth."):
			if err := checkAuthValue(key, value); err != nil {
				return nil, err
			}
		default:
			kind, ok := appAllowed[key]
			if !ok {
				return nil, fmt.Errorf("未登记的参数键")
			}
			switch kind {
			case "bool":
				if value != "true" && value != "false" {
					return nil, fmt.Errorf("%s: 开关需为true/false", key)
				}
			case "text":
				// M13-T06：密钥类键允许 env:VAR（运行期由 pkg/llm 解析）与 enc:（M13 预留密文）
				// 前缀值；裸 env: 缺变量名在任何 text 键上都不完整，配置页即拦下。
				if strings.HasPrefix(value, "env:") && strings.TrimSpace(strings.TrimPrefix(value, "env:")) == "" {
					return nil, fmt.Errorf("%s: env: 后需跟环境变量名", key)
				}
			case "tier":
				if value != "small" && value != "large" {
					return nil, fmt.Errorf("%s: 档位无效", key)
				}
			case "provider":
				if value != "none" && value != "openai" && value != "hash" {
					return nil, fmt.Errorf("嵌入方式无效")
				}
			case "weight":
				n, e := strconv.ParseFloat(value, 64)
				if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 10 {
					return nil, fmt.Errorf("权重需在0到10")
				}
			case "qps":
				n, e := strconv.ParseFloat(value, 64)
				if e != nil || math.Trunc(n) != n || n < 1 || n > 50 {
					return nil, fmt.Errorf("%s: 每秒请求需在1到50的整数", key)
				}
			case "quota":
				n, e := strconv.ParseFloat(value, 64)
				if e != nil || math.Trunc(n) != n || n < 0 || n > 100000 {
					return nil, fmt.Errorf("%s: 每日配额需在0到100000的整数（0表示不限）", key)
				}
			case "timeout_sec":
				n, e := strconv.ParseFloat(value, 64)
				if e != nil || math.Trunc(n) != n || n < 1 || n > 120 {
					return nil, fmt.Errorf("%s: 超时需在1到120秒的整数", key)
				}
			case "sourcesjson":
				if err := checkSourceChain(key, value); err != nil {
					return nil, err
				}
			case "templates":
				if err := checkTemplateChain(key, value); err != nil {
					return nil, err
				}
			case "quietcooldown":
				n, e := strconv.ParseFloat(value, 64)
				if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || math.Trunc(n) != n || n < 0 || n > 86400000 {
					return nil, fmt.Errorf("%s: 同因冷却需在0到86400000毫秒的整数（0=不抑制）", key)
				}
			case "quietwindows":
				if err := checkQuietWindows(key, value); err != nil {
					return nil, err
				}
			case "score0100":
				n, e := strconv.ParseFloat(value, 64)
				if e != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 || n > 100 {
					return nil, fmt.Errorf("%s: 分数阈值需在0到100", key)
				}
			case "url":
				if value != "" {
					u, e := url.Parse(value)
					if e != nil || u.Host == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.RawQuery != "" || u.Fragment != "" {
						return nil, fmt.Errorf("%s: 需为不含凭据/查询串的HTTP地址", key)
					}
				}
			}
		}
		out[key] = value
	}
	merged := map[string]string{}
	for k, v := range current {
		merged[k] = v
	}
	for k, v := range out {
		merged[k] = v
	}
	for _, pair := range [][2]string{
		{"m06.fb.gap_min", "m06.fb.gap_max"},
		{"m06.pd.dd_min", "m06.pd.dd_max"},
		{"m06.lr.min_streak", "m06.lr.max_streak"},
		{"m06.lr.gap_min", "m06.lr.gap_max"},
		{"m06.as.gap_min", "m06.as.gap_max"},
		{"m06.vb.min_gain", "m06.vb.max_gain"},
		{"m06.select_score", "m06.high_score"},
	} {
		lo, a := strconv.ParseFloat(merged[pair[0]], 64)
		hi, b := strconv.ParseFloat(merged[pair[1]], 64)
		if a == nil && b == nil && lo > hi {
			return nil, fmt.Errorf("上下界顺序无效")
		}
	}
	return out, nil
}
func strictObject(raw string, v any) error {
	if !strings.HasPrefix(strings.TrimSpace(raw), "{") {
		return fmt.Errorf("object required")
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	var trailing any
	if err := d.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("JSON必须是单个对象")
	}
	return nil
}

// checkTemplateChain 校验 app.trade.auto.templates（M13-T02）：严格 JSON 字符串
// 数组（拒绝尾随垃圾），长度 1..6、去重、元素属于现行生产模板白名单。
// 空串清除覆盖走 appAllowed 既有空值分支，不经这里。
func checkTemplateChain(key, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "[") {
		return fmt.Errorf("%s: 模板白名单需为JSON字符串数组", key)
	}
	var names []string
	d := json.NewDecoder(strings.NewReader(trimmed))
	if err := d.Decode(&names); err != nil {
		return fmt.Errorf("%s: 模板白名单需为JSON字符串数组", key)
	}
	var trailing any
	if err := d.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%s: 模板白名单必须是单个JSON数组", key)
	}
	if len(names) < 1 || len(names) > 6 {
		return fmt.Errorf("%s: 模板白名单长度需在1到6", key)
	}
	seen := map[string]bool{}
	for _, n := range names {
		if !tradeTemplateSet[n] {
			return fmt.Errorf("%s: 存在未登记的选股模板", key)
		}
		if seen[n] {
			return fmt.Errorf("%s: 模板白名单不得重复", key)
		}
		seen[n] = true
	}
	return nil
}

// quietWindow 对应前端 alert-quiet.ts 的静默窗：HH:MM 起止 + 适用级别（跨午交由
// 消费侧 inQuietWindow 两段并集消化）。L4 恒直通（M12 §8.3），服务端不入选项——
// 拒收 L4 可避免配置页手写引入「休眠 L4」的歧义。
// 空串清除覆盖走 appAllowed 既有空值分支，不经这里。
type quietWindow struct {
	Start  string   `json:"start"`
	End    string   `json:"end"`
	Levels []string `json:"levels"`
}

var quietLevelSet = map[string]bool{"L1": true, "L2": true, "L3": true}

// checkQuietWindows 校验 app.alert.quiet.windows：严格 JSON 数组（拒尾随垃圾与
// 未知字段），窗 0..8 个、起止 HH:MM 且零长度窗拒收、级别仅 L1..L3 窗内去重。
// 错误文案不携带提交值。
func checkQuietWindows(key, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "[") {
		return fmt.Errorf("%s: 静默窗需为JSON数组", key)
	}
	var ws []quietWindow
	d := json.NewDecoder(strings.NewReader(trimmed))
	d.DisallowUnknownFields()
	if err := d.Decode(&ws); err != nil {
		return fmt.Errorf("%s: 静默窗需为JSON数组", key)
	}
	var trailing any
	if err := d.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%s: 静默窗必须是单个JSON数组", key)
	}
	if len(ws) > 8 {
		return fmt.Errorf("%s: 静默窗数量需在0到8", key)
	}
	for _, w := range ws {
		s, sok := hhmmToMinutes(w.Start)
		e, eok := hhmmToMinutes(w.End)
		if !sok || !eok {
			return fmt.Errorf("%s: 静默窗起止需为HH:MM", key)
		}
		if s == e {
			return fmt.Errorf("%s: 静默窗起止不能相同", key)
		}
		if len(w.Levels) < 1 || len(w.Levels) > 3 {
			return fmt.Errorf("%s: 静默窗级别需在1到3项", key)
		}
		seen := map[string]bool{}
		for _, l := range w.Levels {
			if !quietLevelSet[l] {
				return fmt.Errorf("%s: 静默窗级别仅L1到L3（L4恒直通）", key)
			}
			if seen[l] {
				return fmt.Errorf("%s: 静默窗级别不得重复", key)
			}
			seen[l] = true
		}
	}
	return nil
}

// hhmmToMinutes 把 'H:MM'/'HH:MM' 解析为当日分钟数；与前端 alert-levels.ts
// parseHHMM 同一容差（小时 1..2 位、分钟恒两位，0..23 / 0..59）。
func hhmmToMinutes(raw string) (int, bool) {
	hm, m, ok := strings.Cut(strings.TrimSpace(raw), ":")
	if !ok || len(hm) < 1 || len(hm) > 2 || len(m) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(hm)
	mi, err2 := strconv.Atoi(m)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || mi < 0 || mi > 59 {
		return 0, false
	}
	return h*60 + mi, true
}

// tradeTemplateNames 现行生产模板白名单。同步纪律：与 pkg/rules 注册的模板常量
// 同源——参数量不能 import strategy biz（biz→params 依赖环），故在用 pkg/rules 的
// 导出常量登记；新增生产模板先在 pkg/rules 落常量再加进本表。
var tradeTemplateNames = []string{
	rules.NameFirstBoard,
	rules.NamePullback,
	rules.NameLeaderRelay,
	rules.NameAuctionStrong,
	rules.NameVolumeBreakout,
}

var tradeTemplateSet = func() map[string]bool {
	m := make(map[string]bool, len(tradeTemplateNames))
	for _, s := range tradeTemplateNames {
		m[s] = true
	}
	return m
}()

// checkSourceChain 校验 app.domain.<domain>.sources：严格 JSON 字符串数组（拒绝尾随垃圾），
// 长度 1..6、去重、元素在源白名单且都声明支持该域。错误文案不携带提交值。
// 空串清除覆盖走 appAllowed 既有空值分支，不经这里。
func checkSourceChain(key, raw string) error {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "[") {
		return fmt.Errorf("%s: 降级链需为JSON字符串数组", key)
	}
	var names []string
	d := json.NewDecoder(strings.NewReader(trimmed))
	if err := d.Decode(&names); err != nil {
		return fmt.Errorf("%s: 降级链需为JSON字符串数组", key)
	}
	var trailing any
	if err := d.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%s: 降级链必须是单个JSON数组", key)
	}
	domain := strings.TrimSuffix(strings.TrimPrefix(key, "app.domain."), ".sources")
	if len(names) < 1 || len(names) > 6 {
		return fmt.Errorf("%s: 降级链长度需在1到6", key)
	}
	seen := map[string]bool{}
	for _, n := range names {
		if !dsSourceSet[n] {
			return fmt.Errorf("%s: 存在未登记的数据源", key)
		}
		if seen[n] {
			return fmt.Errorf("%s: 降级链不得重复", key)
		}
		seen[n] = true
		if !SupportsDataSource(domain, n) {
			return fmt.Errorf("%s: 存在不支持该域的数据源", key)
		}
	}
	return nil
}
