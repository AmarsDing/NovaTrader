package productmode

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/go-kratos/kratos/v2/config"
	"github.com/go-kratos/kratos/v2/config/file"
)

func TestFromConfig(t *testing.T) {
	for _, c := range []struct {
		name, yaml, env string
		want            Mode
		ok              bool
	}{
		{"没有这一段：默认自用", "trade: {}\n", "", SelfUse, true},
		{"显式自用", "product:\n  mode: self_use\n", "", SelfUse, true},
		{"公开研究", "product:\n  mode: public_research\n", "", PublicResearch, true},
		{"拼错按更严格处理", "product:\n  mode: self-use\n", "", PublicResearch, false},
		{"类型不对按更严格处理", "product:\n  mode: [self_use]\n", "", PublicResearch, false},
		{"写错层级按更严格处理", "product: self_use\n", "", PublicResearch, false},
		{"留空按更严格处理", "product:\n  mode:\n", "", PublicResearch, false},
		{"环境变量优先", "product:\n  mode: self_use\n", "public_research", PublicResearch, true},
		{"环境变量不认识", "product:\n  mode: self_use\n", "demo", PublicResearch, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv(EnvMode, c.env)
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(c.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			src := config.New(config.WithSource(file.NewSource(path)))
			defer src.Close()
			if err := src.Load(); err != nil {
				t.Fatal(err)
			}
			got, ok := FromConfig(src)
			if got != c.want || ok != c.ok {
				t.Fatalf("got %s/%v, want %s/%v", got, ok, c.want, c.ok)
			}
		})
	}
}

func TestPublicIsStrictForUnknown(t *testing.T) {
	for m, want := range map[Mode]bool{"": false, SelfUse: false, PublicResearch: true, "other": true} {
		if m.Public() != want {
			t.Errorf("%q: %v", m, m.Public())
		}
	}
}
