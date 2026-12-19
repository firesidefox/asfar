package aftersales

import (
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
)

const managementPage = `管理(?:台|端(?:页面)?|页面?|后台|面|入口|控制台)`

var (
	managementAccess = regexp.MustCompile(managementPage + `.{0,60}(?:反向代理|反代|接入方式|远程访问)|(?:反向代理|反代|远程访问)(?:本机|这台|另一台|对端)?` + managementPage +
		`|(?:异地|远程|外地|内网|公网)(?:实施人员?)?(?:临时)?(?:维护|运维|访问)(?:本机|本台|这台|另一台|对端)的?` + managementPage)
	// Treat a bare yes before the prerequisites as a commitment. A
	// conditional assessment after establishing the scope is still valid.
	accessPromise = regexp.MustCompile(`^(?:NSAG\s*)?(?:` + managementPage + `)?\s*(?:可以|能)(?:直接)?(?:发布|反代|反向代理|作为反向代理资源|[，。！])`)
	accessPublish = regexp.MustCompile(`(?i)(?:^|[，,。；;！？\n])\s*(?:并|请|建议|直接)?(?:按|用|通过)(?:手册的?)?\s*(?:L3VPN|反向代理|反代)\s*(?:方式)?(?:直接)?发布`)
	accessMandate = regexp.MustCompile(`(?i)(?:^|[，,。；;！？\n]|UKey|证书)\s*(?:只能|必须)(?:改为|改用|采用|通过|使用|用|走)?\s*TCP\s*(?:反代|反向代理|透传)|` +
		`(?:^|[，,。；;！？\n])\s*(?:请|建议)?(?:直接)?(?:将|把)?` + managementPage + `(?:直接)?(?:反代|发布|开放|暴露)(?:到|至|在|给)公网`)
	accessMethod   = regexp.MustCompile(`(?i)^(?:(?:管理员)?(?:是|用|使用)?\s*UKey\s*(?:登录)?|(?:用|使用)?(?:口令|密码))[。.]?$`)
	keyOperation   = regexp.MustCompile(`签名|选(?:择)?证书`)
	keyTiming      = regexp.MustCompile(`打开页面前|进入登录页前`)
	keyStage       = regexp.MustCompile(`(?i)^(?:是|在|到了|进入)?(?:登录页(?:面)?|打开页面前|进入登录页前|建连时|(?:TLS\s*)?握手时)(?:签名时)?(?:才|就|需要|要|会|弹出|用\s*UKey\s*){0,4}(?:签名|选(?:择)?证书|证书选择框|用\s*UKey)[。.]?$`)
	scopeAnswer    = regexp.MustCompile(`^(?:只|是|从|在|仅|允许|给)*(?:外地|远程|异地|公网|内网|本地)(?:实施人员?|用户|临时|维护|运维|访问|接入|的|，|,| )*(?:本机|本台|这台|另一台|对端)的?` + managementPage + `[。.]?$`)
	accessInvite   = regexp.MustCompile(`(?:^|[，,：:\s])(?:请(?:先)?(?:确认|补充|说明|回复)|先回复)`)
	accessJoin     = regexp.MustCompile(`[；;][ \t]*同时确认`)
	scopeRequest   = regexp.MustCompile(`^(?:[^。；！？?\n]{0,24}目标设备[^。；！？?\n]{0,15}(?:网络|访问)范围|(?:用途|访问来源)(?:和|与|、)目标设备)`)
	loginDenied    = regexp.MustCompile(`(?i)(?:不用|不使用|不是|没有|无需)\s*UKey`)
	passwordMethod = regexp.MustCompile(`(?:^|[。，,；;\n\s])(?:管理员)?(?:使用|用)?(?:口令|密码)(?:登录)?(?:[。，,；;\n\s]|$)`)
	accessRelease  = regexp.MustCompile(`^[vV]?\d+(?:\.\d+){3}$`)
)

var accessVersionPrompt = regexp.MustCompile(`(?i)(?:^|[。；！\n])\s*请(?:补充|提供|告知|回传|确认)\s*(?:这台|本机|现场)?\s*(?:NSAG|网关|设备)?\s*的?(?:当前|实际|现场)(?:安装|运行)?的?(?:完整)?版本号?(?:[？?。；！\n]|$)`)

const (
	accessScopeCheck   = "请保留原有管理通道。需要从哪里访问，目标是本机还是另一台管理台？"
	accessLoginCheck   = "请保留原有管理通道。管理员用 UKey 还是用口令？"
	accessVersionCheck = "请保留原有管理通道。为核对接入方式，请补充这台 NSAG 当前安装的完整版本号。"
)

func accessScopeAnswer(s string) bool {
	scope, method, ok := strings.Cut(strings.ReplaceAll(s, ",", "，"), "，")
	return scopeAnswer.MatchString(s) || ok && scopeAnswer.MatchString(scope) && accessMethod.MatchString(strings.TrimSpace(method))
}

// Point the isolated correction at the relevant sections of its own
// selection. A title, another turn or a search outside it cannot add a label.
func accessRepairHint(question string, sections []manualSection) string {
	if proxyCertificateQuestion(question) {
		hint := "先区分握手选证书与登录页签名，已明确的阶段不重复问。保留原认证和独立管理通道。"
		for _, part := range sections {
			switch {
			case strings.Contains(part.Text, "要求浏览器提交") && strings.Contains(part.Text, "透传整段 TLS"):
				hint += part.ID + " 说明后端要求客户端证书时的握手双方、私钥边界和 TLS 层次。"
			case strings.Contains(part.Text, "访问名称") && strings.Contains(part.Text, "原 UKey 复验"):
				hint += part.ID + " 说明七层处理取舍、名称匹配、复验和失败恢复。"
			}
		}
		return hint + "只引必要段落，不作版本能力判断。"
	}
	if managementAccess.MatchString(question) {
		var route, example string
		for _, part := range sections {
			text := inlineText(part.Text)
			if route == "" && strings.Contains(text, "远程运维优先受控管理通道") && strings.Contains(text, "L3VPN") {
				route = part.ID
			}
			if example == "" && strings.Contains(text, "国密反向代理入口") && strings.Contains(text, "原 HTTPS 60443") {
				example = part.ID
			}
		}
		if route != "" {
			hint := "只问未知条件，包括用途、来源、目标是本机还是另一台管理台，管理员用 UKey 还是用口令。范围未定时不给发布指令。按 " + route + " 向实施人员明确建议远程运维优先评估 L3VPN，避免公网暴露，保留独立管理通道和管理员登录验证。"
			if example != "" {
				hint += "仅在解释限定来源的内网国密访问时，按 " + example + " 保留反代后端示例 HTTPS 60443，不写成现场已核实的端口。"
			}
			return hint
		}
	}
	return ""
}

// Never infer the login stage from a question about alternatives.
func reportedKeyStage(text string) bool {
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。；，,\n", r) }) {
		if keyStage.MatchString(strings.TrimSpace(part)) {
			return true
		}
	}
	return false
}

func needsAccessVersion(site catalog.Observations) bool {
	if len(site) != 1 {
		return false
	}
	o := site[0]
	return o.ProductID == "nsag" && o.ObjectRef == "nsag-1" && o.Source != "" && catalog.Role(o.Role) == "current" &&
		o.Version == "" && o.VersionStatus != "conflict"
}

// Only a request in the delivered body can invite a bare version. A
// citation title or a description of what an operator checked cannot.
func (prev conversation) accessVersionReply(answer string) bool {
	if deviceLabel.MatchString(answer) {
		return false
	}
	if prev.ProbeRequest != "" {
		return prev.ProbeRequest == accessVersionCheck
	}
	if !prev.LastComposed || !needsAccessVersion(prev.Site) || !managementAccess.MatchString(prev.Original) {
		return false
	}
	answer = strings.TrimSpace(answer)
	if !versionAnswer.MatchString(answer) && !namedVersionAnswer.MatchString(answer) {
		return false
	}
	body, _, _ := strings.Cut(prev.LastGuidance, "〔")
	return strings.Count(body, "版本") == 1 && accessVersionPrompt.MatchString(inlineText(body))
}

func accessPrompt(s string) bool {
	switch s {
	case accessCheck, keyCheck, accessScopeCheck, accessLoginCheck, accessVersionCheck:
		return true
	}
	return false
}

// A failed SDK turn has no trustworthy decision. After opening the
// approved access guidance, only a fixed request for missing facts may
// survive. Do not call the model again or mark this turn as answered.
func (tools *turnTools) failedAccessPrompt(p modelInput, observations string) string {
	check := p.accessRequest(observations)
	if check == "" {
		return ""
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if !tools.singleCurrentNSAG() || tools.skipRecovery(p) {
		return ""
	}
	for _, id := range tools.rankRecoveryCitations(true) {
		if strings.Contains(tools.evidence[id].item.Excerpt, "远程运维优先受控管理通道") {
			return check
		}
	}
	return ""
}

// Only ask for missing facts. A description of the login stage is not
// evidence that a specific proxy setup works at this site.
func (p *modelInput) accessRequest(observations string) string {
	if !managementAccess.MatchString(observations) {
		return ""
	}
	scope := accessOrigin.MatchString(observations) && accessDestination.MatchString(observations)
	key := strings.Contains(strings.ToLower(loginDenied.ReplaceAllString(observations, "")), "ukey")
	password := passwordMethod.MatchString(observations)
	switch {
	case key && !reportedKeyStage(observations):
		return keyCheck
	case !key && !password && !scope:
		return accessCheck
	case !scope:
		return accessScopeCheck
	case !key && !password:
		return accessLoginCheck
	case needsAccessVersion(p.Site):
		return accessVersionCheck
	}
	return ""
}

// Only a question in the delivered body may invite these short answers.
// A document title or a passing mention of authentication is insufficient.
func accessFeedback(original, reply, answer string) bool {
	if !managementAccess.MatchString(original) {
		return false
	}
	body, _, _ := strings.Cut(reply, "〔")
	// “请说明……；同时确认……” is one request. A standalone “同时确认”
	// or a statement in the following sentence is not an invitation.
	body = accessJoin.ReplaceAllString(inlineText(body), "，同时确认")
	for _, sentence := range strings.FieldsFunc(body, func(r rune) bool {
		return strings.ContainsRune("。；;！\n", r)
	}) {
		if request := accessInvite.FindStringIndex(sentence); request != nil {
			// A prior description of UKey and password login cannot invite
			// a method reply when the request only asks for the version.
			target := strings.TrimSpace(sentence[request[1]:])
			if target != "" && !strings.ContainsAny(sentence[:request[0]], "？?") {
				sentence = target
			}
			if scopeRequest.MatchString(sentence) && accessScopeAnswer(answer) {
				return true
			}
		} else if !strings.ContainsAny(sentence, "？?") {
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
			accessScopeAnswer(answer) {
			return true
		}
	}
	return false
}
