package gateway

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"server/pkg/secret"
)

func newAccessGate(t *testing.T) (*Gate, *memParams, *memAudit) {
	t.Helper()
	t.Setenv(secret.ConfigKeyFileEnv, filepath.Join(t.TempDir(), "appcfg.key"))
	t.Setenv(secret.ConfigKeyEnv, "")
	hash, err := bcrypt.GenerateFromPassword([]byte("pw"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	audit := &memAudit{}
	store := &memParams{on: true, rows: map[string]string{}}
	gate := testGate(string(hash), audit)
	gate.Params = store
	return gate, store, audit
}

// 改自己的口令后：旧令牌 401、响应带新令牌、审计落 config.password.change。
func TestPasswordChangeRevokesOwnTokens(t *testing.T) {
	gate, store, audit := newAccessGate(t)
	oldToken := login(t, gate, "ada", "pw")

	res := postJSON(t, gate, "/api/config/password", `{"base_revision":0,"current_password":"pw","new_password":"newpw-123"}`, oldToken)
	if res.Code != http.StatusOK {
		t.Fatalf("改密 %d %s", res.Code, res.Body)
	}
	var body struct {
		Token    string `json:"token"`
		PwdEpoch int64  `json:"pwd_epoch"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Token == "" || body.PwdEpoch != 1 {
		t.Fatalf("响应应带新令牌与 epoch=1：%+v", body)
	}
	if store.rows["app.auth.ada.pwd_epoch"] != "1" {
		t.Fatalf("epoch 未自增：%+v", store.rows)
	}
	if err := bcrypt.CompareHashAndPassword([]byte(store.rows["app.auth.ada.password_hash"]), []byte("newpw-123")); err != nil {
		t.Fatalf("新口令哈希不可用：%v", err)
	}
	if !hasAction(audit, "config.password.change") {
		t.Fatal("缺少 config.password.change 审计")
	}

	// 旧令牌（epoch=0）立即失效。
	req := httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.Header.Set("Authorization", "Bearer "+oldToken)
	rec := httptest.NewRecorder()
	gate.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("旧令牌应 401，实际 %d %s", rec.Code, rec.Body)
	}
	// 新令牌可用。
	req = httptest.NewRequest(http.MethodGet, "/api/config", nil)
	req.Header.Set("Authorization", "Bearer "+body.Token)
	rec = httptest.NewRecorder()
	gate.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("新令牌应可用，实际 %d %s", rec.Code, rec.Body)
	}
	// 再用旧口令改 → 400。
	res = postJSON(t, gate, "/api/config/password", `{"base_revision":1,"current_password":"pw","new_password":"another-123"}`, body.Token)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("旧口令应被拒，实际 %d %s", res.Code, res.Body)
	}
}

// 通用 PUT 不允许直接写口令哈希，必须走改密接口（须当前口令）。
func TestConfigPutRejectsPasswordHash(t *testing.T) {
	gate, _, _ := newAccessGate(t)
	owner := login(t, gate, "ada", "pw")
	hash, _ := bcrypt.GenerateFromPassword([]byte("x"), bcrypt.MinCost)
	res := putJSON(t, gate, "/api/config", `{"base_revision":0,"values":{"app.auth.ada.password_hash":"`+string(hash)+`"}}`, owner)
	if res.Code != http.StatusBadRequest {
		t.Fatalf("直接写口令哈希应 400，实际 %d %s", res.Code, res.Body)
	}
}

// 保存 app.ds.* 后必须把 datahub 重算结果整块挂在 source_reload 下（前端按 source_reload.message
// 显示「已加载/待加载」）。早期实现把 attempted/updated 平铺到顶层，前端永远读不到。
func TestConfigSaveNestsSourceReload(t *testing.T) {
	gate, _, _ := newAccessGate(t)
	gate.Settings.Upstreams = map[string]string{"datahub": "http://127.0.0.1:1"}
	owner := login(t, gate, "ada", "pw")
	res := putJSON(t, gate, "/api/config", `{"base_revision":0,"values":{"app.ds.sina.timeout_sec":"6"}}`, owner)
	if res.Code != http.StatusOK {
		t.Fatalf("保存 %d %s", res.Code, res.Body)
	}
	var body map[string]any
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	reload, ok := body["source_reload"].(map[string]any)
	if !ok {
		t.Fatalf("缺少 source_reload 对象：%v", body)
	}
	if _, exists := body["attempted"]; exists {
		t.Fatal("重算字段不应平铺到顶层")
	}
	if _, ok := reload["failed"]; !ok {
		t.Fatalf("source_reload 缺少 failed 字段：%v", reload)
	}
}

func TestConfigSecurityReadOnly(t *testing.T) {
	gate, _, _ := newAccessGate(t)
	owner := login(t, gate, "ada", "pw")
	req := httptest.NewRequest(http.MethodGet, "/api/config/security", nil)
	req.Header.Set("Authorization", "Bearer "+owner)
	rec := httptest.NewRecorder()
	gate.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("security %d %s", rec.Code, rec.Body)
	}
	text := rec.Body.String()
	for _, want := range []string{`"editable":false`, `"fingerprint"`, `"requires_rebuild":true`, `"effective_order"`} {
		if !strings.Contains(text, want) {
			t.Errorf("security 响应缺少 %s：%s", want, text)
		}
	}
}

// 测试连接：值不合法当场给出可读结论；viewer 不能测；审计只记键与结果码。
func TestConfigTestEndpoint(t *testing.T) {
	gate, _, audit := newAccessGate(t)
	owner := login(t, gate, "ada", "pw")
	viewer := login(t, gate, "bob", "pw")

	res := postJSON(t, gate, "/api/config/test", `{"key":"app.ds.tushare.token","value":"x"}`, viewer)
	if res.Code != http.StatusForbidden {
		t.Fatalf("viewer 测试应 403，实际 %d", res.Code)
	}
	res = postJSON(t, gate, "/api/config/test", `{"key":"app.auth.allowed_origins","value":"http://bad/path"}`, owner)
	if res.Code != http.StatusOK {
		t.Fatalf("origins 测试 %d %s", res.Code, res.Body)
	}
	var out testResult
	if err := json.Unmarshal(res.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.OK || out.Code != "bad_origin" {
		t.Fatalf("非法 origin 应失败：%+v", out)
	}
	res = postJSON(t, gate, "/api/config/test", `{"key":"app.auth.metrics_token","value":"short"}`, owner)
	out = testResult{}
	_ = json.Unmarshal(res.Body.Bytes(), &out)
	if out.OK || out.Code != "weak" {
		t.Fatalf("短令牌应提示太弱：%+v", out)
	}
	sawTest := false
	for _, row := range audit.rows {
		if row.Action == "config.test" {
			sawTest = true
		}
	}
	if !sawTest {
		t.Fatal("缺少 config.test 审计")
	}
}
