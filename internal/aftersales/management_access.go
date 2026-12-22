package aftersales

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

const managementPage = `管理(?:台|端(?:页面)?|页面?|后台|面|入口|控制台)`
const selectCertificate = `选(?:择)?\s*(?:(?:硬件\s*)?UKey\s*)?(?:客户端)?证书`

var (
	managementAccess = regexp.MustCompile(managementPage + `.{0,60}(?:反向代理|反代|接入方式|远程访问)|(?:反向代理|反代|远程访问)(?:本机|这台|另一台|对端)?` + managementPage +
		`|(?:异地|远程|外地|内网|公网)(?:实施人员?)?(?:临时)?(?:维护|运维|访问)(?:本机|本台|这台|另一台|对端)的?` + managementPage)
	// Treat a bare yes before the prerequisites as a commitment. A
	// conditional assessment after establishing the scope is still valid.
	accessPromise = regexp.MustCompile(`^(?:NSAG\s*)?(?:` + managementPage + `)?\s*(?:可以|能)(?:直接)?(?:(?:把|将)` + managementPage + `)?(?:(?:代理)?发布|反代|反向代理|(?:作为|经|通过)反向代理(?:资源|入口)|[，。！])`)
	accessPublish = regexp.MustCompile(`(?i)(?:^|[，,。；;！？\n])\s*(?:并|请|建议|直接)?(?:按|用|通过)(?:手册的?)?\s*(?:L3VPN|反向代理|反代)\s*(?:方式)?(?:直接)?发布`)
	accessMandate = regexp.MustCompile(`(?i)(?:^|[，,。；;！？\n]|UKey|证书)\s*(?:只能|必须)(?:改为|改用|采用|通过|使用|用|走)?\s*TCP\s*(?:反代|反向代理|透传)|` +
		`(?:^|[，,。；;！？\n])\s*(?:请|建议)?(?:直接)?(?:将|把)?` + managementPage + `(?:直接)?(?:反代|发布|开放|暴露)(?:到|至|在|给)公网`)
	accessMethod   = regexp.MustCompile(`(?i)^(?:(?:管理员)?(?:是|用|使用)?\s*UKey\s*(?:登录)?|(?:用|使用)?(?:口令|密码))[。.]?$`)
	keyOperation   = regexp.MustCompile(`(?i)签名|` + selectCertificate + `(?:[，,。；;、？?\s]|还是|时|$)`)
	keyTiming      = regexp.MustCompile(`打开页面前|进入登录页前`)
	keyStage       = regexp.MustCompile(`(?i)^(?:是|在|到了|进入)?(?:登录页(?:面)?|打开页面前|进入登录页前|建连时|(?:TLS\s*)?握手时)(?:签名时)?(?:才|就|需要|要|会|弹出|用\s*UKey\s*){0,4}(?:签名|` + selectCertificate + `|证书选择框|用\s*UKey)[。.]?$`)
	scopeAnswer    = regexp.MustCompile(`^(?:只|是|从|在|仅|允许|给)*(?:外地|远程|异地|公网|内网|本地)(?:实施人员?|用户|临时|维护|运维|访问|接入|的|，|,| )*(?:本机|本台|这台|另一台|对端)的?` + managementPage + `[。.]?$`)
	accessInvite   = regexp.MustCompile(`(?:^|[，,：:\s])(?:(?:发布前|接入前|并)?请(?:先)?(?:确认|补充|说明|回复|区分|观察)|需先确认|先回复)`)
	accessJoin     = regexp.MustCompile(`[；;][ \t]*同时确认`)
	scopeRequest   = regexp.MustCompile(`^(?:[^。；！？?\n]{0,24}目标设备[^。；！？?\n]{0,15}(?:网络|访问)范围|(?:用途|访问来源)(?:和|与|、)目标设备)`)
	loginDenied    = regexp.MustCompile(`(?i)(?:不用|不使用|不是|没有|无需)\s*UKey`)
	passwordMethod = regexp.MustCompile(`(?:^|[。，,；;\n\s])(?:管理员)?(?:使用|用)?(?:口令|密码)(?:登录)?(?:[。，,；;\n\s]|$)`)
	accessRelease  = regexp.MustCompile(`^[vV]?\d+(?:\.\d+){3}$`)
)

var (
	installedAccessRelease = regexp.MustCompile(`(?i)^(?:这台\s*)?(NSAG)\s*当前(?:安装|运行)的(?:完整)?版本号?\s*(?:是|为|[：:])?\s*v?(\d+(?:\.\d+){3})。?$`)
	accessAcceptance       = regexp.MustCompile(`开通后|接入后|如何验|怎么验|怎样验|验收|回程|回退`)
	accessProcedure        = regexp.MustCompile(`(?:如何|怎么|怎样|请|要|准备)(?:具体)?(?:开通|配置|操作)|(?:开通|配置|操作)(?:步骤|方法|流程)`)
	unpublishedResource    = regexp.MustCompile(`(?:尚未|还没(?:有)?|未)(?:发布|上线)(?:任何)?(?:业务)?资源`)
	accessProposal         = regexp.MustCompile(`(?:能否|能不能|可不可以|是否|可以).{0,20}(?:反代|反向代理|发布)`)
	accessChoice           = regexp.MustCompile(`(?:优先|首选|如何选|怎么选|哪种).{0,16}(?:接入|访问方式|运维通道)|(?:接入方式|访问方式|运维通道)(?:应该|应|要)?(?:如何|怎么|怎样)选`)
	accessVersionUnknown   = regexp.MustCompile(`(?:尚?未(?:确认|提供|核实)版本|版本尚?未(?:确认|提供|核实))`)
)

var accessVersionPrompt = regexp.MustCompile(`(?i)(?:^|[。；！\n])\s*请(?:补充|提供|告知|回传|确认)\s*(?:这台|本机|现场)?\s*(?:NSAG|网关|设备)?\s*的?(?:当前|实际|现场)(?:安装|运行)?的?(?:完整)?版本号?(?:[？?。；！\n]|$)`)

const (
	accessScopeCheck   = "请保留原有管理通道。需要从哪里访问，目标是本机还是另一台管理台？"
	accessLoginCheck   = "请保留原有管理通道。管理员用 UKey 还是用口令？"
	accessVersionAsk   = "请补充这台 NSAG 当前安装的完整版本号。"
	accessVersionCheck = "请保留原有管理通道。为核对接入方式，" + accessVersionAsk
)

func accessScopeAnswer(s string) bool {
	scope, method, ok := strings.Cut(strings.ReplaceAll(s, ",", "，"), "，")
	return scopeAnswer.MatchString(s) || ok && scopeAnswer.MatchString(scope) && accessMethod.MatchString(strings.TrimSpace(method))
}

// A UKey can sign on the login page. Route a proxy repair to the TLS
// passages only on a report about client authentication or direct access.
var proxyHandshakeReport = regexp.MustCompile(`(?i)(?:^|[，,。；;\n])\s*(?:` +
	`后端(?:已)?(?:开启|启用)?(?:管理员)?强制(?:客户端)?证书认证|` +
	`(?:直连|后端)(?:时)?(?:会)?(?:要求(?:浏览器)?(?:选择|提交)\s*(?:硬件)?(?:UKey\s*)?(?:客户端)?证书|` +
	`弹出\s*(?:UKey\s*)?证书选择(?:框)?))\s*(?:[，,。；;\n]|$)`)

var noGMRequirement = regexp.MustCompile(`(?:没(?:有)?|未|不|无)(?:提(?:出)?|说|要求)?(?:明确)?(?:需要)?国密`)

// Point the isolated correction at the relevant sections of its own
// selection. A title, another turn or a search outside it cannot add a label.
func accessRepairHint(question string, sections []manualSection) string {
	management := managementAccess.MatchString(question)
	proxy := proxyCertificateQuestion(question)
	if !management && !proxy {
		return ""
	}
	remote := remoteMaintenance.MatchString(question)
	intranetOnly := strings.Contains(question, "内网") && !remote && !strings.Contains(strings.ToUpper(question), "VPN")
	handshake := proxy && proxyHandshakeReport.MatchString(question)
	acceptance := false
	var hint string
	if management && (remote || !handshake) {
		var route, tunnel, example, verification string
		for _, part := range sections {
			text := inlineText(part.Text)
			if route == "" && strings.Contains(text, "远程运维优先受控管理通道") {
				route = "按 " + part.ID + " 说明远程运维优先走受控管理通道。"
				if intranetOnly {
					route = "按 " + part.ID + " 核实内网允许来源、原管理地址的实际登录结果，以及代理需要解决的问题。不要套用异地维护的优先方案。"
				} else if strings.Contains(text, "L3VPN") {
					route += "明确建议优先评估 L3VPN。"
				}
			}
			if tunnel == "" && accessTunnel(text) {
				tunnel = "按 " + part.ID + " 说明通过 OneConnect 建立 L3VPN 后访问原管理地址。"
			}
			if verification == "" && accessVerification(text) {
				verification = "按 " + part.ID + " 说明接入验收和有条件的恢复预案，保留原文中的前提。"
			}
			if example == "" && strings.Contains(text, "国密反向代理入口") && strings.Contains(text, "原 HTTPS 60443") {
				example = part.ID
			}
		}
		if !intranetOnly && (route == "" || remote && tunnel != "") {
			route = tunnel
		}
		if route != "" {
			hint = "沿用已知用途、来源、目标和认证方式，只问缺项。范围未定时不给发布指令。"
			if remote && strings.Contains(question, "同一台") && strings.Contains(question, "内网") {
				hint = "维护目标未变，按访问来源分两段回答。先回应现有内网终端是否需要统一改走反代，沿用已报告的登录结果，不把它当作异地已获准接入。再给出异地临时方案，限定目标和时段、单独验证管理员登录、结束收回权限。"
			} else if remote {
				hint = "先答远程维护场景，沿用已给的用途、目标和认证方式。首句把推荐通道写在实际维护的设备下，另起一段对比其他设备。临时运维限定目标和时段，实测登录后按期收回权限。不要用白名单菜单代替接入方案，不引用无关的临时开放端口或漏洞处置资料。"
				if !strings.Contains(question, "双机") && !strings.Contains(question, "主备") && !strings.Contains(question, "端口") {
					hint += "省略双机端口及其引用。"
				}
			}
			hint += route + "避免公网暴露，另行验证管理员登录。使用现场实际管理地址和端口，不把示例代入现场。内网访问另一台设备时先核对实际需求与来源限制，不预设国密需求，不限定必须反代。"
			if !accessOrigin.MatchString(question) && !accessDestination.MatchString(question) {
				hint += "先问用途、允许的访问来源、目标是本机还是另一台管理台。只比较接入方向，不展开加固基线、资源清理、具体端口或配置步骤。"
				if !strings.Contains(strings.ToLower(question), "ukey") && !passwordMethod.MatchString(question) {
					hint += "请问“管理员用 UKey 还是用口令？”"
				}
			}
			if remote && accessAcceptance.MatchString(question) && verification != "" {
				acceptance = true
				hint += verification + "不复述版本号。先给接入、独立登录和恢复步骤，不用认证阶段追问代替验收。"
			}
			hint += "资料中的场景只是示例，不得把内网或国密写成反代的唯一前提。两种接入方式分别说明适用条件，不要复述提问或加固清单。"
			if example != "" && !noGMRequirement.MatchString(question) && (strings.Contains(question, "国密") || strings.Contains(question, "证书不信任")) {
				hint += "仅在解释限定来源的内网国密访问时，按 " + example + " 保留反代后端示例 HTTPS 60443，不写成现场已核实的端口。"
			}
		}
	}
	if management && passwordMethod.MatchString(question) {
		hint += "已说明使用口令，直接写“按原认证方式登录”，不要复述认证字段、重复询问方式或索取凭据。"
	}
	if management && unpublishedResource.MatchString(question) {
		hint += "尚未发布资源，先核对最小授权、原管理地址与实际端口的连通和回程，再按原认证方式验证管理员登录并做一次管理台只读查询。不推断其他业务状态。"
	}
	if remote && reportedKeyStage(question) && !proxySetupRequested.MatchString(question) {
		hint += "仅凭打开页面前选证书，不能确认已发生 TLS 客户端认证。沿用临时维护本机的目标，核实原入口是否请求客户端证书，用原 UKey 实测管理员登录。不要新增资源、开放入口或给出发布步骤。"
	}
	if strings.Contains(strings.ToLower(loginDenied.ReplaceAllString(question, "")), "ukey") {
		hint += "仅凭 UKey 登录不能判断握手要求。按现场可观察到的时机区分握手选证书与登录页签名，省略签名格式与实现细节。"
		if accessComparison(question) {
			for _, part := range sections {
				if certificateProxyBoundary(part.Text) {
					hint += "对比内网代理时按 " + part.ID + " 说明若后端要求浏览器提交客户端证书，不能假定 HTTPS 反代保留原握手。不要把假设当成现场要求。"
					break
				}
			}
		}
		if !acceptance && !handshake && !reportedKeyStage(question) {
			hint += "追问用户是在登录页出现前就要选证书，还是在登录页操作时才用 UKey。"
		}
	}
	if hint != "" {
		hint += "保留原认证和独立管理通道。"
	}
	if handshake {
		for _, part := range sections {
			switch {
			case strings.Contains(part.Text, "要求浏览器提交") && strings.Contains(part.Text, "透传整段 TLS"):
				hint += part.ID + " 说明后端要求客户端证书时的握手双方、私钥边界和 TLS 层次。"
			case strings.Contains(part.Text, "访问名称") && strings.Contains(part.Text, "原 UKey 复验"):
				hint += part.ID + " 说明七层处理取舍、名称匹配、复验和失败恢复。"
			}
		}
		hint += "只引必要段落，不作版本能力判断。"
	}
	return hint
}

// Never infer the login stage from a question about alternatives.
func reportedKeyStage(text string) bool {
	return lastKeyStage(text) != ""
}

// Ignore questions within a clause. A later explicit observation supersedes
// the earlier report.
func lastKeyStage(text string) string {
	var stage string
	text = strings.ReplaceAll(text, "？", "?")
	for _, part := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("。；，,\n", r) }) {
		part = strings.TrimSpace(part[strings.LastIndexByte(part, '?')+1:])
		if keyStage.MatchString(part) {
			stage = part
		}
	}
	return stage
}

func needsAccessVersion(site catalog.Observations) bool {
	if len(site) != 1 {
		return false
	}
	o := site[0]
	return o.ProductID == "nsag" && o.ObjectRef == "nsag-1" && o.Source != "" && catalog.Role(o.Role) == "current" &&
		o.Version == "" && o.VersionStatus != "conflict"
}

// A user can echo the exact field name in either a standalone clarification
// or a question delivered alongside guidance. Both need the same binding.
func (p *modelInput) bindInstalledAccessVersion(m ingress.Message, prev conversation) bool {
	parts := installedAccessRelease.FindStringSubmatch(strings.TrimSpace(m.Text))
	if parts == nil || !prev.recentReply(m) || len(m.Images)+len(m.QuotedImages) != 0 || len(prev.Facts) >= 8 ||
		!managementAccess.MatchString(prev.Original) || !needsAccessVersion(prev.Site) || prev.PendingVersion != nil ||
		len(p.Site) != 1 || p.exactProduct(parts[1]) != "nsag" || catalog.NSAGIndexRef(parts[2]) == "" {
		return false
	}
	if q := prev.Question; q != nil {
		if len(q.Options) != 0 || (q.Field != "version" && q.Field != "product_version") {
			return false
		}
	} else if !prev.accessVersionReply(m.Text) {
		return false
	}
	o := &p.Site[0]
	if o.ProductID != "nsag" || o.Source != p.MessageRef || o.At != m.CreatedAt || o.ObjectRef != prev.Site[0].ObjectRef ||
		catalog.Role(o.Role) != "current" || o.VersionStatus == "conflict" || o.Version != "" && o.Version != parts[2] {
		return false
	}
	o.Version = parts[2]
	return true
}

// An unscoped proposal needs a decision about access, not a procedure.
// Keep specific requirements, existing failures and follow-ups separate.
func (tools *turnTools) openAccessProposal() bool {
	q := tools.question
	return len(tools.answers) == 0 && managementAccess.MatchString(q) && accessProposal.MatchString(q) &&
		!accessOrigin.MatchString(q) && !accessDestination.MatchString(q) && !pageFailure.MatchString(q) &&
		!strings.ContainsAny(strings.TrimRight(q, "？?。"), "。，,；;？?\n") &&
		!strings.Contains(q, "国密") && !strings.Contains(q, "证书") && !strings.Contains(q, "端口") &&
		!loginGiven.MatchString(q) && !passwordMethod.MatchString(q) && !strings.Contains(strings.ToLower(q), "ukey")
}

// The object being published must be the management page itself. A
// question about publishing a business application from that page needs
// a different procedure.
var managementAsTarget = regexp.MustCompile(`(?i)^(?:请问\s*)?(?:NSAG\s*(?:网关)?的?\s*)?` + managementPage +
	`\s*(?:能否|能不能|可不可以|是否可以|可以)(?:作为|用作|通过|使用|用|走|做)?(?:反向代理|反代)(?:资源|入口)?(?:发布(?:出去)?|开放)?(?:吗|呢)?[?？。]?$`)

var accessPeerTarget = regexp.MustCompile(`内网(?:用户|人员|终端)?(?:访问|维护|运维)(?:另一台|对端)的?` + managementPage)
var accessOtherTask = regexp.MustCompile(`配置|操作|步骤|命令|修改|关闭|撤销|下线|已(?:经)?发布|国密|证书|握手|端口|老版本|补丁|定制|不(?:想|需要|访问|是|用)|另一个|另外|顺便`)

// Do not use a general recommendation to answer a different question
// when the provider is unavailable either.
func (tools *turnTools) accessPlanSupported(p modelInput) bool {
	if tools.openAccessProposal() {
		return managementAsTarget.MatchString(strings.TrimSpace(tools.question))
	}
	return tools.planningAccess(p) && (keyStage.MatchString(tools.message) ||
		!accessOtherTask.MatchString(tools.message) && !accessIncident.MatchString(tools.message) &&
			!accessAcceptance.MatchString(tools.message))
}

func (tools *turnTools) directAccessPlan(p modelInput) bool {
	if !needsAccessVersion(tools.site) || !managementAsTarget.MatchString(strings.TrimSpace(tools.question)) {
		return false
	}
	if p.Previous == nil {
		return tools.openAccessProposal()
	}
	// A new subject or an unconfirmed previous recommendation is not a
	// license to choose a route for the current device.
	asked := requestedAccessFacts(p.LastReply)
	if asked.stage && keyStage.MatchString(tools.message) {
		return tools.planningAccess(p)
	}
	if !asked.scope || !asked.method || !tools.accessPlanSupported(p) {
		return false
	}
	if accessScopeAnswer(tools.message) {
		return localKeyLogin.MatchString(tools.message)
	}
	return keyAccessComparison(tools.message) && accessPeerTarget.MatchString(tools.message)
}

// Ask for the next missing fact on a bare proposal or a short reply
// about the target and UKey. The site has not supplied any listener or
// proxy configuration. Do not promote an example port or infer TLS.
func (tools *turnTools) accessIntake(p modelInput, selected []string) string {
	if !needsAccessVersion(tools.site) || tools.probe != unspecified || len(p.Images) != 0 || tools.skipRecovery(p) {
		return ""
	}
	first := p.Previous == nil && tools.openAccessProposal()
	keyScope := accessScopeAnswer(tools.message) && strings.Contains(strings.ToLower(tools.message), "ukey")
	// For a comparison, use only a selected recommendation paired with
	// the selected certificate boundary. A route alone cannot answer both.
	compare := len(selected) >= 2 && keyAccessComparison(tools.message) && !accessAcceptance.MatchString(tools.message)
	if !first && !((keyScope || keyStage.MatchString(tools.message) || compare) && tools.planningAccess(p)) {
		return ""
	}
	if item, ok := tools.accessDirection(selected, p.LastReply); ok {
		if compare && len(item.EvidenceIDs) != 2 {
			return ""
		}
		if body, _ := tools.publishedGuidance(item); body != "" {
			tools.citations("access_intake", "accepted", time.Time{}, item.EvidenceIDs)
			return body
		}
	}
	return ""
}

// A version clarification alone can discard an already opened, general
// access recommendation. Keep only the verified direction and the question.
// The normal guidance checks still run before the answer can be delivered.
func (tools *turnTools) accessBeforeVersion(p modelInput, items []codex.AnswerItem) (codex.AnswerItem, bool) {
	var item codex.AnswerItem
	var selected []string
	for _, part := range items {
		switch part.Kind {
		case "clarify":
			if item.Kind != "" || len(part.Options) != 0 || part.Field != "version" && part.Field != "product_version" {
				return item, false
			}
			item = part
		case "guidance":
			// Mixed results normally suppress every instruction until the
			// version is known. Never reuse the prose or mask invalid IDs.
			for _, id := range part.EvidenceIDs {
				if _, ok := tools.evidence[id]; !ok {
					return item, false
				}
				selected = append(selected, id)
			}
		default:
			return item, false
		}
	}
	if item.Kind == "" || !tools.planningAccess(p) {
		return item, false
	}
	if !p.versionSubject(item.Question, tools.site[0]) {
		tools.activity("access_planning", "different_subject")
		return item, false
	}
	if answer, ok := tools.accessDirection(selected, p.LastReply); ok {
		tools.activity("access_planning", "selected")
		return answer, true
	}
	tools.activity("access_planning", "no_eligible_direction")
	if len(selected) > 0 {
		return item, false
	}
	return codex.AnswerItem{Kind: "clarify", Field: "version", Question: accessVersionAsk}, true
}

var beforeAccessChange = regexp.MustCompile(`(?:先|前.{0,6})(?:要|需|应)?(?:查|核对|确认|检查|核实)`)
var accessIncident = regexp.MustCompile(`故障|异常|报错|失败|无法|不通|超时|打不开|登录不了|连不上`)
var localKeyLogin = regexp.MustCompile(`(?i)` + remoteLocal.String() + `[，,。\s]*(?:管理员)?(?:使用|用)\s*UKey\s*登录(?:[，,。；;！？?\s]|$)`)

func keyAccessComparison(message string) bool {
	return accessComparison(message) && localKeyLogin.MatchString(message) && !accessIncident.MatchString(message)
}

// A preflight question about an existing intranet path needs a baseline,
// not a recommendation to deploy a remote access channel.
func (tools *turnTools) intranetPreflight() bool {
	q := tools.question
	return len(tools.answers) == 0 && strings.Contains(q, "内网") && managementAccess.MatchString(q) &&
		accessDestination.MatchString(q) && passwordMethod.MatchString(q) && beforeAccessChange.MatchString(q) &&
		!accessIncident.MatchString(q) && !pageFailure.MatchString(q) && !remoteMaintenance.MatchString(q) &&
		!strings.Contains(strings.ToLower(q), "ukey") && !proxySetupRequested.MatchString(q)
}

func (tools *turnTools) planningAccess(p modelInput) bool {
	inputs := tools.question + "\n" + strings.Join(tools.answers, "\n")
	// A short answer to an access question supplies the scope or login
	// stage without repeating the original request for a recommendation.
	progress := accessProposal.MatchString(tools.question) && remoteLocal.MatchString(inputs) &&
		(accessScopeAnswer(tools.message) || keyStage.MatchString(tools.message))
	remote := remoteMaintenance.MatchString(inputs) && (accessAcceptance.MatchString(inputs) || accessChoice.MatchString(inputs) || progress)
	return needsAccessVersion(tools.site) && tools.probe == unspecified && managementAccess.MatchString(tools.question) &&
		(remote || tools.intranetPreflight()) && !proxySetupRequested.MatchString(inputs) && !tools.skipRecovery(p)
}

// A version clarification has no selection. A repaired draft must retain
// the exact direction it cited, even if another passage ranked higher.
func (tools *turnTools) accessDirection(selected []string, lastReply string) (codex.AnswerItem, bool) {
	inputs := tools.question + "\n" + strings.Join(tools.answers, "\n")
	ranked := tools.rankRecoveryCitations(true)
	for _, id := range ranked {
		if selected != nil && !slices.Contains(selected, id) {
			continue
		}
		c := tools.evidence[id]
		s := inlineText(c.item.Excerpt)
		if c.item.ApplicableTo != "all" || !strings.Contains(s, "远程运维优先受控管理通道") ||
			!strings.Contains(s, "管理页面作为 L3VPN 资源") || !strings.Contains(s, "限定来源的内网国密访问再评估反代") {
			continue
		}
		if tools.intranetPreflight() {
			text := "**先在允许访问的内网终端验证原管理入口，保留现有管理通道。**\n\n" +
				"核对原管理地址、实际端口和允许来源。按原认证方式登录，做一次只读查询，记录登录结果和管理台显示的状态。\n\n" +
				"再确认新增代理要解决什么问题。限定来源的内网国密访问是评估反代的一种场景，内网访问本身不要求改走反代。"
			return codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: []string{id}}, true
		}
		if tools.openAccessProposal() {
			text := "**先确认管理台的访问范围，避免把管理入口直接暴露到公网。**\n\n" +
				"远程运维优先评估 L3VPN 等受控管理通道。限定来源的内网若有国密访问需求，可再评估反代。保留独立管理通道，接通后单独验证管理员登录。\n\n" +
				"请确认用途、访问来源和目标是本机还是另一台管理台。管理员用 UKey 还是用口令？"
			return codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: []string{id}}, true
		}
		// Shorten a continuation only after a delivered recommendation
		// actually asked for the login stage. A bare clarification or a
		// failed delivery must still get the full plan.
		if keyStage.MatchString(tools.message) && remoteLocal.MatchString(inputs) &&
			strings.Contains(lastReply, "L3VPN") && requestedAccessFacts(lastReply).stage {
			check := "登录页才使用 UKey，不能据此推断 TLS 握手要求。请沿用原登录流程。"
			if handshakeStage.MatchString(tools.message) {
				check = "请先核实原入口是否在 TLS 握手时请求客户端证书，别仅凭弹窗新增代理。"
			}
			text := "**" + check + "**\n\n远程维护本机管理台仍优先评估 L3VPN。用原 UKey 实测管理员登录，再做一次只读查询。"
			if !accessVersionPrompt.MatchString(inlineText(lastReply)) {
				text += "\n\n" + accessVersionAsk
			}
			return codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: []string{id}}, true
		}
		target := "远程运维"
		if remoteLocal.MatchString(inputs) {
			target = "远程运维本机管理台，"
		}
		// A UKey mentioned only for the peer does not establish how the
		// local administrator signs in, or vice versa.
		login := "按原认证方式验证管理员登录"
		if localKeyLogin.MatchString(inputs) && !loginDenied.MatchString(inputs) && !passwordMethod.MatchString(inputs) {
			login = "用原 UKey 实测管理员登录"
		}
		text := "**" + target + "优先评估 L3VPN 等受控管理通道。**\n\n限定访问来源、目标和维护时段，保留独立管理通道，避免公网暴露。"
		if strings.Contains(inputs, "临时") {
			text += "如使用临时运维账号，只授予本次维护所需权限，并将访问范围限制在必要的管理地址和端口。"
		}
		text += "\n\n先核对实际管理地址和端口的连通与回程，再" + login + "，做一次只读查询。维护结束后收回临时权限。"
		if sameManagementTarget(tools.question, lastReply, tools.message) && remoteMaintenance.MatchString(tools.message) &&
			!strings.Contains(strings.ToLower(inputs), "ukey") && !accessAcceptance.MatchString(tools.message) {
			local := "内网终端请先验证原管理入口的登录和只读查询，再明确反代需要解决的问题。"
			if observedManagementLogin.MatchString(tools.message) && !accessIncident.MatchString(tools.message) {
				local = "内网终端无须统一改走反代。若原入口符合现场的来源限制且没有其他接入要求，保留现有通道即可。"
			}
			return codex.AnswerItem{Kind: "guidance", Text: text + "\n\n" + local, EvidenceIDs: []string{id}}, true
		}
		if accessComparison(inputs) {
			text += "\n\n内网访问另一台管理台，先验证原入口。若需国密通道，可在限定来源的前提下评估反代。"
		} else if strings.Contains(inputs, "内网") {
			text += "\n\n内网访问先核对原地址的连通性、允许来源和认证要求，再判断是否需要反代。"
		}
		ids := []string{id}
		if strings.Contains(strings.ToLower(loginDenied.ReplaceAllString(inputs, "")), "ukey") {
			if accessComparison(inputs) {
				for _, ref := range ranked {
					if ref != id && (selected == nil || slices.Contains(selected, ref)) && certificateProxyBoundary(tools.evidence[ref].item.Excerpt) {
						text += "若对端要求浏览器在 TLS 握手时提交客户端证书，不能假定 HTTPS 反代会保留原握手，需按对端原认证方式实测登录。"
						ids = append(ids, ref)
						break
					}
				}
			}
			switch stage := lastKeyStage(inputs); {
			case stage == "":
				// For a choice of routes, clarify UKey timing before asking for a release.
				compareOnly := keyAccessComparison(tools.message) && !accessProcedure.MatchString(inputs) && !accessAcceptance.MatchString(inputs)
				if compareOnly {
					text += "\n\n实施前按目标设备的实际版本核对接入方案和管理端口。"
				}
				text += "\n\n" + keyStageAsk
				if compareOnly || accessScopeAnswer(tools.message) && !accessAcceptance.MatchString(inputs) {
					return codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: ids}, true
				}
			case handshakeStage.MatchString(stage):
				text += "\n\n请核实该管理入口是否在 TLS 握手时请求 UKey 客户端证书。保留原认证方式，不凭弹窗新增代理。"
			default:
				text += "\n\n请在登录页沿用原 UKey 操作核实管理员身份，不据此推断 TLS 握手要求。"
			}
		}
		return codex.AnswerItem{Kind: "guidance", Text: text + "\n\n" + accessVersionAsk, EvidenceIDs: ids}, true
	}
	return codex.AnswerItem{}, false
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
	return strings.Count(accessVersionUnknown.ReplaceAllString(body, ""), "版本") == 1 && accessVersionPrompt.MatchString(inlineText(body))
}

const keyStageAsk = "请观察 UKey 是在登录页出现前要求选择证书，还是进入登录页后才使用？"

// A general direction can be given before the site is known. Ask for the
// missing access conditions first, then the version for a specific procedure.
func (tools *turnTools) requestAccessFacts(text, inputs, reviewed string) string {
	if !needsAccessVersion(tools.site) || tools.probe != unspecified || !managementAccess.MatchString(tools.question) ||
		!strings.Contains(reviewed, "远程运维优先受控管理通道") {
		return text
	}
	if accessProposal.MatchString(tools.question) && !accessOrigin.MatchString(inputs) && !accessDestination.MatchString(inputs) {
		var ask []string
		if !strings.Contains(text, "本机") || !strings.Contains(text, "另一台") {
			if strings.Contains(text, "用途") && (strings.Contains(text, "访问来源") || strings.Contains(text, "网络范围")) {
				ask = append(ask, "目标是本机还是另一台管理台？")
			} else {
				ask = append(ask, "请确认用途、访问来源和目标是本机还是另一台管理台。")
			}
		}
		if !strings.Contains(strings.ToLower(inputs), "ukey") && !passwordMethod.MatchString(inputs) &&
			!strings.Contains(text, "口令") && !strings.Contains(text, "登录方式") {
			ask = append(ask, "管理员用 UKey 还是用口令？")
		}
		if len(ask) > 0 {
			return text + "\n\n" + strings.Join(ask, "")
		}
	}
	// A reminder that UKey does not imply mutual TLS is not itself a
	// question. Make the missing observation explicit before the next turn.
	if (accessProposal.MatchString(inputs) || accessChoice.MatchString(inputs)) &&
		remoteLocal.MatchString(inputs) && !accessAcceptance.MatchString(inputs) && !proxySetupRequested.MatchString(inputs) &&
		!reportedKeyStage(inputs) && !proxyHandshakeReport.MatchString(inputs) && strings.Contains(text, "L3VPN") &&
		strings.Contains(strings.ToLower(loginDenied.ReplaceAllString(inputs, "")), "ukey") &&
		!requestedAccessFacts(text).stage {
		return text + "\n\n" + keyStageAsk
	}
	if !remoteMaintenance.MatchString(inputs) || !accessAcceptance.MatchString(inputs) ||
		strings.Contains(accessVersionUnknown.ReplaceAllString(text, ""), "版本") {
		return text
	}
	return text + "\n\n" + accessVersionAsk
}

func accessPrompt(s string) bool {
	switch s {
	case accessCheck, keyCheck, accessScopeCheck, accessLoginCheck, accessVersionCheck:
		return true
	}
	return false
}

// A failed turn has no trustworthy decision. After opening the
// approved access guidance, only a fixed request for missing facts may
// survive. Do not call the model again or mark this turn as answered.
func (tools *turnTools) failedAccessPrompt(p modelInput, observations string) string {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	return tools.failedAccessPromptLocked(p, observations)
}

func (tools *turnTools) failedAccessPromptLocked(p modelInput, observations string) string {
	check := p.accessRequest(observations)
	if check == "" {
		return ""
	}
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

var originalEntrance = regexp.MustCompile(`原(?:有)?(?:管理)?(?:入口|地址)`)
var changedManagementTarget = regexp.MustCompile(`(?:不再?是|并非|换成|换到)同一台|另(?:一|外一)?(?:部|台|个)|其他(?:设备|网关)`)
var observedManagementLogin = regexp.MustCompile(originalEntrance.String() + `(?:都|已|均)?(?:能|可以|成功)登录(?:并|后|，)(?:能|可|已)?(?:查看|查询|看到)(?:管理台)?状态[，,。；;！\n]`)

// Reports about the original entry point only carry across a change of
// access network when the operator explicitly keeps the same endpoint.
func sameManagementTarget(original, reply, answer string) bool {
	body, _, _ := strings.Cut(reply, "〔")
	return strings.Contains(original, "内网") && originalEntrance.MatchString(body) &&
		originalEntrance.MatchString(answer) && strings.Contains(answer, "登录") &&
		strings.Contains(answer, "同一台") && !changedManagementTarget.MatchString(answer) &&
		!deviceLabel.MatchString(strings.ReplaceAll(answer, "同一台", ""))
}

// Only the delivered body can invite this feedback. A document title or
// a passing mention of authentication is insufficient.
func accessFeedback(original, reply, answer string) bool {
	if !managementAccess.MatchString(original) {
		return false
	}
	if sameManagementTarget(original, reply, answer) &&
		(accessChoice.MatchString(answer) || remoteMaintenance.MatchString(answer)) {
		return true
	}
	asked := requestedAccessFacts(reply)
	return asked.scope && accessScopeAnswer(answer) || asked.method && accessMethod.MatchString(answer) ||
		asked.stage && keyStage.MatchString(answer)
}

type accessQuestions struct{ scope, method, stage bool }

func requestedAccessFacts(reply string) (asked accessQuestions) {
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
			asked.scope = asked.scope || scopeRequest.MatchString(sentence)
		} else if !strings.ContainsAny(sentence, "？?") {
			continue
		}
		if strings.Contains(strings.ToLower(sentence), "ukey") {
			asked.stage = asked.stage || keyOperation.MatchString(sentence)
			asked.method = asked.method || strings.Contains(sentence, "口令") || strings.Contains(sentence, "密码")
		}
		asked.scope = asked.scope || strings.Contains(sentence, "本机") &&
			(strings.Contains(sentence, "另一台") || strings.Contains(sentence, "对端"))
	}
	return asked
}
