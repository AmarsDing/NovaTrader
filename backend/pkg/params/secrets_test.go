package params

import (
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"server/pkg/secret"
)

// 测试用独立密钥文件，避免污染仓库目录。
func testConfigKey(t *testing.T) {
	t.Helper()
	t.Setenv(secret.ConfigKeyFileEnv, filepath.Join(t.TempDir(), "appcfg.key"))
	t.Setenv(secret.ConfigKeyEnv, "")
	if _, err := secret.ConfigKey(); err != nil {
		t.Fatalf("初始化配置密钥失败：%v", err)
	}
}

func TestSealSecretsEncryptsOnlySecrets(t *testing.T) {
	testConfigKey(t)
	out, err := sealSecrets(map[string]string{
		"app.ds.tushare.token": "tushare-plain-token",
		"app.brain.large.key":  "sk-plain",
		"app.ds.tushare.qps":   "2",
		"app.ds.sina.on":       "true",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"app.ds.tushare.token", "app.brain.large.key"} {
		if !secret.IsEncrypted(out[k]) {
			t.Fatalf("%s 应以 encv1: 落库，实际 %q", k, out[k])
		}
		plain, err := secret.DecryptValue(out[k])
		if err != nil {
			t.Fatalf("%s 解密失败：%v", k, err)
		}
		if strings.HasPrefix(plain, secret.CipherPrefix) {
			t.Fatalf("%s 出现二次加密", k)
		}
	}
	if out["app.ds.tushare.qps"] != "2" || out["app.ds.sina.on"] != "true" {
		t.Fatalf("非密钥键不应加密：%+v", out)
	}
}

func TestSealSecretsKeepsCiphertextAndEmpty(t *testing.T) {
	testConfigKey(t)
	enc, err := secret.EncryptValue("keep-me")
	if err != nil {
		t.Fatal(err)
	}
	out, err := sealSecrets(map[string]string{
		"app.ds.tushare.token": enc,
		"app.ds.tavily.token":  "",
	})
	if err != nil {
		t.Fatal(err)
	}
	if out["app.ds.tushare.token"] != enc {
		t.Fatal("已加密值不应被再次加密（回滚/幂等）")
	}
	if out["app.ds.tavily.token"] != "" {
		t.Fatal("清除语义应保持空串")
	}
}

// app.auth.metrics_token 以 "_token" 结尾，不匹配 ".token" 后缀规则，必须显式按密钥处理，
// 否则会明文落库并在配置快照里回显（2026-11-10 部署验证发现）。
func TestSealSecretsCoversAuthKeys(t *testing.T) {
	testConfigKey(t)
	if !Secret("app.auth.metrics_token") {
		t.Fatal("指标抓取令牌必须按密钥处理")
	}
	out, err := sealSecrets(map[string]string{
		"app.auth.metrics_token":   "0123456789abcdef",
		"app.auth.allowed_origins": "http://127.0.0.1:9302",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !secret.IsEncrypted(out["app.auth.metrics_token"]) {
		t.Fatalf("指标抓取令牌应加密落库，实际 %q", out["app.auth.metrics_token"])
	}
	if out["app.auth.allowed_origins"] != "http://127.0.0.1:9302" {
		t.Fatalf("允许来源不是密钥，不应加密：%q", out["app.auth.allowed_origins"])
	}
}

func TestValidateAuthKeyValues(t *testing.T) {
	hash, err := bcrypt.GenerateFromPassword([]byte("pw-test-123"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	valid := []map[string]string{
		{"app.auth.allowed_origins": "http://192.168.4.44:9302,https://trade.example.com"},
		{"app.auth.metrics_token": "0123456789abcdef"},
		{"app.auth.admin.pwd_epoch": "3"},
		{"app.auth.admin.password_hash": string(hash)},
	}
	for _, v := range valid {
		if _, err := ValidatePatch(nil, v); err != nil {
			t.Errorf("拒绝了合法 app.auth 值 %v：%v", v, err)
		}
	}
	bad := []map[string]string{
		{"app.auth.allowed_origins": "ftp://x"},
		{"app.auth.allowed_origins": "http://x/path"},
		{"app.auth.metrics_token": "has space"},
		{"app.auth.admin.pwd_epoch": "-1"},
		{"app.auth.admin.password_hash": "not-bcrypt"},
		{"app.auth.BAD.password_hash": string(hash)},
	}
	for _, v := range bad {
		if _, err := ValidatePatch(nil, v); err == nil {
			t.Errorf("接受了非法 app.auth 值 %v", v)
		}
	}
	// 空值 = 清除，必须放行。
	for _, k := range []string{"app.auth.metrics_token", "app.auth.allowed_origins", "app.auth.admin.password_hash"} {
		if _, err := ValidatePatch(nil, map[string]string{k: ""}); err != nil {
			t.Errorf("%s 清除被拒：%v", k, err)
		}
	}
}

func TestValidatePatchRejectsUnreadableBlacklist(t *testing.T) {
	if _, err := ValidatePatch(nil, map[string]string{"risk.blacklist": "600519，平安银行"}); err == nil {
		t.Fatal("an unreadable code would silently never match")
	}
	out, err := ValidatePatch(nil, map[string]string{"risk.blacklist": "600519，sz000001"})
	if err != nil || out["risk.blacklist"] == "" {
		t.Fatal(out, err)
	}
}
