package gateway

import (
	"context"
	"os"
	"strconv"
	"strings"

	"server/pkg/appcfg"
)

// 运行期读取的访问与安全配置（P2）。
//
// 读取顺序恒为：界面（strategy_config 的 app.auth.*） > 环境变量 > 配置文件。
// 环境变量只做首次引导与灾备兜底，不再要求改 .env 才能换口令/白名单。
// 缓存由 pkg/appcfg 提供（最长 5 秒），因此界面上显示「保存即生效（≤5s）」。
const (
	KeyMetricsToken   = "app.auth.metrics_token"
	KeyAllowedOrigins = "app.auth.allowed_origins"

	EnvMetricsToken = "NT_METRICS_TOKEN"
	EnvNTMCPEnabled = "NTMCP_ENABLED"
	EnvNTMCPToken   = "NT_MCP_TOKEN"
)

// PasswordHashKey / PwdEpochKey 是账号级键；epoch 用于改密后吊销旧令牌。
func PasswordHashKey(user string) string { return "app.auth." + user + ".password_hash" }
func PwdEpochKey(user string) string     { return "app.auth." + user + ".pwd_epoch" }

// allowedOrigins 返回当前生效的跨域白名单（界面优先，env/file 兜底）。
func (g *Gate) allowedOrigins() []string {
	if v := strings.TrimSpace(appcfg.Get(context.Background(), KeyAllowedOrigins)); v != "" {
		return splitOrigins(v)
	}
	return g.Settings.AllowedOrigins
}

// MetricsToken 返回当前生效的指标抓取令牌（界面优先，其次 NT_METRICS_TOKEN）。
func MetricsToken() string {
	if v := strings.TrimSpace(appcfg.Get(context.Background(), KeyMetricsToken)); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv(EnvMetricsToken))
}

// EpochValid 判断令牌签发时的口令版本号是否仍是当前值；改密后旧令牌立即失效。
func EpochValid(ctx context.Context, p Principal) bool {
	raw := strings.TrimSpace(appcfg.Get(ctx, PwdEpochKey(p.Name)))
	if raw == "" {
		return p.Epoch == 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return p.Epoch == 0
	}
	return p.Epoch == n
}

// epochValid 与 EpochValid 同语义，但走 Gate 的存储回退（单测/降级也能生效）。
func (g *Gate) epochValid(ctx context.Context, p Principal) bool {
	raw := g.storedValue(ctx, PwdEpochKey(p.Name))
	if raw == "" {
		return p.Epoch == 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return p.Epoch == 0
	}
	return p.Epoch == n
}

// storedValue 优先读 appcfg（生产：ent 绑定后的 5s 缓存）；未绑定（单测/降级）时
// 直接问参数存储，保证运行期语义与测试一致。
func (g *Gate) storedValue(ctx context.Context, key string) string {
	if v := strings.TrimSpace(appcfg.Get(ctx, key)); v != "" {
		return v
	}
	if g.Params != nil && g.Params.Enabled() {
		if rows, err := g.Params.LoadParams(ctx); err == nil {
			return strings.TrimSpace(rows[key])
		}
	}
	return ""
}

// effectiveUsers 在配置文件账号上叠加界面保存的口令哈希。
func (g *Gate) effectiveUsers(ctx context.Context) []User {
	out := append([]User(nil), g.Settings.Users...)
	for i := range out {
		if hash := g.storedValue(ctx, PasswordHashKey(out[i].Name)); hash != "" {
			out[i].PasswordHash = hash
		}
	}
	return out
}

// passwordSource 说明该账号口令当前由哪一层提供：ui / env / file。
func (g *Gate) passwordSource(ctx context.Context, user string) string {
	if g.storedValue(ctx, PasswordHashKey(user)) != "" {
		return "ui"
	}
	switch strings.ToLower(user) {
	case "admin":
		if os.Getenv(EnvAdminPassword) != "" {
			return "env"
		}
	case "viewer":
		if os.Getenv(EnvViewerPassword) != "" {
			return "env"
		}
	}
	return "file"
}

// pwdEpoch 读取账号当前口令版本号；缺失或非法按 0 处理。
func (g *Gate) pwdEpoch(ctx context.Context, user string) int64 {
	raw := g.storedValue(ctx, PwdEpochKey(user))
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// defaultPassword 判断该账号是否仍在用内置默认口令。
func defaultPassword(users []User, name string) bool {
	for _, u := range users {
		if u.Name != name {
			continue
		}
		return u.PasswordHash == defaultAdminHash || u.PasswordHash == defaultViewerHash
	}
	return false
}
