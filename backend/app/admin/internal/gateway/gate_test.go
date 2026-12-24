package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"server/pkg/params"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func TestTokenRoundTrip(t *testing.T) {
	now := time.Date(2026, 10, 9, 2, 0, 0, 0, time.UTC)
	user := User{Name: "owner", DisplayName: "主人", Role: "owner"}
	token, err := Issue("secret", user, now)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse("secret", token, now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "owner" || got.Role != "owner" || got.Display != "主人" {
		t.Fatalf("principal %+v", got)
	}
	if _, err := Parse("secret", token, now.Add(tokenTTL)); err == nil {
		t.Fatal("expired token accepted")
	}
	if _, err := Parse("other", token, now); err == nil {
		t.Fatal("wrong secret accepted")
	}
	settings := Settings{Secret: "secret", Users: []User{{Name: "owner", Role: "owner"}}}
	if AllowSocket(settings, token+"x", now) {
		t.Fatal("tampered token allowed")
	}
	if !AllowSocket(settings, token, now) {
		t.Fatal("valid token rejected")
	}
	settings.Users = nil
	if AllowSocket(settings, token, now) {
		t.Fatal("deleted account allowed")
	}
}

func TestLoginAndProxy(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	var seen string
	var user string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.URL.Path
		user = r.Header.Get("X-User")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer up.Close()
	audit := &memAudit{}
	gate := testGate(string(hash), audit)
	gate.Settings.Upstreams["backtest"] = up.URL
	gate.Settings.Upstreams["trade"] = up.URL

	res := postJSON(t, gate, "/api/v1/login", `{"user_name":"ada","password":"nope"}`, "")
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("bad password %d %s", res.Code, res.Body)
	}
	res = postJSON(t, gate, "/api/v1/login", `{"user_name":"ada","password":"pw"}`, "")
	if res.Code != http.StatusOK {
		t.Fatalf("login %d %s", res.Code, res.Body)
	}
	var body struct {
		Token string `json:"token"`
		User  struct {
			Role string `json:"role"`
		} `json:"user"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.User.Role != "owner" || body.Token == "" {
		t.Fatalf("body %s", res.Body)
	}

	viewer := login(t, gate, "bob", "pw")
	denied := postJSON(t, gate, "/api/trade/orders", `{}`, viewer)
	if denied.Code != http.StatusForbidden {
		t.Fatalf("viewer %d %s", denied.Code, denied.Body)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/backtest/strategies?limit=1", nil)
	req.Header.Set("Authorization", "Bearer "+body.Token)
	req.Header.Set("Origin", "http://127.0.0.1:9302")
	got := httptest.NewRecorder()
	gate.ServeHTTP(got, req)
	if got.Code != 200 || seen != "/v1/backtest/strategies" || user != "ada" {
		t.Fatalf("proxy status %d path %s user %s body %s", got.Code, seen, user, got.Body)
	}
	// D-04c：白名单内的跨域回显 Origin，不再回 ACAO:*。
	if got.Header().Get("Access-Control-Allow-Origin") != "http://127.0.0.1:9302" {
		t.Fatalf("CORS got %q", got.Header().Get("Access-Control-Allow-Origin"))
	}

	// 白名单外源不得拿到 ACAO（浏览器会拦截读取）。
	bad := httptest.NewRequest(http.MethodGet, "/api/backtest/strategies?limit=1", nil)
	bad.Header.Set("Authorization", "Bearer "+body.Token)
	bad.Header.Set("Origin", "http://evil.example")
	badRes := httptest.NewRecorder()
	gate.ServeHTTP(badRes, bad)
	if badRes.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("evil origin got ACAO %q", badRes.Header().Get("Access-Control-Allow-Origin"))
	}

	ordered := postJSON(t, gate, "/api/trade/orders", `{"symbol":"000001"}`, body.Token)
	if ordered.Code != 200 || seen != "/v1/trade/orders" {
		t.Fatalf("order %d path %s", ordered.Code, seen)
	}
	if !hasAction(audit, "login") || !hasAction(audit, "trade.order") {
		t.Fatalf("audit %+v", audit.rows)
	}
}

func TestOpsStatus(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	datahub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"sources":[{"source":"tdx","state":"closed"},{"source":"ak","state":"unavailable"},{"source":"bk","state":"half_open","last_error":"恢复探测中"},{"source":"cz","state":"coverage_unknown","last_error":"补源返回记录不等于历史全市场覆盖率"}]}`))
	}))
	defer datahub.Close()
	brain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			_, _ = w.Write([]byte(`{"status":"ok"}`))
			return
		}
		_, _ = w.Write([]byte(`{"tiers":[{"model":"small","configured":false,"p95Ms":"12"}]}`))
	}))
	defer brain.Close()
	gate := testGate(string(hash), &memAudit{})
	gate.NATSUp = func() bool { return true }
	gate.PingDB = func(context.Context) error { return nil }
	for name := range gate.Settings.Upstreams {
		gate.Settings.Upstreams[name] = "http://127.0.0.1:1"
	}
	gate.Settings.Upstreams["datahub"] = datahub.URL
	gate.Settings.Upstreams["brain"] = brain.URL

	token := login(t, gate, "ada", "pw")
	req := httptest.NewRequest(http.MethodGet, "/api/ops/status", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res := httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != 200 {
		t.Fatalf("ops %d %s", res.Code, res.Body)
	}
	var body struct {
		Services  []map[string]string `json:"services"`
		Sources   []map[string]string `json:"sources"`
		Models    []map[string]string `json:"models"`
		Resources []map[string]string `json:"resources"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Sources) != 4 || body.Sources[1]["status"] != "down" {
		t.Fatalf("sources %+v", body.Sources)
	}
	// W2-c 拆态：半开/覆盖率未证实=warn 橙并带上业务解释，不再是「非故障即绿」。
	if body.Sources[2]["status"] != "warn" || body.Sources[2]["detail"] != "恢复探测中" ||
		body.Sources[3]["status"] != "warn" || body.Sources[3]["detail"] != "补源返回记录不等于历史全市场覆盖率" {
		t.Fatalf("sources warn 拆态 %+v", body.Sources)
	}
	// W2-c 拆态：模型「未配置」是结构性缺省（暗点 unknown），不是 down 红；熔断才红。
	if len(body.Models) != 1 || body.Models[0]["status"] != "unknown" || body.Models[0]["detail"] != "未配置" || body.Models[0]["latency"] != "12" {
		t.Fatalf("models %+v", body.Models)
	}
	if !hasNode(body.Services, "admin", "ok") || !hasNode(body.Services, "nats", "ok") || !hasNode(body.Services, "market", "down") {
		t.Fatalf("services %+v", body.Services)
	}
	if !hasName(body.Resources, "磁盘") || !hasName(body.Resources, "显存") {
		t.Fatalf("resources %+v", body.Resources)
	}
}

func hasName(rows []map[string]string, name string) bool {
	for _, row := range rows {
		if row["name"] == name || strings.HasPrefix(row["name"], name) {
			return true
		}
	}
	return false
}

// testAccounts 给只验令牌、不走登录的用例用：令牌对应的账号必须真实存在。
var testAccounts = []User{{Name: "owner", Role: "owner"}, {Name: "viewer", Role: "viewer"}}

func testGate(hash string, audit Auditor) *Gate {
	return &Gate{
		Settings: BuildSettings(FileConfig{Users: []User{
			{Name: "ada", DisplayName: "Ada", Role: "owner", PasswordHash: hash},
			{Name: "bob", DisplayName: "Bob", Role: "viewer", PasswordHash: hash},
		}}, "", "secret"),
		Audit: audit,
		Now:   func() time.Time { return time.Date(2026, 10, 9, 3, 0, 0, 0, time.UTC) },
	}
}

func postJSON(t *testing.T, gate *Gate, path, raw, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	return res
}

func login(t *testing.T, gate *Gate, name, password string) string {
	t.Helper()
	res := postJSON(t, gate, "/api/v1/login", `{"user_name":"`+name+`","password":"`+password+`"}`, "")
	if res.Code != 200 {
		t.Fatalf("login %s %d %s", name, res.Code, res.Body)
	}
	var body struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Token
}

func TestAuditSplitsAttemptAndResult(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	okUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer okUp.Close()
	badUp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer badUp.Close()

	audit := &memAudit{}
	gate := testGate(string(hash), audit)
	gate.Settings.Upstreams["trade"] = okUp.URL
	gate.Settings.Upstreams["risk"] = badUp.URL
	owner := login(t, gate, "ada", "pw")

	if res := postJSON(t, gate, "/api/trade/orders", `{"symbol":"000001"}`, owner); res.Code != http.StatusOK {
		t.Fatalf("success forward %d %s", res.Code, res.Body)
	}
	if res := postJSON(t, gate, "/api/risk/params", `{}`, owner); res.Code != http.StatusInternalServerError {
		t.Fatalf("failure forward %d %s", res.Code, res.Body)
	}

	byAction := map[string][]Entry{}
	for _, e := range audit.rows {
		if e.Action == "login" {
			continue
		}
		byAction[e.Action] = append(byAction[e.Action], e)
	}
	// 每次转发都必须有 attempt 在前、result 在后，且 attempt 绝不带 ok=true。
	for _, action := range []string{"trade.order", "risk.params"} {
		rows := byAction[action]
		if len(rows) != 2 {
			t.Fatalf("%s rows %+v", action, rows)
		}
		if rows[0].Phase != PhaseAttempt || rows[0].Outcome != OutcomePending || rows[0].OK {
			t.Fatalf("%s attempt %+v", action, rows[0])
		}
		if rows[1].Phase != PhaseResult {
			t.Fatalf("%s result phase %+v", action, rows[1])
		}
	}
	if got := byAction["trade.order"][1]; !got.OK || got.Outcome != OutcomeSuccess {
		t.Fatalf("success result %+v", got)
	}
	if got := byAction["risk.params"][1]; got.OK || got.Outcome != OutcomeFailure {
		t.Fatalf("failure result %+v", got)
	}
}

func TestAuditListEndpoint(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	audit := &memAudit{}
	gate := testGate(string(hash), audit)

	// 未登录 → 401
	req := httptest.NewRequest(http.MethodGet, "/api/v1/audit", nil)
	res := httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("anon %d %s", res.Code, res.Body)
	}

	token := login(t, gate, "ada", "pw")
	req = httptest.NewRequest(http.MethodGet, "/api/v1/audit?action=login&limit=5", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res = httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("list %d %s", res.Code, res.Body)
	}
	var body struct {
		Items []Row `json:"items"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Items) == 0 {
		t.Fatal("no rows returned")
	}
	for _, row := range body.Items {
		if row.Action != "login" {
			t.Fatalf("filter leaked %q", row.Action)
		}
	}
}

func TestNormalizeConfig(t *testing.T) {
	got, err := normalizeConfig(map[string]string{" m06.select_score ": " 75 "})
	if err != nil || got["m06.select_score"] != "75" {
		t.Fatalf("m06 %+v %v", got, err)
	}
	if _, err := normalizeConfig(map[string]string{"market.sentiment.rules": `{"hot_min_up":80}`}); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeConfig(map[string]string{"risk.max_single_pct": "0.05"}); err != nil {
		t.Fatal("valid risk parameter rejected")
	}
	if _, err := normalizeConfig(map[string]string{"m06.select_score": "x"}); err == nil {
		t.Fatal("bad number accepted")
	}
	if _, err := normalizeConfig(map[string]string{"market.sentiment.rules": "[]"}); err == nil {
		t.Fatal("array accepted")
	}
	if _, err := normalizeConfig(map[string]string{"app.ds.tushare.token": "tok"}); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeConfig(map[string]string{"app.agent.technical": "small"}); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeConfig(map[string]string{"app.agent.technical": "gpt"}); err == nil {
		t.Fatal("bad tier accepted")
	}
	if _, err := normalizeConfig(map[string]string{"other": "1"}); err == nil {
		t.Fatal("unknown key accepted")
	}
}

func TestConfigEndpoint(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	audit := &memAudit{}
	store := &memParams{on: true, rows: map[string]string{}}
	gate := testGate(string(hash), audit)
	gate.Params = store

	res := httptest.NewRecorder()
	gate.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("anon %d", res.Code)
	}

	owner := login(t, gate, "ada", "pw")
	viewer := login(t, gate, "bob", "pw")
	res = putJSON(t, gate, "/api/config", `{"values":{"m06.select_score":"80"}}`, viewer)
	if res.Code != http.StatusForbidden {
		t.Fatalf("viewer %d %s", res.Code, res.Body)
	}
	res = putJSON(t, gate, "/api/config", `{"values":{"m06.select_score":"80"}}`, owner)
	if res.Code != http.StatusPreconditionRequired {
		t.Fatalf("blind legacy write %d", res.Code)
	}
	res = putJSON(t, gate, "/api/config", `{"base_revision":0,"values":{"m06.select_score":"80"}}`, owner)
	if res.Code != http.StatusOK {
		t.Fatalf("save %d %s", res.Code, res.Body)
	}
	if store.rows["m06.select_score"] != "80" {
		t.Fatalf("stored %+v", store.rows)
	}
	if !hasAction(audit, "config.save") {
		t.Fatal("audit missing")
	}
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.Header.Set("Authorization", "Bearer "+owner)
	res = httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != http.StatusOK || !strings.Contains(res.Body.String(), `"m06.select_score":"80"`) {
		t.Fatalf("load %d %s", res.Code, res.Body)
	}
}

func putJSON(t *testing.T, gate *Gate, path, raw, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, path, bytes.NewBufferString(raw))
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res := httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	return res
}

type memParams struct {
	on       bool
	rows     map[string]string
	revision int
}

func (m *memParams) ReadConfig(ctx context.Context) (params.Snapshot, error) {
	v, e := m.LoadParams(ctx)
	return params.Snapshot{Revision: m.revision, Values: v}, e
}
func (m *memParams) SaveConfig(ctx context.Context, base int, v map[string]string) (params.Snapshot, error) {
	if base != m.revision {
		return params.Snapshot{}, params.ErrConflict
	}
	if err := m.SaveParams(ctx, v); err != nil {
		return params.Snapshot{}, err
	}
	m.revision++
	return m.ReadConfig(ctx)
}
func (m *memParams) VersionConfig(context.Context, int) (params.Snapshot, error) {
	return params.Snapshot{}, errors.New("missing")
}
func (m *memParams) RollbackConfig(context.Context, int, int) (params.Snapshot, error) {
	return params.Snapshot{}, errors.New("missing")
}
func (m *memParams) ConfigReceipts(context.Context) ([]params.Receipt, error) { return nil, nil }
func (m *memParams) ConfigHistory(context.Context) ([]ConfigVersion, error)   { return nil, nil }

func (m *memParams) Enabled() bool { return m.on }

func (m *memParams) LoadParams(context.Context) (map[string]string, error) {
	out := make(map[string]string, len(m.rows))
	for k, v := range m.rows {
		out[k] = v
	}
	return out, nil
}

func (m *memParams) SaveParams(_ context.Context, values map[string]string) error {
	for k, v := range values {
		m.rows[k] = v
	}
	return nil
}

func hasAction(a *memAudit, action string) bool {
	for _, row := range a.rows {
		if row.Action == action && row.OK {
			return true
		}
	}
	return false
}

func hasNode(rows []map[string]string, name, status string) bool {
	for _, row := range rows {
		if row["name"] == name && row["status"] == status {
			return true
		}
	}
	return false
}

type memBackup struct {
	calls  int
	result BackupResult
	err    error
}

func (m *memBackup) Backup(context.Context) (BackupResult, error) {
	m.calls++
	return m.result, m.err
}

// TestBackupNeedsOwnerAndConfirm 覆盖 FR-11-08：备份是写盘动作，
// 必须登录 + Owner + 二次确认口令，且成败都留审计。
func TestBackupNeedsOwnerAndConfirm(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	audit := &memAudit{}
	runner := &memBackup{result: BackupResult{
		Path:     "backups/novatrader-novatrader-20261012-090000.sql",
		Size:     2048,
		Database: "novatrader",
		At:       time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC),
	}}
	gate := testGate(string(hash), audit)
	gate.Backup = runner

	if res := postJSON(t, gate, "/api/ops/backup", `{"confirm":"BACKUP"}`, ""); res.Code != http.StatusUnauthorized {
		t.Fatalf("anon %d %s", res.Code, res.Body)
	}
	owner := login(t, gate, "ada", "pw")
	viewer := login(t, gate, "bob", "pw")

	if res := postJSON(t, gate, "/api/ops/backup", `{"confirm":"BACKUP"}`, viewer); res.Code != http.StatusForbidden {
		t.Fatalf("viewer %d %s", res.Code, res.Body)
	}
	if res := postJSON(t, gate, "/api/ops/backup", `{"confirm":""}`, owner); res.Code != http.StatusBadRequest {
		t.Fatalf("missing confirm %d %s", res.Code, res.Body)
	}
	if runner.calls != 0 {
		t.Fatalf("runner ran %d times without confirm", runner.calls)
	}

	res := postJSON(t, gate, "/api/ops/backup", `{"confirm":"BACKUP"}`, owner)
	if res.Code != http.StatusOK {
		t.Fatalf("backup %d %s", res.Code, res.Body)
	}
	var body BackupResult
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Path != runner.result.Path || body.Size != 2048 || body.Database != "novatrader" {
		t.Fatalf("body %s", res.Body)
	}
	if runner.calls != 1 {
		t.Fatalf("runner calls %d", runner.calls)
	}
	if !hasAction(audit, "ops.backup") {
		t.Fatalf("audit %+v", audit.rows)
	}

	gate.Backup = &memBackup{err: errors.New("找不到 pg_dump（pg_dump）")}
	res = postJSON(t, gate, "/api/ops/backup", `{"confirm":"BACKUP"}`, owner)
	if res.Code != http.StatusServiceUnavailable {
		t.Fatalf("fail %d %s", res.Code, res.Body)
	}
	last := audit.rows[len(audit.rows)-1]
	if last.Action != "ops.backup" || last.OK {
		t.Fatalf("audit failure row %+v", last)
	}
}

// TestBackupSurvivesExpiredRequest 复现线上约束：kratos 给每个请求 1s 超时
// （configs/config.yaml http.timeout），备份必须不被请求 ctx 掐死。
func TestBackupSurvivesExpiredRequest(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	runner := &memBackup{result: BackupResult{Path: "backups/a.sql", Size: 1, Database: "db"}}
	gate := testGate(string(hash), &memAudit{})
	gate.Backup = runner
	owner := login(t, gate, "ada", "pw")

	req := httptest.NewRequest(http.MethodPost, "/api/ops/backup", strings.NewReader(`{"confirm":"BACKUP"}`))
	ctx, cancel := context.WithTimeout(req.Context(), 0)
	defer cancel()
	req = req.WithContext(ctx)
	req.Header.Set("Authorization", "Bearer "+owner)
	res := httptest.NewRecorder()
	gate.ServeHTTP(res, req)
	if res.Code != http.StatusOK || runner.calls != 1 {
		t.Fatalf("expired request killed backup: %d %s calls=%d", res.Code, res.Body, runner.calls)
	}
}

type memAudit struct {
	rows []Entry
}

func (m *memAudit) Enabled() bool { return true }

func (m *memAudit) Write(_ context.Context, e Entry) error {
	m.rows = append(m.rows, e)
	return nil
}

func (m *memAudit) List(_ context.Context, action, phase string, limit int) ([]Row, error) {
	if limit <= 0 {
		limit = 100
	}
	out := make([]Row, 0, len(m.rows))
	for i := len(m.rows) - 1; i >= 0 && len(out) < limit; i-- {
		e := m.rows[i]
		if action != "" && e.Action != action {
			continue
		}
		p := e.Phase
		if p == "" {
			p = PhaseResult
		}
		switch phase {
		case PhaseAttempt:
			if p != PhaseAttempt {
				continue
			}
		case PhaseResult, "":
			if p != PhaseResult {
				continue
			}
		}
		out = append(out, Row{
			ID:    i + 1,
			Actor: e.Actor, Role: e.Role, Action: e.Action,
			Target: e.Target, Detail: e.Detail, OK: e.OK,
			Phase: p, Outcome: e.Outcome,
			CreatedAt: time.Date(2026, 10, 9, 3, 0, i, 0, time.UTC),
		})
	}
	return out, nil
}
