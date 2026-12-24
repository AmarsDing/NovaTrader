package redact

import (
	"strings"
	"testing"
)

func TestMapAndLine(t *testing.T) {
	got := Map(map[string]any{"token": "abc", "symbol": "600519.SH"})
	if got["token"] != "***" || got["symbol"] != "600519.SH" {
		t.Fatal(got)
	}
	line := Line("login token=super-secret symbol=600519")
	if line != "login token=*** symbol=600519" {
		t.Fatal(line)
	}
}

func TestLineCoversCommonShapes(t *testing.T) {
	for _, in := range []string{
		`Authorization: Bearer LEAKED.abc.def`,
		`{"access_token":"LEAKED","x":1}`,
		`{"password": "LEAKED"}`,
		`got bearer LEAKED-0123456789`,
		`dial postgres://nova:LEAKED@db:5432/x failed`,
		`post https://open.feishu.cn/open-apis/bot/v2/hook/LEAKED-1 timeout`,
		`GET /v1?api_key=LEAKED&n=1`,
	} {
		if got := Line(in); strings.Contains(got, "LEAKED") {
			t.Errorf("泄漏：%q -> %q", in, got)
		}
	}
	for _, in := range []string{"600519.SH 触发（现价 1500.20，10:00:00）", "成交 100股 @ 12.3"} {
		if got := Line(in); got != in {
			t.Errorf("普通文本不该变：%q -> %q", in, got)
		}
	}
}

func TestMapCoversNested(t *testing.T) {
	got := Map(map[string]any{"list": []any{map[string]any{"client_secret": "x", "n": 1}}, "X-Api-Key": "y"})
	item := got["list"].([]any)[0].(map[string]any)
	if item["client_secret"] != "***" || item["n"] != 1 || got["X-Api-Key"] != "***" {
		t.Fatalf("%v", got)
	}
}
