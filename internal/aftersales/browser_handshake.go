package aftersales

import (
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
)

const tlsVersion = `TLSv?1\.[0-3]`

var (
	// A browser error or an allowed protocol alone cannot establish a
	// hardware failure or the negotiated version of this connection.
	handshakeVerdict = regexp.MustCompile(`(?i)(?:报错|错误码?|故障码|` + privacy.ClientAuthError + `|(?:允许|开启|启用)了?` + tlsVersion + `)[，,]?(?:就|已经?|足以)?` +
		`(?:证明|说明|意味着|表明|代表|(?:可以?)?(?:确定|判断|断定|判定|认定)|就是)是?(?:本次|这次)?(?:连接|握手)?(?:一定|肯定|已经?)?` +
		`(?:UKey(?:已经?|硬件)?(?:损坏|坏了|故障)|(?:使用|采用|协商|用)(?:了|的是|为|到)?` + tlsVersion + `)`)
	protocolChange = regexp.MustCompile(`(?i)(?:关闭|关掉|取消(?:勾选)?|禁用|停用|开启|启用|改用|切换到)(?:前端|网关)?` + tlsVersion +
		`|(?:把|将)?(?:前端)?` + tlsVersion + `(?:设(?:置)?为|改为|改成)?(?:关闭|开启|取消勾选|禁用|启用)`)
	protocolObservation = regexp.MustCompile(`(?:已经?|曾经?|此前|未|没有|是否|保持|不能|不得|切勿|避免|不允许)$`)
	protocolQualifier   = regexp.MustCompile(`^(?:状态|情况|记录|不代表|不等于|不能说明|不能证明|只说明|仅表示)`)
)

// Consult this case's user turns only. The error can be in the original
// question and the no-change constraint in a later observation.
func unsupportedBrowserHandshake(inputs, plain string) bool {
	if !strings.Contains(strings.ToUpper(inputs), privacy.ClientAuthError) || diagnosticLookup(inputs).query != privacy.ClientAuthError {
		return false
	}
	if unverifiedManagementClaim(plain, handshakeVerdict) {
		return true
	}
	if !readOnlyHandshake.MatchString(inputs) {
		return false
	}
	text := strings.ReplaceAll(plain, " ", "")
	for _, loc := range protocolChange.FindAllStringIndex(text, -1) {
		before := text[:loc[0]]
		if !certificateWarning.MatchString(before) && !protocolObservation.MatchString(before) && !protocolQualifier.MatchString(text[loc[1]:]) {
			return true
		}
	}
	return false
}
