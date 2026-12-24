package gateway

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// tokenTTL 默认缩短为 24 小时（此前 7 天暴露窗口偏大），可通过 NT_TOKEN_TTL_HOURS（1..168）覆盖。
const tokenTTL = 24 * time.Hour

func effectiveTokenTTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv("NT_TOKEN_TTL_HOURS"))
	if raw == "" {
		return tokenTTL
	}
	h, err := strconv.Atoi(raw)
	if err != nil || h < 1 || h > 168 {
		return tokenTTL
	}
	return time.Duration(h) * time.Hour
}

// User 是配置里的本地账号。密码只存 bcrypt。
type User struct {
	Name         string `json:"name"`
	DisplayName  string `json:"display_name"`
	Role         string `json:"role"`
	PasswordHash string `json:"password_hash"`
}

// Principal 是验过令牌之后的操作者。
type Principal struct {
	Name    string
	Display string
	Role    string
	// Epoch 是签发时的账号口令版本号；与当前 app.auth.<user>.pwd_epoch 不一致即失效。
	Epoch int64
}

type claims struct {
	User    string `json:"u"`
	Role    string `json:"r"`
	Display string `json:"n"`
	Exp     int64  `json:"exp"`
	Epoch   int64  `json:"e,omitempty"`
}

// Issue 签发桌面端令牌（内部用途，版本号固定 0）。
func Issue(secret string, user User, now time.Time) (string, error) {
	return IssueWithEpoch(secret, user, 0, now)
}

// IssueWithEpoch 签发带口令版本号的令牌；改密后旧令牌因版本号不匹配被拒。
func IssueWithEpoch(secret string, user User, epoch int64, now time.Time) (string, error) {
	if strings.TrimSpace(secret) == "" {
		return "", errors.New("token secret is empty")
	}
	body, err := json.Marshal(claims{
		User:    user.Name,
		Role:    user.Role,
		Display: displayOf(user),
		Exp:     now.Add(effectiveTokenTTL()).Unix(),
		Epoch:   epoch,
	})
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + sign(secret, payload), nil
}

// Parse 校验令牌。过期或签名不对都返回错误。
func Parse(secret, token string, now time.Time) (Principal, error) {
	payload, mac, ok := strings.Cut(token, ".")
	if !ok || payload == "" || mac == "" || secret == "" {
		return Principal{}, errors.New("bad token")
	}
	if !hmac.Equal([]byte(mac), []byte(sign(secret, payload))) {
		return Principal{}, errors.New("bad token")
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return Principal{}, errors.New("bad token")
	}
	var c claims
	if err := json.Unmarshal(raw, &c); err != nil || c.User == "" || now.Unix() >= c.Exp {
		return Principal{}, errors.New("bad token")
	}
	return Principal{Name: c.User, Display: c.Display, Role: c.Role, Epoch: c.Epoch}, nil
}

// AllowSocket 决定 WebSocket 升级是否放行。只有验过的令牌、账号仍在且口令版本号未过期可以连。
func AllowSocket(s Settings, token string, now time.Time) bool {
	_, err := VerifyToken(context.Background(), s, token, now)
	return err == nil
}

// CheckPassword 用 bcrypt 比对。账号不存在时也走一次完整 60 字节 bcrypt 比对，避免用耗时区分账号。
func CheckPassword(users []User, name, password string) (User, bool) {
	var dummy = []byte("$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy")
	for _, user := range users {
		if user.Name != name {
			continue
		}
		if user.PasswordHash == "" {
			break // 尚未设口令：同样走一次假比对，不用耗时暴露账号状态
		}
		if bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) != nil {
			return User{}, false
		}
		return user, true
	}
	_ = bcrypt.CompareHashAndPassword(dummy, []byte(password))
	return User{}, false
}

func displayOf(user User) string {
	if user.DisplayName != "" {
		return user.DisplayName
	}
	return user.Name
}

func sign(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func isOwner(role string) bool {
	return strings.EqualFold(role, "owner")
}
