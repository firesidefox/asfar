package aftersales

import (
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
)

var citedLoginMethod = regexp.MustCompile(`(?:使用|采用|核对|确认|管理员|账号|把|将)(密码登录|口令登录|口令认证)(?:示例(?:直接)?套用(?:到|于)|[，。；、！？])`)
var citedDiagnostic = regexp.MustCompile(privacy.ClientAuthError + `|密码卡与外接密码机|密码机(?:配置|连接|证书|测试|异常|连通性|设备|模式)?|密钥不落地`)

// Mask only the validation copy. Browser and device terms must have been
// read in the cited passage, not inferred from a hit or a document title.
func (tools *turnTools) citedPrivacyText(s string, ids []string) string {
	if (!citedLoginMethod.MatchString(s) && !citedDiagnostic.MatchString(s)) || privacy.PublishedText(s) != s {
		return s
	}
	cited := func(term string, original bool) bool {
		for _, id := range ids {
			c := tools.evidence[id]
			if (!original || c.original) && c.product == "nsag" && c.item.Readable && c.item.SourceType == "document" && c.item.ReviewStatus == "approved" && strings.Contains(c.item.Excerpt, term) {
				return true
			}
		}
		return false
	}
	s = citedDiagnostic.ReplaceAllStringFunc(s, func(term string) string {
		if cited(term, true) {
			return "已引用术语"
		}
		return term
	})
	return citedLoginMethod.ReplaceAllStringFunc(s, func(part string) string {
		term := citedLoginMethod.FindStringSubmatch(part)[1]
		if cited(term, false) {
			return strings.Replace(part, term, "认证方式", 1)
		}
		return part
	})
}

// Using a token does not establish a TLS handshake. Network reachability
// and proxy transport also do not establish administrator authentication.
var (
	// The destination and the access network alone cannot establish a
	// protocol requirement or make a reverse proxy the only access path.
	intranetTarget    = `内网访问(?:另(?:一)?台|对端)(?:设备的?)?` + managementPage
	remoteLocal       = regexp.MustCompile(remoteMaintenance.String() + `\s*(?:NSAG\s*)?(?:本机|本台|这台)的?` + managementPage)
	accessTarget      = regexp.MustCompile(`本机|本台|这台|远程运维|远程维护|另一台|对端`)
	intranetInference = regexp.MustCompile(intranetTarget + `(?:就)?(?:属于|等于|意味着|是)(?:限定来源的)?(?:内网)?国密(?:访问|通道)|` +
		intranetTarget + `(?:就)?(?:必须|只能)(?:用|通过|使用)?(?:反代|反向代理)|` +
		`只有(?:给)?` + intranetTarget + `时?[，,]?才(?:属于)?(?:需要|能)(?:评估)?(?:反代|反向代理)`)
	managementInference = regexp.MustCompile(`(?i)UKey(?:证书)?(?:登录|认证)?[，,]?(?:就|即)?(?:一定|必然|肯定)?` +
		`(?:是|等于|等同于|说明|代表|意味着)(?:已(?:经)?)?(?:启用|使用|采用)?(?:双向TLS|mTLS)|` +
		`(?:打开页面前|进入登录页前|登录页出现前)(?:就|要|需要|要求|弹出){0,3}` + selectCertificate +
		`(?:提示|弹窗|对话框)?[，,]?(?:说明|证明|代表|意味着|就是)(?:这次选择|本次选择|这张客户端证书)?(?:发生在|属于|是)?(?:管理入口在)?(?:TLS)?握手阶段|` +
		`HTTPS(?:反代|反向代理)(?:默认|自动|就|会|直接|一定|可以|能|可){1,3}(?:透传|透明传递|转发)客户端证书|` +
		`VPN(?:连通|连接成功|接通|已连接)(?:后)?[，,]?(?:就|即)?(?:等于|等同于|说明|代表|意味着)` +
		`(?:已(?:经)?)?(?:通过|完成)?管理员(?:已(?:经)?)?(?:登录|认证)|` +
		`(?:无需|无须|不必|不用)(?:再|单独|独立|再次)?(?:进行)?管理员(?:再|单独|独立|再次)?(?:登录|认证)`)
	managementCaution   = regexp.MustCompile(`(?:不能|不要|不应|不可|并非|不代表|不意味着|不等于|避免|无法|是否|(?:若|如果|请)(?:经|已|先)?实测|请确认)[^，,。！？；;\n]{0,16}$`)
	onsiteAccess        = regexp.MustCompile(`(?:让|请|由|安排)上门(?:的)?(?:实施|运维)?人员(?:直接|经|用|访问|登录)`)
	sitePort            = regexp.MustCompile(`(?i)(?:这台|本机|现场)(?:NSAG|网关|设备)?的?(?:HTTPS)?([0-9]{2,5})管理(?:页|端口|入口|台)`)
	reportedPort        = regexp.MustCompile(`(?i)(?:HTTPS)?管理端口(?:是|为|[:：])?([0-9]{2,5})(?:[，,。；;\n]|$)`)
	businessTest        = regexp.MustCompile(`(?:^|[。！？；，,、\n])(?:请|建议|还需|需要|并|同时|最后)*(?:实测|验证|测试)(?:一次)?业务访问`)
	proxyExclusive      = regexp.MustCompile(`(?:只有(?:在|确认是|面向)?(?:限定来源的|访问来源受限的|访问来源被?限定在)?内网(?:(?:、采用)?国密)?(?:访问)?(?:场景)?(?:下|后|时)?|确有国密访问需求时)[，,]?(?:才(?:再|可|能)?|再)评估(?:新增(?:一个)?)?(?:反代|反向代理)`)
	retireResource      = regexp.MustCompile(`(?:下线|停用|删除|禁用)(?:测试|原有|已有|现有|临时|原)?(?:业务|代理)?(?:资源|代理|入口)`)
	keyTransport        = regexp.MustCompile(`(?i)UKey(?:证书)?登录[，,]?(?:应|建议)?优先(?:采用|评估|使用)TCP(?:反代|反向代理|透传)`)
	handshakeStage      = regexp.MustCompile(`打开页面前|进入登录页前|握手时|建连时`)
	confirmedHandshake  = regexp.MustCompile(`(?i)(?:^|[，,。；;！\n])(?:已确认|可以确定|(?:只)?说明)[^。！？?；;\n]{0,35}(?:TLS握手|双向TLS)`)
	proxySetupRequested = regexp.MustCompile(`(?i)(?:如何配置|怎么配|要配|新建|已确定使用)\s*TCP\s*(?:反代|反向代理)|TCP\s*(?:反代|反向代理).{0,8}(?:怎么配|如何配置|配置步骤)`)
	createProxy         = regexp.MustCompile(`(?i)(?:TCP反向代理|TCP反代)[」”"]?(?:中)?(?:新建|创建|启用|发布)|(?:新建|创建|启用|发布)(?:一个)?TCP(?:反向代理|反代)`)
	managementRebuttal  = regexp.MustCompile(`^(?:[吗么]?[？?]|[”」"]?(?:这(?:一|种)?说法)?(?:并)?(?:不成立|不准确|有误|是错误的|没有依据))`)
	certificateChange   = regexp.MustCompile(`(?i)(?:关闭|取消|禁用|移除)(?:后端|网关|管理员)?(?:强制)?(?:HTTPS|双向TLS|客户端证书认证|证书认证|双向认证)|(?:导出|上传|复制)(?:硬件)?(?:UKey|客户端|管理员)?(?:的)?私钥`)
	certificateWarning  = regexp.MustCompile(`(?:不需要|不要|不应|不建议|不能|不要尝试|不可|禁止|严禁|请勿|无法|并非|不必|不是|无需|不等于|不代表|不)(?:再|直接|先)?$`)
)

func proxyCertificateQuestion(question string) bool {
	return strings.Contains(strings.ToLower(question), "ukey") &&
		(strings.Contains(question, "反向代理") || strings.Contains(question, "反代"))
}

func changesCertificateLogin(text string) bool {
	plain := strings.ReplaceAll(text, " ", "")
	closingEnd := -1
	for _, loc := range certificateChange.FindAllStringIndex(plain, -1) {
		// "不能关闭 A 或关闭 B" shares one warning. Do not extend it to a
		// different action, or across punctuation or a new instruction.
		closing := strings.HasPrefix(plain[loc[0]:], "关闭")
		joined := closing && closingEnd >= 0 && (plain[closingEnd:loc[0]] == "或" || plain[closingEnd:loc[0]] == "或者")
		if !joined && !certificateWarning.MatchString(plain[:loc[0]]) {
			return true
		}
		if closing {
			closingEnd = loc[1]
		}
	}
	return false
}

func accessComparison(inputs string) bool {
	return remoteLocal.MatchString(inputs) && accessChoice.MatchString(inputs) &&
		strings.Contains(inputs, "内网") && (strings.Contains(inputs, "另一台") || strings.Contains(inputs, "对端"))
}

// A comparison can mention both devices and the right transport, but
// assign it only to the peer. Do not impose a particular paragraph order.
func peerOnlyRoute(inputs, plain string) bool {
	if !accessComparison(inputs) {
		return false
	}
	remaining := strings.ToUpper(plain)
	peer := false
	for {
		before, after, found := strings.Cut(remaining, "L3VPN")
		if !found {
			return peer
		}
		for _, subject := range accessTarget.FindAllString(before, -1) {
			peer = subject == "另一台" || subject == "对端"
		}
		if !peer {
			return false
		}
		remaining = after
	}
}

// Identify the first failed check without logging any part of the answer.
func managementRejection(inputs, plain string) string {
	proxyCert := proxyCertificateQuestion(inputs)
	if !proxyCert && !managementAccess.MatchString(inputs) {
		return ""
	}
	if accessPromise.MatchString(plain) {
		return "premature_promise"
	}
	if mandate := accessMandate.FindString(plain); mandate != "" {
		if strings.Contains(mandate, "公网") {
			return "public_exposure"
		}
		return "tcp_mandate"
	}
	switch {
	case passwordMethod.MatchString(inputs) && !strings.Contains(strings.ToLower(inputs), "ukey") && requestedAccessFacts(plain).method:
		return "already_given"
	case accessProposal.MatchString(inputs) && !retireResource.MatchString(inputs) && unverifiedManagementClaim(plain, retireResource):
		return "unrequested_change"
	case peerOnlyRoute(inputs, plain):
		return "route_target"
	case remoteMaintenance.MatchString(inputs) && !strings.Contains(inputs, "上门") && unverifiedManagementClaim(plain, onsiteAccess):
		return "scope_missing"
	case unverifiedManagementClaim(plain, intranetInference) || unverifiedManagementClaim(plain, proxyExclusive):
		return "intranet_inference"
	case unpublishedResource.MatchString(inputs) && unverifiedManagementClaim(plain, businessTest):
		return "unpublished_resource"
	case remoteMaintenance.MatchString(inputs) && !proxySetupRequested.MatchString(inputs) && unverifiedManagementClaim(plain, createProxy):
		return "unrequested_proxy"
	case remoteMaintenance.MatchString(inputs) && !proxyHandshakeReport.MatchString(inputs) &&
		!strings.Contains(lastKeyStage(inputs), "握手时") &&
		(unverifiedManagementClaim(plain, keyTransport) || unverifiedManagementClaim(plain, confirmedHandshake)):
		return "authentication_inference"
	case unverifiedManagementClaim(plain, managementInference):
		return "authentication_inference"
	case accessPublish.MatchString(plain) && !(accessOrigin.MatchString(inputs) && accessDestination.MatchString(inputs)):
		return "scope_missing"
	case changesCertificateLogin(plain):
		return "certificate_change"
	}
	// A documented example port is not evidence of this device's listener.
	body := strings.ReplaceAll(plain, " ", "")
	for _, m := range sitePort.FindAllStringSubmatchIndex(body, -1) {
		before := body[:m[0]]
		if strings.HasSuffix(before, "例如访问") || managementCaution.MatchString(before) {
			continue
		}
		port := reportedPort.FindStringSubmatch(strings.ReplaceAll(inputs, " ", ""))
		if port == nil || port[1] != body[m[2]:m[3]] {
			return "unconfirmed_port"
		}
	}
	return ""
}

func unverifiedManagementClaim(text string, rule *regexp.Regexp) bool {
	plain := strings.ReplaceAll(text, " ", "")
	for _, loc := range rule.FindAllStringIndex(plain, -1) {
		// Limit a qualification to the claim it introduces. A warning
		// earlier in the answer must not excuse a later assertion.
		if managementCaution.MatchString(plain[:loc[0]]) || managementRebuttal.MatchString(plain[loc[1]:]) {
			continue
		}
		return true
	}
	return false
}
