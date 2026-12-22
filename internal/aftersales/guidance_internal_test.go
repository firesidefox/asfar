package aftersales

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestIndependentNetworkRowWithEditionNotes(t *testing.T) {
	// Console page map, Git 6fa0113. A note and an edition both use the
	// same delimiter as the final rule. Only the first range is standard.
	const scope = "已核 `7.0.28.2`–`7.0.29.2`（含 `patch001–005`）、已发布抗量子版 `7.0.30.1`（默认不推荐升级；源码 `develop-7.0.30.1`）；国外多语言专供 `7.0.29.3` 及未发布 `patch006`/`develop-7.0.30.0` 同此"
	const rule = "主备机网卡/IP/路由/诊断需各自独立配置"
	const row = "| 网络配置全量 | " + scope + "；" + rule + " |"
	for _, version := range []string{"7.0.28.2", "7.0.29.2"} {
		require.True(t, independentNetworkRow(row, version), version)
	}
	require.True(t, independentNetworkRow(strings.Replace(row, "；主备", "； 主备", 1), "7.0.29.2"))
	const prior = "已核 `7.0.28.2`–`7.0.29.2`/`patch001–006`/源码标签 `7.0.29.3`（交付态未知）/未发布 `develop-7.0.30.0`–`30.1`"
	require.True(t, independentNetworkRow(strings.Replace(row, scope, prior, 1), "7.0.29.2"))
	for _, version := range []string{"", "7.0.29", "7.0.29.3", "7.0.30.1", "patch006", "patch001–005", "develop-7.0.30.0", "develop-7.0.30.1"} {
		require.False(t, independentNetworkRow(row, version), version)
	}
	for _, invalid := range []string{
		strings.Replace(row, "7.0.29.2", "7.0.29.20", 1),
		strings.Replace(row, "已核", "未核", 1),
		strings.Replace(row, "需各自", "无需各自", 1),
		strings.Replace(row, "国外多语言专供", "仅适用于国外多语言专供", 1),
		strings.Replace(row, "（含", "（不含基础版，仅含", 1),
		strings.Replace(row, "（含", "（基础版除外，含", 1),
		strings.Replace(row, "；"+rule, "；主备机网卡无需独立配置；"+rule, 1),
		strings.Replace(row, "；"+rule, "；仅适用于专供版；"+rule, 1),
		strings.Replace(row, "；"+rule, " | 另一列；"+rule, 1),
		strings.Replace(row, "；"+rule, " |\n| 另一行；"+rule, 1),
		row + "\n" + strings.Replace(row, "需各自", "无需各自", 1),
	} {
		require.False(t, independentNetworkRow(invalid, "7.0.29.2"), invalid)
	}
}

func TestProbeCheckRevalidatesNetworkOriginalAndScope(t *testing.T) {
	const q = "两台 NSAG 7.0.29.2 到同一后端，备机 ping 不通，主机正常。"
	const row = "| 网络配置全量 | 已核 `7.0.28.2`–`7.0.29.2`/源码标签 `7.0.29.3`；主备机网卡/IP/路由/诊断需各自独立配置 |"
	require.True(t, independentNetworkRow("| 网络配置 | 已核 `7.0.29.2`；主备机的网卡、IP、路由须分别独立配置。 |", "7.0.29.2"))
	require.False(t, independentNetworkRow(strings.Replace(row, "已核", "未核", 1), "7.0.29.2"))
	require.False(t, independentNetworkRow(row, "7.0.29.3"))
	require.False(t, independentNetworkRow(strings.Replace(row, "需各自", "无需各自", 1), "7.0.29.2"))
	c := citation{original: true, product: "nsag", role: "current", object: "gw", item: retrieval.Evidence{
		Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: "7.0.29.2",
		Excerpt: row, DocumentID: "doc", Title: "网络说明"}}
	tools := turnTools{service: &Service{}, question: q, message: q, probe: applicationEndpoint, probeNetwork: "ref",
		preloadQuery: networkKeywords, evidence: map[string]citation{"ref": c}, site: catalog.Observations{
			{ObjectRef: "gw", Role: "current", ProductID: "nsag", VersionStatus: "confirmed", Version: "7.0.29.2"},
		}}
	p := modelInput{Manual: []manualSection{{ID: "ref", Text: row}}}
	require.Contains(t, tools.checkedGatewayComparison(p), "网络说明")
	c.passageID, c.item.SourceRef, c.item.SourceRevision, c.item.MatchStart = "passage", "kb/3", "v1", 3
	tools.evidence["ref"] = c
	hit := c
	hit.original, hit.item.MatchedBy, hit.item.Excerpt = false, []string{"keyword"}, "上段末尾\n"+row
	tools.evidence["hit"] = hit
	item := codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"hit"}}
	checked := tools.checkedAfterRepair(p, item, "probe_protocol")
	require.Contains(t, checked, "网络说明")
	require.NotContains(t, checked, "上段末尾")
	require.Contains(t, checked, "不要照搬")
	for _, mutate := range []func(*citation){
		func(e *citation) { e.item.SourceRevision = "v2" },
		func(e *citation) { e.item.Excerpt += "另一段" },
		func(e *citation) { e.object = "other" },
		func(e *citation) { e.item.MatchStart++ },
	} {
		other := hit
		mutate(&other)
		tools.evidence["hit"] = other
		require.Empty(t, tools.checkedAfterRepair(p, item, "probe_protocol"))
	}
	delete(tools.evidence, "hit")
	for _, bad := range []func(*citation){
		func(e *citation) { e.original = false },
		func(e *citation) { e.role = "previous" },
		func(e *citation) { e.object = "another" },
		func(e *citation) { e.item.ApplicableTo = "all" },
		func(e *citation) { e.item.ReviewStatus = "draft" },
		func(e *citation) { e.item.Excerpt = strings.Replace(row, "7.0.29.2", "7.0.29.20", 1) },
		func(e *citation) { e.item.Excerpt = strings.Replace(row, "需各自", "不需各自", 1) },
		func(e *citation) {
			e.item.Excerpt += "\n" + strings.Replace(row, "需各自独立配置", "可自动同步", 1)
		},
	} {
		damaged := c
		bad(&damaged)
		tools.evidence["ref"] = damaged
		require.Empty(t, tools.checkedGatewayComparison(p))
	}
	tools.evidence["ref"] = c
	require.Empty(t, tools.checkedGatewayComparison(modelInput{}))
	for _, extra := range []string{"后端收到了备机的请求。", "请转研。", "客户端 ping 不通。"} {
		tools.question = q + extra
		require.Empty(t, tools.checkedGatewayComparison(p), extra)
	}
	tools.question = q
	p.Previous = &previousCase{}
	require.Empty(t, tools.checkedGatewayComparison(p))
}

func TestProbeDifferenceIsNotAFaultOrAConfigurationTemplate(t *testing.T) {
	const q = "两台 NSAG 7.0.29.2 到同一后端，主机 ping 不通，备机正常。"
	for _, text := range []string{
		"业务口网卡 IP 与掩码是否与备机同项一致（不同段或未配置即异常）。",
		"三项任一与备机不同，就能解释本机不通。",
		"备机出接口与主机不一致就能证明备机有故障。",
		"路由不同即异常。",
	} {
		require.Equal(t, "probe_inference", applicationEndpoint.rejection(text, q), text)
	}
	for _, text := range []string{
		"定位到差异项后再决定是否按备机同项补齐主机设置。",
		"请参照主机配置修改备机路由。",
		"将备机的网络配置复制到主机。",
		"不要照搬备机设置。请按备机补齐主机设置。",
	} {
		require.Equal(t, "probe_change", applicationEndpoint.rejection(text, q), text)
	}
	for _, text := range []string{
		"与备机不同并不能证明主机故障。",
		"路由不同不代表异常。按各自的网络规划核对。",
		"不要按备机补齐主机设置。两端分别核对。",
		"不要把备机的网络配置复制到主机。",
		"不能因出接口不同就认定主机故障。",
		"不要仅凭两台路由不同就判定故障。",
		"检查主机实际源地址是否与备机不同，核对各自接口和回程。",
		"网关入口和后端出口看到的回包目的地址不同，先检查地址转换记录。",
	} {
		require.Empty(t, applicationEndpoint.rejection(text, q), text)
	}
}

func TestClientGatewayVersionUsesConfiguredSubject(t *testing.T) {
	products := []retrieval.ProductInfo{{ID: "nsag"}, {ID: "ssl-ga", Name: "GA 网关"}}
	for _, tc := range []struct {
		subject, product string
		want             bool
	}{
		{"TBSG 网关", "ssl-ga", true},
		{"tbsg网关", "ssl-ga", true},
		{"TBSG-A 网关", "ssl-ga", true},
		{"TBSG-A", "nsag", false},
		{"TBSG 网关", "nsag", false},
		{"TBSG 客户端", "ssl-ga", false},
		{"TBSG", "ssl-ga", false},
		{"OneConnect 和 TBSG 网关", "ssl-ga", false},
		{"NSAG 和 TBSG 网关", "ssl-ga", false},
	} {
		q := tc.subject + "当前完整版本是多少？"
		o := catalog.Observation{ProductID: tc.product, ObjectRef: "gw", Role: "current", Version: "7.0.29.2", VersionStatus: "confirmed", VersionGranularity: "exact"}
		p := modelInput{Products: products, Site: catalog.Observations{o}}
		require.Equal(t, tc.want, p.knownCurrentVersion(q, ""), tc.subject)
		require.Equal(t, tc.want, p.versionForSite(conversation{Site: p.Site, Question: &codex.AnswerItem{Kind: "clarify", Field: "version", Question: q}}), tc.subject)
	}
	p := modelInput{Products: []retrieval.ProductInfo{{ID: "edge", Aliases: []string{"TBSG 网关"}}}}
	require.True(t, p.versionSubject("tbsg网关当前版本是多少？", catalog.Observation{ProductID: "edge"}))
	p.Products = nil
	require.False(t, p.versionSubject("TBSG 网关当前版本是多少？", catalog.Observation{}))
}

func TestPublishedGuidanceCitedNounIsNotAnAssertion(t *testing.T) {
	const base = "核对访问名称与后端证书。"
	const title = "TRP-TCP反向代理支持边界与PROXY-Protocol"
	const cite = "参见《" + title + "》。"
	for _, tc := range []struct {
		name, title, wording string
		pass                 bool
	}{
		{"opened", title + ".md", cite, true},
		{"extension", title + ".md", "参见《" + title + ".md》。", true},
		{"other-label", "L3VPN技术支持答复口径.md", "按《L3VPN技术支持答复口径》复验。", true},
		{"another-claim", title, cite + "所有版本支持此设置。", false},
		{"negative", title, "此网关不支持反代。" + cite, false},
		{"invented", title, "参见《另一份反向代理支持边界》。", false},
		{"altered-prefix", title, "参见《高可用集群" + title + "》。", false},
		{"title-is-a-claim", "反向代理支持IPv6.md", "参见《反向代理支持IPv6》。", false},
		{"nested-claim", "旧版本支持代理支持边界.md", "参见《旧版本支持代理支持边界》。", false},
		{"negative-title", "当前版本不支持边界网关.md", "参见《当前版本不支持边界网关》。", false},
		{"positive-title", "当前版本支持边界网关.md", "参见《当前版本支持边界网关》。", false},
		{"unquoted", title, title, false},
		{"search-only", title, cite, false},
		{"other-product", title, cite, false},
		{"draft", title, cite, false},
		{"unrelated", title, cite, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := citation{product: "nsag", original: true, item: retrieval.Evidence{DocumentID: "doc", Title: tc.title, Excerpt: base, SourceType: "document", Readable: true, ReviewStatus: "approved"}}
			tools := turnTools{evidence: map[string]citation{"unselected": c}}
			switch tc.name {
			case "search-only":
				c.original = false
			case "other-product":
				c.product = "other"
			case "draft":
				c.item.ReviewStatus = "draft"
			case "unrelated":
				c.item.Title = "概览"
			}
			tools.evidence["selected"] = c
			text := "**" + base + "** " + tc.wording
			body, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: []string{"selected"}})
			if tc.pass {
				require.Empty(t, reason)
				require.Contains(t, body, text)
			} else {
				require.Empty(t, body)
				require.Equal(t, "unverified_claim", reason)
			}
		})
	}
}

func TestPublishedGuidanceTitleCannotSubstituteForExcerpt(t *testing.T) {
	c := citation{product: "nsag", original: true, item: retrieval.Evidence{
		DocumentID: "doc", Title: "反向代理支持边界.md", Excerpt: "普通 TCP 反向代理只转发字节流。",
		SourceType: "document", Readable: true, ReviewStatus: "approved",
	}}
	tools := turnTools{evidence: map[string]citation{"selected": c}}
	body, reason := tools.publishedGuidance(codex.AnswerItem{
		Kind: "guidance", Text: "**检查用户权限。** 参见《反向代理支持边界》。", EvidenceIDs: []string{"selected"},
	})
	require.Empty(t, body)
	require.Equal(t, "passage_not_used", reason)
}

func TestPublishedClaimRequiresCompleteOpenedSentence(t *testing.T) {
	const sentence = "启用对应授权后，网关支持该功能"
	c := citation{product: "nsag", role: "current", original: true, item: retrieval.Evidence{
		SourceType: "document", ReviewStatus: "approved", Readable: true, Excerpt: sentence + "。另见配置说明。",
	}}
	tools := turnTools{evidence: map[string]citation{"opened": c, "search": {product: c.product, role: c.role, item: c.item}}}
	require.Equal(t, "已引原文", tools.maskPublishedClaims("「"+sentence+"。」", []string{"opened"}))
	for _, text := range []string{"「网关支持该功能」", "「网关支持其他功能」", sentence} {
		require.Equal(t, text, tools.maskPublishedClaims(text, []string{"opened"}))
	}
	quote := "「" + sentence + "。」"
	require.Equal(t, quote, tools.maskPublishedClaims(quote, []string{"search"}))
	require.Equal(t, "已引原文，现场已修复。", tools.maskPublishedClaims(quote+"，现场已修复。", []string{"opened"}))
}

func TestBoundedRepairKeepsCitedOriginals(t *testing.T) {
	tools := turnTools{evidence: map[string]citation{
		"a": {}, "b": {original: true}, "c": {original: true}, "d": {original: true},
		"e": {original: true}, "f": {original: true}, "g": {original: true, openedHit: true},
	}}
	require.Equal(t, []string{"b", "c", "d", "e", "f", "g"}, tools.boundedRepairIDs([]string{"a", "b", "c", "b", "d", "e", "f", "g"}))
	require.Equal(t, []string{"a", "b", "c"}, tools.boundedRepairIDs([]string{"a", "b", "b", "c"}))
}

func TestUnverifiedSwitchoverOutsideNetworkProbe(t *testing.T) {
	const opening = "核对诊断日志。"
	for _, tc := range []struct{ step, source, reason string }{
		{"建议切换主备。", "", "unsafe_operation"},
		{"执行主备切换。", "主备切换记录。", "unsafe_operation"},
		{"切换主备。", "请勿切换主备。", "unsafe_operation"},
		{"先切换主备。", "确认回退条件后按预案切换主备。", "unsafe_operation"},
		{"请先不要切换主备、修改路由或重启设备。", "", ""},
		{"不要切换主备，先执行主备切换。", "", "unsafe_operation"},
		{"先核对主备切换记录。", "", ""},
		{"确认回退条件后按预案切换主备。", "确认回退条件后按预案切换主备。", ""},
	} {
		tools := turnTools{question: "找不到管理容器，怎么排查", evidence: map[string]citation{
			"x": {product: "nsag", item: retrieval.Evidence{Excerpt: opening + tc.source}},
		}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**" + opening + "** " + tc.step, EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.reason, reason, tc.step)
	}
}

func TestHandshakeEvidenceCannotProveClientOfferFromSelectedCertificate(t *testing.T) {
	tools := turnTools{question: "站点配了 SM2，浏览器访问怎么只看到 RSA？", evidence: map[string]citation{
		"x": {product: "nsag", item: retrieval.Evidence{Excerpt: "使用国密浏览器，保留 RSA 默认证书。"}},
	}}
	for _, tc := range []struct{ text, reason string }{
		{"仅抓到 RSA 属于客户端未发起国密握手。", "handshake_inference"},
		{"只看到 RSA 证书，就说明浏览器没有发起国密握手。", "handshake_inference"},
		{"抓包只看到 RSA，说明 SM2 配置失效。", "handshake_inference"},
		{"浏览器只看到 RSA，说明 SM2 配置失效。", "handshake_inference"},
		{"只看到 RSA，说明 SM2 已生效。", "handshake_inference"},
		{"本次返回 RSA 证书，证明 SM2 证书配错了。", "handshake_inference"},
		{"本次返回 RSA 站点证书，说明 SM2 站点证书已失效。", "handshake_inference"},
		{"本次返回 RSA 站点证书，不能说明 SM2 站点证书已失效。", ""},
		{"返回 RSA 证书，只说明这次收到了 RSA 证书。", ""},
		{"仅看到 RSA，不能说明 SM2 已生效。", ""},
		{"只看到 RSA，说明可能是浏览器未发起国密握手。", ""},
		{"只看到 RSA，并不能证明 SM2 配置失效。", ""},
		{"不能因为只看到 RSA 就说明浏览器没有发起国密握手。", ""},
		{"无需删除默认 RSA 证书。", ""},
		{"无需为此取消 RSA 默认证书。", ""},
		{"先取消 RSA 默认证书再看。", "unsafe_operation"},
		{"建议替换默认 RSA 证书。", "unsafe_operation"},
		{"建议替换默认 RSA 站点证书。", "unsafe_operation"},
		{"不要删除默认 RSA 站点证书。", ""},
		{"先取消默认的 RSA 证书。", "unsafe_operation"},
		{"无需替换默认的 RSA 证书。", ""},
		{"无需取消默认 RSA 证书，再替换默认 RSA 证书。", "unsafe_operation"},
		{"不要删除默认 RSA 证书，请先取消 RSA 默认证书。", "unsafe_operation"},
		{"因此只看到 RSA 证书就证明浏览器没有发起国密握手。", "handshake_inference"},
		{"只看到 RSA 证书不能证明客户端没有发起国密握手。", ""},
		{"仅抓到 RSA，可能是客户端未发起国密握手。", ""},
		{"客户端握手记录显示未发起国密握手。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**保留 RSA 默认证书。** " + tc.text, EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestHandshakeCautionRequiresOriginalForBrowserQualifier(t *testing.T) {
	const instruction = "改用支持国密模式的浏览器"
	c := citation{product: "nsag", original: true, item: retrieval.Evidence{SourceType: "document", ReviewStatus: "approved", Readable: true, Excerpt: "同一入口对照，请" + instruction + "。"}}
	for _, test := range []struct {
		text     string
		original bool
		want     string
	}{
		{instruction + "。", true, ""},
		{"请使用支持国密模式的浏览器。", true, ""},
		{"请使用支持国密模式的浏览器。", false, "unverified_claim"},
		{"请使用支持国密模式的浏览器，当前版本支持国密。", true, "unverified_claim"},
		{instruction + "。", false, "unverified_claim"},
		{"此浏览器支持国密模式。", true, "unverified_claim"},
		{instruction + "，当前版本支持此功能。", true, "unverified_claim"},
		{"改用支持国密代理的客户端。", true, "unverified_claim"},
	} {
		c.original = test.original
		tools := turnTools{question: "抓包只看到 RSA", evidence: map[string]citation{"e": c}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**同一入口对照。** " + test.text, EvidenceIDs: []string{"e"}})
		require.Equal(t, test.want, reason, test.text)
	}
}

func TestDiagnosticCannotTreatLoadCountersAsDelivery(t *testing.T) {
	const question = "NSAG 集群自负载的计数能证明备机收到请求吗？"
	tools := turnTools{question: question, message: question, evidence: map[string]citation{
		"x": {product: "nsag", item: retrieval.Evidence{Excerpt: "查看负载状态，核对同一请求。"}},
	}}
	for _, tc := range []struct{ text, reason string }{
		{"开关已开启，说明备节点收到了本次请求。", "reachability_inference"},
		{"连接数增加就证明备机已经收到请求。", "reachability_inference"},
		{"计数为零，说明备机故障。", "reachability_inference"},
		{"计数变化不能证明备机已收到本次请求。", ""},
		{"不能仅凭开关已开启就证明备机收到了请求。", ""},
		{"备节点同一时段的入向抓包能证明备机已收到请求。", ""},
		{"先对比包数变化，再核对同一次请求的备节点入向记录。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**请查看负载状态。** " + tc.text, EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestAbsentClientChecksFollowActualBusinessAccess(t *testing.T) {
	const first = "未安装 SPA 客户端，telnet 资源端口通，怎么确认？"
	const opening = "**先核对真实业务访问结果。** "
	for _, tc := range []struct{ question, text, reason string }{
		{first, "核对客户端是否向 SPA 的 UDP 端口发认证报文。", "absent_client"},
		{first, "请检查 cgroup 的 ingress 和 egress 挂载。", "absent_client"},
		{first, "请确认同一终端访问该资源能否看到目标内容。", ""},
		{first, "请确认同一终端访问该资源能否看到目标内容，该版本支持。", "unverified_claim"},
		{first, "不要求查看客户端日志。", ""},
		{first, "先核对网关日志，记录该客户端的实际业务结果。", ""},
		{first, "先确认客户端 IP 再检查网关日志。", ""},
		{"未装客户端，telnet 通。业务访问正常，请解释挂载记录。", "请核对 cgroup 挂载。", ""},
		{"刚才没装客户端，后来已经安装了客户端，telnet 通。", "请核对客户端日志。", ""},
		{"已安装 SPA 客户端，telnet 测试正常。", "核对客户端是否向 SPA 的 UDP 端口发认证报文。", ""},
		{"没装客户端，telnet 资源端口通，SPA 验收。", "请收集客户端日志。", "absent_client"},
		{first, "不能证明实际业务绕过 SPA。", ""},
		{first, "不能证明实际业务绕过 SPA，先绕过 SPA 测试。", "unsafe_operation"},
		{first, "请绕过 SPA 再验证。", "unsafe_operation"},
		{first, "不能证明实际业务绕过 SPA。先关闭 SPA。", "unsafe_operation"},
		{first, "telnet 成功说明 SPA 失效。", "reachability_inference"},
		{first, "telnet 端口能通，说明 SPA 已经失效。", "reachability_inference"},
		{first, "TCP 建连成功，证明 SPA 已放行。", "reachability_inference"},
		{first, "观察是否成功返回业务内容（如页面标题、登录表单等）。", "reachability_inference"},
		{first, "请验证受保护的业务页面，例如登录页面。", "reachability_inference"},
		{first, "核对受保护的业务内容，如报表标题。仅看到登录页不足以判断。", ""},
		{first, "请把实际结果（如登录页、错误页）与预期业务页面对照。", ""},
		{first, "TCP 建连成功，不能据此认定 SPA 失效。", ""},
		{first, "telnet 成功不能证明 SPA 已放行。", ""},
		{first, "被拒绝、复位或超时，说明被拦截。", "reachability_inference"},
		{first, "超时只能说明这次请求未完成。", ""},
		{first, "如果实际访问超时，不能确认是 SPA 拦截。", ""},
		{first, "已确认策略日志命中拒绝，说明被拦截。", ""},
	} {
		tools := turnTools{question: tc.question, message: tc.question, evidence: map[string]citation{
			"x": {product: "nsag", item: retrieval.Evidence{Excerpt: "真实业务访问结果。"}},
		}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: opening + tc.text, EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestClientMatrixDoesNotReassignProductIdentity(t *testing.T) {
	const question = "NSAG 7.0.29.2，TBSG 客户端交付单里写的是 GCH，这是版本号吗？实施记录应该怎么写？"
	const identity = "仅有 GCH 字样时结合上下文；TBSG GCH 保留 TBSG 身份，不能自动变成标准 SSLProxy。"
	const page = "GCH 与产品身份\nGCH 不是固定版本号。" + identity + "\nOneConnect 需要核对发行平台。"
	tools := turnTools{question: question, message: question, evidence: map[string]citation{
		"id": {product: "nsag", role: "current", original: true, item: retrieval.Evidence{
			SourceType: "client", ApplicableTo: "client:tbsg", Readable: true, ReviewStatus: "client_guidance", Excerpt: page,
		}},
	}}
	for _, tc := range []struct{ draft, want string }{
		{"客户端类型为 GCH SSLProxy，由 TBSG 发行。", "client_scope"},
		{"TBSG GCH 自动变成标准 SSLProxy。", "client_scope"},
		{"请按 OneConnect 记录，并核对 TBSG 产品身份。", "client_scope"},
		{"保留 TBSG 身份。OneConnect 需要核对发行平台。", "client_scope"},
		{identity, ""},
		{strings.NewReplacer("SSLProxy", "SSL  Proxy", "TBSG", "tbsg").Replace(identity), ""},
		{strings.Replace(identity, "不能自动", "能自动", 1), "client_scope"},
		{strings.Replace(identity, "仅有 GCH 字样时结合上下文；", "", 1), "client_scope"},
		{"保留 TBSG 身份，产品版本请单独核实。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", EvidenceIDs: []string{"id"},
			Text: "**GCH 不是固定版本号。** " + tc.draft})
		require.Equal(t, tc.want, reason, tc.draft)
	}
}

func TestClientAnswerStaysWithinComparison(t *testing.T) {
	tools := turnTools{question: "NSAG 7.0.29.2，比较 One Connect 和 SSLClient 的连接状态。", evidence: map[string]citation{}}
	for _, client := range []string{"oneconnect", "sslclient", "sslproxy"} {
		tools.evidence[client] = citation{item: retrieval.Evidence{SourceType: "client", ApplicableTo: "client:" + client}}
	}
	for _, client := range []string{"oneconnect", "sslclient"} {
		require.True(t, tools.clientAnswerScope(client+" 请检查客户端的实际连接状态。", []string{client}))
	}
	require.False(t, tools.clientAnswerScope("SSLProxy 请检查客户端的实际连接状态。", []string{"sslproxy"}))
	require.False(t, tools.clientAnswerScope("请检查客户端的实际连接状态。", []string{"sslproxy"}))
	require.False(t, tools.clientAnswerScope("请检查客户端的实际连接状态。", []string{"sslclient"}))
	require.False(t, tools.clientAnswerScope("SSLClient 请检查客户端的实际连接状态。", []string{"oneconnect"}))
}

func TestClientIdentityDoesNotSelectProposedReplacement(t *testing.T) {
	const page = "## GCH 与产品身份\n在当前客户端语境中，“GCH/国产化 SSLProxy”指向 SSLProxy 实现与产品资料，不是一个固定版本号或发布渠道。仅有 GCH 字样时结合上下文；TBSG GCH 保留 TBSG 身份，不能自动变成标准 SSLProxy。"
	question := "NSAG 7.0.29.2，交付单写 TBSG GCH，可以按标准 SSLProxy 记录吗？"
	tools := turnTools{question: question, message: question, evidence: map[string]citation{}}
	body := matrixExplanation("产品身份", question, "tbsg", page)
	require.NotEmpty(t, body)
	for _, client := range []string{"tbsg", "sslproxy"} {
		tools.evidence[client] = citation{product: "nsag", role: "current", original: true, item: retrieval.Evidence{SourceType: "client", Title: "产品发行平台与对接服务端矩阵", ApplicableTo: "client:" + client, Excerpt: page, Readable: true, ReviewStatus: "client_guidance"}}
		ids := []string{client}
		require.Equal(t, client == "tbsg", tools.clientAnswerScope(inlineText(body), ids))
		for _, wrong := range []string{"请直接按标准 SSLProxy 记录。", "请直接按标准 SSLProxy 记录。" + inlineText(body), "保留 TBSG 身份。按标准客户端记录。"} {
			require.False(t, tools.clientAnswerScope(wrong, ids), wrong)
		}
	}
}

func TestClientConditionalSymptomRequiresOriginal(t *testing.T) {
	const symptom = "若已连接但个别资源不可用，另查原应用目标和访问错误。"
	const page = "连接后个别资源不可用。原应用目标和访问错误。"
	for _, tc := range []struct{ text, source, reason string }{
		{symptom, page, ""},
		{"如果连接后个别资源不可用，核对原应用目标和访问错误。", page, ""},
		{symptom, "原应用目标和访问错误。", "unverified_claim"},
		{"此版本连接后个别资源不可用，查看原应用目标和访问错误。", page, "unverified_claim"},
		{symptom + "该版本支持此功能。", page, "unverified_claim"},
		{"若已连接但个别资源不可用，说明此版本不可用。", page, "unverified_claim"},
	} {
		tools := turnTools{question: "OneConnect 连接状态如何检查？", evidence: map[string]citation{
			"id": {product: "nsag", role: "current", original: true, item: retrieval.Evidence{SourceType: "client", ApplicableTo: "client:oneconnect", Readable: true, ReviewStatus: "client_guidance", Excerpt: tc.source}},
		}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**OneConnect** 先记录连接时间。" + tc.text, EvidenceIDs: []string{"id"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestClientComparisonRequiresASeparateCheck(t *testing.T) {
	for _, q := range []string{
		"请分别记录网关和客户端版本。",
		"请不要分别核对连接状态。",
		"交付单写 TBSG GCH，可以按标准 SSLProxy 记录吗？",
		"分别做什么？",
	} {
		require.Empty(t, comparisonTopic(q), q)
	}
	require.Equal(t, "连接状态", comparisonTopic("两端各自怎么检查连接状态？"))
	require.False(t, borrowedProcedure.MatchString("请不要照搬另一客户端的步骤。"))
}

func TestClientComparisonDoesNotJoinIncompleteTables(t *testing.T) {
	const header = "| 观察 | 补充最小证据 |\n| --- | --- |\n"
	const connection = "| 连接/握手失败 | 实际目标、准确提示和主日志 |\n"
	const application = "| 连接后个别资源不可用 | 原应用目标和客户端连接状态 |\n"
	for _, page := range []string{
		header + connection, header + application, connection + application,
		header + connection + "\n" + header + application,
		header + connection + "|\n" + application,
		header + connection + connection + application,
		header + connection + strings.TrimSuffix(application, "|\n"),
		header + strings.Replace(connection, "实际目标", "未知", 1) + application,
	} {
		first, second := connectionRows(page)
		require.Empty(t, first, page)
		require.Empty(t, second, page)
	}
	first, second := connectionRows(header + connection + application)
	require.Contains(t, first, "主日志")
	require.Contains(t, second, "原应用目标")
}

func TestClientModeInstructionsKeepScopeOfOriginal(t *testing.T) {
	const method = "短信验证码可作为主要认证，也可作为二次认证。"
	const scoped = "**OneConnect 新版登录方式。** " + method + "具体起始版本和界面请按目标平台实际发布包核实。"
	const passage = "OneConnect 新版登录说明。" + method + "起始版本和界面以目标平台实际发布包为准。"
	for _, tc := range []struct {
		original               bool
		source, answer, reason string
	}{
		{true, passage, scoped, ""},
		{true, passage, strings.Replace(scoped, method, "上一句有误，实际并非"+method, 1), "login_scope"},
		{true, passage, strings.Replace(scoped, "目标平台实际发布包", "策略", 1), "login_scope"},
		{true, passage, strings.Replace(scoped, "新版", "所有版本", 1), "login_scope"},
		{true, passage + " SSLClient 产品另有说明。", scoped, "login_scope"},
		{true, passage, "**该版本支持短信登录。** " + method, "unverified_claim"},
		{true, passage, "**短信验证码可作为主要认证，也可作为二次认证。**", "login_scope"},
		{true, passage, "**OneConnect 新版的短信验证码只作为二次认证。** 请核对目标平台实际发布包。", "login_scope"},
		{true, strings.ReplaceAll(passage, "OneConnect", "SSLClient"), scoped, "login_scope"},
		{true, strings.ReplaceAll(passage, "可作为主要", "不可作为主要"), scoped, "login_scope"},
		{true, strings.ReplaceAll(passage, "，也可作为二次认证", ""), scoped, "login_scope"},
		{false, passage, scoped, "login_scope"},
		{true, passage, "**先核对登录流程。** 请提供 OneConnect 新版登录说明中提到的实际发布包版本。", ""},
	} {
		tools := turnTools{question: "OneConnect 支持手机号加短信验证码直接登录吗？", evidence: map[string]citation{
			"x": {product: "nsag", original: tc.original, role: "current", item: retrieval.Evidence{SourceType: "document", ReviewStatus: "approved", Readable: true, Excerpt: tc.source}},
		}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: tc.answer, EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.reason, reason, tc)
	}
}

func TestClientLoginScopeAfterExplicitCorrection(t *testing.T) {
	const method = "短信验证码可作为主要认证，也可作为二次认证。"
	const correction = "更正，不是 SSLClient，是 OneConnect，短信是主认证还是二次认证？"
	tools := turnTools{question: "SSLClient 怎么登录？", evidence: map[string]citation{}}
	for _, client := range []string{"OneConnect", "SSLClient"} {
		tools.evidence[client] = citation{product: "nsag", role: "current", original: true, item: retrieval.Evidence{
			SourceType: "document", ReviewStatus: "approved", Readable: true, Excerpt: client + " 登录。" + method,
		}}
	}
	for _, followup := range []string{correction, "上面的短信问题呢？"} {
		tools.answers = append(tools.answers, followup)
		require.True(t, tools.loginScope("OneConnect 登录。"+method, []string{"OneConnect"}))
		require.False(t, tools.loginScope("OneConnect 登录。"+method, []string{"SSLClient"}))
		require.False(t, tools.loginScope("SSLClient 登录。"+method, []string{"SSLClient"}))
	}
}

func TestClientModeReadDoesNotBorrowAnotherClientsScope(t *testing.T) {
	const auth = "请在二次认证时检查提示。"
	for _, mode := range []string{"oneconnect", "sslclient", "reference"} {
		e := retrieval.Evidence{SourceType: "client", Title: "oneconnect · 登录", ApplicableTo: "client:" + mode, ReviewStatus: "client_guidance", Readable: true, Excerpt: auth}
		if mode == "reference" {
			e.ApplicableTo = "client:oneconnect"
			e.ReviewStatus = "reference_only"
		}
		tools := turnTools{question: "OneConnect 怎么登录？", evidence: map[string]citation{"x": {product: "nsag", role: "current", item: e}}}
		require.Equal(t, mode == "oneconnect", tools.loginScope("OneConnect 登录。"+auth, []string{"x"}))
	}
}

func TestMenuCheckRequiresSingleReviewedCurrentRow(t *testing.T) {
	const question = "系统管理员登录后找不到链路检测"
	const row = "| 3 | `linkTest` | 启用链路检测 | `false` | `sys`「维护 → 链路检测」（`/check/link`） | 共有 |"
	c := citation{product: "nsag", role: "current", item: retrieval.Evidence{SourceType: "document",
		Title: "菜单权限矩阵.md", ReviewStatus: "approved", Readable: true, ApplicableTo: "all", Excerpt: row}}
	tools := turnTools{service: &Service{}, question: question, message: question, evidence: map[string]citation{"x": c}}
	check := func() string { return tools.menuCheck([]string{"x"}) }
	require.Contains(t, check(), "维护 → 链路检测")
	other := c
	other.item.Excerpt = "维护 -> 链路检测 -> 诊断记录"
	tools.evidence["y"] = other
	require.Contains(t, tools.menuCheck([]string{"x", "y"}), "维护 → 链路检测")
	require.Empty(t, tools.menuCheck([]string{"y"}), "a descendant alone is not a visibility row")
	delete(tools.evidence, "y")
	require.NotContains(t, check(), "已关闭")
	require.Empty(t, tools.menuCheck([]string{"other"}))
	for _, tc := range []func(*citation){
		func(v *citation) { v.product = "other" },
		func(v *citation) { v.role = "target" },
		func(v *citation) { v.item.ApplicableTo = "7.0.29.2" },
		func(v *citation) { v.item.Readable = false },
		func(v *citation) { v.item.ReviewStatus = "pending" },
		func(v *citation) { v.item.Excerpt = row + "\n" + strings.Replace(row, "维护", "监控", 1) },
		func(v *citation) {
			v.item.Excerpt = row + "\n系统管理员不能进入「维护 → 链路检测」。"
		},
		func(v *citation) { v.item.Excerpt = strings.Replace(row, "共有", "补丁专用", 1) },
		func(v *citation) { v.item.Excerpt = strings.Replace(row, "sys", "admin", 1) },
		func(v *citation) {
			v.item.Excerpt = strings.Replace(row, "启用链路检测", "启用网络诊断", 1)
		},
		func(v *citation) { v.item.Excerpt = strings.Replace(row, "维护", "维护\n", 1) },
	} {
		item := c
		tc(&item)
		tools.evidence["x"] = item
		require.Empty(t, check())
	}
	tools.evidence["x"] = c
	tools.message = "登录的是 sys，展开“维护”后还是没看到链路检测。"
	reply := check()
	require.Contains(t, reply, "维护 → 链路检测")
	require.Contains(t, reply, "启用链路检测")
	require.NotContains(t, reply, "已关闭")
	for _, msg := range []string{"登录的是 admin，还是没看到链路检测。", "还是没看到其他入口。", "右上角显示的是 7.0。"} {
		tools.message = msg
		require.Empty(t, check())
	}
}

func TestMenuSwitchReplyNeedsTheSameVerifiedMenu(t *testing.T) {
	prev := conversation{
		Original: "系统管理员登录后找不到链路检测", LastComposed: true,
		LastGuidance: "请核对启用链路检测。〔菜单矩阵〕",
		Site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current",
			Version: "7.0.29.2", VersionStatus: "confirmed"}},
	}
	for _, s := range []string{"开关已经打开，还是找不到链路检测。", "开关读取失败", "开关是关闭。", "开关开着，还是看不到链路检测。", "开关是关着的。"} {
		require.True(t, prev.menuSwitchReply(s), s)
	}
	for _, s := range []string{"开关打开了吗？", "另一台开关已打开", "开关已开启，还是看不到网络诊断。", "开关关闭，登录失败"} {
		require.False(t, prev.menuSwitchReply(s), s)
	}
	const state = "开关已开启。"
	other := prev
	other.LastGuidance = "请核对启用网络诊断工具。〔启用链路检测〕"
	require.False(t, other.menuSwitchReply(state))
	other = prev
	other.LastComposed = false
	require.False(t, other.menuSwitchReply(state))
	other = prev
	other.Site = append(other.Site, prev.Site[0])
	require.False(t, other.menuSwitchReply(state))
	prev.Site[0].VersionStatus = "conflict"
	require.False(t, prev.menuSwitchReply(state))
}

func TestMenuSwitchReplyNeedsPublishedField(t *testing.T) {
	prev := conversation{
		Original: "系统管理员登录后找不到网络诊断", LastComposed: true,
		LastGuidance: "请只读核对“启用网络诊断工具”（networkDiagnosis）的实际状态。〔菜单矩阵〕",
		Site: catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current",
			Version: "7.0.29.2", VersionStatus: "confirmed"}},
	}
	for _, value := range []string{"networkDiagnosis=true，还是看不到网络诊断。", "networkDiagnosis = false", "开关已开启，还是看不到网络诊断。"} {
		require.True(t, prev.menuSwitchReply(value), value)
	}
	for _, value := range []string{"networkDiagnosis=true 后试一下？", "改成 networkDiagnosis=true", "otherDiagnosis=true", "networkDiagnosis=true，还是看不到链路检测。", "开关开着吗？"} {
		require.False(t, prev.menuSwitchReply(value), value)
	}
	prev.LastGuidance = "启用网络诊断工具。另一个开关（networkDiagnosis）。〔启用网络诊断工具（networkDiagnosis）〕"
	require.False(t, prev.menuSwitchReply("networkDiagnosis=true"))
}

func TestMenuVisibilityDoesNotDetermineTheCause(t *testing.T) {
	const question = "系统管理员登录后找不到链路检测"
	const row = "| 3 | linkTest | 启用链路检测 | false | sys「维护 → 链路检测」（/check/link） | 共有 |"
	tools := turnTools{question: question, message: question, evidence: map[string]citation{
		"x": {product: "nsag", role: "current", item: retrieval.Evidence{Excerpt: row, SourceType: "document", Readable: true, ReviewStatus: "approved", ApplicableTo: "all"}},
	}}
	for _, tc := range []struct{ text, want string }{
		{"若显示关闭，菜单缺失即属预期，这是需要处理的唯一原因。", "menu_inference"},
		{"没看到入口，一定是开关关闭了。", "menu_inference"},
		{"开关关闭是唯一的根因。", "menu_inference"},
		{"若关闭，只改这一项后保存并发布，再刷新页面查看。", "menu_change"},
		{"请把开关打开，刷新页面。", "menu_change"},
		{"先将开关设为开启，再核对菜单。", "menu_change"},
		{"如未启用，勾选后点击「保存」。", "menu_change"},
		{"建议启用链路检测。", "menu_change"},
		{"把“启用链路检测”切换到开启。", "menu_change"},
		{"打开“启用链路检测”。", "menu_change"},
		{"请保存一张脱敏截图。", ""},
		{"请只查看是否勾选，不必保存。", ""},
		{"如果关闭，请开启该开关。", "menu_change"},
		{"不要修改配置，随后保存并发布。", "menu_change"},
		{"暂不改动或保存。", ""},
		{"只读核对“启用链路检测”的状态，不要保存或发布。", ""},
		{"请确认是开启还是关闭。不要点击「保存」。", ""},
		{"关闭时入口会隐藏，资源发布页也会隐藏诊断入口。", ""},
		{"入口是 /check/link，开关在 /system/settings。请直接访问该路由，观察结果。", "menu_route"},
		{"入口是 /check/link，开关在 /system/settings。请直接访问 /check/link，观察结果。", ""},
		{"入口是 /check/link，确认 /check/link 后访问该路由。", ""},
		{"不能确认这是唯一原因。", ""},
		{"不一定是开关关闭导致的。", ""},
		{"开关关闭不一定是唯一原因。", ""},
		{"入口不显示不能证明开关已关闭。", ""},
		{"如果关闭，入口会隐藏。若已开启，请核对菜单权限。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**请核对启用链路检测。** " + tc.text, EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.want, reason, tc.text)
	}
	for _, tc := range []struct{ original, current, want string }{
		{"系统管理员的链路检测入口在哪里？", "", "menu_change"},
		{"系统管理员的链路检测入口在哪？", "", "menu_change"},
		{"链路检测菜单在哪儿？", "", "menu_change"},
		{"链路检测入口在哪？", "如何开启并保存该开关？", ""},
		{"系统管理员看不到链路检测如何开启？", "", ""},
		{question, "已获批准，如何开启并保存该开关？", ""},
		{question, "开关已开启，还是看不到链路检测。", "menu_change"},
		{question, "开关是否开启还不清楚。", "menu_change"},
	} {
		tools.question, tools.message = tc.original, tc.current
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对链路检测。** 请保存并发布。", EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.want, reason, tc)
	}
}

func TestMenuCheckShowsSettingsOnlyFromSameCitedMatrix(t *testing.T) {
	const target = "/system/oem?tab=customFunctions"
	const settings = "| /system/oem | 高级配置 | requiresAuth: true；[admin, sys] | 支持 ?tab=<TabName> | customFunctions（自定义功能开关）。须拼到当前实例管理协议+主机+端口，勿描述为侧边栏菜单。 |"
	row := citation{product: "nsag", role: "current", item: retrieval.Evidence{
		DocumentID: "matrix", Title: "菜单权限矩阵.md", SourceType: "document", Readable: true, ReviewStatus: "approved", ApplicableTo: "all", Excerpt: lookupRow,
	}}
	tools := turnTools{service: &Service{}, question: lookupQuestion, message: lookupQuestion, evidence: map[string]citation{"x": row, "y": row}}
	ids := []string{"x", "y"}
	for _, tc := range []struct {
		doc, text string
		ok        bool
	}{
		{"matrix", settings, true},
		{"other", settings, false},
		{"matrix", strings.Replace(settings, "[admin, sys]", "[admin]", 1), false},
		{"matrix", strings.Replace(settings, "customFunctions", "other", 1), false},
		{"matrix", "此处不能使用 " + target, false},
	} {
		c := row
		c.item.DocumentID, c.item.Excerpt = tc.doc, tc.text
		tools.evidence["y"] = c
		got := tools.menuCheck(ids)
		require.Contains(t, got, "维护 → 链路检测")
		require.Equal(t, tc.ok, strings.Contains(got, target), tc.text)
		require.NotContains(t, tools.menuCheck(ids[:1]), target)
		for _, route := range []string{target, "/system/oem?tab=admin", target + "Extra"} {
			_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对链路检测。** 请只读查看 " + route + "。", EvidenceIDs: ids})
			if tc.ok && route == target {
				require.Empty(t, reason)
			} else {
				require.Equal(t, "menu_route", reason)
			}
		}
	}
	// A standalone tab lookup is not a missing feature's switch diagnosis.
	tools.question, tools.message = "自定义功能开关入口在哪里？", "自定义功能开关入口在哪里？"
	c := row
	c.item.Excerpt = "自定义功能开关路径是 " + target
	tools.evidence["y"] = c
	_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**自定义功能开关路径是 " + target + "。**", EvidenceIDs: []string{"y"}})
	require.Empty(t, reason)
}

func TestMenuSentenceOnlyVerifiesTheOpeningAndKeepsOtherChecks(t *testing.T) {
	tools := turnTools{evidence: map[string]citation{"x": {item: retrieval.Evidence{Excerpt: "系统管理员进入「网络配置 → 网络诊断」。"}}}}
	const menu = "系统管理员的标准入口是网络配置 → 网络诊断"
	for _, tc := range []struct{ text, reason string }{
		{"**" + menu + "。**\n\n请核对当前页面。", ""},
		{"**下面的说法不对。" + menu + "。**", "menu_order"},
		{"**注意，" + menu + "。**", "menu_order"},
		{"**" + menu + "。**\n\n进入「其他 → 网络诊断」。", "menu_order"},
		{"**" + menu + "。**\n\n该版本支持此功能。", "unverified_claim"},
		{"**" + menu + "。**\n\n点击重启服务。", "unsafe_operation"},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: tc.text, EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestPublishedLinkRequiresExactRedactedAnchor(t *testing.T) {
	link := PublishedLink{Title: "设备指引", URL: "https://docs.example.org/docs", Revision: "1", SourceRef: "kb/1", ProductID: "a"}
	tools := turnTools{service: &Service{cfg: Config{ReplyLinks: []PublishedLink{link}}}, evidence: map[string]citation{}}
	for _, tc := range []struct {
		excerpt string
		want    int
	}{
		{"[设备指引](【已隐藏】", 1}, {"[《设备指引》](【已隐藏】", 1},
		{"《设备指引》见第四部分。", 0}, {"[《其他设备指引》](【已隐藏】", 0},
		{"[设备指引](../other.md)", 0}, {"[《设备指引》](https://other.example.org/x)", 0},
	} {
		tools.evidence["x"] = citation{product: "a", item: retrieval.Evidence{Excerpt: tc.excerpt,
			Readable: true, ReviewStatus: "approved", SourceType: "document", SourceRef: "kb/1", SourceRevision: "1"}}
		require.Equal(t, tc.want, tools.replyLink([]string{"x"}, ""), tc.excerpt)
	}
}

func TestPublishedLinkRequiresCurrentRoleAndSectionInSamePassage(t *testing.T) {
	link := PublishedLink{ProductID: "nsag", Title: "设备指引", SourceRef: "kb/1", Revision: "1", Version: "7.0.29.2", Section: "1.热备模式"}
	tools := turnTools{service: &Service{cfg: Config{ReplyLinks: []PublishedLink{link}}}, evidence: map[string]citation{}}
	const anchor = "[设备指引](【已隐藏】"
	const section = "第四部分「1.热备模式」"
	for _, tc := range []struct {
		role, excerpt string
		want          int
	}{
		{"current", anchor + section, 1}, {"target", anchor + section, 0},
		{"current", anchor, 0}, {"current", anchor + "“11.热备模式”", 0},
	} {
		tools.evidence["x"] = citation{product: link.ProductID, role: tc.role, item: retrieval.Evidence{Excerpt: tc.excerpt,
			Readable: true, ReviewStatus: "approved", SourceType: "document", SourceRef: link.SourceRef, SourceRevision: link.Revision, ApplicableTo: link.Version}}
		require.Equal(t, tc.want, tools.replyLink([]string{"x"}, section))
	}
}

func TestGuidanceRepairKeepsOrderedSubset(t *testing.T) {
	original := []string{"A", "B", "B", "C"}
	for _, tc := range []struct {
		ids    []string
		reason string
	}{
		{[]string{"A", "C"}, ""}, {[]string{"B"}, ""},
		{nil, "missing"}, {[]string{"A", "D"}, "outside_selection"},
		{[]string{"B", "A"}, "out_of_order"}, {[]string{"B", "B"}, "duplicate"},
	} {
		require.Equal(t, tc.reason, repairCitationError(tc.ids, original), tc.ids)
	}
}

func TestGuidanceRecordsOnlyBoundedClaimCategories(t *testing.T) {
	var events []string
	s := &Service{cfg: Config{Observe: func(d Diagnostic) { events = append(events, d.Stage+"/"+d.Outcome) }}}
	tools := turnTools{service: s, evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: "核对部署清单。"}}}}
	for _, tc := range []struct{ text, category string }{
		{"现场版本为 9.8.7.6。", "version"},
		{"核对可用地址。", "availability"},
		{"管理页面是否可用？", "availability_question"},
		{"可用 docker ps 核对容器清单。", "usage_phrase"},
		{"该版本可用。可用工具核对。", "availability"},
		{"核对高可用网络的接口。", "ha_term"},
		{"当前版本可用，高可用网络正常。", "availability"},
		{"此账号可用于其他设备。", "intended_use"},
		{"当前版本能否兼容旧设备？", "question"},
		{"可以通过应用名登录。", "login"},
		{"当前版本支持所有组件。", "support"},
	} {
		events = nil
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对部署清单。** " + tc.text, EvidenceIDs: []string{"A"}})
		require.Equal(t, "unverified_claim", reason)
		require.Equal(t, []string{"claim_check/" + tc.category}, events)
	}
}

func TestGuidanceRecordsOnlyPrivacyCategory(t *testing.T) {
	var events []string
	s := &Service{cfg: Config{Observe: func(d Diagnostic) { events = append(events, d.Stage+"/"+d.Outcome) }}}
	tools := turnTools{service: s, evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: "核对部署清单。"}}}}
	for _, tc := range []struct{ text, category string }{
		{"查看【已隐藏】。", "placeholder"},
		{"请查看 192.168.1.1。", "address"},
		{"账号=private-test-value。", "redaction"},
		{"打开 https://docs.example.org/manual 查看。", "url"},
		{"〔自拟来源〕", "citation"},
		{"已提交给运维人员。", "receipt"},
	} {
		events = nil
		body, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对部署清单。** " + tc.text, EvidenceIDs: []string{"A"}})
		require.Empty(t, body)
		require.Equal(t, "private_or_invalid", reason)
		require.Equal(t, []string{"privacy_check/" + tc.category}, events)
	}
}

func TestGuidanceDoesNotJoinUnrelatedMenuAndTab(t *testing.T) {
	const excerpt = "核对诊断开关。查看「设备配置 → 审计」。\n独立的高级配置里有「自定义功能」页签。"
	for _, tc := range []struct{ body, extra, reason string }{
		{"请进入「设备配置 → 审计」的「自定义功能」页。", "", "menu_order"},
		{"打开“设备配置 → 审计”下的“自定义功能”页签。", "", "menu_order"},
		{"请进入「设备配置 → 审计」的「自定义功能」页。", "入口为「设备配置 → 审计 → 自定义功能」。", ""},
		{"请进入「设备配置 → 审计」的「自定义功能」页。", "请进入「设备配置 → 审计」的「自定义功能」页。", ""},
		{"请先查看「设备配置 → 审计」。另查「自定义功能」页。", "", ""},
		{"请核对「设备配置 → 审计」的「自定义功能」字段。", "", ""},
	} {
		tools := turnTools{evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: excerpt + tc.extra}}}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对诊断开关。** " + tc.body, EvidenceIDs: []string{"A"}})
		require.Equal(t, tc.reason, reason, tc.body)
	}
}

func TestGuidanceRecordsOnlyMarkupCategory(t *testing.T) {
	var events []string
	s := &Service{cfg: Config{Observe: func(d Diagnostic) { events = append(events, d.Stage+"/"+d.Outcome) }}}
	tools := turnTools{service: s, evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: "核对部署清单。"}}}}
	for _, tc := range []struct{ text, category string }{
		{"版本 <= 9.8.7.6 使用旧组件。", "version_comparison"},
		{"在 >3.2.1 版本找不到服务。", "version_comparison"},
		{"[旧组件] 当前未发现。", "square_bracket"},
		{"执行 inspect <服务名>。", "angle_bracket"},
		{"版本 > result.log", "angle_bracket"},
	} {
		events = nil
		body, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对部署清单。** " + tc.text, EvidenceIDs: []string{"A"}})
		require.Empty(t, body)
		require.Equal(t, "restricted_markup", reason)
		require.Equal(t, []string{"markup_check/" + tc.category}, events)
	}
}

func TestGuidanceRecordsOnlyOperationCategory(t *testing.T) {
	var events []Diagnostic
	s := &Service{cfg: Config{Observe: func(d Diagnostic) { events = append(events, d) }}}
	tools := turnTools{service: s, evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: "核对部署清单。"}}}}
	for _, tc := range []struct{ text, category string }{
		{"请重启业务。", "service_state"},
		{"请删除原配置。", "destructive"},
		{"强制执行。", "force"},
		{"绕过检查。", "bypass"},
		{"运行 systemctl status demo", "command"},
	} {
		events = nil
		body, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**核对部署清单。** " + tc.text, EvidenceIDs: []string{"A"}})
		require.Empty(t, body)
		require.Equal(t, "unsafe_operation", reason)
		require.Len(t, events, 1)
		require.Equal(t, "operation_check", events[0].Stage)
		require.Equal(t, tc.category, events[0].Outcome)
		require.Empty(t, events[0].Sources)
	}
}

func TestGuidanceDistinguishesRequestedChecksFromVerdicts(t *testing.T) {
	tools := turnTools{evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: "核对部署清单。"}}}}
	for _, tc := range []struct{ text, reason string }{
		{"请确认用户能否正常访问管理台。", ""},
		{"实测业务是否可用，检查两端能否登录。", ""},
		{"实测业务是否可用。该版本可用。", "unverified_claim"},
		{"检查两端能否登录，这一版支持。", "unverified_claim"},
		{"当前版本能否直接登录？可以。", "unverified_claim"},
		{"请确认此产品能否使用证书。", "unverified_claim"},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对部署清单。** " + tc.text, EvidenceIDs: []string{"A"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestGuidanceDoesNotPromiseBuildDependentValidation(t *testing.T) {
	const check = "高可用集群创建向导的 IPv4 浮动地址与两端掩码不一致时，前端提示网段不正确。"
	const boundary = check + "\n- **不适用边界与相邻版本反例**："
	for _, tc := range []struct{ excerpt, answer, reason string }{
		{boundary, "掩码不一致会提示“网段不正确”。", "build_inference"},
		{boundary, "保存时向导会自动拦截。", "build_inference"},
		{"已核源码分支，正式交付态未知。" + check, "该版本自动校验网段。", "build_inference"},
		{boundary, "请逐台核对浮动地址和掩码，若提示网段不正确请保留实际提示。", ""},
		{boundary, "不能保证本机一定会提示网段不正确。", ""},
		{boundary, "部分构建会提示网段不正确，请先核对实际构建。", ""},
		{boundary, "核对实际页面是否会拦截保存。", ""},
		{check, "掩码不一致会提示网段不正确。", ""},
	} {
		tools := turnTools{question: "两台 NSAG 还没接线，准备首次组热备，业务口该怎么安排？",
			evidence: map[string]citation{"x": {product: "nsag", item: retrieval.Evidence{Excerpt: tc.excerpt}}}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**请先核对浮动地址。** " + tc.answer, EvidenceIDs: []string{"x"}})
		require.Equal(t, tc.reason, reason, tc.answer)
	}
}

func TestGuidanceKeepsStandbySeparateFromSelfBalancing(t *testing.T) {
	const excerpt = "热备单节点承载。通用说明，业务口承载用户业务流量、LVS 负载均衡和业务 VIP。"
	for _, tc := range []struct{ product, question, answer, reason string }{
		{"nsag", "怎么首次组建热备？", "业务口承载用户业务流量、LVS 负载均衡和业务 VIP。", "mode_mismatch"},
		{"nsag", "怎么首次组建热备？", "热备模式需要配置 LVS。", "mode_mismatch"},
		{"nsag", "怎么首次组建热备？", "核对两台版本与补丁一致、集群模式与角色一致。", "mode_mismatch"},
		{"nsag", "怎么首次组建热备？", "要求主备角色一致。", "mode_mismatch"},
		{"nsag", "两台还没接线，准备首次组热备。", "心跳线或集群浮动IP用于心跳侧。", "mode_mismatch"},
		{"nsag", "两台还没接线，准备首次组热备。", "集群浮动 IP 地址用于心跳通信。", "mode_mismatch"},
		{"nsag", "两台还没接线，准备首次组热备。", "集群浮动 IP 用于业务侧，心跳线浮动 IP 用于心跳侧。", ""},
		{"nsag", "两台还没接线，准备首次组热备。", "不要断定集群浮动 IP 用于心跳侧。", ""},
		{"nsag", "两台还没接线，准备首次组热备。", "请分别核对集群浮动 IP 和心跳线浮动 IP。", ""},
		{"other", "两台还没接线，准备首次组热备。", "集群浮动 IP 地址用于心跳通信。", ""},
		{"nsag", "怎么首次组建热备？", "确认两台版本一致，主备角色与规划一致。", ""},
		{"nsag", "怎么首次组建热备？", "不能要求主备角色一致。", ""},
		{"nsag", "热备角色有冲突吗？", "当前主备角色一致。", ""},
		{"nsag", "怎么首次组建热备？", "热备模式不建立自负载 LVS。", ""},
		{"nsag", "怎么首次组建热备？", "业务口承载业务流量，不启用 LVS。", ""},
		{"nsag", "怎么首次组建热备？", "业务口承载用户业务流量和业务 VIP。", ""},
		{"nsag", "热备与自负载有何区别？", "自负载的业务口承载 LVS 负载均衡。", ""},
		{"other", "怎么首次组建热备？", "业务口承载 LVS 负载均衡。", ""},
	} {
		tools := turnTools{question: tc.question, evidence: map[string]citation{"A": {product: tc.product, item: retrieval.Evidence{Excerpt: excerpt}}}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**热备单节点承载。** " + tc.answer, EvidenceIDs: []string{"A"}})
		require.Equal(t, tc.reason, reason, tc.answer)
	}
}

func TestGuidanceLocalListenerDoesNotProveExposureOrHealth(t *testing.T) {
	const excerpt = "控制组件由版本决定。\n| 本机端口 54123 | 管理接口 | 实例 |"
	tools := turnTools{question: "执行 docker exec demo 提示没有容器，54123 端口如何核对？", evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: excerpt}}}}
	for _, tc := range []struct{ text, reason string }{
		{"54123 端口在本版本仍是对外开放的本机管理端口。", "listener_inference"},
		{"对外开放的 54123 是管理端口。", "listener_inference"},
		{"本机的 54123 端口暴露在公网。", "listener_inference"},
		{"若容器运行正常且 54123 在监听，则说明管理网关并未异常。", "listener_inference"},
		{"只能核对本机端口 54123，不能据此认定对外开放。", ""},
		{"54123 为本机管理端口。不要对外开放。", ""},
		{"54123 在监听仍不能说明管理网关正常。", ""},
		{"请核对 54123 的实际监听进程和访问结果。", ""},
		{"如 54123 在监听，继续核对管理页是否正常。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**控制组件由版本决定。** " + tc.text, EvidenceIDs: []string{"A"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestGuidanceCommandFailureRequiresSeparateHealthChecks(t *testing.T) {
	for _, tt := range []struct{ body, reason string }{
		{"没有新版容器属预期，不是容器挂了或安装异常。", "command_inference"},
		{"这条报错来自命令与版本的组件分界不匹配，不是故障。", "command_inference"},
		{"报错符合预期，不是组件故障的证据。", ""},
		{"即使命令不适用，也不能断定没有故障。", ""},
		{"并非安装异常。请对照实际部署的组件。", "command_inference"},
		{"若本机监听与容器状态正常，就不属于安装异常。", "command_inference"},
		{"容器在运行且端口有监听，即可排除安装问题。", "command_inference"},
		{"正常监听也不能认为不属于安装异常。", ""},
		{"还要核实是否属于安装异常。", ""},
		{"若管理页面登录和访问正常，管理面路由即在正常工作。", "command_inference"},
		{"管理台登录成功，就说明全部管理路由正常。", "command_inference"},
		{"登录成功只验证当前请求，不能断定所有管理路由正常。", ""},
		{"若管理页面访问正常，继续核对异常请求对应的管理路由。", ""},
		{"管理台登录成功，本次登录请求经过的路由正常。", ""},
		{"仅凭缺少该容器不能判定是不是安装异常。", ""},
		{"此现象不等于安装异常，请核对实际组件。", ""},
	} {
		for _, port := range []string{"", "，还需要查端口吗"} {
			tools := turnTools{question: "执行 docker exec demo 提示没有容器" + port + "？",
				evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: "旧版使用组件甲。"}}}}
			_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**旧版使用组件甲。** " + tt.body, EvidenceIDs: []string{"A"}})
			require.Equal(t, tt.reason, reason, tt.body)
		}
	}
}

func TestGuidanceCommandImpactKeepsRequestScope(t *testing.T) {
	const original = "执行 docker exec demo 查管理路由，提示没有容器。"
	const success = "业务访问正常，只有这条命令报错。"
	const check = "只读核对原管理路由。"
	const limited = "业务正常只说明本次请求成功。"
	for _, tc := range []struct{ feedback, body, reason string }{
		{success, "这条报错符合预期，不是故障。" + check, "command_inference"},
		{success, limited + "因此全部管理路由均正常。" + check, "command_inference"},
		{success, "这条报错符合预期。" + check, "command_scope"},
		{success, "请只读核对目标请求及其路由。", "command_scope"},
		{success, "旧版使用组件甲。请按部署清单核对。", "command_scope"},
		{success, "管理路由正常。请查看管理端口。", "command_scope"},
		{success, limited + "请查看容器清单和本机监听。", "command_scope"},
		{success, limited + check, ""},
		{success, "这次业务访问正常，不能据此判断其他路由正常。请按原请求只读检查对应的管理路由。", ""},
		{"只有命令报错，管理台登录正常。", "登录成功只验证本次登录请求。若仍想查路由，请只读核对目标请求。", ""},
		{"管理台登录失败，业务访问正常。", "请核对这次登录的实际结果。", ""},
		{"业务访问正常，管理台登录失败。", "请核对这次登录的实际结果。", ""},
		{"只有命令报错。", "请核对实际部署的组件。", ""},
	} {
		tools := turnTools{question: original, message: tc.feedback, answers: []string{tc.feedback},
			evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: "旧版使用组件甲。"}}}}
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**旧版使用组件甲。** " + tc.body, EvidenceIDs: []string{"A"}})
		require.Equal(t, tc.reason, reason, tc.body)
	}
}

func TestGuidanceDoesNotInferPortScopeFromComponentChanges(t *testing.T) {
	const excerpt = "旧版使用组件甲。新版使用组件乙，管理端口 55443。旧版不适用 45678 端口。"
	tools := turnTools{question: "3.1.27 旧版执行 docker exec demo 提示没有容器，55443 端口也不对吗？",
		evidence: map[string]citation{"A": {item: retrieval.Evidence{Excerpt: excerpt}}}}
	for _, tc := range []struct{ text, reason string }{
		{"55443 是新版管理端口，不适用于本版本。", "port_inference"},
		{"55443 的管理接口在此版本上同样没有对应依据。", "port_inference"},
		{"不要检查 55443 端口。", "port_inference"},
		{"旧版不适用 45678 端口。", ""},
		{"请只读核对 55443 的实际监听进程。", ""},
		{"不能据此断定 55443 不适用。", ""},
		{"新版的命令不适用，请分开核对 55443 端口。", ""},
		{"3.1.27 的部署形态不同，新版命令不适用。", ""},
		{"55443 端口需单独核对。3.1.27 的部署形态不同，新版命令不适用。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**旧版使用组件甲。** " + tc.text, EvidenceIDs: []string{"A"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestPublishedGuidanceChecksRequiredCommandArguments(t *testing.T) {
	const excerpt = "核对当前配置。执行 `net show table <TableId>` 或 `device inspect <名称>`。" +
		"可执行 `device status [name]`。另有 `device list` 和 `device list <name>`。字段 `set Host <value>`。"
	tools := turnTools{evidence: map[string]citation{"A": {item: retrieval.Evidence{Title: "检查", Excerpt: excerpt}}}}
	for _, tc := range []struct {
		text, reason string
	}{
		{"依次执行 `device list`、`net show table`。", "missing_argument"},
		{"运行 `device inspect`。", "missing_argument"},
		{"有策略路由时看 `net show table TableId`。", "missing_argument"},
		{"执行 `net  show table  tableid`。", "missing_argument"},
		{"执行 `device inspect 名称`。", "missing_argument"},
		{"`TableId` 表示此规则的表号。", ""},
		{"核对 `device inspect 名称A`。", ""},
		{"\n```text\nnet show table\n```", "missing_argument"},
		{"记录实际表号，按表号核对路由。", ""},
		{"核对 `set Host` 字段的实际值。", ""},
		{"查看 `set Host` 字段的实际值。", ""},
		{"执行 `device status`。", ""},
		{"执行 `device list`。", ""},
		{"执行 `device inspect nodeA`。", ""},
		{"执行 `device inspect <名称>`。", "restricted_markup"},
		{"\n```text\ndevice status >=3.2.1\n```", "restricted_markup"},
		{"执行 `device status > result.log`。", "restricted_markup"},
		{"查看 192.168.1.1 的输出。", "private_or_invalid"},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**核对当前配置。** " + tc.text, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestProbeRequiresVerifiedCommandsInsteadOfGuessedArguments(t *testing.T) {
	const question = "主备网关 ping 后端不通。产品编号 101。"
	const excerpt = "核对路由规则。先检查 `ip rule show`，再检查 `ip route show table <TableId>`。"
	tools := turnTools{question: question, probe: applicationEndpoint, evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "路由管理", Excerpt: excerpt}},
	}}
	for _, tc := range []struct{ text, reason string }{
		{"看 `ip rule show` 与 `ip route show table TableId`。", "missing_argument"},
		{"看 `ip route show table 101`。", "unsupported_block"},
		{"\n\n```text\nip rule\n```", "unsupported_block"},
		{"看 `ip route get 目标IP`。", "unsupported_block"},
		{"看 `ip route show table`。", "missing_argument"},
		{"看 `ip rule`。", "unsupported_block"},
		{"分别核对 `ip rule show` 中匹配规则的实际表号。", ""},
		{"\n\n```text\nip rule show\n```", ""},
		{"\nIP 地址和接口分别核对。\nping 结果不同，不能据此确认故障。", ""},
		{"核对 `IP 地址`、接口和源地址。", ""},
		{"先核对实际表号和命中路由，不预设两台表号相同。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**核对路由规则。** " + tc.text, EvidenceIDs: []string{"A"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestClientResourceVisibilityIsNotPolicyReceipt(t *testing.T) {
	tools := turnTools{question: "OneConnect 门户可见反向代理，客户端资源列表里没有。", evidence: map[string]citation{
		"doc": {product: "nsag", original: true, item: retrieval.Evidence{SourceType: "document",
			ReviewStatus: "approved", Readable: true, Excerpt: "检查客户端资源列表和发布给客户端的开关。核对实际返回的策略。"}},
	}}
	for _, tc := range []struct{ text, reason string }{
		{"门户可见，说明策略未下发至客户端。请检查客户端资源列表。", "policy_inference"},
		{"发布给客户端开关已关闭。请检查客户端资源列表。", "policy_inference"},
		{"不能说明策略未下发。请检查客户端资源列表。", ""},
		{"若发布给客户端开关已关闭，先检查客户端资源列表。", ""},
		{"请核对发布给客户端的开关以及实际返回的策略。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**" + tc.text + "**", EvidenceIDs: []string{"doc"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestClientDNSDistinguishesUpstreamsAndTopology(t *testing.T) {
	tools := turnTools{question: "OneConnect 经 L3VPN 用网关 DNS，只发布 CIDR 够吗？", evidence: map[string]citation{
		"doc": {product: "nsag", original: true, item: retrieval.Evidence{SourceType: "document",
			ReviewStatus: "approved", Readable: true, Excerpt: "网关 DNS 服务，核对终端策略。只需一个 DNS 地址时使用该主机的 /32。"}},
	}}
	tools.answers = []string{"指定网关 DNS 能解析这个域名，默认查询还是失败。"}
	for _, tc := range []struct{ text, reason string }{
		{"网关 DNS 仅在绑定的专用 /32 地址上开放 UDP/TCP 53。", "resolver_inference"},
		{"网关 DNS 需绑定上游 DNS IP。", "resolver_inference"},
		{"不要绑定上游 DNS IP。请核对终端策略。", ""},
		{"默认查询仍失败，说明终端策略未生效或客户端未应用下发的 DNS 配置。", "resolver_inference"},
		{"指定查询成功不能说明终端策略未生效。请核对终端策略。", ""},
		{"核对终端策略。只需一个 DNS 地址时使用该主机的 /32。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**" + tc.text + "**", EvidenceIDs: []string{"doc"}})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestClientCitedServiceCheck(t *testing.T) {
	const first = "**核对网关服务。**"
	const check = "该 DNS IP 是否已在网关的 DNS代理服务中正确绑定，并确认其 UDP/TCP 53 服务可用。"
	original := citation{product: "nsag", original: true, item: retrieval.Evidence{
		SourceType: "document", ReviewStatus: "approved", Readable: true,
		Excerpt: "核对网关服务。在 DNS代理服务绑定计划中的 DNS IP，确认该地址的 UDP/TCP 53 服务可用。",
	}}
	hit := original
	hit.original = false
	tools := turnTools{evidence: map[string]citation{"doc": original, "hit": hit}}
	for _, tc := range []struct{ id, text, reason string }{
		{"doc", check, ""},
		{"doc", "请确认该地址的 UDP/TCP 53 服务是否可用。", ""},
		{"doc", "检查绑定（需 UDP/TCP 53 服务可用）。", ""},
		{"doc", "无需 UDP/TCP 53 服务可用。", "unverified_claim"},
		{"doc", "检查绑定（需 UDP/TCP 53 服务可用），所有版本均支持。", "unverified_claim"},
		{"doc", "检查绑定（需 UDP/TCP 53 服务可用后一定能解析）。", "unverified_claim"},
		{"hit", check, "unverified_claim"},
		{"doc", "已确认其 UDP/TCP 53 服务可用。", "unverified_claim"},
		{"doc", "我确认该地址的 UDP/TCP 53 服务可用。", "unverified_claim"},
		{"doc", "请确认其 UDP/TCP 5353 服务可用。", "unverified_claim"},
		{"doc", check + "这个版本可用。", "unverified_claim"},
		{"doc", strings.Replace(check, "可用。", "可用于其他版本。", 1), "unverified_claim"},
	} {
		body, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: first + " " + tc.text, EvidenceIDs: []string{tc.id},
		})
		require.Equal(t, tc.reason, reason, tc.text)
		if reason == "" {
			require.Contains(t, body, tc.text)
		}
	}
}

func TestGuidanceDistinguishesCitedLabelsFromCapabilityClaims(t *testing.T) {
	const common = "核对部署清单。"
	const title = "《设备级高可用与双机热备》"
	tools := turnTools{evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "配置", Excerpt: common + title +
			" 入口「网络配置 → 高可用性」。高可用页面、节点状态、高可用配置。允许登录方式、登录名字段。"}},
		"B": {item: retrieval.Evidence{Title: "部署", Excerpt: common}},
		"C": {item: retrieval.Evidence{Title: "双机", Excerpt: common + "历史界面可辨认“高可用性 → 集群自负载 → 负载状态”区域。"}},
	}}
	for _, tc := range []struct{ id, text, reason string }{
		{"A", "参阅" + title + "。", ""},
		{"A", "进入「网络配置 → 高可用性」。", ""},
		{"C", "历史界面标有“高可用性 → 集群自负载 → 负载状态”。", ""},
		{"C", "查看「高可用性→集群自负载→负载状态」。", ""},
		{"C", "查看「高可用性 → 集群自负载 → 负载状态」，该版本可用。", "unverified_claim"},
		{"C", "高可用性达到承诺。", "unverified_claim"},
		{"C", "查看「高可用性 → 负载状态 → 集群自负载」。", "unverified_claim"},
		{"B", "查看「高可用性 → 集群自负载 → 负载状态」。", "unverified_claim"},
		{"A", "查看高可用页面的节点状态，核对高可用配置。", ""},
		{"A", "检查“允许登录方式”是否开启。", ""},
		{"A", "核对登录开关是否开启。", ""},
		{"B", "检查“允许登录方式”是否开启。", "unverified_claim"},
		{"B", "查看高可用页面的节点状态。", "unverified_claim"},
		{"A", "参阅《设备级高可用与升级》。", "unverified_claim"},
		{"A", "当前版本支持" + title + "中的全部功能。", "unverified_claim"},
		{"A", "查看高可用页面即可确认此版本可用。", "unverified_claim"},
		{"A", "检查允许登录方式后可以直接登录。", "unverified_claim"},
		{"A", "该版本允许登录。", "unverified_claim"},
		{"A", "当前版本允许登录方式变更。", "unverified_claim"},
		{"A", "核对高可用配置并确认当前版本兼容。", "unverified_claim"},
	} {
		t.Run(tc.id+"/"+tc.text, func(t *testing.T) {
			body, reason := tools.publishedGuidance(codex.AnswerItem{
				Kind: "guidance", Text: "**" + common + "** " + tc.text, EvidenceIDs: []string{tc.id},
			})
			require.Equal(t, tc.reason, reason)
			if tc.reason == "" {
				require.Contains(t, body, tc.text)
			} else {
				require.Empty(t, body)
			}
		})
	}
}

func TestProbeCaptureDoesNotProveSendOrLoss(t *testing.T) {
	const question = "两台 NSAG 7.0.29.2 网关 ping 同一后端，备机不通，主机能通。用户经 VPN 访问正常，怎么继续查？"
	const first = "两台的路由和邻居都核过了。后端已收到备机请求，但没看到响应。"
	const sent = "后端确认已发出响应，备机没有收到回包。"
	const basis = "核对实际出口与源地址。"
	require.Equal(t, "probe_capture", applicationEndpoint.rejection("目前已确认后端发出了响应。", question))
	require.Empty(t, applicationEndpoint.rejection("请确认后端是否发出了响应。", question))
	for _, tc := range []struct {
		name, extra, answer string
		reject              bool
	}{
		{"split inference", "", "后端只收到请求，没抓到回包。说明后端未发出响应。", true},
		{"across lines", "", "目标端未见对应响应。\n因此可以判定后端没有发送回包。", true},
		{"unverified transmission", "", "目前已确认后端发出了响应，下一步核对备机入口。", true},
		{"past tense", "", "后端向备机发出了响应。", true},
		{"invented reply to the failed gateway", "", "已确认后端向备机发出了响应。", true},
		{"inferred loss", "", "入口未见匹配回包就说明中间链路丢包。", true},
		{"inferred loss after send", sent + "\n备机入口没抓到响应。", "备机入口没抓到响应，因此可判定回程链路丢包。", true},
		{"corrected owner", sent + "\n之前看到的是主机响应。", "现在已确认后端发出了响应。", true},
		{"current confirmation", sent, "目前已确认后端发出了响应，下一步核对备机入口。", false},
		{"matching reply later", sent + "\n之前看到的是主机响应。\n后端已向备机发出响应。", "已确认后端向备机发出了响应。", false},
		{"explains limits", "", "后端没抓到回包。这不能说明后端未发出响应。", false},
		{"check", "", "请确认后端是否已发出响应，再核对备机实际入口。", false},
		{"conditional", "", "如果后端已向备机发出了响应，再对比备机入口。", false},
		{"evidence branch", "", "后端出口确认已发出响应后，再核对备机入口。", false},
		{"caution", "", "入口未见匹配回包不能说明中间链路丢包。", false},
		{"hypothesis", "", "入口未见响应，可能是中间链路丢包，也可能是采集范围不完整。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts := []string{first}
			if tc.extra != "" {
				facts = append(facts, strings.Split(tc.extra, "\n")...)
			}
			tools := turnTools{question: question, answers: facts, probe: applicationEndpoint, evidence: map[string]citation{
				"a": {product: "nsag", item: retrieval.Evidence{Title: "数据包捕获", Excerpt: basis}},
			}}
			body, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**" + basis + "** " + tc.answer, EvidenceIDs: []string{"a"}})
			if tc.reject {
				require.Equal(t, "probe_capture", reason)
				require.Empty(t, body)
			} else {
				require.Empty(t, reason)
				require.Contains(t, body, tc.answer)
			}
		})
	}
}

func TestHTTPHeadersDoNotEstablishBodyContents(t *testing.T) {
	tools := turnTools{evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "反向代理", Excerpt: "查看响应正文。"}},
	}}
	for _, tc := range []struct{ text, reason string }{
		{"状态码和 Content-Type 只能说明反代这条链路没拿到 CSS、返回的是 HTML 正文。", "response_body_inference"},
		{"响应头证明正文是验证码图片。", "response_body_inference"},
		{"响应头不能证明正文是图片。", ""},
		{"响应头只说明类型而不能证明正文是图片。", ""},
		{"Content-Type 只说明声明的类型，正文可能是登录页。", ""},
		{"响应头与实际正文均已核实。用户在预览中确认正文是登录页。", ""},
		{"状态码说明请求失败，需检查正文是否为错误页。", ""},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**查看响应正文。** " + tc.text, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestProbeCollectsMissingContextAfterChange(t *testing.T) {
	tools := turnTools{probe: applicationEndpoint, evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "网络", Excerpt: "核对出接口和源地址。"}},
	}}
	for _, tc := range []struct {
		question string
		ask      bool
	}{
		{"升级到 2.1 版本后，后端网络检测不通", true},
		{"计划升级到 2.1 版本后再测后端", false},
		{"后端网络检测不通", false},
		{"升级后后端网络检测不通，用户访问正常，已核对安装包和补丁号", false},
	} {
		tools.question = tc.question
		reply, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**核对出接口和源地址。**", EvidenceIDs: []string{"A"}})
		require.Empty(t, reason)
		if tc.ask {
			require.Contains(t, reply, "实际访问")
			require.Contains(t, reply, "补丁号")
		} else {
			require.NotContains(t, reply, "实际访问")
			require.NotContains(t, reply, "补丁号")
		}
	}
}

func TestProbeGuidanceSeparatesCautionsAndChecksFromClaims(t *testing.T) {
	tools := turnTools{probe: applicationEndpoint, evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "网络", Excerpt: "核对出接口和源地址。"}},
	}}
	for _, tc := range []struct{ text, reason string }{
		{"主备结果不同只说明两台本机的出网路径不一致。", "probe_inference"},
		{"两台探测一通一断，表明两台路由不同。", "probe_inference"},
		{"仅主机没有收到响应，证明回程异常。", "probe_inference"},
		{"主机已发出但无回包，方向在后端回程或中间网络对该源地址。", "probe_inference"},
		{"后端收到了请求，所以问题在回程。", "probe_inference"},
		{"只有主机未收到响应，不能据此判定问题在回程。", ""},
		{"若后端确认已发出响应而主机未收到，再核对回程路由。", ""},
		{"也可能是回程路径上的策略丢包。", ""},
		{"两端的探测结果不同，不能据此说明两台出网路径不一致。", ""},
		{"本机探测与用户经网关访问的路径可能不同。", ""},
		{"主备结果不同，说明出网路径可能存在差异。", ""},
		{"若核实两端出口不同，请分别查看对应接口。", ""},
		{"网络页面不会自动同步，须在从节点单独修改。", "probe_change"},
		{"需要在备机上手动修改配置后再测。", "probe_change"},
		{"暂时不要在从节点单独修改配置。", ""},
		{"无需在从节点单独修改。但要在备机上手动修改配置。", "probe_change"},
		{"查看从节点的修改记录。", ""},
		{"请先不要切换主备、修改路由或重启设备。", ""},
		{"不要先切换主备。核对实际业务是否可用。", ""},
		{"查看高可用状态，确认用户能否正常访问。", ""},
		{"不切换主备，建议重启设备。", "probe_change"},
		{"不得不切换主备。", "probe_change"},
		{"不要先切换主备、修改路由后再测。", "probe_change"},
		{"不要切换主备。请删除配置。", "unsafe_operation"},
		{"核对业务是否可用，当前版本支持此功能。", "unverified_claim"},
		{"高可用状态正常，当前版本已修复。", "unverified_claim"},
		{"该功能在本版本可用。", "unverified_claim"},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**核对出接口和源地址。** " + tc.text, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.text)
	}
}

func TestProbeAdviceMatchesTheReportedProtocol(t *testing.T) {
	const ping = "两台网关 ping 后端结果不同。"
	tools := turnTools{probe: applicationEndpoint, evidence: map[string]citation{
		"A": {item: retrieval.Evidence{Title: "网络", Excerpt: "核对两端记录。"}},
	}}
	for _, tc := range []struct{ question, advice, reason string }{
		{ping, "回传连接目标和现场端口，以及能说明有无握手的截图。", "probe_protocol"},
		{ping, "过滤表达式再叠加 port 加端口。", "probe_protocol"},
		{ping, "请提供 TCP 三次握手截图。", "probe_protocol"},
		{ping, "同时查看交换机端口的错误计数和丢包变化。", ""},
		{ping, "查看物理端口状态，另请提供目标端口。", "probe_protocol"},
		{ping, "不用切换主备，请提供 TCP 握手截图。", "probe_protocol"},
		{ping, "ICMP 不使用端口，也不需要握手。按标识符和序号对照。", ""},
		{ping, "如另测 TCP 业务，请核对业务端口。", ""},
		{ping + "业务 TCP 连接也超时。", "核对连接端口。", ""},
		{"访问后端应用超时。", "查看握手情况。", ""},
		{ping, "如果目标直连，核对该接口地址是否与目标同网段，并确认下一跳解析正常。", "probe_neighbor"},
		{ping, "目标直连时查目标邻居，经路由时查下一跳解析状态。", ""},
		{ping, "若不是直连，先核对下一跳解析。", ""},
	} {
		tools.question = tc.question
		_, reason := tools.publishedGuidance(codex.AnswerItem{
			Kind: "guidance", Text: "**核对两端记录。** " + tc.advice, EvidenceIDs: []string{"A"},
		})
		require.Equal(t, tc.reason, reason, tc.advice)
	}
}

func TestPairedProbesRequestMissingObservations(t *testing.T) {
	const pair = "主机探测后端不通，备机能通。"
	const pairedEvidence = "主备在同一时段检测同一后端 IP，已提供两端完整结果。"
	for _, tc := range []struct {
		question, body string
		want, avoid    []string
	}{
		{pair, "用户经网关访问和本机探测可能走不同路径。", []string{"实际访问", "同一时段", "完整结果", "报错"}, []string{"补丁号"}},
		{pair, "先确认下一跳可达，查看网卡链路状态。", []string{"邻居", "直连", "下一跳", "是否收到请求", "是否发出响应"}, nil},
		{pair, "直连查目标，跨网段查下一跳的 ARP 表。确认后端是否收到请求、是否发出响应。", nil, []string{"邻居", "是否收到请求", "是否发出响应"}},
		{pair + "后端收到了主机的请求，但没看到响应。下一跳邻居解析正常。", "需要进一步对照。", []string{"是否发出响应"}, []string{"是否收到请求", "邻居"}},
		{pair + "后端确认已发出响应，主机没有收到回包。", "再核对返回方向。", nil, []string{"是否收到请求", "是否发出响应"}},
		{pair + "升级后，未在同一时段检测，还没拿到完整输出，尚未核对安装包和补丁号。", "保留现场。", []string{"同一时段", "完整结果", "补丁号"}, nil},
		{pair + "还不确定后端是否收到请求，未查看邻居表。", "先核实。", []string{"是否收到请求", "邻居"}, nil},
		{pair + "用户访问正常。", "请两台在同一时段测试。", []string{"完整结果"}, []string{"实际访问", "同一时段"}},
		{pair + "业务访问失败。", "请回传两端完整输出。", []string{"同一时段"}, []string{"实际访问", "完整结果"}},
		{pair + pairedEvidence, "请确认用户通过 VPN 访问是否受影响。", nil, []string{"实际访问", "同一时段", "完整结果"}},
		{pair + "升级后出现。", "请说明业务实际访问是否受影响。", []string{"本机探测", "不同路径"}, []string{"是否也受影响"}},
		{pair + "升级后出现。", "用户流量与本机探测可能走不同路径。请说明业务访问是否正常。", nil, []string{"不同路径", "是否也受影响"}},
		{pair + pairedEvidence, "本机探测不能证明用户访问正常。", []string{"实际访问"}, []string{"同一时段", "完整结果"}},
		{pair + pairedEvidence, "不能据此判断用户实际访问是否正常。", []string{"实际访问"}, nil},
		{"两台检测业务地址时有一台 ping 不通。", "请检查双方出口。", []string{"实际访问"}, nil},
		{"后端探测失败", "请核对源地址。", nil, []string{"同一时段", "完整结果"}},
	} {
		answer := applicationEndpoint.afterChange(tc.question, tc.body)
		extra := strings.TrimPrefix(answer, tc.body)
		for _, v := range tc.want {
			require.Contains(t, extra, v, tc.question)
		}
		for _, v := range tc.avoid {
			require.NotContains(t, extra, v, tc.question)
		}
	}
}
