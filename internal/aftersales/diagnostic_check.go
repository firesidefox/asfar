package aftersales

import (
	"cmp"
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

var (
	diagnosticChange  = regexp.MustCompile(`关掉|关闭|停用|移除|改动|修改|(?:请|帮我|直接|如何|怎么|顺便)[^，,。；;！？\n]{0,20}(?:开启|启用|删掉|保存|发布|执行)`)
	readOnlyHandshake = regexp.MustCompile(`(?:^|[^能是])不能改配置|不改配置|(?:^|[^非要别不])只读(?:检查|核对|排查|取证)`)
	portConnected     = regexp.MustCompile(`(?i)telnet[^，。；？\n否不没未非]{0,24}(?:能通|仍然通|连通|成功|连上了)`)
	protectedRequest  = regexp.MustCompile(`(?i)(?:访问|打开|请求|读取|查看|GET\s+)[^，。；\n]{0,20}(?:页面|路径|接口|文件|只读资源)`)
	loadReceipt       = regexp.MustCompile(`(?:备节点|备机).{0,8}(?:收到|接到|实收|分到(?:了)?(?:请求|流量))`)
	loadSample        = regexp.MustCompile(`(?:选(?:择|取|定)?|发起|进行|执行|记录|记下|找出|定位)(?:一[次条个笔]|同一[次条个笔])?.{0,12}(?:访问|请求|测试|时间|标识)`)
)

// A read-only comparison needs the observation and its limits. Both must
// be in the current read. Never borrow a second grant from search or a
// previous turn, or replace a model answer based on other material.
func (tools *turnTools) diagnosticCheck(p modelInput, draft codex.AnswerItem, reason, stage string) (string, bool) {
	if draft.Kind != "guidance" || len(draft.EvidenceIDs) == 0 {
		return "", false
	}
	switch reason {
	case "", "unverified_claim", "absent_client", "handshake_inference", "reachability_inference", "passage_not_used", "policy_inference", "resolver_inference":
	case "restricted_markup":
		// Never rewrite brackets in place. A comparison can be derived
		// without this draft, but must not reinterpret a version operator.
		if markupCategory(draft.Text) != "square_bracket" || strings.ContainsAny(draft.Text, "<>") {
			return "", false
		}
	case "private_or_invalid":
		// Discard a draft containing an example endpoint. Other failures
		// such as fabricated citations or delivery receipts stay blocked.
		if category := privacyCategory(draft.Text); category != "address" && category != "url" {
			return "", false
		}
	default:
		return "", false
	}
	if reason != "" {
		draft.Text = ""
	}
	return tools.compareOriginals(p, draft, reason, stage)
}

// Both the malformed response and the timed-out correction are discarded.
// Only a recognized observation following a delivered diagnostic can use
// the independent check. Keep the original execution error for the caller.
func (tools *turnTools) reportAfterRepairTimeout(ctx context.Context, p modelInput) string {
	if p.diagnosticReport == nil || p.Previous == nil {
		return ""
	}
	return tools.independentDiagnostic(ctx, p, "timeout")
}

// Only a fresh question or a recognized observation can use the two
// originals preloaded before the provider failed. Never infer a change.
func (tools *turnTools) diagnosticAfterProviderFailure(ctx context.Context, p modelInput, cause error) string {
	if !providerFailure(cause) || len(p.Manual) != 2 || p.Previous != nil && p.diagnosticReport == nil {
		return ""
	}
	scope := tools.question + "\n" + tools.message
	if !p.onlyProduct("nsag", scope) || sourceRequest.MatchString(scope) || riskyOperation.MatchString(scope) ||
		operationalChange.MatchString(scope) || clarificationChange.MatchString(scope) || diagnosticChange.MatchString(scope) {
		return ""
	}
	return tools.independentDiagnostic(ctx, p, "provider_failure")
}

func (tools *turnTools) independentDiagnostic(ctx context.Context, p modelInput, reason string) string {
	if ctx.Err() != nil || tools.service.current(ctx, tools.turn) != nil || !tools.service.publicationCurrent(ctx) {
		return ""
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if tools.called || len(tools.evidence) != 2 {
		return ""
	}
	body, _ := tools.compareOriginals(p, codex.AnswerItem{}, reason, "")
	return body
}

func (tools *turnTools) compareOriginals(p modelInput, draft codex.AnswerItem, reason, stage string) (string, bool) {
	if p.DiagnosticFocus == "" || len(p.Manual) != 2 || tools.skipRecovery(p) || tools.otherCall || tools.clientLookup ||
		!tools.diagnosticScope(p) || newTopic.MatchString(tools.message) ||
		len(tools.imageText)+len(tools.history)+len(tools.sources)+len(tools.facts) != 0 ||
		len(deploymentRelease.FindAllString(tools.message, 2)) > 1 {
		return "", false
	}
	ids := []string{p.Manual[0].ID, p.Manual[1].ID}
	for _, id := range draft.EvidenceIDs {
		if id != ids[0] && id != ids[1] {
			return "", false
		}
	}
	o, err := tools.site.Resolve(catalog.Selection{ProductID: "nsag"})
	if err != nil || o.Role != "current" {
		return "", false
	}
	var page [2]retrieval.Evidence
	for i, id := range ids {
		c := tools.evidence[id]
		if !c.original || c.product != o.ProductID || c.role != o.Role || c.object != o.ObjectRef ||
			c.item.DocumentID != p.Manual[i].DocumentID || c.item.ID != id {
			return "", false
		}
		page[i] = c.item
	}
	topic := p.lookupDiagnostic(tools.message)
	if len(tools.clientContext()) != 0 {
		topic = tools.clientGatewayTopic(&p)
	}
	if !topic.matches(tools.knowledgeQuery(o, "answer", topic.query), &page[0]) ||
		diagnosticBoundary(o.ProductID, page[:], topic.boundary) == nil {
		return "", false
	}
	text := topic.comparison(tools.message, inlineText(page[0].Excerpt), inlineText(page[1].Excerpt), inlineText(draft.Text), reason != "")
	if text == "" {
		return "", false
	}
	if stage != "" {
		tools.citations(stage, cmp.Or(reason, "diagnostic_incomplete"), time.Time{}, draft.EvidenceIDs)
	}
	body, rejected := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: ids})
	if rejected != "" {
		tools.activity("diagnostic_check", rejected)
		return "", true // Never fall back to a known incomplete draft.
	}
	tools.citations("diagnostic_check", "accepted", time.Time{}, ids)
	return body, true
}

func hasDiagnosticTerms(text string, terms ...string) bool {
	for _, s := range terms {
		if !strings.Contains(text, s) {
			return false
		}
	}
	return true
}

// Recheck the positive instructions as well as the limiting statements.
// A new edition that changes either must go through ordinary review.
func (topic diagnosticTopic) comparison(question, first, limit, draft string, rejected bool) string {
	switch topic.query {
	case clientDNS:
		// Recover only a read-only comparison. The second paragraph must
		// explicitly distinguish the listener from the system upstreams.
		if !rejected || diagnosticChange.MatchString(question) ||
			!hasDiagnosticTerms(first, "绑定计划中的 DNS IP", "UDP/TCP 53", "VPN CIDR", "配套授权", "下发自定义地址", "同一个 DNS IP", "收到并应用策略") ||
			!strings.Contains(first+limit, "GW_DNS") ||
			!hasDiagnosticTerms(limit, "网关系统上游列表", "不等于网关自己的 CoreDNS", "已绑定且可达的网关 DNS IP") {
			return ""
		}
		if hasDiagnosticTerms(question, "指定网关 DNS 能解析", "默认查询", "失败") &&
			hasDiagnosticTerms(first, "指定网关 DNS 能解析而日常查询失败时", "优先检查终端实际 DNS 和策略应用", "不要重复修改已验证有效的本地记录") {
			return "**先核对终端实际 DNS 和策略应用情况。** 指定网关 DNS 能解析，只能确认这次指定查询成功。\n\n1. 检查 OneConnect 接入 L3VPN 后是否收到并应用策略，实际 DNS 是否为刚才指定的网关地址。\n2. 在同一台电脑对同一域名比较默认查询和指定查询，记录各自使用的 DNS 和返回结果。先不要改本地记录。"
		}
		if strings.Contains(question, "CIDR") && strings.Contains(question, "发布") && strings.Contains(question, "够") {
			return "**只发布 CIDR 资源还不够。** 资源授权解决访问范围，终端策略决定向哪个地址查询。\n\n1. 核对网关 DNS 绑定地址、UDP/TCP 53 服务和当前用户对该地址的资源授权。\n2. 核对终端策略的「下发自定义地址」是否填写同一网关 DNS 地址。网关系统的上游列表与这个地址用途不同。\n3. OneConnect 接入 L3VPN 后，确认客户端收到并应用策略，检查实际 DNS，再查询目标域名。"
		}
	case clientPublication:
		if !rejected || diagnosticChange.MatchString(question) ||
			!hasDiagnosticTerms(first, "接管", "此开关不代替用户授权", "门户和客户端策略 → 发布给客户端") ||
			!hasDiagnosticTerms(limit, "同一用户授权", "PPS 实际返回及命中节点", "策略已有", "实际接管的地址、端口与报错") {
			return ""
		}
		return "**先查发布和策略，暂不重装客户端。** 门户可见还不能确定客户端拿到了目标资源。\n\n1. 确认该反向资源需要 OneConnect 接管，在资源编辑页核对「门户和客户端策略 → 发布给客户端」。\n2. 若已开启，核对同一用户的个人策略。缺少目标资源时，对照用户授权、PPS 实际返回和命中节点。\n3. 若策略已有该资源，核对客户端实际接管的地址、端口和具体报错。"
	case privacy.ClientAuthError:
		// Do not turn a diagnosis into a change or override a valid answer.
		// Both the TLS leg and the protocol-specific rule must be explicit.
		if !rejected || !readOnlyHandshake.MatchString(question) ||
			!hasDiagnosticTerms(first, "浏览器名称不能代替个人证书算法或实际协议的确认", "浏览器到网关的前端 TLS") ||
			!hasDiagnosticTerms(limit, "TLS 1.3 RSA 握手规则，CertificateVerify 使用 RSA-PSS", "不能仅凭报错归责于某个 UKey、浏览器或网关组件") {
			return ""
		}
		return "**" + privacy.ClientAuthError + " 指向个人证书的握手签名算法协商，不能据此认定 UKey 损坏或已使用 TLS 1.3。**\n\n" +
			"保持配置不变，先查浏览器到网关前端这一段。\n\n" +
			"1. 按报错时间核对实际命中的反向代理资源、前端允许的协议和同次握手实际选择的协议。允许 TLS 1.3 不等于协商了 TLS 1.3。\n" +
			"2. 核对所选个人证书的公钥算法。如果实际为 TLS 1.3 且使用 RSA 证书，再检查浏览器通过驱动调用 UKey 完成 RSA-PSS 签名的环节。若协议或证书类型不同，按实际握手核对双方的签名算法。"
	case spaAccess:
		webResult := reportedLoginPage(question)
		example := webResult || strings.Contains(question, "请求") || strings.Contains(question, "对照")
		if !webResult && !portConnected.MatchString(question) ||
			!hasDiagnosticTerms(first, "到目标端口成功只证明客户端到某个 TCP 监听或转发入口能建连", "同一客户端、同一时间点的真实业务访问结果", "缺省同网段放行名单") ||
			!strings.Contains(limit, "| 对齐放行名单、在线终端和日志时间窗 |") {
			return ""
		}
		// Naming protected content is enough to explain the test outcome,
		// but does not tell the operator which read-only request to make.
		concrete := protectedRequest.MatchString(draft) && hasDiagnosticTerms(draft, "受保护", "源地址") &&
			(strings.Contains(draft, "在线终端") || strings.Contains(draft, "认证记录"))
		if !rejected && webResult && concrete && hasDiagnosticTerms(draft, "登录", "时间", "实际") {
			return ""
		}
		if !rejected && !webResult && !strings.Contains(draft, "管理台登录") && hasDiagnosticTerms(draft, "TCP", "业务") && (!example || concrete) {
			return ""
		}
		if !example {
			return "**telnet 通只证明 TCP 能建连，不能据此判定 SPA 已放行或失效。**\n\n请用同一台测试机，沿原路径向原地址和端口发起获准的真实业务访问。若是 Web 资源，对比实际返回与预期的受保护内容。仅见登录页、拒绝或超时，都不能单独确定原因。\n\n若意外读到内容，再按访问时间核对网关实际看到的源地址、放行名单（含缺省同网段条件）和在线终端记录。"
		}
		opening := "**用原资源的一次只读请求对照预期业务内容。TCP 连通和状态码都不足以证明 SPA 放行。**"
		if webResult {
			opening = "**收到登录页只能确认页面有响应，不能证明已经取得受保护的业务内容。**\n\n记录本次访问的时间、目标、状态码、预期内容和实际返回。仅凭页面和状态码还不能判断 SPA 是否放行。"
		}
		return opening + "\n\n1. 保持同一台测试机、原目标、端口和访问路径不变。若是 Web 资源，在获准范围内打开一个受保护的只读页面，核对实际返回的业务内容。仅出现登录页、被拒绝或超时，都不能单独确定原因。\n2. 若意外取得受保护内容，记录这次真实业务访问的时间，核对网关实际看到的源地址和 NAT 前后的差异，再对照放行名单、缺省同网段放行条件、在线终端和同一时段的认证记录。"
	case siteHandshake:
		if !hasDiagnosticTerms(first, "普通 Chrome / Edge 浏览器默认不支持国密协议", "不代表 SM2 配置失效，也无需为此取消 RSA 默认证书", "核对资源前端 SSL 已启用国密协议且签名/加密双证书配套", "TLCP") ||
			!strings.Contains(limit, "共同上限：浏览器看到某张证书只说明这次客户端握手收到该证书") ||
			strings.Contains(question, "已确认") || strings.Contains(question, "私钥") {
			return ""
		}
		compare := certificateRetry.MatchString(question) || strings.Contains(question, "对照") || strings.Contains(question, "配对")
		if !rejected && hasDiagnosticTerms(draft, "国密模式", "握手", "RSA") &&
			(!compare && strings.Contains(draft, "TLS") || compare && hasDiagnosticTerms(draft, "签名", "加密", "前端")) {
			return ""
		}
		if !compare {
			return "**保留默认 RSA 证书。普通浏览器通常默认走国际 TLS，单次握手收到 RSA 不足以判定 SM2 配置失效。**\n\n先用有国密模式的浏览器开启该模式，访问同一域名和端口。核实实际握手是否协商了 TLCP，并对比两次返回的站点证书。若仍有疑问，再核对资源前端 SSL 的国密协议和 SM2 签名/加密双证书。"
		}
		opening := "**先对照访问端的实际握手和反代资源的前端 SSL，保留默认 RSA 证书。**"
		return opening + "\n\n1. 在同一域名和端口，分别用普通模式和国密模式访问，记录实际握手协议（国际 TLS 或国密 TLCP）和返回的站点证书。\n2. 只读核对对应资源前端 SSL 是否启用了国密协议、SM2 签名/加密双证书是否配套。若国密模式下仍收到 RSA，请提供同次握手和前端设置的脱敏结果，单凭返回证书不能判定配置有误。"
	case loadStatus:
		counter := standbyCounter.MatchString(question)
		if !counter && !loadReceipt.MatchString(question) || !hasDiagnosticTerms(first, "集群自负载状态页历史读图参考", "开关启用或计数变化不单独证明备节点在真实业务接口收到同一请求、完成响应或业务恢复", "零计数也不单独定位故障") ||
			!strings.Contains(limit, "首轮只完成主从同一时间窗抓包") || strings.Contains(question, "不返回") {
			return ""
		}
		acceptance := counter || strings.Contains(question, "验收") || strings.Contains(question, "怎样确认")
		// Observing counters needs no traffic sample. Acceptance requires
		// an action to identify one visit, not just a list of fields.
		if !rejected && hasDiagnosticTerms(draft, "负载状态", "转发地址", "连接数", "包数", "备") &&
			(!acceptance || hasDiagnosticTerms(draft, "时间", "端口", "响应") && loadSample.MatchString(draft)) {
			return ""
		}
		if !acceptance {
			return "**开关已打开或计数有变化，都不能证明备节点收到了这次请求。**\n\n在集群自负载的“负载状态”区域，按节点查看转发地址、连接数和包数。零计数也不能单独判定故障。\n\n要确认实收，按访问时间、业务 VIP 和端口核对备节点真实业务网卡的入向流量。收到请求后，还要分别确认是否发出响应、用户访问是否成功。"
		}
		opening := "**验收时要在备节点找到同一次访问的入向流量或访问记录。**"
		return opening + "\n\n1. 在集群自负载的“负载状态”区域只读查看各节点的转发地址、连接数和包数。开关和累计值无法定位单次请求，零计数也不能单独判定故障。\n2. 选一次业务访问，记下时间、业务 VIP 和端口。对照备节点真实业务网卡同一时间窗的入向流量或对应的访问记录，来源已知时一起核对。\n3. 收到请求、发出响应和用户访问成功要分别确认。"
	}
	return ""
}
