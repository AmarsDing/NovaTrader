package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"server/pkg/params"
	"server/pkg/privatefile"
	"server/pkg/secret"
)

type flakyParams struct {
	*memParams
	down bool
}

func (f *flakyParams) LoadParams(ctx context.Context) (map[string]string, error) {
	if f.down {
		return nil, errors.New("db down")
	}
	return f.memParams.LoadParams(ctx)
}

func getAs(t *testing.T, g *Gate, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, req)
	return rec
}

// 库读不到时不能退回配置文件里的旧口令，也不能让改密前的令牌复活。
func TestCredentialsFailClosedWhenStoreUnreadable(t *testing.T) {
	gate, store, _ := newAccessGate(t)
	flaky := &flakyParams{memParams: store}
	gate.Params = flaky
	old := login(t, gate, "ada", "pw")
	res := postJSON(t, gate, "/api/config/password", `{"base_revision":0,"current_password":"pw","new_password":"newpw-123"}`, old)
	if res.Code != http.StatusOK {
		t.Fatalf("改密 %d %s", res.Code, res.Body)
	}
	var changed struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &changed); err != nil {
		t.Fatal(err)
	}

	check := func(stage string) {
		t.Helper()
		for _, password := range []string{"pw", "newpw-123"} {
			if res := postJSON(t, gate, "/api/v1/login", `{"user_name":"ada","password":"`+password+`"}`, ""); res.Code != http.StatusServiceUnavailable {
				t.Errorf("%s：口令无法核验时登录应 503，实际 %d %s", stage, res.Code, res.Body)
			}
		}
		for _, token := range []string{old, changed.Token} {
			if res := getAs(t, gate, "/api/config/schema", token); res.Code != http.StatusServiceUnavailable {
				t.Errorf("%s：令牌状态无法确认时应 503，实际 %d", stage, res.Code)
			}
		}
	}
	flaky.down = true
	check("读库失败")
	flaky.down, store.on = false, false
	check("启动时没连上库")

	store.on = true
	if res := getAs(t, gate, "/api/config/schema", old); res.Code != http.StatusUnauthorized {
		t.Fatalf("恢复后旧令牌应 401，实际 %d", res.Code)
	}
	if res := getAs(t, gate, "/api/config/schema", changed.Token); res.Code != http.StatusOK {
		t.Fatalf("恢复后新令牌应可用，实际 %d", res.Code)
	}
	login(t, gate, "ada", "newpw-123")
}

// 账号表是角色的唯一依据：删号即失效，降权即按新角色。
func TestTokenFollowsCurrentAccount(t *testing.T) {
	gate, _, _ := newAccessGate(t)
	token := login(t, gate, "ada", "pw")
	gate.Settings.Users[0].Role = "viewer"
	if res := putJSON(t, gate, "/api/config", `{"base_revision":0,"values":{}}`, token); res.Code != http.StatusForbidden {
		t.Fatalf("降权后写配置应 403，实际 %d", res.Code)
	}
	gate.Settings.Users = gate.Settings.Users[1:]
	if res := getAs(t, gate, "/api/config/schema", token); res.Code != http.StatusUnauthorized {
		t.Fatalf("删号后应 401，实际 %d", res.Code)
	}
	if AllowSocket(gate.Settings, token, gate.now()) {
		t.Fatal("删号后不应能建立长连接")
	}
}

func TestLoginLimitCoversUsernameRotation(t *testing.T) {
	gate, _, _ := newAccessGate(t)
	blocked := 0
	for i := 0; i < LoginMaxPerIP+10; i++ {
		body := `{"user_name":"u` + strings.Repeat("x", i+1) + `","password":"x"}`
		if postJSON(t, gate, "/api/v1/login", body, "").Code == http.StatusTooManyRequests {
			blocked++
		}
	}
	if blocked != 10 {
		t.Fatalf("同一地址换账号试应在 %d 次后被挡，实际挡下 %d 次", LoginMaxPerIP, blocked)
	}
}

// 登录成功过的设备有自己的额度：同一出口地址上的陌生人试错不能把本人锁在门外。
func TestKnownDeviceNotLockedByOthers(t *testing.T) {
	gate, _, _ := newAccessGate(t)
	res := postJSON(t, gate, "/api/v1/login", `{"user_name":"bob","password":"pw"}`, "")
	var body struct {
		Device string `json:"device"`
		Token  string `json:"token"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil || body.Device == "" {
		t.Fatalf("登录应返回设备凭证：%v %s", err, res.Body)
	}
	for i := 0; i < LoginMaxFailures; i++ {
		postJSON(t, gate, "/api/v1/login", `{"user_name":"bob","password":"x"}`, "")
	}
	if res := postJSON(t, gate, "/api/v1/login", `{"user_name":"bob","password":"pw"}`, ""); res.Code != http.StatusTooManyRequests {
		t.Fatalf("陌生来源应已锁定，实际 %d", res.Code)
	}
	with := func(user, password, device string) int {
		return postJSON(t, gate, "/api/v1/login", `{"user_name":"`+user+`","password":"`+password+`","device":"`+device+`"}`, "").Code
	}
	if code := with("bob", "pw", body.Device); code != http.StatusOK {
		t.Fatalf("已认设备应能登录，实际 %d", code)
	}
	// 设备凭证不能互相冒用，也不能当令牌用；登录令牌反过来也不能当设备凭证。
	if id := deviceID(gate.Settings.Secret, body.Device, "ada", gate.now()); id != "" {
		t.Fatal("设备凭证不应跨账号有效")
	}
	if _, err := Parse(gate.Settings.Secret, body.Device, gate.now()); err == nil {
		t.Fatal("设备凭证不应能当登录令牌")
	}
	if id := deviceID(gate.Settings.Secret, body.Token, "bob", gate.now()); id != "" {
		t.Fatal("登录令牌不应能当设备凭证")
	}
	for i := 0; i < LoginMaxFailures; i++ {
		with("bob", "x", body.Device)
	}
	if code := with("bob", "pw", body.Device); code != http.StatusTooManyRequests {
		t.Fatalf("设备自身也有失败上限，实际 %d", code)
	}
}

func TestClientIPTrustsOnlyConfiguredProxies(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	req.RemoteAddr = "10.0.0.2:5555"
	req.Header.Set("X-Forwarded-For", "1.1.1.1, 203.0.113.9, 10.0.0.3")
	if got := clientIP(req, nil); got != "10.0.0.2" {
		t.Fatalf("未配置可信代理时不能采信转发头：%s", got)
	}
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24")}
	if got := clientIP(req, trusted); got != "203.0.113.9" {
		t.Fatalf("应取最右侧的非代理地址：%s", got)
	}
	if _, err := parsePrefixes("10.0.0.1, nope"); err == nil {
		t.Fatal("写错的代理地址应报错")
	}
}

// 已存的模型密钥只能发往它原本配套的地址。
func TestConfigTestKeepsStoredKeyAtItsOwnAddress(t *testing.T) {
	var seen []string
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Header.Get("Authorization"))
		if strings.HasPrefix(r.URL.Path, "/redirect") {
			http.Redirect(w, r, "/landed", http.StatusFound)
		}
	})
	home, other := httptest.NewServer(handler), httptest.NewServer(handler)
	defer home.Close()
	defer other.Close()
	gate, store, _ := newAccessGate(t)
	enc, err := secret.EncryptValue("STORED")
	if err != nil {
		t.Fatal(err)
	}
	store.rows["app.brain.large.key"] = enc
	store.rows["app.brain.large.url"] = home.URL + "/v1"
	token := login(t, gate, "ada", "pw")
	run := func(body string) string {
		seen = nil
		if res := postJSON(t, gate, "/api/config/test", body, token); res.Code != http.StatusOK {
			t.Fatalf("test %d %s", res.Code, res.Body)
		}
		return strings.Join(seen, "|")
	}
	if got := run(`{"key":"app.brain.large.url","value":"` + other.URL + `/v1"}`); got != "" {
		t.Fatalf("换地址测试不应带已存密钥：%q", got)
	}
	if got := run(`{"key":"app.brain.large.url","value":"` + home.URL + `/other"}`); got != "Bearer STORED" {
		t.Fatalf("原地址测试应带已存密钥：%q", got)
	}
	if got := run(`{"key":"app.brain.large.url","value":"` + other.URL + `","credential":"typed"}`); got != "Bearer typed" {
		t.Fatalf("应使用请求里给出的密钥：%q", got)
	}
	if got := run(`{"key":"app.brain.large.url","value":"` + home.URL + `/redirect"}`); strings.Contains(got, "|") {
		t.Fatalf("不应跟随跳转：%q", got)
	}
	// 保存同样不能把旧密钥配给新地址。
	if res := putJSON(t, gate, "/api/config", `{"base_revision":0,"values":{"app.brain.large.url":"`+other.URL+`/v1"}}`, token); res.Code != http.StatusBadRequest {
		t.Fatalf("只换地址不重填密钥应 400，实际 %d", res.Code)
	}
	if res := putJSON(t, gate, "/api/config", `{"base_revision":0,"values":{"app.brain.large.url":"`+other.URL+`/v1","app.brain.large.key":"new-key"}}`, token); res.Code != http.StatusOK {
		t.Fatalf("地址与密钥一起换应放行，实际 %d %s", res.Code, res.Body)
	}
}

func TestConfigTestRefusesMetadataAddress(t *testing.T) {
	res := testModelEndpoint(context.Background(), "http://169.254.169.254/latest", "")
	if res.OK || res.Code != "network" {
		t.Fatalf("链路本地地址应被拒绝：%+v", res)
	}
}

// LIVE 放行与收权：上游按「转发前已有本人的尝试行」核验，网关必须在转发前写好它。
func TestLiveGateAuditPrecedesForward(t *testing.T) {
	gate, _, audit := newAccessGate(t)
	var missing []string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := "trade.grant_live"
		if strings.HasSuffix(r.URL.Path, "revoke") {
			action = "trade.revoke_live"
		}
		for _, e := range audit.rows {
			if e.Action == action && e.Actor == r.Header.Get("X-User") && e.Phase == PhaseAttempt {
				if r.Header.Get("Authorization") != "" {
					missing = append(missing, "登录令牌不应转给上游")
				}
				return
			}
		}
		missing = append(missing, action)
	}))
	defer up.Close()
	gate.Settings.Upstreams["trade"] = up.URL
	token := login(t, gate, "ada", "pw")
	for _, verb := range []string{"grant", "revoke"} {
		if res := postJSON(t, gate, "/api/trade/admission/live/"+verb, `{}`, token); res.Code != http.StatusOK {
			t.Fatalf("%s %d", verb, res.Code)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("转发时缺少尝试留痕：%v", missing)
	}
}

func TestReconcileResolveNeedsAudit(t *testing.T) {
	gate, _, _ := newAccessGate(t)
	token := login(t, gate, "ada", "pw")
	gate.Audit = nil
	if res := postJSON(t, gate, "/api/trade/live/reconcile/resolve", `{}`, token); res.Code != http.StatusServiceUnavailable {
		t.Fatalf("审计不可用时解除对账停机应 503，实际 %d", res.Code)
	}
}

func TestClipKeepsValidUTF8(t *testing.T) {
	for n := 0; n <= 12; n++ {
		if got := clip("重a试b", n); !utf8.ValidString(got) || len(got) > n {
			t.Fatalf("clip(%d)=%q", n, got)
		}
	}
}

type versionedParams struct {
	*memParams
	old params.Snapshot
}

func (v *versionedParams) VersionConfig(context.Context, int) (params.Snapshot, error) {
	return v.old, nil
}
func (v *versionedParams) RollbackConfig(ctx context.Context, _, _ int) (params.Snapshot, error) {
	v.rows = params.RollbackValues(v.rows, v.old.Values)
	v.revision++
	return v.ReadConfig(ctx)
}

// 改过口令后仍能回滚配置，且口令与令牌版本号不跟着退。
func TestRollbackAfterPasswordChange(t *testing.T) {
	gate, store, _ := newAccessGate(t)
	store.rows["m06.select_score"] = "75"
	old, _ := store.ReadConfig(context.Background())
	versioned := &versionedParams{memParams: store, old: old}
	gate.Params = versioned
	first := login(t, gate, "ada", "pw")
	res := postJSON(t, gate, "/api/config/password", `{"base_revision":0,"current_password":"pw","new_password":"newpw-123"}`, first)
	var body struct{ Token string }
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	store.rows["m06.select_score"] = "80"
	if res := postJSON(t, gate, "/api/config/rollback", `{"base_revision":1,"target_revision":1}`, body.Token); res.Code != http.StatusOK {
		t.Fatalf("回滚 %d %s", res.Code, res.Body)
	}
	if store.rows["m06.select_score"] != "75" || store.rows["app.auth.ada.pwd_epoch"] != "1" {
		t.Fatalf("回滚结果不对：%v", store.rows)
	}
	if res := getAs(t, gate, "/api/config/schema", first); res.Code != http.StatusUnauthorized {
		t.Fatalf("回滚后已吊销令牌不应复活，实际 %d", res.Code)
	}
	if res := putJSON(t, gate, "/api/config", `{"base_revision":2,"values":{"app.auth.ada.pwd_epoch":"0"}}`, body.Token); res.Code != http.StatusBadRequest {
		t.Fatalf("不允许直接改令牌版本号，实际 %d", res.Code)
	}
}

// 公开默认口令的账号：能看、能改口令、能紧急停止，其它写操作一律拒绝。
func TestDefaultPasswordIsReadOnly(t *testing.T) {
	gate, _, _ := newAccessGate(t)
	hits := 0
	up := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits++ }))
	defer up.Close()
	gate.Settings.Upstreams["trade"], gate.Settings.Upstreams["risk"] = up.URL, up.URL
	token := login(t, gate, "ada", "pw")
	gate.Settings.Users[0].PasswordHash = defaultAdminHash
	if res := postJSON(t, gate, "/api/trade/orders", `{}`, token); res.Code != http.StatusForbidden || hits != 0 {
		t.Fatalf("默认口令下单应 403，实际 %d，上游被调 %d 次", res.Code, hits)
	}
	if res := postJSON(t, gate, "/api/risk/killswitch", `{}`, token); res.Code != http.StatusOK {
		t.Fatalf("紧急停止不应被挡，实际 %d", res.Code)
	}
	gate.Settings.AllowDefaultPassword = true
	if res := postJSON(t, gate, "/api/trade/orders", `{}`, token); res.Code != http.StatusOK {
		t.Fatalf("本机自测放开后应可下单，实际 %d", res.Code)
	}
}

func TestInitialPasswordFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secrets", "initial")
	make := func() Settings {
		return BuildSettings(FileConfig{Users: []User{{Name: "admin", Role: "owner"}, {Name: "viewer", Role: "viewer"}}}, "", "secret")
	}
	first, second := make(), make()
	if got, err := EnsureInitialPassword(&first, path); err != nil || got != path {
		t.Fatalf("%q %v", got, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	password := strings.TrimSpace(string(raw))
	if len(password) < 16 || !privatefile.Protected(path) {
		t.Fatalf("初始口令强度或文件权限不对：len=%d mode=%v", len(password), info.Mode())
	}
	if _, err := EnsureInitialPassword(&second, path); err != nil {
		t.Fatal(err)
	}
	if _, ok := CheckPassword(second.Users, "admin", password); !ok {
		t.Fatal("重启后初始口令应保持不变")
	}
	if _, ok := CheckPassword(first.Users, "viewer", ""); ok {
		t.Fatal("没有口令的账号不能登录")
	}
	third := make()
	third.Users[0].PasswordHash = "$2a$10$x"
	if got, err := EnsureInitialPassword(&third, path); err != nil || got != "" {
		t.Fatalf("已有口令时不应再生成：%q %v", got, err)
	}
}

func TestPasswordChangeLimits(t *testing.T) {
	gate, _, _ := newAccessGate(t)
	token := login(t, gate, "ada", "pw")
	long := strings.Repeat("长", 25)
	if res := postJSON(t, gate, "/api/config/password", `{"base_revision":0,"current_password":"pw","new_password":"`+long+`"}`, token); res.Code != http.StatusBadRequest {
		t.Fatalf("超过 bcrypt 上限应 400，实际 %d", res.Code)
	}
	last := 0
	for i := 0; i <= LoginMaxFailures; i++ {
		last = postJSON(t, gate, "/api/config/password", `{"base_revision":0,"current_password":"nope","new_password":"newpw-123"}`, token).Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("连续试当前口令应 429，实际 %d", last)
	}
}

func TestLimiterCountsConcurrentAttempts(t *testing.T) {
	now := time.Date(2026, 1, 5, 9, 30, 0, 0, time.UTC)
	l := NewLoginLimiter(func() time.Time { return now })
	allowed := 0
	for i := 0; i < 50; i++ { // 结果都还没回来，额度已经先占掉
		if _, ok, _ := l.Take("k", LoginMaxFailures); ok {
			allowed++
		}
	}
	if allowed != LoginMaxFailures {
		t.Fatalf("并发放行 %d 次", allowed)
	}
	now = now.Add(LoginLockDuration + time.Second)
	if _, ok, _ := l.Take("k", LoginMaxFailures); !ok {
		t.Fatal("锁定期满应恢复")
	}
}

func TestAuditActionCoversStateChanges(t *testing.T) {
	for path, want := range map[string]string{
		"/api/trade/exit-rules":             "trade.exit_rule",
		"/api/trade/exit-rules/7/cancel":    "trade.exit_rule",
		"/api/trade/orders/c1/cancel":       "trade.cancel",
		"/api/backtest/tasks/3/cancel":      "backtest.task",
		"/api/risk/alert/rules/delete":      "risk.alert_rule",
		"/api/datahub/sources/sina/enabled": "datahub.source",
		"/api/trade/live/reconcile/resolve": "trade.reconcile_resolve",
	} {
		if got := auditAction(http.MethodPost, path); got != want {
			t.Errorf("%s -> %q want %q", path, got, want)
		}
	}
}
