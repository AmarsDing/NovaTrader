package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"server/pkg/appcfg"
	"server/pkg/internalhttp"
	"server/pkg/params"
	"server/pkg/secret"

	"golang.org/x/crypto/bcrypt"
)

// 本文件承载配置中心的三个运行期入口：
//   POST /api/config/password  改口令（校验当前口令、自增 pwd_epoch 吊销旧令牌）
//   GET  /api/config/security  运维只读区（主密钥指纹、生效来源、nt-mcp 状态）
//   POST /api/config/test      测试连接（Tushare/Tavily/模型/来源），值不落库不落日志
//
// 以及保存 app.ds.* 之后的 datahub 源开关重算。

// ---------- 改口令 ----------

func (g *Gate) configPassword(w http.ResponseWriter, r *http.Request) {
	principal, ok := g.principal(r)
	if !ok {
		writeErr(w, 401, "未登录")
		return
	}
	if !isOwner(principal.Role) {
		writeErr(w, 403, "当前是查看角色，不能改口令")
		return
	}
	store, ok := g.revisionStore()
	if !ok {
		writeErr(w, 503, "配置版本存储未就绪")
		return
	}
	var req struct {
		Base            *int   `json:"base_revision"`
		User            string `json:"user"`
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	d := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil {
		writeErr(w, 400, "请求不是有效 JSON")
		return
	}
	target := strings.TrimSpace(req.User)
	if target == "" {
		target = principal.Name
	}
	if target != principal.Name && !isOwner(principal.Role) {
		writeErr(w, 403, "只有所有者能改他人口令")
		return
	}
	users, err := g.effectiveUsers(r.Context())
	if err != nil {
		writeErr(w, 503, "参数读取失败，无法核验当前口令")
		return
	}
	self := target == principal.Name
	if self {
		// 拿到别人令牌的人不能在这里无限试当前口令。
		limitKey := "password|" + principal.Name
		if !g.takeLogin(w, r, principal.Name, []limitRule{{limitKey, LoginMaxFailures}}) {
			return
		}
		if _, ok := CheckPassword(users, principal.Name, req.CurrentPassword); !ok {
			writeErr(w, 400, "当前口令不正确")
			return
		}
		g.loginLimiter().Reset(limitKey)
	} else if !knownUser(users, target) {
		writeErr(w, 404, "账号不存在")
		return
	}
	if n := len([]rune(req.NewPassword)); n < 8 || n > 128 {
		writeErr(w, 400, "新口令需 8–128 个字符")
		return
	}
	if len(req.NewPassword) > maxPasswordBytes {
		writeErr(w, 400, fmt.Sprintf("新口令过长：最多 %d 字节（一个汉字占 3 字节）", maxPasswordBytes))
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(req.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		writeErr(w, 500, "生成口令哈希失败")
		return
	}
	current, err := store.ReadConfig(r.Context())
	if err != nil {
		writeErr(w, 503, "参数读取失败")
		return
	}
	if req.Base == nil {
		writeErr(w, 428, "保存需base_revision，请重新读取配置后提交")
		return
	}
	if *req.Base != current.Revision {
		writeErr(w, 409, "配置已被其他窗口或服务修改，请重新读取并核对变更")
		return
	}
	// 版本号自增：本账号所有旧令牌（含其它设备）立即失效。
	epoch, err := g.pwdEpoch(r.Context(), target)
	if err != nil {
		writeErr(w, 503, "参数读取失败")
		return
	}
	epoch++
	patch := map[string]string{
		PasswordHashKey(target): string(hash),
		PwdEpochKey(target):     strconv.FormatInt(epoch, 10),
	}
	if patch, err = params.ValidatePatch(current.Values, patch); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	// 审计先写；失败即拒绝（现状契约）。新旧口令都不进审计。
	if err := g.audit(r.Context(), Entry{Actor: principal.Name, Role: principal.Role, Action: "config.password.change", Target: clip(target, 64), OK: true, Detail: "epoch=" + strconv.FormatInt(epoch, 10)}); err != nil {
		writeErr(w, 503, "审计写入失败")
		return
	}
	saved, err := store.SaveConfig(r.Context(), *req.Base, patch)
	if err != nil {
		writeErr(w, 409, "配置版本冲突，请重新读取")
		return
	}
	// 口令哈希/版本号刚落库，本进程缓存必须立刻失效：否则同一窗口内用新口令登录仍按旧哈希校验。
	appcfg.Invalidate()
	if g.Settings.InitialPasswordFile != "" && isOwner(principal.Role) && self {
		if err := os.Remove(g.Settings.InitialPasswordFile); err != nil && !os.IsNotExist(err) && g.Log != nil {
			g.Log.Warnf("初始口令已作废，但文件未能删除：%v", err)
		}
	}
	extra := map[string]any{"pwd_epoch": epoch}
	// 改自己的口令后签发新令牌，避免前端立刻掉线；改他人则不代发。
	if self {
		role := principal.Role
		if u := findUser(users, target); u != nil {
			role = u.Role
		}
		if token, err := IssueWithEpoch(g.Settings.Secret, User{Name: target, Role: role, DisplayName: principal.Display}, epoch, g.now()); err == nil {
			extra["token"] = token
		}
	}
	g.writeConfig(w, r, store, saved, extra)
}

func (g *Gate) revisionStore() (RevisionStore, bool) {
	if g.Params == nil || !g.Params.Enabled() {
		return nil, false
	}
	store, ok := g.Params.(RevisionStore)
	return store, ok
}

func knownUser(users []User, name string) bool { return findUser(users, name) != nil }

func findUser(users []User, name string) *User {
	for i := range users {
		if users[i].Name == name {
			return &users[i]
		}
	}
	return nil
}

// ---------- 运维只读区 ----------

func (g *Gate) configSecurity(w http.ResponseWriter, r *http.Request) {
	principal, ok := g.principal(r)
	if !ok {
		writeErr(w, 401, "未登录")
		return
	}
	_ = principal
	var stored map[string]string
	if store, ok := g.revisionStore(); ok {
		if snap, err := store.ReadConfig(r.Context()); err == nil {
			stored = snap.Values
		}
	}
	// 密钥永不回显：这里只回「是否可用 / 指纹 / 来源 / 计数」。
	keySource, fingerprint, keyErr := secret.ConfigKeyStatus()
	plaintext := 0
	for k, v := range stored {
		if v != "" && params.Secret(k) && !secret.IsEncrypted(v) {
			plaintext++
		}
	}
	users := []map[string]any{}
	effective, usersErr := g.effectiveUsers(r.Context())
	for _, u := range effective {
		epoch, err := g.pwdEpoch(r.Context(), u.Name)
		if err != nil {
			usersErr = err
			break
		}
		users = append(users, map[string]any{
			"name":             u.Name,
			"role":             u.Role,
			"password_source":  g.passwordSource(r.Context(), u.Name),
			"password_default": IsDefaultPasswordHash(u.PasswordHash),
			"pwd_epoch":        epoch,
		})
	}
	metricsSet := MetricsToken() != ""
	metricsSource := "none"
	if metricsSet {
		if strings.TrimSpace(appcfg.Get(r.Context(), KeyMetricsToken)) != "" {
			metricsSource = "ui"
		} else {
			metricsSource = "env"
		}
	}
	origins := effectiveOrigins(g.Settings)
	originSource := "file"
	if v := strings.TrimSpace(appcfg.Get(r.Context(), KeyAllowedOrigins)); v != "" {
		originSource = "ui"
	} else if strings.TrimSpace(os.Getenv(EnvAllowedOrigins)) != "" {
		originSource = "env"
	}
	authOK := g.Settings.Validate() == nil
	authSource := "file"
	if strings.TrimSpace(os.Getenv(EnvAuthKey)) != "" {
		authSource = "env"
	}
	ntmcpOn := isTruthy(os.Getenv(EnvNTMCPEnabled))
	writeJSON(w, 200, map[string]any{
		"auth_key": map[string]any{
			"configured": g.Settings.Secret != "",
			"length":     len(g.Settings.Secret),
			"source":     authSource,
			"ok":         authOK,
			"editable":   false,
			"hint":       "令牌签名密钥必须先于配置库存在，只能在 .env / config.yaml 注入；界面只做观察者。",
		},
		"config_key": map[string]any{
			"fingerprint":       fingerprint,
			"source":            keySource,
			"ok":                keyErr == nil,
			"error":             errText(keyErr),
			"plaintext_secrets": plaintext,
			"decrypt_failures":  secret.DecryptFailures(),
			"hint":              "默认首启自动生成 secrets/appcfg.key；NT_CONFIG_KEY 手工注入优先。请与 NT_AUTH_KEY 一起备份，丢失后密文不可解。",
		},
		"users":           users,
		"users_error":     errText(usersErr),
		"metrics_token":   map[string]any{"set": metricsSet, "source": metricsSource},
		"allowed_origins": map[string]any{"values": origins, "source": originSource},
		"ntmcp":           map[string]any{"enabled": ntmcpOn, "token_configured": strings.TrimSpace(os.Getenv(EnvNTMCPToken)) != "", "requires_rebuild": true},
		"effective_order": []string{"ui", "env", "file"},
	})
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// ---------- 测试连接 ----------

var testLimiter = struct {
	sync.Mutex
	hits map[string][]time.Time
}{hits: map[string][]time.Time{}}

// allowTest 限制每人每分钟 10 次，避免连点打爆上游。
func allowTest(actor string, now time.Time) bool {
	testLimiter.Lock()
	defer testLimiter.Unlock()
	cut := now.Add(-time.Minute)
	list := testLimiter.hits[actor]
	kept := list[:0]
	for _, t := range list {
		if t.After(cut) {
			kept = append(kept, t)
		}
	}
	if len(kept) >= 10 {
		testLimiter.hits[actor] = kept
		return false
	}
	testLimiter.hits[actor] = append(kept, now)
	return true
}

type testResult struct {
	OK        bool   `json:"ok"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	LatencyMS int64  `json:"latency_ms"`
	CheckedAt string `json:"checked_at"`
}

func (g *Gate) configTest(w http.ResponseWriter, r *http.Request) {
	principal, ok := g.principal(r)
	if !ok {
		writeErr(w, 401, "未登录")
		return
	}
	if !isOwner(principal.Role) {
		writeErr(w, 403, "当前是查看角色，不能测试凭据")
		return
	}
	var req struct {
		Key        string `json:"key"`
		Value      string `json:"value"`
		Credential string `json:"credential"`
	}
	d := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	d.DisallowUnknownFields()
	if d.Decode(&req) != nil {
		writeErr(w, 400, "请求不是有效 JSON")
		return
	}
	key := strings.TrimSpace(req.Key)
	if !testableKey(key) {
		writeErr(w, 400, "该键不支持在线测试")
		return
	}
	if !allowTest(principal.Name, g.now()) {
		writeErr(w, 429, "测试过于频繁，请稍后再试")
		return
	}
	value := strings.TrimSpace(req.Value)
	if value == "" {
		value = g.storedPlain(r.Context(), key)
	}
	start := time.Now()
	res := g.runTest(r.Context(), key, value, strings.TrimSpace(req.Credential))
	res.LatencyMS = time.Since(start).Milliseconds()
	res.CheckedAt = g.now().UTC().Format(time.RFC3339)
	// 审计只记键、结果码与耗时，绝不记值。
	_ = g.audit(r.Context(), Entry{Actor: principal.Name, Role: principal.Role, Action: "config.test", Target: clip(key, 128), OK: res.OK, Detail: res.Code + " " + strconv.FormatInt(res.LatencyMS, 10) + "ms"})
	writeJSON(w, 200, res)
}

func testableKey(key string) bool {
	switch key {
	case "app.ds.tushare.token", "app.ds.tavily.token", KeyAllowedOrigins, KeyMetricsToken,
		"app.brain.large.url", "app.brain.small.url", "app.brain.large.key", "app.brain.small.key":
		return true
	}
	return false
}

// storedPlain 读取已存值并解密（仅进程内使用，不回显）。
func (g *Gate) storedPlain(ctx context.Context, key string) string {
	if g.Params == nil || !g.Params.Enabled() {
		return ""
	}
	rows, err := g.Params.LoadParams(ctx)
	if err != nil {
		return ""
	}
	raw := rows[key]
	if raw == "" {
		return ""
	}
	plain, err := secret.DecryptValue(raw)
	if err != nil {
		return ""
	}
	return plain
}

func (g *Gate) runTest(ctx context.Context, key, value, credential string) testResult {
	switch {
	case key == "app.ds.tushare.token":
		return testTushare(ctx, value)
	case key == "app.ds.tavily.token":
		return testTavily(ctx, value)
	case strings.HasPrefix(key, "app.brain.") && strings.HasSuffix(key, ".url"):
		tier := strings.TrimSuffix(strings.TrimPrefix(key, "app.brain."), ".url")
		// 已存的密钥只发给它原本配套的地址。请求里换了地址又没一并给出密钥时不带密钥测，
		// 否则拿到一个登录态就能把密钥骗到任意服务器（界面上从不回显的值）。
		withheld := false
		if credential == "" && g.storedPlain(ctx, "app.brain."+tier+".key") != "" {
			if sameOrigin(value, g.storedPlain(ctx, "app.brain."+tier+".url")) {
				credential = g.storedPlain(ctx, "app.brain."+tier+".key")
			} else {
				withheld = true
			}
		}
		res := probeModel(ctx, value, credential, g.storedPlain(ctx, "app.brain."+tier+".model"))
		if withheld {
			if res.Code == "401" || res.Code == "403" {
				res.Code = "key_required"
			}
			res.Message += "（地址与已保存的不同，未使用已保存的密钥；要连密钥一起测，请重新填写密钥）"
		}
		return res
	case strings.HasPrefix(key, "app.brain.") && strings.HasSuffix(key, ".key"):
		tier := strings.TrimSuffix(strings.TrimPrefix(key, "app.brain."), ".key")
		return probeModel(ctx, g.storedPlain(ctx, "app.brain."+tier+".url"), value, g.storedPlain(ctx, "app.brain."+tier+".model"))
	case key == KeyAllowedOrigins:
		return testOrigins(value)
	case key == KeyMetricsToken:
		return testMetricsToken(value)
	}
	return testResult{Code: "unsupported", Message: "该键不支持在线测试"}
}

// sameOrigin 比较两个地址的协议、主机与端口；默认端口与显式写出等价。
func sameOrigin(a, b string) bool {
	origin := func(raw string) string {
		u, err := url.Parse(strings.TrimSpace(raw))
		if err != nil || u.Hostname() == "" {
			return ""
		}
		port := u.Port()
		if port == "" {
			port = map[string]string{"http": "80", "https": "443"}[strings.ToLower(u.Scheme)]
		}
		return strings.ToLower(u.Scheme+"://"+u.Hostname()) + ":" + port
	}
	x := origin(a)
	return x != "" && x == origin(b)
}

var errBlockedAddress = errString("address not allowed")

// testHTTPClient 不跟随跳转（目标可以借 302 把请求引到内网），并在解析出 IP 之后
// 拒绝链路本地与组播地址：云主机的元数据服务就在 169.254.169.254。
// 私网与回环要保留，模型服务本来就跑在本机或局域网。
func testHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			return errBlockedAddress
		}
		return nil
	}}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = dialer.DialContext
	transport.DisableKeepAlives = true
	return &http.Client{
		Timeout:       8 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func doJSON(ctx context.Context, method, raw string, headers map[string]string, body any) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, 0, err
		}
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, reader)
	if err != nil {
		return nil, 0, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	res, err := testHTTPClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	out, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	return out, res.StatusCode, err
}

func testTushare(ctx context.Context, token string) testResult {
	if token == "" {
		return testResult{Code: "missing", Message: "未填写令牌"}
	}
	today := time.Now().Format("20060102")
	payload := map[string]any{
		"api_name": "trade_cal",
		"token":    token,
		"params":   map[string]string{"exchange": "SSE", "start_date": today, "end_date": today},
		"fields":   "exchange,cal_date,is_open",
	}
	body, status, err := doJSON(ctx, http.MethodPost, "http://api.tushare.pro", nil, payload)
	if err != nil {
		if isTimeout(err) {
			return testResult{Code: "timeout", Message: "8 秒内无响应，检查服务器出网或代理"}
		}
		return testResult{Code: "network", Message: "无法连接 Tushare：" + shortErr(err)}
	}
	if status >= 500 {
		return testResult{Code: "upstream_" + strconv.Itoa(status), Message: "Tushare 上游故障，稍后重试"}
	}
	var out struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data *struct {
			Items [][]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return testResult{Code: "bad_response", Message: "返回不是预期的 JSON，检查网络是否被劫持"}
	}
	switch out.Code {
	case 0:
		if out.Data == nil || len(out.Data.Items) == 0 {
			return testResult{Code: "empty", Message: "令牌可用，但 trade_cal 未返回数据"}
		}
		return testResult{OK: true, Code: "ok", Message: "令牌可用，已取到交易日历"}
	case 40101:
		return testResult{Code: "40101", Message: "令牌无效或已过期，请到 Tushare 个人页重新复制"}
	case 40203:
		return testResult{Code: "40203", Message: "该接口积分/权限不足，需要在 Tushare 提升积分或换有权限的令牌"}
	default:
		msg := strings.TrimSpace(out.Msg)
		if msg == "" {
			msg = "Tushare 返回错误"
		}
		return testResult{Code: strconv.Itoa(out.Code), Message: translateTushare(msg)}
	}
}

func translateTushare(msg string) string {
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "token") && (strings.Contains(lower, "invalid") || strings.Contains(lower, "expire")):
		return "令牌无效或已过期"
	case strings.Contains(msg, "积分") || strings.Contains(msg, "权限"):
		return "该接口积分/权限不足"
	case strings.Contains(lower, "frequency") || strings.Contains(msg, "频繁"):
		return "调用过于频繁，稍后再试"
	}
	return msg
}

func testTavily(ctx context.Context, token string) testResult {
	if token == "" {
		return testResult{Code: "missing", Message: "未填写密钥"}
	}
	body, status, err := doJSON(ctx, http.MethodPost, "https://api.tavily.com/search", map[string]string{
		"Authorization": "Bearer " + token,
	}, map[string]any{"query": "ping", "max_results": 1})
	if err != nil {
		if isTimeout(err) {
			return testResult{Code: "timeout", Message: "8 秒内无响应，检查服务器出网"}
		}
		return testResult{Code: "network", Message: "无法连接 Tavily：" + shortErr(err)}
	}
	switch {
	case status == 200 || status == 201:
		_ = body
		return testResult{OK: true, Code: "ok", Message: "密钥可用"}
	case status == 401 || status == 403:
		return testResult{Code: strconv.Itoa(status), Message: "密钥无效或已失效"}
	case status == 429:
		return testResult{Code: "429", Message: "额度用尽或触发限流，稍后再试"}
	case status >= 500:
		return testResult{Code: "upstream_" + strconv.Itoa(status), Message: "Tavily 上游故障，稍后重试"}
	default:
		return testResult{Code: strconv.Itoa(status), Message: "Tavily 返回 HTTP " + strconv.Itoa(status)}
	}
}

func testModelEndpoint(ctx context.Context, rawURL, key string) testResult {
	return probeModel(ctx, rawURL, key, "")
}

// 方舟 Agent Plan 的套餐密钥可调用对话，但不一定有查询模型目录的权限。
// 仅对确切的套餐端点发最小探测请求，不附带用户文本、行情或持仓。
func modelProbe(rawURL, model string) (string, string, any) {
	if rawURL == "https://ark.cn-beijing.volces.com/api/plan/v3" && strings.TrimSpace(model) != "" {
		return http.MethodPost, rawURL + "/chat/completions", map[string]any{
			"model": model, "max_tokens": 16,
			"messages": []map[string]string{{"role": "user", "content": "Reply OK."}},
		}
	}
	return http.MethodGet, rawURL + "/models", nil
}

func probeModel(ctx context.Context, rawURL, key, model string) testResult {
	rawURL = strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if rawURL == "" {
		return testResult{Code: "missing", Message: "未填写模型地址"}
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return testResult{Code: "bad_url", Message: "地址需为 http(s)://host[:port]/v1"}
	}
	headers := map[string]string{}
	if key != "" {
		headers["Authorization"] = "Bearer " + key
	}
	method, target, payload := modelProbe(rawURL, model)
	body, status, err := doJSON(ctx, method, target, headers, payload)
	if err != nil {
		if isTimeout(err) {
			return testResult{Code: "timeout", Message: "8 秒内无响应，检查地址与出网"}
		}
		return testResult{Code: "network", Message: "无法连接模型服务：" + shortErr(err)}
	}
	switch {
	case status == 200:
		if method == http.MethodPost {
			var reply struct {
				Choices []json.RawMessage `json:"choices"`
			}
			if json.Unmarshal(body, &reply) != nil || len(reply.Choices) == 0 {
				return testResult{Code: "invalid", Message: "未收到有效的对话接口响应"}
			}
			return testResult{OK: true, Code: "ok", Message: "Agent Plan 对话接口可用，已用保存的模型完成短请求"}
		}
		return testResult{OK: true, Code: "ok", Message: "地址可达且鉴权通过"}
	case status == 401 || status == 403:
		return testResult{Code: strconv.Itoa(status), Message: "密钥不匹配或无权限"}
	case status == 404:
		if method == http.MethodPost {
			return testResult{Code: "404", Message: "对话接口或保存的模型不可用"}
		}
		return testResult{Code: "404", Message: "地址不是 OpenAI 兼容端点（缺少 /v1/models）"}
	case status >= 500:
		return testResult{Code: "upstream_" + strconv.Itoa(status), Message: "模型服务内部错误"}
	default:
		return testResult{Code: strconv.Itoa(status), Message: "模型服务返回 HTTP " + strconv.Itoa(status)}
	}
}

func testOrigins(raw string) testResult {
	list := splitOrigins(raw)
	if len(list) == 0 {
		return testResult{OK: true, Code: "empty", Message: "留空时将只放行同源与回环地址"}
	}
	for _, item := range list {
		u, err := url.Parse(item)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return testResult{Code: "bad_origin", Message: "不是合法 origin：" + item + "（需 scheme://host[:port]，不带路径）"}
		}
	}
	return testResult{OK: true, Code: "ok", Message: "共 " + strconv.Itoa(len(list)) + " 项，格式合法"}
}

func testMetricsToken(value string) testResult {
	if value == "" {
		return testResult{Code: "missing", Message: "未填写令牌"}
	}
	if len(value) < 16 {
		return testResult{Code: "weak", Message: "令牌太短，建议至少 16 位随机字符"}
	}
	if strings.ContainsAny(value, " \t\r\n") {
		return testResult{Code: "bad_token", Message: "令牌不能含空白"}
	}
	return testResult{OK: true, Code: "ok", Message: "格式可用；保存后由 /metrics 校验"}
}

func isTimeout(err error) bool {
	type timeout interface{ Timeout() bool }
	if t, ok := err.(timeout); ok && t.Timeout() {
		return true
	}
	return strings.Contains(strings.ToLower(err.Error()), "timeout")
}

// shortErr 只保留错误类别，避免把带凭据的 URL 写进响应或日志。
func shortErr(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, "://"); i >= 0 {
		msg = msg[:i]
	}
	return clip(msg, 80)
}

// ---------- 保存 app.ds.* 后的数据源重算 ----------

var tokenEnv = map[string]string{
	"tushare":     "TUSHARE_TOKEN",
	"tavily":      "TAVILY_API_KEY",
	"openbb_fred": "FRED_API_KEY",
}

// reloadSources 把保存后的源开关推给 datahub，让启动期「缺令牌即 disabled」的标记
// 按新值重算。失败不回滚保存（配置已落库），只在响应里说明「待数据源重读」。
func (g *Gate) reloadSources(ctx context.Context, saved params.Snapshot, patch map[string]string) map[string]any {
	srcs := map[string]bool{}
	for k := range patch {
		if !strings.HasPrefix(k, "app.ds.") {
			continue
		}
		rest := strings.TrimPrefix(k, "app.ds.")
		if i := strings.Index(rest, "."); i > 0 {
			srcs[rest[:i]] = true
		}
	}
	if len(srcs) == 0 {
		return nil
	}
	base := strings.TrimRight(strings.TrimSpace(g.Settings.Upstreams["datahub"]), "/")
	names := make([]string, 0, len(srcs))
	for src := range srcs {
		names = append(names, src)
	}
	sort.Strings(names)
	out := map[string]any{"attempted": base != "", "updated": []string{}, "pending": []string{}, "failed": []string{}}
	if base == "" {
		out["message"] = "已保存；数据源地址未知，待服务重读"
		return out
	}
	client := internalhttp.Client(3 * time.Second)
	for _, src := range names {
		on := true
		if v, ok := saved.Values["app.ds."+src+".on"]; ok {
			on = strings.EqualFold(strings.TrimSpace(v), "true")
		}
		if on {
			if envName, need := tokenEnv[src]; need {
				token := strings.TrimSpace(saved.Values["app.ds."+src+".token"])
				if token == "" {
					token = strings.TrimSpace(os.Getenv(envName))
				}
				if token == "" {
					out["pending"] = append(out["pending"].([]string), src)
					continue
				}
			}
		}
		body, err := json.Marshal(map[string]bool{"enabled": on})
		if err != nil {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/v1/datahub/sources/"+url.PathEscape(src)+"/enabled", bytes.NewReader(body))
		if err != nil {
			out["failed"] = append(out["failed"].([]string), src)
			continue
		}
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			out["failed"] = append(out["failed"].([]string), src)
			continue
		}
		_, _ = io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode >= 300 {
			out["failed"] = append(out["failed"].([]string), src)
			continue
		}
		out["updated"] = append(out["updated"].([]string), src)
	}
	if len(out["failed"].([]string)) > 0 || len(out["pending"].([]string)) > 0 {
		out["message"] = "已保存；部分数据源待重读后才生效"
	} else {
		out["message"] = "已保存，数据源状态已重算"
	}
	return out
}
