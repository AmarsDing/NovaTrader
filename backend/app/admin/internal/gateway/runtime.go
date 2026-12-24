package gateway

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"server/pkg/appcfg"
	"server/pkg/secret"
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

// errRevoked 表示令牌本身签名有效，但账号已删除、或口令版本号已变。
var errRevoked = errString("token revoked")

type credentialLookup func(ctx context.Context, key string) (string, error)

// appCredential 读 appcfg 里的安全键；本进程没有参数库时按「未设置」处理。
func appCredential(ctx context.Context, key string) (string, error) {
	v, _, err := appcfg.Lookup(ctx, key)
	return strings.TrimSpace(v), err
}

// credential 读账号口令哈希与版本号。读不到就报错，绝不当成「没改过口令」：
// 那会退回配置文件里的旧口令，并让改密前签发的令牌重新有效。
func (g *Gate) credential(ctx context.Context, key string) (string, error) {
	if v, bound, err := appcfg.Lookup(ctx, key); bound {
		return strings.TrimSpace(v), err
	}
	if g.Params == nil {
		return "", nil
	}
	if !g.Params.Enabled() {
		return "", appcfg.ErrUnavailable
	}
	rows, err := g.Params.LoadParams(ctx)
	if err != nil {
		return "", appcfg.ErrUnavailable
	}
	plain, err := secret.DecryptValue(rows[key])
	if err != nil {
		return "", appcfg.ErrUnavailable
	}
	return strings.TrimSpace(plain), nil
}

func currentEpoch(ctx context.Context, lookup credentialLookup, user string) (int64, error) {
	raw, err := lookup(ctx, PwdEpochKey(user))
	if err != nil || raw == "" {
		return 0, err
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, appcfg.ErrUnavailable
	}
	return n, nil
}

// resolvePrincipal 把验过签名的令牌对到当前账号：角色与显示名以账号表为准，
// 令牌里的角色只是签发时的快照——账号被删或降权后不能继续按旧角色放行。
func resolvePrincipal(ctx context.Context, users []User, lookup credentialLookup, p Principal) (Principal, error) {
	user := findUser(users, p.Name)
	if user == nil {
		return Principal{}, errRevoked
	}
	epoch, err := currentEpoch(ctx, lookup, p.Name)
	if err != nil {
		return Principal{}, err
	}
	if p.Epoch != epoch {
		return Principal{}, errRevoked
	}
	return Principal{Name: user.Name, Display: displayOf(*user), Role: user.Role, Epoch: epoch}, nil
}

// VerifyToken 是网关之外的入口（WebSocket、/metrics）用的完整校验：签名、有效期、账号、版本号。
func VerifyToken(ctx context.Context, s Settings, token string, now time.Time) (Principal, error) {
	p, err := Parse(s.Secret, token, now)
	if err != nil {
		return Principal{}, err
	}
	return resolvePrincipal(ctx, s.Users, appCredential, p)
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

// effectiveUsers 在配置文件账号上叠加界面保存的口令哈希。任一哈希无法确认即报错。
func (g *Gate) effectiveUsers(ctx context.Context) ([]User, error) {
	out := append([]User(nil), g.Settings.Users...)
	for i := range out {
		hash, err := g.credential(ctx, PasswordHashKey(out[i].Name))
		if err != nil {
			return nil, err
		}
		if hash != "" {
			out[i].PasswordHash = hash
		}
	}
	return out, nil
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

// pwdEpoch 读取账号当前口令版本号；缺失为 0，读不到报错。
func (g *Gate) pwdEpoch(ctx context.Context, user string) (int64, error) {
	return currentEpoch(ctx, g.credential, user)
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
