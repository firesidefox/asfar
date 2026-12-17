// Package privacy removes common secrets from after-sales text. This baseline
// cannot recognize every customer name, private address or device identifier.
// A human must review imported drafts before publication.
package privacy

import (
	"regexp"

	"github.com/Tencent/WeKnora/internal/types"
)

// Strip complete values before applying WeKnora's built-in patterns. For
// example a private-key header alone does not cover its following PEM body.
// Four numeric components may denote firmware versions, not IP addresses.
var sensitive = []*regexp.Regexp{
	regexp.MustCompile(`(?is)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?(?:-----END [A-Z0-9 ]*PRIVATE KEY-----|$)`),
	regexp.MustCompile(`(?i)https?://[^\s，。；、<>"']+`),
	regexp.MustCompile(`(?i)\b(?:authorization|proxy-authorization|cookie|set-cookie)\s*[:=]\s*[^\r\n]*`),
	regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+[a-z0-9._~+/=-]+`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+`),
	regexp.MustCompile(`(?i)(?:\bip(?:v4)?\b|地址)\s*[:=：＝为是]?\s*(?:[0-9]{1,3}\.){3}[0-9]{1,3}(?::[0-9]{1,5})?`),
	regexp.MustCompile(`(?i)(?:\b(?:password|passwd|pwd|secret|(?:client|app)[_-]?secret|(?:access|refresh|id|session|api|auth)?[_-]?token|(?:access|api)[_-]?key|webhook|username|account)\b` +
		`|密码|口令|密钥|秘钥|令牌|帐号|账号|用户名|客户名称?|设备序列号|设备标识|私钥)["']?\s*[:=：＝为是]\s*(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s,;，。、；]+)`),
	regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`),
}

func Text(s string) string {
	for _, p := range sensitive {
		s = p.ReplaceAllString(s, types.RedactedMemoryPlaceholder)
	}
	out, _ := types.RedactSensitive(s)
	return out
}
