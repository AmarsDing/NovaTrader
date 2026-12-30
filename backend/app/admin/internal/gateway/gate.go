package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"server/pkg/appcfg"
	"server/pkg/internalhttp"

	"github.com/go-kratos/kratos/v2/log"
)

// 审计阶段与结果判定。转发类动作先写 attempt（结果未知，ok 恒 false），
// 转发结束后按真实响应追加 result 行；任何结果未知时都不会出现 ok=true。
const (
	PhaseAttempt = "attempt"
	PhaseResult  = "result"

	OutcomePending = "pending"
	OutcomeSuccess = "success"
	OutcomeFailure = "failure"
)

// Entry 是一条审计。
type Entry struct {
	Actor   string
	Role    string
	Action  string
	Target  string
	Detail  string
	OK      bool
	Phase   string
	Outcome string
}

// Row 是审计查询返回的一行（带主键与入库时间）。
type Row struct {
	ID        int       `json:"id"`
	Actor     string    `json:"actor"`
	Role      string    `json:"role"`
	Action    string    `json:"action"`
	Target    string    `json:"target"`
	Detail    string    `json:"detail"`
	OK        bool      `json:"ok"`
	Phase     string    `json:"phase"`
	Outcome   string    `json:"outcome"`
	CreatedAt time.Time `json:"created_at"`
}

// Auditor 把审计写入数据库。没连上库时 Enabled 为 false。
type Auditor interface {
	Enabled() bool
	Write(ctx context.Context, e Entry) error
}

// AuditReader 是审计查询能力；实现可选，没接库时不实现。
// phase 取值：空（默认，只看结果行，保持历史调用方语义）、attempt、result、all。
type AuditReader interface {
	List(ctx context.Context, action, phase string, limit int) ([]Row, error)
}

// BackupRunner 跑一次数据库备份；实现放在 data 层（pg_dump）。
type BackupRunner interface {
	Backup(ctx context.Context) (BackupResult, error)
}

// BackupResult 是一次备份的结果，字段直接回给前端。
type BackupResult struct {
	Path       string    `json:"path"`
	Size       int64     `json:"size"`
	Database   string    `json:"database"`
	DurationMs int64     `json:"durationMs"`
	At         time.Time `json:"at"`
}

// BackupConfirm 是备份的二次确认口令（FR-11-08）：前端必须原样提交，服务端强制校验。
const BackupConfirm = "BACKUP"

// Gate 是桌面端唯一的 HTTP 入口：登录、页面转发、运维汇总。
type Gate struct {
	Settings Settings
	Audit    Auditor
	Params   ParamStore
	Backup   BackupRunner
	Log      *log.Helper
	NATSUp   func() bool
	PingDB   func(context.Context) error
	// P2 运维只读口：连接池/库内省/NATS 统计。由 data.AuditStore 与 Hub 注入。
	PoolStats      PoolStatsFunc
	DBStats        DBStatsFunc
	NATSStats      NATSStatsFunc
	Observations   *Hub
	WorkspacePrefs WorkspacePrefStore
	Now            func() time.Time
	// ServerContext 返回一个不被单个请求超时约束的 ctx（备份跑 pg_dump 要几分钟，
	// 不能挂在 kratos 默认 1s 的请求超时上）。nil 时退化为 Background。
	ServerContext func() context.Context

	once               sync.Once
	proxies            map[string]*httputil.ReverseProxy
	sseProxies         map[string]*httputil.ReverseProxy
	limiterOnce        sync.Once
	limiter            *LoginLimiter
	observationOnce    sync.Once
	observationHandler http.Handler
	environmentOnce    sync.Once
	environmentHandler http.Handler
	environment        environmentCache
	systemClockOnce    sync.Once
	systemClockHandler http.Handler
}

type route struct {
	name    string
	prefix  string
	trim    string
	join    string
	timeout time.Duration
}

func (g *Gate) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Gate) loginLimiter() *LoginLimiter {
	g.limiterOnce.Do(func() { g.limiter = NewLoginLimiter(g.now) })
	return g.limiter
}

func (g *Gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	WriteCORS(w, r, g.Settings)
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/api/v1/login" {
		g.login(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/api/product" {
		g.product(w, r)
		return
	}
	if !g.admit(w, r) || !g.admitProduct(w, r) {
		return
	}
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/status":
		g.ops(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/readiness":
		g.readiness(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/gpu":
		g.opsGPU(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/broker-files":
		g.opsBrokerFiles(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/db":
		g.opsDB(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/ops/nats":
		g.opsNATS(w, r)
	case r.URL.Path == "/api/ops/observability" || r.URL.Path == "/api/ops/traces":
		g.serveObservability(w, r)
	case r.URL.Path == "/api/ops/dispositions":
		g.dispositions(w, r)
	case r.URL.Path == "/api/ops/dead-letter-replay":
		g.replayDeadLetter(w, r)
	case r.URL.Path == "/api/ops/dead-letter-replay-batch":
		g.replayDeadLetterBatch(w, r)
	case r.URL.Path == "/api/ops/trace-coverage":
		g.traceCoverage(w, r)
	case r.URL.Path == "/api/ops/environment":
		g.serveEnvironment(w, r)
	case r.URL.Path == "/api/ops/time":
		g.serveSystemClock(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/ops/backup":
		g.backup(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/audit":
		g.listAudit(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/config/test":
		g.configTest(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/config/security":
		g.configSecurity(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/api/config/password":
		g.configPassword(w, r)
	case r.URL.Path == "/api/config" || strings.HasPrefix(r.URL.Path, "/api/config/"):
		g.config(w, r)
	case r.URL.Path == "/api/workspace/prefs":
		g.workspacePrefs(w, r)
	default:
		g.forward(w, r)
	}
}

// admit 处理两种不能简单回 401 的情况：
//   - 令牌签名有效但参数库读不到，无法确认它是否已被吊销：回 503，既不放行也不让前端误判掉线；
//   - 账号仍在用随仓库公开的默认口令：等于谁都能登录，改掉之前只能看不能动。
//     紧急停止除外——它只会让系统停下来，不该被口令问题挡住。
//
// 没带令牌或令牌无效的请求照常往下走，由各接口自己回 401。
func (g *Gate) admit(w http.ResponseWriter, r *http.Request) bool {
	parsed, ok := g.bearer(r)
	if !ok {
		return true
	}
	principal, err := resolvePrincipal(r.Context(), g.Settings.Users, g.credential, parsed)
	if errors.Is(err, appcfg.ErrUnavailable) {
		writeErr(w, http.StatusServiceUnavailable, "参数库暂不可用，无法核验登录状态，请稍后重试")
		return false
	}
	if err != nil || r.Method == http.MethodGet || r.Method == http.MethodHead || g.Settings.AllowDefaultPassword {
		return true
	}
	switch r.URL.Path {
	case "/api/config/password", "/api/risk/killswitch":
		return true
	}
	users, err := g.effectiveUsers(r.Context())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "参数库暂不可用，无法核验登录状态，请稍后重试")
		return false
	}
	if defaultPassword(users, principal.Name) {
		writeErr(w, http.StatusForbidden, "当前账号仍是公开的默认口令，请先在「访问与安全」修改口令再操作")
		return false
	}
	return true
}

func (g *Gate) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserName string `json:"user_name"`
		Password string `json:"password"`
		Device   string `json:"device"`
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求读不了")
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求不是 JSON")
		return
	}
	req.UserName = strings.TrimSpace(req.UserName)
	if req.UserName == "" || req.Password == "" {
		writeErr(w, http.StatusBadRequest, "请输入账号和密码")
		return
	}
	if g.Settings.Secret == "" {
		writeErr(w, http.StatusServiceUnavailable, "令牌密钥未配置")
		return
	}
	limiter := g.loginLimiter()
	// 登录过的设备单独计数，不受同一来源地址上其他人的失败影响。
	ipKey := "ip|" + clientIP(r, g.Settings.TrustedProxies)
	limitKey := ipKey + "|" + strings.ToLower(req.UserName)
	keys := []limitRule{{ipKey, LoginMaxPerIP}, {limitKey, LoginMaxFailures}}
	if id := deviceID(g.Settings.Secret, req.Device, req.UserName, g.now()); id != "" {
		keys = []limitRule{{"device|" + id, LoginMaxFailures}}
	}
	if !g.takeLogin(w, r, req.UserName, keys) {
		return
	}
	refund := func() {
		for _, k := range keys {
			limiter.Refund(k.key)
		}
	}
	users, err := g.effectiveUsers(r.Context())
	if err != nil {
		refund()
		writeErr(w, http.StatusServiceUnavailable, "参数库暂不可用，无法核验口令，请稍后重试")
		return
	}
	user, ok := CheckPassword(users, req.UserName, req.Password)
	if !ok {
		loginFailuresTotal.Inc()
		g.audit(r.Context(), Entry{Actor: clip(req.UserName, 64), Action: "login", Phase: PhaseResult, Outcome: OutcomeFailure, Detail: "rejected"})
		writeErr(w, http.StatusUnauthorized, "账号或密码错误")
		return
	}
	epoch, err := g.pwdEpoch(r.Context(), user.Name)
	if err != nil {
		refund()
		writeErr(w, http.StatusServiceUnavailable, "参数库暂不可用，无法核验口令，请稍后重试")
		return
	}
	limiter.Refund(ipKey)
	limiter.Reset(keys[len(keys)-1].key)
	loginSuccessTotal.Inc()
	token, err := IssueWithEpoch(g.Settings.Secret, user, epoch, g.now())
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "令牌签发失败")
		return
	}
	if err := g.audit(r.Context(), Entry{
		Actor: user.Name, Role: user.Role, Action: "login", OK: true, Phase: PhaseResult, Outcome: OutcomeSuccess, Detail: "ok",
	}); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "审计写入失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"token":                token,
		"device":               issueDevice(g.Settings.Secret, user.Name, g.now()),
		"must_change_password": IsDefaultPasswordHash(user.PasswordHash),
		"user": map[string]string{
			"id":           user.Name,
			"name":         user.Name,
			"display_name": displayOf(user),
			"role":         user.Role,
		},
	})
}

type limitRule struct {
	key string
	max int
}

// takeLogin 依次占用各维度额度；任一维度已锁定就退回前面占用的，并回 429。
func (g *Gate) takeLogin(w http.ResponseWriter, r *http.Request, actor string, keys []limitRule) bool {
	limiter := g.loginLimiter()
	for i, k := range keys {
		retryAfter, allowed, first := limiter.Take(k.key, k.max)
		if allowed {
			continue
		}
		for _, prev := range keys[:i] {
			limiter.Refund(prev.key)
		}
		seconds := int(retryAfter/time.Second) + 1
		w.Header().Set("Retry-After", strconv.Itoa(seconds))
		loginRateLimitedTotal.Inc()
		if first {
			g.audit(r.Context(), Entry{Actor: clip(actor, 64), Action: "login", Phase: PhaseResult, Outcome: OutcomeFailure, Detail: "rate_limited"})
		}
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("登录尝试过于频繁，请 %d 秒后再试", seconds))
		return false
	}
	return true
}

// listAudit 读取审计日志：GET /api/v1/audit?action=&limit=，需登录。
func (g *Gate) listAudit(w http.ResponseWriter, r *http.Request) {
	if _, ok := g.principal(r); !ok {
		writeErr(w, http.StatusUnauthorized, "未登录")
		return
	}
	reader, ok := g.Audit.(AuditReader)
	if !ok || reader == nil {
		writeErr(w, http.StatusServiceUnavailable, "审计未启用")
		return
	}
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	// phase 为空时只返回 result 行：与拆分前「一次动作一条审计」的读法保持一致；
	// 需要看「转发尝试」明细时显式传 phase=attempt，phase=all 返回全部。
	phase := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("phase")))
	switch phase {
	case "", PhaseAttempt, PhaseResult, "all":
	default:
		writeErr(w, http.StatusBadRequest, "phase 只支持 attempt/result/all")
		return
	}
	limit, err := strconv.Atoi(strings.TrimSpace(r.URL.Query().Get("limit")))
	if err != nil {
		limit = 100
	}
	rows, err := reader.List(r.Context(), action, phase, limit)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "审计读取失败")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": rows})
}

// backup 触发一次数据库备份：POST /api/ops/backup，仅 Owner，且必须带二次确认口令。
// 备份是写盘动作，审计写不进去就不放行（与 config.save 同一口径）。
func (g *Gate) backup(w http.ResponseWriter, r *http.Request) {
	principal, ok := g.principal(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "未登录")
		return
	}
	if !isOwner(principal.Role) {
		writeErr(w, http.StatusForbidden, "需要 Owner")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "请求读不了")
		return
	}
	var req struct {
		Confirm string `json:"confirm"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "请求不是 JSON")
		return
	}
	if strings.TrimSpace(req.Confirm) != BackupConfirm {
		writeErr(w, http.StatusBadRequest, "备份需要输入 "+BackupConfirm+" 二次确认")
		return
	}
	if g.Audit == nil || !g.Audit.Enabled() {
		writeErr(w, http.StatusServiceUnavailable, "审计未启用")
		return
	}
	if g.Backup == nil {
		writeErr(w, http.StatusServiceUnavailable, "备份未启用（数据库未配置）")
		return
	}
	// 请求 ctx 不直接用：kratos 默认给每个请求 1s 超时（见 server/http.go），
	// 而 pg_dump 跑几分钟很正常。挂到 ServerContext 上，进程在跑就能跑完，
	// 客户端断了备份也不作废（AuditStore.Backup 自带 60 分钟上限）。
	ctx := context.Background()
	if g.ServerContext != nil {
		ctx = g.ServerContext()
	}
	result, err := g.Backup.Backup(ctx)
	if err != nil {
		_ = g.audit(r.Context(), Entry{
			Actor: principal.Name, Role: principal.Role, Action: "ops.backup", Phase: PhaseResult, Outcome: OutcomeFailure,
			Target: clip(BackupConfirm, 32), Detail: clip(err.Error(), 512),
		})
		writeErr(w, http.StatusServiceUnavailable, "备份失败："+clip(err.Error(), 200))
		return
	}
	if err := g.audit(r.Context(), Entry{
		Actor: principal.Name, Role: principal.Role, Action: "ops.backup", Phase: PhaseResult, Outcome: OutcomeSuccess,
		Target: clip(result.Path, 256), OK: true,
		Detail: result.Database + " " + strconv.FormatInt(result.Size, 10) + " bytes",
	}); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "审计写入失败")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (g *Gate) forward(w http.ResponseWriter, r *http.Request) {
	principal, ok := g.principal(r)
	if !ok {
		writeErr(w, http.StatusUnauthorized, "未登录")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !isOwner(principal.Role) {
		writeErr(w, http.StatusForbidden, "需要 Owner")
		return
	}
	if !validateForwardPath(r.URL) {
		writeErr(w, http.StatusBadRequest, "非法请求路径")
		return
	}
	item, ok := matchRouteURL(r.URL)
	if !ok {
		writeErr(w, http.StatusNotFound, "没有这个接口")
		return
	}
	isSSE := isSSEStreamRequest(r)
	if r.Method == http.MethodPost && (r.URL.Path == "/api/brain/briefing" || r.URL.Path == "/api/brain/review/ai") {
		item.timeout = sseStreamTimeout
	}
	action := auditAction(r.Method, r.URL.Path)
	auditTarget := r.URL.Path
	// 审计里的方法固定用客户端的原始方法：下面 HEAD 会被降级成 GET 转发，
	// 若用 r.Method 记结果，attempt 行是 HEAD、result 行却变成 GET，同一动作两行对不上。
	auditMethod := r.Method
	if action != "" {
		// D-09：先落「转发尝试」（pending，ok=false），转发结束再按真实响应追加 result。
		// 任何结果未知的时刻都不会出现 ok=true；审计库不可写时敏感动作照旧直接 503。
		if err := g.audit(r.Context(), Entry{
			Actor: principal.Name, Role: principal.Role, Action: action,
			Target: clip(r.URL.Path, 256), Phase: PhaseAttempt, Outcome: OutcomePending, Detail: r.Method,
		}); err != nil {
			writeErr(w, http.StatusServiceUnavailable, "审计写入失败")
			return
		}
	}
	proxy := g.proxy(item.name)
	if isSSE {
		proxy = g.sseProxy(item.name)
	}
	if proxy == nil {
		writeErr(w, http.StatusBadGateway, "上游未配置")
		g.recordResult(r.Context(), principal, action, auditTarget, auditMethod, http.StatusBadGateway)
		return
	}
	rewriteRoutePath(r.URL, item)
	// 身份与角色都由网关重写（Header.Set 覆盖浏览器直连伪造），
	// 下游敏感写操作据此做 Owner 判定（T7-02：backtest 审批三件套）。
	r.Header.Set("X-User", principal.Name)
	r.Header.Set("X-User-Role", principal.Role)
	// 登录令牌只给网关自己用；上游不校验它，带过去只会多一个泄漏点。
	r.Header.Del("Authorization")
	internalhttp.StripBrowserHeaders(r.Header)
	// D-10：HEAD 统一降级为 GET 转发。上游 kratos 只注册了 GET，HEAD 会落到 404；
	// 降级后由 net/http 负责丢弃响应体，客户端仍只拿到头与内容长度。
	if r.Method == http.MethodHead {
		r.Method = http.MethodGet
	}
	timeout := item.timeout
	var ctx context.Context
	var cancel context.CancelFunc
	if isSSE {
		if timeout < sseStreamTimeout {
			timeout = sseStreamTimeout
		}
		// 解除底层连接写超时，防止长 SSE 研判在 20s 处被断开返回 502。
		_ = http.NewResponseController(w).SetWriteDeadline(time.Time{})
		w.Header().Set("X-Accel-Buffering", "no")
		w.Header().Set("Cache-Control", "no-cache")
		// SSE 必须透传客户端断开/Abort 取消信号给上游 brain，立即释放 DGX Spark GPU 算力。
		ctx, cancel = context.WithTimeout(r.Context(), timeout)
	} else {
		ctx, cancel = context.WithTimeout(context.WithoutCancel(r.Context()), timeout)
	}
	defer cancel()
	if action == "" {
		proxy.ServeHTTP(w, r.WithContext(ctx))
		return
	}
	rec := &statusRecorder{ResponseWriter: w}
	proxy.ServeHTTP(rec, r.WithContext(ctx))
	// 结果写入不能复用请求 ctx（客户端断开/请求超时都会取消），单独给短超时。
	writeCtx, writeCancel := context.WithTimeout(context.WithoutCancel(r.Context()), 3*time.Second)
	defer writeCancel()
	g.recordResult(writeCtx, principal, action, auditTarget, auditMethod, rec.Status())
}

// recordResult 追加一条真实结果审计；status=0 表示上游未给出响应（未知，保持 pending）。
func (g *Gate) recordResult(ctx context.Context, p Principal, action, target, method string, status int) {
	if action == "" {
		return
	}
	outcome, ok, detail := OutcomeFailure, false, fmt.Sprintf("%s %d", method, status)
	switch {
	case status >= 200 && status < 300:
		// 只把 2xx 记为成功：3xx 表示上游没有真正执行（API 上游不产生重定向），
		// 记成 ok=true 会让审计把「没落地」的写动作报成已生效。
		outcome, ok = OutcomeSuccess, true
	case status == 0:
		outcome, detail = OutcomePending, method+" unknown"
	}
	if err := g.audit(ctx, Entry{
		Actor: p.Name, Role: p.Role, Action: action, Target: clip(target, 256),
		Phase: PhaseResult, Outcome: outcome, OK: ok, Detail: detail,
	}); err != nil && g.Log != nil {
		g.Log.Errorf("审计结果写入失败 action=%s target=%s: %v", action, target, err)
	}
}

// bearer 只验签名与有效期，不查账号状态。
func (g *Gate) bearer(r *http.Request) (Principal, bool) {
	header := r.Header.Get("Authorization")
	token := strings.TrimSpace(strings.TrimPrefix(header, "Bearer "))
	if token == "" || token == header {
		return Principal{}, false
	}
	p, err := Parse(g.Settings.Secret, token, g.now())
	return p, err == nil
}

// principal 返回当前操作者。改密、删号后旧令牌立即失效，角色以账号表为准。
func (g *Gate) principal(r *http.Request) (Principal, bool) {
	p, ok := g.bearer(r)
	if !ok {
		return Principal{}, false
	}
	p, err := resolvePrincipal(r.Context(), g.Settings.Users, g.credential, p)
	return p, err == nil
}

func (g *Gate) audit(ctx context.Context, e Entry) error {
	if g.Audit == nil || !g.Audit.Enabled() {
		if g.Log != nil && (e.Action == "login" || e.OK) {
			g.Log.Warnf("审计未启用，跳过 %s", e.Action)
		}
		if sensitive(e.Action) && e.Action != "login" {
			return errAuditOff
		}
		return nil
	}
	err := g.Audit.Write(ctx, e)
	if err != nil {
		auditWriteFailures.Inc()
	}
	return err
}

var errAuditOff = errString("audit disabled")

type errString string

func (e errString) Error() string { return string(e) }

func sensitive(action string) bool {
	if action == "trade.plan" || action == "backtest.dataset" || action == "research.job" {
		return true
	}
	switch action {
	case "login", "risk.mode", "risk.killswitch", "risk.killswitch.reset", "risk.params", "config.save",
		"config.password.change", "config.secret.clear",
		"trade.order", "trade.algo_order", "trade.cancel", "trade.algo_cancel", "trade.confirm", "trade.grant_live", "trade.revoke_live", "trade.cash_baseline", "trade.hitl", "trade.matrix_rebalance", "trade.reconcile_resolve",
		"strategy.approve", "strategy.reject", "strategy.rollback",
		"ops.backup", "ops.disposition", "ops.dead_letter_replay":
		return true
	default:
		return false
	}
}

func auditAction(method, path string) string {
	clean := strings.TrimRight(path, "/")
	if clean == "" {
		return ""
	}
	switch {
	case method == http.MethodPost && strings.HasPrefix(clean, "/api/backtest/research/"):
		return "research.job"
	case method == http.MethodPost && hasPathBoundary(clean, "/api/trade/plans"):
		return "trade.plan"
	case method == http.MethodPost && clean == "/api/backtest/datasets":
		return "backtest.dataset"
	case method == http.MethodPost && clean == "/api/risk/mode":
		return "risk.mode"
	case method == http.MethodPost && clean == "/api/risk/killswitch/reset":
		return "risk.killswitch.reset"
	case method == http.MethodPost && clean == "/api/risk/killswitch":
		return "risk.killswitch"
	case method == http.MethodPost && clean == "/api/risk/params":
		return "risk.params"
	case method == http.MethodPost && clean == "/api/trade/orders":
		return "trade.order"
	case method == http.MethodPost && clean == "/api/trade/algo/orders":
		return "trade.algo_order"
	case method == http.MethodPost && strings.HasPrefix(clean, "/api/trade/algo/orders/") && strings.HasSuffix(clean, "/cancel") && len(clean) > len("/api/trade/algo/orders/cancel"):
		return "trade.algo_cancel"
	// 下面几类此前没有留痕，或被后面的后缀规则误记成撤单（止盈止损规则、回测任务的 /cancel）。
	case method == http.MethodPost && hasPathBoundary(clean, "/api/trade/exit-rules"):
		return "trade.exit_rule"
	case method == http.MethodPost && clean == "/api/trade/reconcile":
		return "trade.reconcile"
	case method == http.MethodPost && clean == "/api/trade/roll":
		return "trade.roll"
	case method == http.MethodPost && hasPathBoundary(clean, "/api/risk/alert/rules"):
		return "risk.alert_rule"
	case method == http.MethodPost && hasPathBoundary(clean, "/api/backtest/tasks"):
		return "backtest.task"
	case method == http.MethodPost && hasPathBoundary(clean, "/api/datahub/sources"):
		return "datahub.source"
	case method == http.MethodPost && strings.HasSuffix(clean, "/cancel"):
		return "trade.cancel"
	case method == http.MethodPost && strings.HasSuffix(clean, "/confirm"):
		return "trade.confirm"
	// M13-T05：LIVE 放行/收权先写审计后转发（动作名与 trade biz.LiveGateAudit* 同源）；
	// 审计关闸时代理直接 503，绝不出现「未审计先放行」。
	case method == http.MethodPost && clean == "/api/trade/admission/live/grant":
		return "trade.grant_live"
	case method == http.MethodPost && clean == "/api/trade/admission/live/revoke":
		return "trade.revoke_live"
	// LIVE 资金基线种子同属「先写审计后转发」（与 grant/revoke 同纪律）；
	// owner 闸门由 forward 对所有非 GET 统一收口。
	case method == http.MethodPost && clean == "/api/trade/live/cash-baseline":
		return "trade.cash_baseline"
	// 解除对账停机等于恢复开仓，同样先写审计后转发。
	case method == http.MethodPost && clean == "/api/trade/live/reconcile/resolve":
		return "trade.reconcile_resolve"
	case method == http.MethodPost && hasPathBoundary(clean, "/api/trade/hitl"):
		return "trade.hitl"
	case method == http.MethodPost && clean == "/api/trade/matrix/rebalance-weights":
		return "trade.matrix_rebalance"
	case method == http.MethodPost && strings.Contains(clean, "/approve"):
		return "strategy.approve"
	case method == http.MethodPost && strings.Contains(clean, "/reject"):
		return "strategy.reject"
	case method == http.MethodPost && strings.Contains(clean, "/rollback"):
		return "strategy.rollback"
	default:
		return ""
	}
}

// sseStreamTimeout 要盖过智脑最长的一档：深度研判预算为 10 × analyze_timeout（默认 30 秒，共 300 秒），
// 另留 20 秒收尾。短于它时深度研判每次都会在第 180 秒被网关掐断再续跑。
const sseStreamTimeout = 320 * time.Second

func isSSEStreamRoute(path, accept string) bool {
	if strings.HasPrefix(path, "/api/brain/") && (strings.HasSuffix(path, "/stream") || strings.Contains(path, "/stream/")) {
		return true
	}
	return strings.HasPrefix(path, "/api/brain/") && strings.Contains(strings.ToLower(accept), "text/event-stream")
}

// RequestDeadline 保留原始客户端的取消链路。SSE 入口和反代使用同一判定。
func RequestDeadline(normal time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d := normal
			if isSSEStreamRequest(r) {
				d = sseStreamTimeout
			} else if r.Method == http.MethodPost && r.URL.Path == "/api/config/test" {
				// 测试连接使用 8 秒 HTTP 客户端，另留时间写入审计。
				d = 10 * time.Second
			}
			if d <= 0 {
				next.ServeHTTP(w, r)
				return
			}
			ctx, cancel := context.WithTimeout(r.Context(), d)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// isSSEStreamRequest 完整覆盖 brain 的 SSE 触发口径：
// /analyze/stream、/ask/stream、Accept: text/event-stream 以及
// /checkpoints/:thread_id/(resume|retry-missing)?stream=true。
func isSSEStreamRequest(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return false
	}
	raw := effectiveRawPath(r.URL)
	if isSSEStreamRoute(raw, r.Header.Get("Accept")) {
		return true
	}
	return strings.HasPrefix(raw, "/api/brain/") && strings.EqualFold(r.URL.Query().Get("stream"), "true")
}

func effectiveRawPath(u *url.URL) string {
	if u == nil {
		return ""
	}
	if u.RawPath != "" {
		return u.RawPath
	}
	return u.Path
}

// validateForwardPath 拒绝路径穿越（./..）、空段（//）、反斜杠与控制字符（含百分号转义形态），
// 防止绕过 Fail-Closed 审计或穿透到上游内部端点（/metrics、/internal/observability）。
func validateForwardPath(u *url.URL) bool {
	if u == nil || u.Path == "" || !strings.HasPrefix(u.Path, "/") {
		return false
	}
	raw := effectiveRawPath(u)
	if !strings.HasPrefix(raw, "/") {
		return false
	}
	for _, s := range []string{u.Path, raw} {
		for i := 0; i < len(s); i++ {
			b := s[i]
			if b == '\\' || b < 0x20 || b == 0x7f {
				return false
			}
		}
	}
	lowerRaw := strings.ToLower(raw)
	if strings.Contains(lowerRaw, "%5c") || strings.Contains(lowerRaw, "%00") {
		return false
	}
	if !segmentsClean(u.Path, false) || !segmentsClean(raw, true) {
		return false
	}
	return true
}

func segmentsClean(p string, unescape bool) bool {
	body := strings.TrimPrefix(p, "/")
	if body == "" {
		return false
	}
	parts := strings.Split(body, "/")
	for i, seg := range parts {
		if seg == "" {
			// 允许单个末尾斜杠（审计侧会做 TrimRight 归一），拒绝路径中段空段（//）。
			if i == len(parts)-1 && len(parts) > 1 {
				continue
			}
			return false
		}
		if seg == "." || seg == ".." {
			return false
		}
		if unescape {
			dec, err := url.PathUnescape(seg)
			if err != nil {
				return false
			}
			for j := 0; j < len(dec); j++ {
				if dec[j] == '\\' || dec[j] < 0x20 || dec[j] == 0x7f {
					return false
				}
			}
			for _, sub := range strings.Split(dec, "/") {
				if sub == "" || sub == "." || sub == ".." {
					return false
				}
			}
		}
	}
	return true
}

func hasPathBoundary(path, prefix string) bool {
	if strings.HasSuffix(prefix, "/") {
		return strings.HasPrefix(path, prefix)
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func (rt route) rewritePath(path string) string {
	return rt.join + strings.TrimPrefix(path, rt.trim)
}

func rewriteRoutePath(u *url.URL, item route) string {
	forwardPath := item.rewritePath(u.Path)
	u.Path = forwardPath
	if u.RawPath != "" {
		switch {
		case item.trim == "":
			u.RawPath = item.join + u.RawPath
		case hasPathBoundary(u.RawPath, item.trim):
			u.RawPath = item.join + strings.TrimPrefix(u.RawPath, item.trim)
		default:
			u.RawPath = ""
		}
	}
	return forwardPath
}

func matchRoute(path string) (route, bool) {
	if isSSEStreamRoute(path, "") {
		return route{name: "brain", prefix: "/api/brain/", trim: "/api/brain", join: "/v1/brain", timeout: sseStreamTimeout}, true
	}
	for _, item := range routes {
		if hasPathBoundary(path, item.prefix) {
			return item, true
		}
	}
	return route{}, false
}

// matchRouteURL 按未解码的 RawPath（若存在）匹配路由前缀，确保 %2F 不能伪造路径段边界，
// 同时保持路径参数内部的合法转义（如 /api/backtest/arena/entry/model%3Aqwen%2F7b）无损透传。
func matchRouteURL(u *url.URL) (route, bool) {
	if u == nil {
		return route{}, false
	}
	rt, ok := matchRoute(effectiveRawPath(u))
	if !ok {
		return route{}, false
	}
	if !hasPathBoundary(u.Path, rt.prefix) {
		return route{}, false
	}
	return rt, true
}

// routes 声明桌面端 /api/* 到各后端微服务的权威转发与前缀重写表（按顺序最先命中）：
//   - market   : /api/market/*   -> /v1/market/*   (含 V2: /auction/board, /microstructure/:symbol, /sector-roles, /regime/*, /lhb/seats)
//   - intel    : 升级路由原样透传 (/narratives, /events/*, /causal-graph*, /policy-diff, /holding-shock, /impact/*)；其余 /api/intel/* -> /v1/intel/*
//   - risk     : /api/risk/*     -> /risk/v1/*
//   - trade    : /api/trade/hitl/* 原样透传；其余 /api/trade/* -> /v1/trade/*
//     (含 V2: /matrix, /matrix/rebalance-weights, /etf-rotation, /t0/status, /playbooks, /cash-repo/plan,
//     /tca/live, /algo/plan, /algo/orders, /algo/orders/:parent_id/cancel)
//   - strategy : /api/strategy/* -> /v1/strategy/* (含 V2: /diagnose-drop, /attributions/:symbol)
//   - backtest : /api/backtest/* -> /v1/backtest/* (3m 超时；含 V2: /lifecycle, /tca, /metrics28, /arena/*, /what-if)
//   - brain    : /api/brain/*    -> /v1/brain/*    (SSE 320s 无缓冲透传；含 /analyze/stream, /ask/stream, /checkpoints/*)
//   - notify   : /api/notify/*   -> /notify/v1/*   (含 V2: /incidents*, /feishu/command)
//   - datahub  : /api/datahub/*  -> /v1/datahub/*  (3m 超时)
var routes = []route{
	{name: "market", prefix: "/api/market/", trim: "/api/market", join: "/v1/market", timeout: 20 * time.Second},
	// intel 升级路由在上游 intel_http.go 直接挂载在 /api/intel/*（非 /v1/intel/*），原样透传。
	{name: "intel", prefix: "/api/intel/narratives", trim: "", join: "", timeout: 20 * time.Second},
	{name: "intel", prefix: "/api/intel/events/", trim: "", join: "", timeout: 20 * time.Second},
	{name: "intel", prefix: "/api/intel/causal-graph", trim: "", join: "", timeout: 20 * time.Second},
	{name: "intel", prefix: "/api/intel/policy-diff", trim: "", join: "", timeout: 20 * time.Second},
	{name: "intel", prefix: "/api/intel/holding-shock", trim: "", join: "", timeout: 20 * time.Second},
	{name: "intel", prefix: "/api/intel/impact/", trim: "", join: "", timeout: 20 * time.Second},
	{name: "intel", prefix: "/api/intel/", trim: "/api/intel", join: "/v1/intel", timeout: 20 * time.Second},
	{name: "intel", prefix: "/api/kb/", trim: "/api/kb", join: "/v1/kb", timeout: 20 * time.Second},
	{name: "risk", prefix: "/api/risk/", trim: "/api/risk", join: "/risk/v1", timeout: 20 * time.Second},
	// trade HITL 路由在上游 desk.go 直接挂载在 /api/trade/hitl/*（非 /v1/trade/hitl/*），原样透传。
	{name: "trade", prefix: "/api/trade/hitl/", trim: "", join: "", timeout: 20 * time.Second},
	{name: "trade", prefix: "/api/trade/", trim: "/api/trade", join: "/v1/trade", timeout: 20 * time.Second},
	{name: "strategy", prefix: "/api/strategy/", trim: "/api/strategy", join: "/v1/strategy", timeout: 20 * time.Second},
	{name: "backtest", prefix: "/api/backtest/", trim: "/api/backtest", join: "/v1/backtest", timeout: 3 * time.Minute},
	{name: "brain", prefix: "/api/brain/", trim: "/api/brain", join: "/v1/brain", timeout: 20 * time.Second},
	{name: "notify", prefix: "/api/notify/", trim: "/api/notify", join: "/notify/v1", timeout: 20 * time.Second},
	// security/全市场 clist、macro/overseas 等采集常超过 20s；与 backtest 同级放宽
	{name: "datahub", prefix: "/api/datahub/", trim: "/api/datahub", join: "/v1/datahub", timeout: 3 * time.Minute},
}

func (g *Gate) initProxies() {
	g.once.Do(func() {
		g.proxies = map[string]*httputil.ReverseProxy{}
		g.sseProxies = map[string]*httputil.ReverseProxy{}
		for name, raw := range g.Settings.Upstreams {
			target, err := url.Parse(raw)
			if err != nil || target.Scheme == "" || target.Host == "" {
				continue
			}
			proxy := upstreamProxy(target)
			proxy.Transport = internalhttp.Transport(nil)
			proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
				WriteCORS(w, r, g.Settings)
				writeErr(w, http.StatusBadGateway, "服务不可用")
			}
			if g.Settings.Mode.Public() && publicScrubbed[name] {
				proxy.ModifyResponse = scrubResponse
			}
			g.proxies[name] = proxy

			sseProxy := upstreamProxy(target)
			// FlushInterval=-1 启用逐块无缓冲实时透传（SSE 必需）。
			sseProxy.FlushInterval = -1
			sseTransport := http.DefaultTransport.(*http.Transport).Clone()
			sseTransport.ResponseHeaderTimeout = sseStreamTimeout
			sseProxy.Transport = internalhttp.Transport(sseTransport)
			sseProxy.ModifyResponse = func(resp *http.Response) error {
				resp.Header.Set("X-Accel-Buffering", "no")
				resp.Header.Set("Cache-Control", "no-cache")
				return nil
			}
			sseProxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
				WriteCORS(w, r, g.Settings)
				writeErr(w, http.StatusBadGateway, "流式研判上游不可用")
			}
			g.sseProxies[name] = sseProxy
		}
	})
}

// upstreamProxy 把 Host 改成上游自己的地址。标准库默认保留浏览器访问网关时的 Host，
// 从局域网打开界面时它是 192.168.x.x，上游在未配令牌时只认本机 Host，会把正常请求拒掉。
func upstreamProxy(target *url.URL) *httputil.ReverseProxy {
	proxy := httputil.NewSingleHostReverseProxy(target)
	director := proxy.Director
	proxy.Director = func(r *http.Request) {
		director(r)
		r.Host = target.Host
	}
	return proxy
}

func (g *Gate) proxy(name string) *httputil.ReverseProxy {
	g.initProxies()
	return g.proxies[name]
}

func (g *Gate) sseProxy(name string) *httputil.ReverseProxy {
	g.initProxies()
	return g.sseProxies[name]
}

// clip 按字节截到 n，但只在字符边界落刀：PostgreSQL 拒收非法 UTF-8，
// 半个汉字会让整条审计（连同它守着的敏感动作）写入失败。
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func writeErr(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]string{"message": message})
}

func writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}
