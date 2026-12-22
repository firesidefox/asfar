package aftersales

import (
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

var (
	// A request for an error, a specific control or the login stage may be
	// relevant. Match only a generic question about progress through a UI.
	pagePrompt = regexp.MustCompile(`(?:^|[。！？!?\n])\s*(?:请问|请)?(?:说明|提供|补充|告知)?(?:一下)?(?:你|您)?(?:当前|现在|目前)?(?:所在的?页面(?:名称)?(?:或卡住的步骤)?|在哪个页面|卡在(?:哪一步|哪个步骤))(?:呢|吗)?[。！？!?]?$`)
	// A clarification has no citations. Leave requests for existing observations
	// and progress ("是否已保存") alone, but never publish a procedure here.
	clarificationProgress = regexp.MustCompile(`(?:已经?|是否)(?:完成|点击)?(?:保存(?:并发布)?|发布)|^(?:点击)?(?:保存|发布|重启)(?:之)?后(?:有|是否|提示|出现|报错|的)`)
	clarificationMenu     = regexp.MustCompile(`[→➜⇒>＞]|(?:菜单|路径|入口)(?:在|是|位于|为|[：:])|点击|单击|双击|依次选择|前往|跳转到|` +
		`(?:进入|展开|打开|请到|请在|位于).{0,40}(?:[「“【]|页|配置|管理|菜单|查看|核对|查找|升级)|[」”】](?:里|中|下)?的?[「“【]`)
	clarificationCommand = regexp.MustCompile(`(?i)[=＝]|(?:执行|运行|输入|敲入)[ ：:]*[a-z]|/[a-z0-9_.-]+/|\x60[^\x60\n]*[ /][^\x60\n]*\x60|\x60\x60\x60|` +
		`\b(?:sudo|shutdown|reboot)\b|\b(?:docker|podman|kubectl|systemctl|cat|ping|ip|curl|wget|grep)\s+[a-z0-9/.-]|\b[a-z][\w.-]*\s+--?[a-z]`)
	clarificationChange = regexp.MustCompile(`改为|改成|设为|置为|调成|(?:^|[，,。；;：:\n]|请|先|再|然后|并|建议|尝试|(?:把|将).{1,24})\s*(?:重新)?` +
		`(?:启用|停用|开启|关闭|禁用|切换|修改|重启|删除|执行|运行|保存|发布|勾选|设置)`)
	// “用 X 登录” can name a client or an authentication method. Require
	// an account label for arbitrary names, or an explicit administrator role.
	loginGiven = regexp.MustCompile(`(?i)(?:用|以)\s*(?:sys|admin|root|[\p{Han}]{0,5}管理员\s*(?:账号|身份)?|[a-z][\w.-]*\s*(?:账号|账户|用户|身份|角色))\s*登录|` +
		`登录(?:身份|账号|账户|用户|角色)?(?:的)?(?:是|为|[:：])\s*(?:[a-z][\w.-]*|[\p{Han}]{0,5}管理员)`)
	loginQuestion   = regexp.MustCompile(`(?i)登录(?:的)?(?:身份|账号|账户|用户|角色|是\s*(?:谁|哪|[a-z]))|(?:用|以)(?:.{0,12}(?:账号|用户|管理员|身份|角色).{0,5}|\s*[a-z][\w.-]*\s*)登录`)
	explicitVersion = regexp.MustCompile(`(?i)(?:\bupgradeVersion\b|(?:当前|安装|现场)版本号?)\s*(?:是|为|[:：])?\s*v?\d+(?:\.\d+){3,}\b`)
	otherVersion    = regexp.MustCompile(`另一|对端|补丁|客户端|包名|构建|升级包`)
	otherLoad       = regexp.MustCompile(`另一|对端|主机|备机|主节点|备节点|组建后|计划|拟由`)
	targetVersion   = regexp.MustCompile(`目标|计划|拟升级|准备升级`)
)

// Check the subject both before suppressing a duplicate clarification and
// before accepting the user's short answer. A client release, for instance,
// is independent of the gateway even when only the gateway is registered.
func (p *modelInput) versionSubject(q string, o catalog.Observation) bool {
	role := catalog.Role(o.Role)
	if subject := tbsgGateway.FindString(q); subject != "" && (o.ProductID == "" || p.tbsgProduct(subject) != o.ProductID) {
		return false
	}
	if otherVersion.MatchString(q) || len(clientsIn(q)) > 0 ||
		o.ProductID != "ca" && certificateIssuer.MatchString(q) ||
		role != "target" && targetVersion.MatchString(q) ||
		role != "previous" && strings.Contains(q, "升级前") ||
		role != "current" && strings.Contains(q, "当前") {
		return false
	}
	for _, product := range p.Products {
		if product.ID == o.ProductID {
			continue
		}
		for _, label := range append([]string{product.ID, product.Name}, product.Aliases...) {
			if label != "" && strings.Contains(strings.ToLower(q), strings.ToLower(label)) {
				return false
			}
		}
	}
	return true
}

// A bare number still answers the delivered question. Only apply it to a
// catalog observation when the question concerns that same version.
func (p *modelInput) versionForSite(prev conversation) bool {
	if prev.PendingVersion != nil {
		return true // A compatibility check already selected the precise slot.
	}
	if len(prev.Site) != 1 {
		return false
	}
	if prev.Question == nil {
		return true // The service already checked the management access prompt.
	}
	q := inlineText(prev.Question.Question)
	if !p.versionSubject(q, prev.Site[0]) {
		return false
	}
	labels := deviceLabel.FindAllString(q, 2)
	if len(labels) != 1 {
		return len(labels) == 0
	}
	// The only remaining picture may have been selected as "第二张" and
	// the follow-up may ask for "第二台". Use its actual original number.
	if len(prev.Pictures) == 1 && prev.Pictures[0].ObjectRef == prev.Site[0].ObjectRef {
		n := prev.Pictures[0].Number
		numbers := [...]string{"1一", "2二", "3三", "4四"}
		return n > 0 && n <= len(numbers) && strings.ContainsAny(labels[0], numbers[n-1])
	}
	original := deviceLabel.FindAllString(prev.Original, 2)
	return len(original) == 1 && original[0] == labels[0]
}

// Use only the already selected case, never a failed turn, the model's
// previous reply or an inferred version from a display label. This is a
// duplicate-question check only. It cannot establish a catalog observation.
func (p *modelInput) knownCurrentVersion(question, observations string) bool {
	if len(p.Site) > 1 || deviceLabel.MatchString(question) {
		return false
	}
	var o catalog.Observation
	if len(p.Site) == 1 {
		o = p.Site[0]
	}
	if !p.versionSubject(question, o) {
		return false
	}
	if catalog.Role(o.Role) != "current" || o.VersionStatus == "conflict" {
		return false
	}
	if o.VersionStatus == "confirmed" && (o.VersionGranularity == "exact" || o.VersionGranularity == "version" && strings.Count(o.Version, ".") >= 3) {
		return true
	}
	return explicitVersion.MatchString(observations)
}

// The caller has validated every item, including its citation handles.
// Keep the question unless the service can answer from opened originals.
func (tools *turnTools) answerBeforePagePrompt(p modelInput, question codex.AnswerItem, items []codex.AnswerItem) (string, int) {
	if len(question.Options) != 0 || question.Field != "purpose" && question.Field != "affected_object" ||
		!pagePrompt.MatchString(strings.TrimSpace(question.Question)) || tools.probe != unspecified ||
		pageFailure.MatchString(tools.message) || tools.skipRecovery(p) || tools.clientLookup {
		return "", 0
	}
	ids, _ := tools.recoverySelection(true, p.Defaults)
	if len(ids) == 0 {
		return "", 0
	}
	if len(items) > 1 {
		// Do not expand the selection supplied with a mixed answer.
		ids = nil
		for _, part := range items {
			if part.Kind == "clarify" {
				continue
			}
			if part.Kind != "guidance" || len(part.EvidenceIDs) == 0 {
				return "", 0
			}
			for _, id := range part.EvidenceIDs {
				if !tools.evidence[id].original {
					return "", 0
				}
				ids = append(ids, id)
			}
		}
		if len(ids) == 0 || len(ids) > maxRepairPassages {
			return "", 0
		}
	}
	switch {
	case tools.standbyPlanning():
		return tools.checkedStandbyPlan(ids, "")
	case tools.menuLocationOnly() && tools.message == tools.question:
		return tools.menuCheck(ids), 0
	case tools.singleCurrentNSAG() && tools.planningAccess(p):
		return tools.accessIntake(p, ids), 0
	}
	return "", 0
}

// After a failed correction, discard the draft and its choices. The only
// useful context here is a missing fact for the specific question we read.
func (tools *turnTools) failedSiteQuestion(p modelInput) string {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if p.Previous != nil || tools.skipRecovery(p) || tools.clientLookup || tools.probe != unspecified {
		return ""
	}
	if ids, _ := tools.recoverySelection(true, p.Defaults); len(ids) == 0 {
		return ""
	}
	plan := tools.standbyPlanning()
	menu := tools.missingMenuName()
	// A manual may have more than two opened rows. The ranking cap on
	// excerpts sent for repair must not decide which site fact is missing.
	for _, c := range tools.evidence {
		if !c.original || !approvedNSAGDocument(c.product, &c.item) || c.role != "current" {
			continue
		}
		for _, row := range strings.Split(inlineText(c.item.Excerpt), "\n") {
			if plan && c.item.ApplicableTo == tools.site[0].Version && standbyRole.MatchString(strings.TrimSpace(row)) {
				return loadCheck
			}
			if menu != "" && matchingMenuRow(row, menu) != nil && !menuQualifier.MatchString(row) &&
				tools.menuLocationOnly() && tools.menuProduct() == "nsag" && p.onlyProduct("nsag", tools.question) &&
				(len(tools.site) == 1 || len(p.Defaults) == 1 && p.Defaults[0] == "nsag") {
				return menuReleaseCheck
			}
		}
	}
	return ""
}

var sourceSubject = regexp.MustCompile(`(?i)源码|源代码|仓库|分支|提交号|source code`)
var sourceConclusion = regexp.MustCompile(`根据|显示|证实|表明|可见|后确认|最新源码`)
var sourceAssertion = regexp.MustCompile(`(?i)(?:已(?:经)?|刚|未(?:能)?|没有)(?:在线|联网|从远端)?(?:拉取|同步|读|查|检索|搜索|核对|核实|定位|命中|找到|确认)|` +
	`(?:查到|查过|查阅|命中|定位到|位于)|第\s*\d+\s*行|\.[a-z0-9]+:\d+\b|\b[0-9a-f]{7,40}\b`)

// Clarifications have no evidence IDs. Only the host can render a
// location or lookup result, even when a separate item cites a real hit.
func (tools *turnTools) sourceClaim(item codex.AnswerItem) bool {
	requested := tools.sourceRequested()
	claim := func(text string) bool {
		q := inlineText(text)
		mentions := sourceSubject.MatchString(q)
		return (requested || mentions) && sourceAssertion.MatchString(q) || mentions && sourceConclusion.MatchString(q)
	}
	if claim(item.Question) {
		return true
	}
	for _, option := range item.Options {
		if claim(option.Label) {
			return true
		}
	}
	return false
}

const (
	errorDetailCheck = "报错前做了什么操作？请补充完整报错文字、错误码或脱敏截图。"
	blankStageCheck  = "管理页面在登录前就空白，还是登录后才空白？如果有失败请求，请补充脱敏后的请求路径和状态码，不要附带查询参数或凭据。"
)

var (
	// A generic device picker may contain example image labels even on a
	// text-only turn. Do not install those choices as follow-up targets.
	numberedScreen = regexp.MustCompile(`(?:图(?:片)?\s*[一二三四1-4](?:$|[^张个份次步下并起])|第\s*[一二三四1-4]\s*张)`)
	incidentDetail = regexp.MustCompile(`错误码|状态码|报错|提示|操作|原文|登录(?:之)?[前后]|请求|哪个环节|哪一步|最后一步|时间|截图|截屏|图片|照片`)
	// Only replace a generic question about a first, otherwise unspecified
	// incident. Keep specific operations, affected pairs and quoted details.
	briefIncident = regexp.MustCompile(`(?i)^NSAG\s*(?:网关\s*)?(?:v?[0-9]+(?:\.[0-9]+){2,3}\s*)?(?:的)?` +
		`(?:(?:出现|提示|报|报了|报出)?(?:未知|不明)(?:错误|异常)|管理(?:台|页(?:面)?|界面)(?:显示|一片|是|出现)?(?:空白|白屏))了?` +
		`(?:[，,。 ]*(?:请(?:帮忙|专家)?(?:看一下|分析|排查)|怎么(?:查|排查|处理)))?[。？?!！]?$`)
)

func (p *modelInput) textIncidentQuestion(item codex.AnswerItem, q string) (codex.AnswerItem, string) {
	if len(p.Images)+len(p.Missing) != 0 {
		return item, ""
	}
	phantom := numberedScreen.MatchString(q)
	for _, opt := range item.Options {
		phantom = phantom || numberedScreen.MatchString(opt.Label)
	}
	version := item.Field == "version" || item.Field == "product_version"
	generic := (version || item.Field == "affected_object") && !incidentDetail.MatchString(q)
	if (phantom || generic) && p.Previous == nil && len(p.Site) == 1 && p.Site[0].ProductID == "nsag" &&
		briefIncident.MatchString(strings.TrimSpace(p.Message)) {
		question := errorDetailCheck
		if strings.Contains(p.Message, "管理") {
			question = blankStageCheck
		}
		return codex.AnswerItem{Kind: "clarify", Field: "affected_object", Question: question}, "incident_detail"
	}
	if !phantom {
		return item, ""
	}
	safe := codex.AnswerItem{Kind: "clarify", Field: "affected_object", Question: "请说明受影响的设备和具体操作。如有报错，请补充脱敏截图。"}
	if version && !p.knownCurrentVersion("", p.Message) {
		safe.Field, safe.Question = "version", "请补充设备当前安装的完整版本号。"
	} else if item.Field == "product" || item.Field == "product_id" {
		safe.Field, safe.Question = "product", productScopeQuestion
	}
	return safe, "missing_image"
}

func (p *modelInput) checkedClarification(item codex.AnswerItem, observations string) (codex.AnswerItem, string) {
	q := inlineText(item.Question)
	// A question can smuggle in the same unsupported diagnosis as a draft.
	// Discard its choices and only ask for missing observations.
	nsag := len(p.Site) > 0 || len(p.Defaults) == 1 && p.Defaults[0] == "nsag"
	for _, site := range p.Site {
		nsag = nsag && site.ProductID == "nsag"
	}
	report := observations + "\n" + p.Message
	if len(p.ProductQuestions) == 2 && unsupportedDenialCause(report, q) {
		return codex.AnswerItem{Kind: "clarify", Field: "affected_object",
			Question: "请按产品分别补充失败请求的时间、方法、脱敏路径和实际响应状态，以便对照各自的访问记录。"}, "menu_inference"
	}
	if nsag && unsupportedDenialCause(report, q) {
		if !mentionsDenial(report) {
			return codex.AnswerItem{Kind: "clarify", Field: "affected_object",
				Question: "请按同一次失败请求核对网关和上游的访问记录。两端是否收到请求，各自记录的状态码是什么？请隐去查询参数和凭据。"}, "menu_inference"
		}
		if p.Previous != nil && p.Previous.Question != nil && p.Previous.Question.Question == denialTimeCheck &&
			faultTime.MatchString(strings.TrimSpace(p.Message)) {
			return codex.AnswerItem{Kind: "clarify", Field: "affected_object",
				Question: "仅凭 403 还不能确定是哪一层拒绝。请按这个时间、请求方法和路径核对访问记录。网关和管理服务各自是否收到这次请求，返回的状态码分别是什么？请隐去查询参数和凭据。"}, "menu_inference"
		}
		if deniedRequestRow.MatchString(p.Message) && !recordCount.MatchString(p.Message) {
			return codex.AnswerItem{Kind: "clarify", Field: "fault_time", Question: denialTimeCheck}, "menu_inference"
		}
		if requestDenied.MatchString(denialStatusText(p.Message)) {
			return codex.AnswerItem{Kind: "clarify", Field: "fault_time", Question: denialRequestCheck}, "menu_inference"
		}
		return codex.AnswerItem{Kind: "clarify", Field: "affected_object",
			Question: "仅凭 403 还不能确定原因。请补充发生时间和对应页面或请求的脱敏信息。"}, "menu_inference"
	}
	if safe, reason := p.textIncidentQuestion(item, q); reason != "" {
		return safe, reason
	}
	actions := clarificationProgress.ReplaceAllString(q, " ")
	// “配置为准” asks about the configuration source. Its “置为”
	// substring is not a change instruction. Check the rest as usual.
	if basisQuestion.MatchString(q) && deploymentMode(observations) == "热备" {
		actions = basisQuestion.ReplaceAllString(actions, "哪台设备的配置？")
	}
	stageQuestion := managementAccess.MatchString(observations) && strings.Contains(strings.ToLower(q), "ukey") && keyOperation.MatchString(q)
	if stageQuestion {
		actions = keyTiming.ReplaceAllString(actions, " ")
	}
	version := item.Field == "version" || item.Field == "product_version"
	known := (version || strings.Contains(q, "版本")) && p.knownCurrentVersion(q, observations)
	reason := ""
	switch {
	case clarificationMenu.MatchString(actions) || clarificationChange.MatchString(actions) ||
		clarificationCommand.MatchString(item.Question) || clarificationCommand.MatchString(q):
		reason = "instruction"
	case (item.Field == "purpose" || item.Field == "affected_object") && !requestImage.MatchString(q) &&
		!otherLoad.MatchString(q) && (loadQuestion.MatchString(q) || strings.Contains(q, "承载现网业务") && len(item.Options) > 0) &&
		p.standbyField(p.Message) == loadField:
		return codex.AnswerItem{Kind: "clarify", Field: "affected_object", Question: wiringBasisCheck}, "already_given"
	case !requestImage.MatchString(q) && (known || stageQuestion && reportedKeyStage(observations) || !deviceLabel.MatchString(q) && loginQuestion.MatchString(q) && loginGiven.MatchString(observations)):
		reason = "already_given"
	default:
		return item, ""
	}

	// Replace the whole draft, including choices. Do not turn a standalone
	// display label into a pending version slot for the next unrelated case.
	safe := codex.AnswerItem{Kind: "clarify", Field: "affected_object", Question: "请补充当前现象的原始提示或脱敏截图。"}
	if stageQuestion && p.accessRequest(observations) == accessVersionCheck {
		safe.Field, safe.Question = "version", accessVersionCheck
	} else if !version && reason == "instruction" && accessProposal.MatchString(observations) &&
		!pageFailure.MatchString(observations) && p.accessRequest(observations) == accessCheck {
		// Before publication there is no failure screen to capture. Keep
		// only the missing access conditions, never the proposed procedure.
		safe.Field, safe.Question = "purpose", accessCheck
	} else if p.Previous == nil && displayReply.MatchString(strings.TrimSpace(p.Message)) {
		safe.Question = "请说明想确认的功能或当前遇到的具体问题。"
	} else if version && !known {
		safe.Field, safe.Question = "version", "请补充设备当前安装的完整版本号。"
	}
	return safe, reason
}
