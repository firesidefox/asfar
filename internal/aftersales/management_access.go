package aftersales

import (
	"regexp"
	"strings"
)

const managementPage = `管理(?:台|端(?:页面)?|页面?|后台|面|入口|控制台)`

var (
	managementAccess = regexp.MustCompile(managementPage + `.{0,60}(?:反向代理|反代|接入方式|远程访问)|(?:反向代理|反代|远程访问)(?:本机|这台|另一台|对端)?` + managementPage)
	// Treat a bare yes before the prerequisites as a commitment. A
	// conditional assessment after establishing the scope is still valid.
	accessPromise = regexp.MustCompile(`^(?:NSAG\s*)?(?:` + managementPage + `)?\s*(?:可以|能)(?:直接)?(?:发布|反代|反向代理|作为反向代理资源|[，。！])`)
	accessMandate = regexp.MustCompile(`(?i)(?:^|[，,。；;！？\n]|UKey|证书)\s*(?:只能|必须)(?:改为|改用|采用|通过|使用|用|走)?\s*TCP\s*(?:反代|反向代理|透传)|` +
		`(?:^|[，,。；;！？\n])\s*(?:请|建议)?(?:直接)?(?:将|把)?` + managementPage + `(?:直接)?(?:反代|发布|开放|暴露)(?:到|至|在|给)公网`)
	accessMethod = regexp.MustCompile(`(?i)^(?:(?:管理员)?(?:是|用|使用)?\s*UKey\s*(?:登录)?|(?:用|使用)?(?:口令|密码))[。.]?$`)
	keyOperation = regexp.MustCompile(`签名|选(?:择)?证书`)
)

// Only ask for missing facts. A description of the login stage is not
// evidence that a specific proxy setup works at this site.
func accessRequest(observations string) string {
	if !managementAccess.MatchString(observations) {
		return ""
	}
	if strings.Contains(strings.ToLower(observations), "ukey") {
		if !keyOperation.MatchString(observations) {
			return keyCheck
		}
		return ""
	}
	return accessCheck
}

// Only a question in the delivered body may invite these short answers.
// A document title or a passing mention of authentication is insufficient.
func accessFeedback(original, reply, answer string) bool {
	if !managementAccess.MatchString(original) {
		return false
	}
	body, _, _ := strings.Cut(reply, "〔")
	for _, sentence := range strings.FieldsFunc(inlineText(body), func(r rune) bool {
		return strings.ContainsRune("。；！\n", r)
	}) {
		if !strings.ContainsAny(sentence, "？?") && !strings.Contains(sentence, "请确认") && !strings.Contains(sentence, "请补充") {
			continue
		}
		if strings.Contains(strings.ToLower(sentence), "ukey") {
			if keyStage.MatchString(answer) && keyOperation.MatchString(sentence) {
				return true
			}
			if accessMethod.MatchString(answer) && (strings.Contains(sentence, "口令") || strings.Contains(sentence, "密码")) {
				return true
			}
		}
		if strings.Contains(sentence, "本机") && (strings.Contains(sentence, "另一台") || strings.Contains(sentence, "对端")) &&
			accessOrigin.MatchString(answer) && accessDestination.MatchString(answer) {
			return true
		}
	}
	return false
}
