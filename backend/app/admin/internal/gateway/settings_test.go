package gateway

import "testing"

// 环境变量注入内置默认口令时，默认口令告警必须照常命中；换成别的口令则不命中。
func TestEnvDefaultPasswordStillFlagged(t *testing.T) {
	t.Setenv(EnvAuthKey, "")
	t.Setenv(EnvViewerPassword, "")
	t.Setenv(EnvAllowedOrigins, "")

	s := Settings{Users: []User{{Name: "admin", Role: "owner", PasswordHash: "placeholder"}}}
	t.Setenv(EnvAdminPassword, "123456")
	if err := ApplyEnvOverrides(&s); err != nil {
		t.Fatal(err)
	}
	if !defaultPassword(s.Users, "admin") || len(DefaultPasswordWarnings(s.Users)) != 1 {
		t.Fatal("环境变量注入默认口令后，默认口令告警没有命中")
	}
	if _, ok := CheckPassword(s.Users, "admin", "123456"); !ok {
		t.Fatal("沿用内置哈希后，该口令应仍可登录")
	}

	t.Setenv(EnvAdminPassword, "a-different-strong-password")
	if err := ApplyEnvOverrides(&s); err != nil {
		t.Fatal(err)
	}
	if defaultPassword(s.Users, "admin") || len(DefaultPasswordWarnings(s.Users)) != 0 {
		t.Fatal("非默认口令被误报为默认口令")
	}
	if _, ok := CheckPassword(s.Users, "admin", "a-different-strong-password"); !ok {
		t.Fatal("新口令应可登录")
	}
}
