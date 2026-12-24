package params

import "testing"

func TestRollbackKeepsCredentialsAndLiveGrant(t *testing.T) {
	current := map[string]string{
		"app.auth.admin.password_hash": "new", "app.auth.admin.pwd_epoch": "3",
		"m06.select_score": "80", "app.auth.allowed_origins": "http://new",
	}
	target := map[string]string{
		"app.auth.admin.password_hash": "old", "app.auth.admin.pwd_epoch": "1", "app.auth.viewer.pwd_epoch": "1",
		"m06.select_score": "75", "app.auth.allowed_origins": "http://old",
		liveGrantKey: `{"granted_by":"admin"}`, "risk.live_admitted": "true",
	}
	got := RollbackValues(current, target)
	want := map[string]string{
		"app.auth.admin.password_hash": "new", "app.auth.admin.pwd_epoch": "3",
		"m06.select_score": "75", "app.auth.allowed_origins": "http://old",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s=%q want %q", k, got[k], v)
		}
	}
	// 现在已放行、旧版本没放行：放行留痕不受回滚影响（收权走准入流程），准入开关允许被收紧。
	got = RollbackValues(map[string]string{liveGrantKey: "g", "risk.live_admitted": "true"}, map[string]string{})
	if got[liveGrantKey] != "g" || got["risk.live_admitted"] != "" {
		t.Fatalf("got %v", got)
	}
}
