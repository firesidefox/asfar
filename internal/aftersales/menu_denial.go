package aftersales

import (
	"regexp"
	"strings"
)

const (
	denialSubject     = `(?i:sys)?(?:账[号户]|帐号|用户|角色)的?`
	denialPermission  = `(?:(?:(?:网络诊断|链路检测)(?:菜单)?|菜单)的?)?(?:访问)?权限`
	missingAccess     = `(?:(?:没有|无|缺少)` + denialPermission + `|无权访问|` + denialPermission + `(?:不足|不够))`
	requestMethodPath = `(?:GET|HEAD|POST|PUT|DELETE|PATCH|OPTIONS)[ \t]+/[a-z0-9._~%/-]*`
)

var (
	consoleContext     = regexp.MustCompile(`(?i)\bsys\b|系统管理员|管理台|控制台|菜单`)
	otherConsoleTarget = regexp.MustCompile(`(?i)资源|业务|反代|代理|客户端|另问|工单|附件|例如|样例|其他设备|另一台|traceroute|探测|连通`)
	consolePage        = regexp.MustCompile(`(?:打开|点击|进入|访问)[^。！？\n]{0,40}(?:页面|入口|菜单)|(?:管理台|控制台|菜单)页面`)
	requestDenied      = regexp.MustCompile(`(?i)(?:\bHTTP(?:/[123](?:\.\d)?)?|状态码(?:为|是)?|(?:请求|接口|XHR)\s*返回(?:了|的是|为)?)\s*[:：]?\s*403\b`)
	denialSummary      = regexp.MustCompile(`(?im)(?:(?:返回(?:了|的是|为)?|截?图(?:中|里)?的?|错误(?:码|代码)(?:为|是)?)\s*[:：]?\s*403\b|\b403\s+Forbidden\b|^\s*403\s*(?:说明|表明|表示|代表|证明|就是))`)
	deniedRequestRow   = regexp.MustCompile(`(?i)\b` + requestMethodPath + `[ \t]+(?:HTTP(?:/[123](?:\.\d)?)?[ \t]+)?403\b`)
	requestTarget      = regexp.MustCompile(`(?i)\b` + requestMethodPath)
	recordCount        = regexp.MustCompile(`\b403\s*条`)
	denialRoute        = regexp.MustCompile(`(?:^|[^a-zA-Z0-9_./%-])/403(?:$|[^a-zA-Z0-9_./%-])`)
	noPageRedirect     = regexp.MustCompile(`(?:页面|地址栏)(?:没有|没|未)跳转(?:到\s*/403)?\s*[，,。；;\n]`)
	networkPanel       = regexp.MustCompile(`(?i)F12|\bNetwork\b|XHR|fetch|网络面板|开发者工具|地址栏`)
	denialMethodPath   = regexp.MustCompile(`(?i)^(?:` + requestMethodPath + `[，, \t]+(.+?)|(.+?)[，, \t]+` + requestMethodPath + `)。?$`)
	denialQualifier    = regexp.MustCompile(`(?:不|可能|若|如果|假如|(?:没有|无|缺少)证据(?:能|可以)?|(?:核对|区分|判断)[^，,。；;！？\n]{0,24}还)$`)
	denialCause        = regexp.MustCompile(`(?i)(?:说明|表明|表示|代表|证明|确定|确认|就是|属于?|是因为|是|由|被)(?:为|是|被)?(?:当前|该|这个)?` +
		`(?:前端|后端|后台|代理|网关|路由|守卫|许可|License|` + denialSubject + `|权限)(?:路由|前置|守卫|接口|服务|层|权限|的){0,4}` +
		`(?:拒绝|拦截|拦下|返回(?:的|[，,。；;！!\n]|$)|不足|不够|导致|问题|限制|异常|` + missingAccess + `)|(?:角色|许可|License|(?:账[号户]|帐号)权限)(?:基本|均|都|都已)?(?:正常|没问题|无异常)`)
	// A declarative clause can assert a cause without a verb like “说明”.
	// Require both boundaries so a check, condition or question stays intact.
	assertedDenial = regexp.MustCompile(`(?:^|[，,。；;：:！!？?\n])(?:但|但实际上|但是|所以)?(?:当前|该|这个)?(?:` +
		denialSubject + missingAccess + `|(?:前端路由守卫|后端接口|网关|代理)(?:拒绝|拦截)了(?:这次|该|本次)请求)(?:[，,。；;！!\n]|$)`)
)

const denialRequestCheck = "仅凭请求返回 403 还不能确定是哪一层拒绝。请补充发生时间、请求方法和脱敏路径，便于对照同一次请求。请去掉查询参数和凭据。"
const denialTimeCheck = "仅凭请求返回 403 还不能确定是哪一层拒绝。请补充发生时间，便于按已提供的方法和路径对照同一次请求。"

// Normalize only for status detection. A copied Network row can contain
// 403 in the path or a record count even when the request succeeded.
func denialStatusText(text string) string {
	if !strings.Contains(text, "403") {
		return text
	}
	text = recordCount.ReplaceAllString(text, "多条")
	text = deniedRequestRow.ReplaceAllString(text, "HTTP 403")
	return requestTarget.ReplaceAllString(text, "请求")
}

// Only link a concrete observation from the same session to the delivered
// check. The status does not establish which layer rejected the request.
func denialNetworkReport(text string) bool {
	sameSession := strings.HasPrefix(text, "同一会话") || strings.HasPrefix(text, "同一登录会话")
	if !sameSession || deviceLabel.MatchString(text) || otherConsoleTarget.MatchString(text) || !networkPanel.MatchString(text) {
		return false
	}
	// “页面没有跳转” negates only navigation, not a separate HTTP
	// observation. Never treat a negated /403 target itself as evidence.
	text = denialStatusText(text)
	if requestDenied.MatchString(text) {
		text = noPageRedirect.ReplaceAllString(text, "，")
	} else if !denialRoute.MatchString(text) {
		return false
	}
	before, _, _ := strings.Cut(text, "403")
	return !otherMenuScenario.MatchString(before)
}

// A full report can identify a console page independently of a previous
// answer. Do not turn a business resource or a network trace into a menu case.
func (tools *turnTools) standaloneMenuDenial(p modelInput) bool {
	text := tools.message
	if !observedForbidden.MatchString(text) || p.Previous != nil || len(p.Images) != 0 ||
		!tools.singleCurrentNSAG() || tools.site[0].VersionStatus != "confirmed" || tools.site[0].Version == "" ||
		tools.skipRecovery(p) || deviceLabel.MatchString(text) || newTopic.MatchString(text) ||
		otherConsoleTarget.MatchString(text) || denialDetails.MatchString(text) ||
		echoProbe.MatchString(text) || probeFault.MatchString(text) || clusterLink.MatchString(text) {
		return false
	}
	before, _, _ := strings.Cut(text, "403")
	// A previous sentence may negate menu visibility, not the 403.
	observation := before
	if i := strings.LastIndexAny(before, "。！？\n"); i >= 0 {
		observation = before[i:]
	}
	return consoleContext.MatchString(before) && consolePage.MatchString(observation) &&
		!otherMenuScenario.MatchString(observation) && !backendEndpoint.MatchString(before)
}

func mentionsDenial(text string) bool {
	if !strings.Contains(text, "403") {
		return false
	}
	text = denialStatusText(text)
	return observedForbidden.MatchString(text) || requestDenied.MatchString(text) ||
		denialRoute.MatchString(text) || denialSummary.MatchString(text)
}

// A screenshot status may appear only in the draft. It can trigger the
// same attribution check but cannot establish an observation for the user.
func unsupportedDenialCause(message, plain string) bool {
	if !mentionsDenial(message) && !mentionsDenial(plain) {
		return false
	}
	text := strings.ReplaceAll(plain, " ", "")
	if assertedDenial.MatchString(text) {
		return true
	}
	for _, m := range denialCause.FindAllStringIndex(text, -1) {
		prefix := text[:m[0]]
		if !menuCaution.MatchString(prefix) && !denialQualifier.MatchString(prefix) {
			return true
		}
	}
	return false
}
