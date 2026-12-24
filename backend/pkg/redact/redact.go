// Package redact 在写日志前遮住令牌、密码和密钥。
package redact

import (
	"regexp"
	"strings"
)

const mask = "***"

// secretName 匹配字段名：access_token、X-Api-Key、client_secret 这类前后缀写法也算。
const secretName = `[\w-]*(?:password|passwd|secret|token|api[_-]?key|authorization|dsn|webhook)[\w-]*`

var (
	nameRe = regexp.MustCompile(`(?i)^` + secretName + `$`)
	// 名字后面可以跟引号（JSON）、空白；值前可以有认证方案，方案本身保留、凭据遮住。
	pairRe   = regexp.MustCompile(`(?i)(\b` + secretName + `["']?\s*[:=]\s*["']?)((?:bearer|basic)\s+)?[^\s,;&"'}\]]+`)
	bearerRe = regexp.MustCompile(`(?i)\b(bearer\s+)[\w.~+/=-]{8,}`)
	userRe   = regexp.MustCompile(`(://)[^\s/@"']+@`)
	hookRe   = regexp.MustCompile(`(/hook/)[\w-]+`)
)

// Map 返回一份副本，敏感字段的值替换为 ***；嵌套的对象与数组一并处理。
func Map(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		if nameRe.MatchString(strings.TrimSpace(k)) {
			out[k] = mask
			continue
		}
		out[k] = value(v)
	}
	return out
}

func value(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return Map(t)
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = value(item)
		}
		return out
	}
	return v
}

// Line 遮住一行文本里的 key=value、JSON 字段、Bearer 令牌、地址里的账号口令与机器人 webhook。
func Line(s string) string {
	s = userRe.ReplaceAllString(s, "${1}"+mask+"@")
	s = hookRe.ReplaceAllString(s, "${1}"+mask)
	s = pairRe.ReplaceAllString(s, "${1}${2}"+mask)
	return bearerRe.ReplaceAllString(s, "${1}"+mask)
}
