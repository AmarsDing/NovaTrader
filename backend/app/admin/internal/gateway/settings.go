package gateway

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"server/pkg/privatefile"
	"server/pkg/productmode"
)

const (
	// DefaultTokenSecret 是历史配置里的默认密钥。它已经随仓库公开，等同于无鉴权，
	// 启动校验必须拒绝（D-04a：任何人都能用它离线自签 owner 令牌）。
	DefaultTokenSecret = "some-secret-key"
	// MinTokenSecretLen 是 HS256 令牌密钥的最小长度（字节）。32 字节以下可被低成本爆破。
	MinTokenSecretLen = 32

	// 内置默认口令的 bcrypt（admin/123456、viewer/viewer 等历史默认），
	// 命中即大声告警但不阻断启动：强制改密涉及首启流程，属于产品决策。
	defaultAdminHash  = "$2a$10$2psNkvTkpR.6Via6N.Zw0uOMjpcDkdwbM6U4tWQhP8xNWcZRQrPmO"
	defaultViewerHash = "$2a$10$cMEZz5.sLqpSDeLLRalDwen68h28syHR3rWGG0bt.TPZGgoMswBQO"

	// 运行时注入用的环境变量（配置文件是 git 跟踪的，凭据走环境变量更安全）。
	EnvAuthKey        = "NT_AUTH_KEY"
	EnvAdminPassword  = "NT_ADMIN_PASSWORD"
	EnvViewerPassword = "NT_VIEWER_PASSWORD"
	EnvAllowedOrigins = "NT_ALLOWED_ORIGINS"

	EnvTrustedProxies       = "NT_TRUSTED_PROXIES"
	EnvAllowDefaultPassword = "NT_ALLOW_DEFAULT_PASSWORD"
)

// maxPasswordBytes 是 bcrypt 能处理的口令长度。汉字一个占 3 字节，24 个以上就会超。
const maxPasswordBytes = 72

// FileConfig 是 config.yaml 里 admin 下、尚未写进 conf.proto 的网关配置。
type FileConfig struct {
	TokenSecret string            `json:"token_secret"`
	Users       []User            `json:"users"`
	Upstreams   map[string]string `json:"upstreams"`
}

// Settings 是网关运行时要用的账号、密钥和上游地址。
type Settings struct {
	Secret    string
	Users     []User
	Upstreams map[string]string
	RedisAddr string
	// Mode 决定是否关闭买卖点、预测与自动交易（见 product.go）。
	Mode productmode.Mode
	// AllowedOrigins 是浏览器跨域白名单（精确匹配 Origin，如 http://127.0.0.1:9302）。
	// 空表示只放行回环地址与本机同源（开发/桌面形态的默认），不再回 ACAO:*。
	AllowedOrigins []string
	// TrustedProxies 是自己的反向代理地址；只有来自它们的请求才采信 X-Forwarded-For。
	TrustedProxies []netip.Prefix
	// AllowDefaultPassword 仅供本机自测：允许仍用内置默认口令的账号执行写操作。
	AllowDefaultPassword bool
	// InitialPasswordFile 非空表示有账号在用首启随机口令；改密后删除该文件。
	InitialPasswordFile string
}

// DefaultUpstreams 是各服务在本机的 HTTP 地址。
func DefaultUpstreams() map[string]string {
	return map[string]string{
		"datahub":  "http://127.0.0.1:2011",
		"market":   "http://127.0.0.1:2021",
		"intel":    "http://127.0.0.1:2031",
		"brain":    "http://127.0.0.1:2051",
		"strategy": "http://127.0.0.1:2061",
		"backtest": "http://127.0.0.1:2071",
		"risk":     "http://127.0.0.1:2081",
		"trade":    "http://127.0.0.1:2091",
		"notify":   "http://127.0.0.1:2101",
	}
}

// BuildSettings 合并默认上游、回测地址和配置文件里的账号。
func BuildSettings(file FileConfig, backtestUpstream, secret string) Settings {
	up := DefaultUpstreams()
	if backtestUpstream != "" {
		up["backtest"] = strings.TrimRight(backtestUpstream, "/")
	}
	for name, raw := range file.Upstreams {
		if raw = strings.TrimRight(strings.TrimSpace(raw), "/"); raw != "" {
			up[name] = raw
		}
	}
	if file.TokenSecret != "" {
		secret = file.TokenSecret
	}
	return Settings{
		Secret:    secret,
		Users:     normalizeUsers(file.Users),
		Upstreams: up,
	}
}

func normalizeUsers(in []User) []User {
	seen := map[string]struct{}{}
	var out []User
	for _, user := range in {
		user.Name = strings.TrimSpace(user.Name)
		user.Role = strings.ToLower(strings.TrimSpace(user.Role))
		user.DisplayName = strings.TrimSpace(user.DisplayName)
		user.PasswordHash = strings.TrimSpace(user.PasswordHash)
		// 没有哈希的账号保留但登不上：配置文件随仓库公开，不该带任何可用口令，
		// 口令由 NT_*_PASSWORD、首启随机口令或界面给出。
		if user.Name == "" {
			continue
		}
		if user.Role != "owner" && user.Role != "viewer" {
			continue
		}
		if _, ok := seen[user.Name]; ok {
			continue
		}
		seen[user.Name] = struct{}{}
		out = append(out, user)
	}
	return out
}

// Validate 是启动前的强密钥校验（D-04a）：空值、历史默认值、长度不足都拒绝启动。
// 返回的错误信息直接打印给运维，必须包含可执行的修复指引。
func (s Settings) Validate() error {
	switch {
	case strings.TrimSpace(s.Secret) == "":
		return fmt.Errorf("auth.key 未配置；请设置 >=%d 字节的随机密钥（可用 `openssl rand -hex 32` 生成），或通过环境变量 %s 注入", MinTokenSecretLen, EnvAuthKey)
	case s.Secret == DefaultTokenSecret:
		return fmt.Errorf("auth.key 仍是仓库默认值 %q，该值已公开、可离线伪造任意角色令牌；请改为 >=%d 字节随机密钥或通过 %s 注入", DefaultTokenSecret, MinTokenSecretLen, EnvAuthKey)
	case len(s.Secret) < MinTokenSecretLen:
		return fmt.Errorf("auth.key 只有 %d 字节，至少需要 %d 字节；请改为随机密钥或通过 %s 注入", len(s.Secret), MinTokenSecretLen, EnvAuthKey)
	}
	return nil
}

// ApplyEnvOverrides 用环境变量覆盖配置文件里的凭据（配置是 git 跟踪的，口令不应固化在仓库）。
// 只覆盖显式设置的值；NT_ADMIN_PASSWORD / NT_VIEWER_PASSWORD 会即时生成 bcrypt。
func ApplyEnvOverrides(s *Settings) error {
	if v := strings.TrimSpace(os.Getenv(EnvAuthKey)); v != "" {
		s.Secret = v
	}
	if v := os.Getenv(EnvAdminPassword); v != "" {
		if err := setPassword(s, "admin", v); err != nil {
			return err
		}
	}
	if v := os.Getenv(EnvViewerPassword); v != "" {
		if err := setPassword(s, "viewer", v); err != nil {
			return err
		}
	}
	if v := strings.TrimSpace(os.Getenv(EnvAllowedOrigins)); v != "" {
		s.AllowedOrigins = splitOrigins(v)
	}
	proxies, err := parsePrefixes(os.Getenv(EnvTrustedProxies))
	if err != nil {
		return err
	}
	s.TrustedProxies = proxies
	s.AllowDefaultPassword = isTruthy(os.Getenv(EnvAllowDefaultPassword))
	// 支持多容器隔离部署时通过 NT_UPSTREAM_<SERVICE>（如 NT_UPSTREAM_DATAHUB=http://nt-market:2011）覆盖上游地址。
	if s.Upstreams == nil {
		s.Upstreams = DefaultUpstreams()
	}
	for name := range DefaultUpstreams() {
		envKey := "NT_UPSTREAM_" + strings.ToUpper(name)
		if v := strings.TrimRight(strings.TrimSpace(os.Getenv(envKey)), "/"); v != "" {
			s.Upstreams[name] = v
		}
	}
	return nil
}

// EnsureInitialPassword 给第一个没有口令的 owner 生成随机初始口令，写进只有本用户可读的
// 文件并返回路径（口令本身不进日志）。文件已在就沿用，重启不会换。所有 owner 都有口令时返回空。
// 界面上改过口令的账号以库里的哈希为准，这个文件随之作废（改密成功时删除）。
func EnsureInitialPassword(s *Settings, path string) (string, error) {
	for i := range s.Users {
		u := &s.Users[i]
		if u.Role != "owner" || u.PasswordHash != "" {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return "", err
		}
		password := strings.TrimSpace(string(raw))
		if password == "" {
			buf := make([]byte, 15)
			if _, err := rand.Read(buf); err != nil {
				return "", err
			}
			password = base64.RawURLEncoding.EncodeToString(buf)
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return "", err
			}
			if err := privatefile.WriteNew(path, []byte(password+"\n")); err != nil {
				return "", err
			}
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return "", err
		}
		u.PasswordHash = string(hash)
		s.InitialPasswordFile = path
		return path, nil
	}
	return "", nil
}

func setPassword(s *Settings, name, password string) error {
	if len(password) > maxPasswordBytes {
		return fmt.Errorf("%s 口令超过 %d 字节（bcrypt 上限）", name, maxPasswordBytes)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("生成 %s 口令哈希失败：%w", name, err)
	}
	// 环境变量注入的若是内置默认口令，沿用内置哈希：重新加盐会让按哈希比对的
	// 默认口令告警、就绪闸和配置页提示全部漏报。
	for _, def := range []string{defaultAdminHash, defaultViewerHash} {
		if bcrypt.CompareHashAndPassword([]byte(def), []byte(password)) == nil {
			hash = []byte(def)
		}
	}
	for i := range s.Users {
		if s.Users[i].Name == name {
			s.Users[i].PasswordHash = string(hash)
			return nil
		}
	}
	return fmt.Errorf("环境变量要求设置 %s 口令，但 admin.users 里没有该账号", name)
}

// splitOrigins 解析跨域白名单：支持逗号/分号/空白分隔（Windows 下环境变量常写成
// "a,b" 或 "a;b"），也支持带引号的整体值。逐项去掉尾部斜杠，空项忽略。
func splitOrigins(raw string) []string {
	raw = strings.Trim(strings.TrimSpace(raw), `"'`)
	f := func(r rune) bool {
		return r == ',' || r == ';' || r == '\n' || r == '\t' || r == ' '
	}
	var out []string
	for _, item := range strings.FieldsFunc(raw, f) {
		if item = strings.Trim(strings.TrimSpace(item), `"'`); item != "" {
			out = append(out, strings.TrimRight(item, "/"))
		}
	}
	return out
}

// IsDefaultPasswordHash 判断当前账号是否仍使用随仓库公开的内置默认口令哈希。
func IsDefaultPasswordHash(hash string) bool {
	return hash == defaultAdminHash || hash == defaultViewerHash
}

// DefaultPasswordWarnings 返回仍在用内置默认口令的账号（不阻断启动，由调用方大声告警）。
// 强制改密需要首启引导与改密接口配合，属产品决策，这里只做可见性。
func DefaultPasswordWarnings(users []User) []string {
	defaults := map[string]string{
		defaultAdminHash:  "admin/123456",
		defaultViewerHash: "历史版本内置的只读口令",
	}
	var out []string
	for _, u := range users {
		if hint, ok := defaults[u.PasswordHash]; ok {
			out = append(out, fmt.Sprintf("账号 %s（%s）仍在使用内置默认口令（%s），请用 %s / %s 注入新口令或替换 bcrypt 哈希", u.Name, u.Role, hint, EnvAdminPassword, EnvViewerPassword))
		}
	}
	return out
}
