package gateway

import (
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"strings"
	"time"
)

// 设备凭证：登录成功后发给客户端保存，下次登录时带上。
// 它不能代替口令，只用来把「这台设备以前登录成功过」和「同一地址上的陌生人」分开计数：
// 反向代理或容器 NAT 后面所有人共用一个来源地址，别人故意输错几次就会把本人一起锁在门外。
const deviceTTL = 180 * 24 * time.Hour

type deviceClaims struct {
	User string `json:"u"`
	ID   string `json:"d"`
	Exp  int64  `json:"exp"`
}

// 签名内容带固定前缀，设备凭证与登录令牌不能互相冒充。
func signDevice(secret, payload string) string { return sign(secret, "device."+payload) }

func issueDevice(secret, user string, now time.Time) string {
	id := make([]byte, 16)
	if _, err := rand.Read(id); err != nil {
		return ""
	}
	body, err := json.Marshal(deviceClaims{User: user, ID: base64.RawURLEncoding.EncodeToString(id), Exp: now.Add(deviceTTL).Unix()})
	if err != nil {
		return ""
	}
	payload := base64.RawURLEncoding.EncodeToString(body)
	return payload + "." + signDevice(secret, payload)
}

// deviceID 返回该账号名下有效设备凭证的编号；无效、过期或属于别的账号都返回空串。
func deviceID(secret, token, user string, now time.Time) string {
	payload, mac, ok := strings.Cut(token, ".")
	if !ok || payload == "" || secret == "" || !hmac.Equal([]byte(mac), []byte(signDevice(secret, payload))) {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return ""
	}
	var c deviceClaims
	if json.Unmarshal(raw, &c) != nil || c.User != user || now.Unix() >= c.Exp {
		return ""
	}
	return c.ID
}
