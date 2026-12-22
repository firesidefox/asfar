// Package privacy removes common secrets from after-sales text. This baseline
// cannot recognize every customer name, private address or device identifier.
// A human must review imported drafts before publication.
package privacy

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/types"
	"github.com/firesidefox/asfar/internal/utils"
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

func stripValues(s string) string {
	for _, p := range sensitive {
		s = p.ReplaceAllString(s, types.RedactedMemoryPlaceholder)
	}
	return s
}

func Text(s string) string {
	out, _ := types.RedactSensitive(stripValues(s))
	return out
}

var privateAddress = regexp.MustCompile(`\b(?:10\.\d{1,3}|172\.(?:1[6-9]|2\d|3[01])|192\.168)\.\d{1,3}\.\d{1,3}\b`)

// RepositoryText is shared by Git ingestion and the replay-only file reader.
// Apply it to whole files before splitting lines or indexing.
func RepositoryText(s string) string {
	return privateAddress.ReplaceAllString(ManualText(utils.CleanMarkdown(s)), types.RedactedMemoryPlaceholder)
}

func HasPrivateAddress(s string) bool { return privateAddress.MatchString(s) }

// ScreenText preserves the order of OCR lines, including error codes.
func ScreenText(s string) string {
	return privateAddress.ReplaceAllString(ManualText(s), types.RedactedMemoryPlaceholder)
}

const loginNoun = `(?:密码|口令)登录|口令认证|口令 vs UKey|密码/(?:UKey|证书)/(?:外部 )?SSO|(?:密码|口令)与证书|密码且已绑证书`
const deviceNoun = `(?:密码机|密钥不落地)(?:[ \t]*(?:SSL|TLS)|[ \t]+(?:PFX|CSR|SM[12]|Index|SDK))?`

// Match the whole manual label before the shorter device name. This also
// lets technicalAssignment remove values assigned to the label.
const noun = loginNoun + "|密码机诊断日志|" + deviceNoun + `|密码(?:策略|设备|安全|算法|代填|找回|重置|审计|卡|认证|错误)|口令(?:错误|策略)|密钥(?:交换|协商|管理|长度|对|用法|文件)`

// ClientAuthError is the complete public identifier in the NSAG browser guide.
const ClientAuthError = "ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS"

var loginTerm = regexp.MustCompile(loginNoun)
var deviceTerm = regexp.MustCompile(deviceNoun)
var publishedTerm = regexp.MustCompile(loginNoun + "|" + deviceNoun)

const deviceSuffix = `异常|连接|配置|运行|测试|连通|证书|设备|模式|类型|厂商|选项|集成|加密|字段|流程|处理|结构|功能|导入|操作|材料|双证|方案|无法|是否|信封|链路|调用|的|与|和`
const deviceEnd = `[，。、；！？（）「」“”【】|)\].,;?!]`

var deviceBoundary = regexp.MustCompile(`^[ \t]*(?:$|[\r\n]|` + deviceEnd + `|异常[:：]|(?:` + deviceSuffix + `)(?:$|[\p{Han}\s]|` + deviceEnd + `))`)

// The memory filter accepts a value on a later line. Only a standalone
// local Markdown image can follow this UI label without being a value.
var forgotPasswordImage = regexp.MustCompile(`(?m)忘记密码([ \t]*\r?\n[\t \r\n]*!\[[\p{Han}_0-9 -]{1,80}\]\(uploads/[\p{Han}_0-9 -]{1,100}\.(?:png|jpe?g)\)[ \t]*\r?)$`)
var loginValue = regexp.MustCompile(`(?:` + loginNoun + `)[ \t]*[a-zA-Z0-9_][^\s,;，。、；]*`)
var loginBoundary = regexp.MustCompile(`^[ \t]*(?:$|[\r\n，。、；！？（）「」“”【】|)\].,;?!]|\*\*(?:$|[\p{Han}\s。，）])|[\p{Han}])`)
var technicalTerm = regexp.MustCompile(noun)
var longToken = regexp.MustCompile(`[a-zA-Z0-9_-]{40,}`)

const assignedValue = `\s*(?:"[^"\r\n]*"|'[^'\r\n]*'|[^\s,;，。、；！？]+)`

var technicalAssignment = regexp.MustCompile(`(?i)(?:` + noun + `)[*_\x60\s]*(?:的?\s*(?:值|内容|pin|密码|口令|密钥|秘钥))?[*_\x60\s]*[:=：＝是为]` + assignedValue)

// Labels can include a role or field name before the credential, as in
// 密码机的管理员 PIN. A question like 配置是否正确 is not an assignment.
var deviceAssignment = regexp.MustCompile(`(?i)(?:密码机|密钥不落地)[\p{Han}\w*\x60 \t()（）【】「」-]*` +
	`(?:[=＝]|(?:值|内容|pin码?|密码|口令|密钥|秘钥|token|配置|账号|用户名|key)[*\x60\s)）】」]*[:：是为])` + assignedValue)
var deviceQuestion = regexp.MustCompile(`^(?:密码机|密钥不落地)(?:配置)?是否[\p{Han}]*[？?”」]*$`)
var deviceValue = regexp.MustCompile(`密码机密钥\s+` + assignedValue +
	`|(?:密码机(?:诊断日志)?|密钥不落地)[ \t]+[a-zA-Z0-9_-][^\s,;，。、；！？]*`)

// ManualText preserves technical nouns in product manuals. The general
// memory filter also treats unlabelled Chinese password values as secrets.
// Break only known nouns before that filter, leaving assignments, URLs,
// credential prefixes and adjacent values subject to the normal checks.
func ManualText(s string) string {
	return filterTerms(s, technicalTerm)
}

// LoginText preserves authentication terminology in full Git publications.
// Other manual exceptions, including diagnostic identifiers, do not apply.
func LoginText(s string) string {
	if !loginTerm.MatchString(s) {
		return Text(s)
	}
	return filterTerms(s, loginTerm)
}

// ProblemText preserves public diagnostics without allowing the additional
// handbook terms in a user's message or changing the follow-up validator.
func ProblemText(s string) string {
	return filterTerms(s, deviceTerm)
}

// PublishedText is restricted to searches and fully approved NSAG Git text.
func PublishedText(s string) string {
	return filterTerms(s, publishedTerm)
}

func filterTerms(s string, terms *regexp.Regexp) string {
	if terms != technicalTerm && !terms.MatchString(s) && !strings.Contains(s, ClientAuthError) {
		return Text(s)
	}
	// A technical assignment can start with a PEM header or Bearer.
	// Strip the complete value before consuming its first word.
	redact := func(v string) string {
		if deviceQuestion.MatchString(v) {
			return v
		}
		return types.RedactedMemoryPlaceholder
	}
	s = deviceAssignment.ReplaceAllStringFunc(stripValues(s), redact)
	s = technicalAssignment.ReplaceAllStringFunc(s, redact)
	s = loginValue.ReplaceAllString(s, types.RedactedMemoryPlaceholder)
	s = deviceValue.ReplaceAllStringFunc(s, func(v string) string {
		if term := deviceTerm.FindString(v); strings.ContainsAny(term, " \t") && deviceBoundary.MatchString(v[len(term):]) {
			return v
		}
		return types.RedactedMemoryPlaceholder
	})
	const marker = "\uE000"
	if strings.Contains(s, marker) {
		return Text(s)
	}
	if terms == technicalTerm {
		s = forgotPasswordImage.ReplaceAllString(s, "忘记密"+marker+"码${1}")
	} else if terms == publishedTerm {
		// The approved label compares two devices. Keep the second noun
		// available for the same independent boundary check as elsewhere.
		s = strings.ReplaceAll(s, "密码卡与外接密码机", "密"+marker+"码卡与外接密码机")
	}
	// Uppercase diagnostic names may exceed the generic opaque token limit.
	// Always remove labelled credentials before treating a name as public.
	if terms != loginTerm && strings.Contains(s, "ERR_SSL_") {
		s = longToken.ReplaceAllStringFunc(s, func(name string) string {
			if name == ClientAuthError || terms == technicalTerm && name == "ERR_SSL_HANDSHAKE_NO_MATCHING_CERTIFICATE_FOUND" {
				return strings.ReplaceAll(name, "_", "_"+marker)
			}
			return name
		})
	}
	var b strings.Builder
	start := 0
	for _, m := range terms.FindAllStringIndex(s, -1) {
		tail := strings.TrimLeftFunc(s[m[1]:], unicode.IsSpace)
		r, _ := utf8.DecodeRuneInString(tail)
		if loginTerm.MatchString(s[m[0]:m[1]]) {
			// A Markdown table cell can end with a vertical bar. Neither
			// a token suffix nor most ASCII punctuation ends a label.
			if strings.ContainsRune("是为", r) || !loginBoundary.MatchString(s[m[1]:]) {
				continue
			}
		} else if deviceTerm.MatchString(s[m[0]:m[1]]) {
			if !deviceBoundary.MatchString(s[m[1]:]) {
				continue
			}
		} else if tail != "" && (strings.ContainsRune(":=：＝是为", r) || !unicode.Is(unicode.Han, r) && !unicode.IsPunct(r)) {
			continue
		}
		_, size := utf8.DecodeRuneInString(s[m[0]:])
		end := m[0] + size
		b.WriteString(s[start:end])
		b.WriteString(marker)
		start = end
	}
	if start > 0 {
		b.WriteString(s[start:])
		s = b.String()
	}
	out, _ := types.RedactSensitive(s)
	return strings.ReplaceAll(out, marker, "")
}
