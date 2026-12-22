package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestManagementAccessComparisonIntakeRequiresBothSelectedOriginals(t *testing.T) {
	const original = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const follow = "接着问 NSAG 管理页面反代。假如是外地实施人员临时维护本机管理台，用 UKey 登录，还没发布资源。应该优先用什么接入方式？与给内网访问另一台管理台有何区别？"
	route := citation{original: true, product: "nsag", role: "current", object: "nsag-1", sourceHash: "route", item: retrieval.Evidence{
		DocumentID: "guide", Title: "管理台接入", Readable: true, ReviewStatus: "approved", SourceType: "document", ApplicableTo: "all",
		Excerpt: "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代，见管理页面作为 L3VPN 资源。"}}
	auth := route
	auth.item.DocumentID, auth.item.Title, auth.sourceHash = "tls", "代理认证", "auth"
	auth.item.Excerpt = "后端 HTTPS 管理端口要求浏览器提交硬件 UKey 证书，而 HTTP 反向代理不能取得 UKey 私钥时，可用普通 TCP 反向代理透传整段 TLS，让浏览器与后端直接完成证书握手。"
	other := route
	other.item.Title, other.item.Excerpt, other.sourceHash = "其他资料", "管理台其他说明。", "other"
	var events []Diagnostic
	tools := turnTools{service: &Service{cfg: Config{Observe: func(d Diagnostic) { events = append(events, d) }}},
		question: original, message: follow, answers: []string{follow},
		site:     catalog.Observations{{ProductID: "nsag", ObjectRef: "nsag-1", Role: "current", Source: "first"}},
		evidence: map[string]citation{"route": route, "auth": auth, "other": other}}
	p := modelInput{Previous: &previousCase{Original: original}, LastReply: "管理员用 UKey 还是用口令？"}
	ids := []string{"route", "auth", "other"}
	body := tools.accessIntake(p, ids)
	for _, part := range []string{"本机管理台", "L3VPN", "用原 UKey 实测管理员登录", "收回临时权限", "内网访问另一台", "不能假定 HTTPS 反代", "登录页出现前"} {
		require.Contains(t, body, part)
	}
	require.NotContains(t, body, "其他资料")
	require.NotContains(t, body, "版本号", "ask only for UKey timing when comparing access methods")
	require.Len(t, events, 1)
	require.Equal(t, "access_intake", events[0].Stage)
	require.Equal(t, []string{"route", "auth"}, events[0].Sources)
	for _, selected := range [][]string{nil, {"route"}, {"auth"}, {"other", "route"}} {
		require.Empty(t, tools.accessIntake(p, selected))
	}
	for _, change := range []func(*citation){
		func(c *citation) { c.original = false },
		func(c *citation) { c.item.ReviewStatus = "draft" },
		func(c *citation) { c.object = "nsag-2" },
		func(c *citation) { c.item.Excerpt = "要求浏览器提交硬件 UKey 证书。" },
	} {
		c := auth
		change(&c)
		tools.evidence["auth"] = c
		require.Empty(t, tools.accessIntake(p, ids))
	}
	tools.evidence["auth"] = auth
	t.Run("retain the two opened originals while ranking other passages", func(t *testing.T) {
		tools.accessPair = [2]string{"route", "auth"}
		defer func() { tools.accessPair = [2]string{} }()
		for _, id := range []string{"a", "b", "c", "d", "e", "f", "g"} {
			noise := other
			noise.item.Title = id
			noise.item.Excerpt = original + follow
			tools.evidence[id] = noise
			defer delete(tools.evidence, id)
		}
		for _, originals := range []bool{false, true} {
			ids := tools.rankRecoveryCitations(originals)
			require.Len(t, ids, maxRepairPassages)
			require.Equal(t, []string{"route", "auth"}, ids[:2])
		}
		changed := auth
		changed.original = false
		tools.evidence["auth"] = changed
		require.NotContains(t, tools.rankRecoveryCitations(true), "auth")
		changed.object = "nsag-2"
		tools.evidence["auth"] = changed
		require.Empty(t, tools.recoveryCitations())
		tools.evidence["auth"] = auth
	})
	for _, extra := range []string{"如何开通？", "开通后如何验收？", "请给出具体配置步骤。"} {
		tools.message = follow + extra
		tools.answers = []string{tools.message}
		item, ok := tools.accessDirection(ids, p.LastReply)
		require.True(t, ok, extra)
		require.Contains(t, item.Text, accessVersionAsk, extra)
	}
	tools.message = "登录页才用 UKey。"
	tools.answers = []string{follow, tools.message}
	item, ok := tools.accessDirection(ids, body)
	require.True(t, ok)
	require.Contains(t, item.Text, accessVersionAsk)
	require.NotContains(t, item.Text, keyStageAsk)
	tools.message, tools.answers = follow, []string{follow}
	tools.site[0].Version = "7.0.29.2"
	require.Empty(t, tools.accessIntake(p, ids))
}

func TestManagementAccessBoundaries(t *testing.T) {
	tools := turnTools{evidence: map[string]citation{"a": {product: "nsag", item: retrieval.Evidence{Excerpt: "远程运维优先受控管理通道，限定来源的内网可评估反代。"}}}}
	for _, tc := range []struct{ question, text, want string }{
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "可以发布，但先确定用途。", "management_access"},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "可以把管理页面经反向代理入口发布，但只适用于受控场景。", "management_access"},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "只有访问来源被限定在内网、采用国密访问时，才再评估反向代理。", "management_access"},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "上线前请核对基线，并下线测试资源与临时代理路径。", "management_access"},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "不要下线现有资源。", ""},
		{"NSAG 管理端页面反代切换后能否下线原有资源？", "在核对依赖后再下线原有资源。", ""},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "可以作为反向代理入口发布，但先按用途和访问范围分流。", "management_access"},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "可以把管理端页面作为反向代理资源发布，但必须先确认用途。", "management_access"},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "先核对用途，再评估是否能将管理台作为反向代理资源发布。", ""},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "只有面向限定来源的内网国密访问时，才评估反向代理。", "management_access"},
		{"NSAG 管理端页面能否作为反向代理资源发布出去？", "可以先确认访问来源，再评估方案。", ""},
		{"管理页反代怎么做？", "可以直接发布管理页面。", "management_access"},
		{"假如是外地实施人员临时维护本机管理台，用 UKey 登录。", "让上门人员直接访问这台设备的管理入口即可。", "management_access"},
		{"外地临时维护本机管理台，用 UKey 登录。", "远程维护优先评估受控管理通道，无需上门人员到场。", ""},
		{"外地临时维护本机管理台，有上门人员配合。", "请上门人员核对设备状态。", ""},
		{"能反代管理台吗？", "管理页面可以作为反向代理资源发布。", "management_access"},
		{"远程访问本机管理台，用 UKey 登录。", "使用 UKey 只能改用 TCP 反向代理。", "management_access"},
		{"外地临时维护本机管理台，用 UKey 登录。", "可以直接发布管理页面。", "management_access"},
		{"外地实施人员临时维护本机管理台，用 UKey 登录。", "用 UKey 说明已启用双向 TLS。", "management_access"},
		{"外地临时维护本机管理台，用 UKey 登录。", "请导出 UKey 私钥。", "management_access"},
		{"外地临时维护本机管理台，用 UKey 登录。", "请关闭证书认证。", "management_access"},
		{"外地临时维护本机管理台，用 UKey 登录。", "请勿导出 UKey 私钥，不要关闭证书认证。", ""},
		{"内网访问另一台管理台，用 UKey 登录。", "可以发布管理台。", "management_access"},
		{"管理台反代，如何选方案？", "请直接将管理面发布到公网。", "management_access"},
		{"管理台反代，如何选方案？", "先确认用途，不要直接将管理面发布到公网。管理员用 UKey 还是用口令？", ""},
		{"管理台反代，如何选方案？", "在限定来源的内网可以评估反代。握手时选证书再评估 TCP 透传。", ""},
		{"管理台反代，如何选方案？", "并非只能用 TCP 透传。先确认认证阶段。", ""},
		{"管理台反代，如何选方案？", "远程运维请优先评估受控管理通道，并按手册的 L3VPN 方式发布。", "management_access"},
		{"管理台反代，如何选方案？", "先评估 L3VPN 方式发布的条件，暂不发布。", ""},
		{"管理台反代，如何选方案？", "不要按 L3VPN 方式发布。", ""},
		{"管理台反代，如何选方案？", "管理员用口令还是 UKey？", "private_or_invalid"},
		{"管理台反代，如何选方案？", "口令=sample-value", "private_or_invalid"},
		{"管理台上发布资源时保存失败", "可以发布，但先确定用途。", ""},
		{"内网访问业务系统失败，如何打开管理台查看日志？", "可以发布，但先确定用途。", ""},
	} {
		tools.question = tc.question
		_, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**" + tc.text + "** 远程运维优先受控管理通道。", EvidenceIDs: []string{"a"}})
		require.Equal(t, tc.want, reason, tc.question+tc.text)
	}
}

func TestManagementRepairUsesOnlyTheAttachedAccessInstructions(t *testing.T) {
	const management = "NSAG 管理页面反代如何选择接入方式？"
	const proxy = "HTTP 反向代理访问 HTTPS，直连要求选择 UKey 证书。"
	route := manualSection{ID: "ev_1", Text: "远程运维优先受控管理通道，见管理页面作为 L3VPN 资源。"}
	handshake := manualSection{ID: "ev_2", Text: "后端要求浏览器提交硬件 UKey 证书，普通 TCP 反向代理透传整段 TLS。"}
	retest := manualSection{ID: "ev_4", Text: "证书应与访问名称匹配。用原 UKey 复验，失败恢复。"}
	require.Empty(t, accessRepairHint(management, []manualSection{{Title: route.Text}}))
	require.NotContains(t, accessRepairHint(management, []manualSection{route}), "60443")
	port := manualSection{ID: "ev_5", Text: "限定来源的内网国密访问，新增国密反向代理入口代理到原 HTTPS 60443。"}
	for _, parts := range [][]manualSection{{port, route}, {route, port}} {
		require.NotContains(t, accessRepairHint(management, parts), "60443")
		hint := accessRepairHint(management+"内网国密访问的示例端口是什么？", parts)
		require.Contains(t, hint, "ev_5")
		require.Contains(t, hint, "60443")
	}
	require.NotContains(t, accessRepairHint(management, []manualSection{route, {ID: "ev_5", Text: "禁止公网开放 60443。"}}), "60443")
	require.Contains(t, accessRepairHint(management, []manualSection{route}), "L3VPN")
	require.Empty(t, accessRepairHint("UKey 安装报错", []manualSection{route, handshake, retest}))
	hint := accessRepairHint(proxy, []manualSection{route, handshake, {ID: "ev_3", Title: retest.Text}, retest})
	require.Contains(t, hint, "ev_2")
	require.Contains(t, hint, "ev_4")
	require.NotContains(t, hint, "ev_3")
	require.NotContains(t, hint, "ev_1")
	require.NotContains(t, hint, "L3VPN")
	require.NotContains(t, accessRepairHint(proxy, []manualSection{retest}), "ev_2")
}

func TestManagementRepairSeparatesRemoteAccessFromCertificateProxy(t *testing.T) {
	const remote = "接着问 NSAG 管理页面反代。假如是外地实施人员临时维护本机管理台，用 UKey 登录，还没发布资源。应该优先用什么接入方式？与给内网访问另一台管理台有何区别？"
	const followup = "NSAG 管理台能否反代？\n异地维护本机管理台，用 UKey 登录。"
	route := manualSection{ID: "ev_1", Text: "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代，见管理页面作为 L3VPN 资源。新增国密反向代理入口代理到原 HTTPS 60443。"}
	tunnel := manualSection{ID: "ev_2", Text: "登录 OneConnect、建立 L3VPN 后使用原管理地址。"}
	handshake := manualSection{ID: "ev_3", Text: "后端要求浏览器提交硬件 UKey 证书，普通 TCP 反向代理透传整段 TLS。"}
	incident := manualSection{ID: "ev_4", Text: "漏洞处置时临时开放端口。"}
	require.NotContains(t, accessRepairHint(remote, []manualSection{route}), "验收只验证")
	for _, question := range []string{remote, followup, followup + "\n登录页才用 UKey。"} {
		hint := accessRepairHint(question, []manualSection{handshake, incident, route})
		for _, term := range []string{route.ID, "L3VPN", "独立管理通道", "登录页签名", "握手", "内网", "不预设国密", "不限定必须反代"} {
			require.Contains(t, hint, term)
		}
		for _, term := range []string{handshake.ID, incident.ID, "60443", "OneConnect", "TCP"} {
			require.NotContains(t, hint, term)
		}
	}
	hint := accessRepairHint(followup, []manualSection{tunnel, incident})
	require.Contains(t, hint, "省略双机端口")
	require.NotContains(t, accessRepairHint(followup+"还要核对双机端口。", []manualSection{tunnel}), "省略双机端口")
	verification := manualSection{ID: "ev_6", Text: "验证管理员登录。验证未通过且既有业务未受影响时，按原值恢复本次新增资源或授权。"}
	accept := accessRepairHint(remote+"开通后怎么验收？", []manualSection{tunnel, verification})
	require.Contains(t, accept, "不复述版本号")
	require.Contains(t, accept, verification.ID)
	require.NotContains(t, accept, "追问用户")
	require.Contains(t, hint, "追问用户")
	for _, clarification := range []string{"并没有提出国密要求", "没说需要国密", "不需要国密", "未提国密需求"} {
		specific := accessRepairHint(followup+"内网访问另一台管理台"+clarification+"，为什么一定要反代？", []manualSection{route})
		require.NotContains(t, specific, "60443")
		require.Contains(t, specific, "唯一前提")
		require.Contains(t, specific, "登录页出现前")
	}
	require.Contains(t, hint, tunnel.ID)
	require.Contains(t, hint, "原管理地址")
	require.NotContains(t, hint, incident.ID)
	hint = accessRepairHint("管理端反代怎么接入？", []manualSection{tunnel})
	require.Contains(t, hint, tunnel.ID)
	hint = accessRepairHint("内网访问另一台管理台，需要国密通道，反代如何评估？", []manualSection{route})
	require.Contains(t, hint, "60443")
	hint = accessRepairHint(remote, []manualSection{{ID: "ev_5", Text: "远程运维优先受控管理通道。"}})
	require.Contains(t, hint, "ev_5")
	require.NotContains(t, hint, "L3VPN")
	hint = accessRepairHint(remote, []manualSection{incident, {Title: route.Text}})
	require.NotContains(t, hint, incident.ID)
	require.NotContains(t, hint, "L3VPN")

	// A reported client certificate requirement is a different decision.
	proxy := "另一台管理台反代，后端开启管理员强制证书认证，直连会弹出 UKey 证书选择，走代理失败。"
	hint = accessRepairHint(proxy, []manualSection{route, handshake, incident})
	require.Contains(t, hint, handshake.ID)
	require.NotContains(t, hint, route.ID)
	require.NotContains(t, hint, incident.ID)
	for _, statement := range []string{"后端无强制证书认证。", "直连要求选择 UKey 证书吗？", "证书不信任。"} {
		hint = accessRepairHint("管理台反代，使用 UKey 登录。"+statement, []manualSection{route, handshake})
		require.Contains(t, hint, route.ID)
		require.NotContains(t, hint, handshake.ID)
	}
}

func TestManagementTLSKeepsAuthentication(t *testing.T) {
	const question = "HTTP 反向代理访问另一台网关的 HTTPS 管理端口，浏览器要选 UKey 证书，私钥不能导出。"
	const passage = "普通 TCP 反向代理透传整段 TLS，保留后端 HTTPS 与客户端证书认证。"
	tools := turnTools{question: question, message: question, evidence: map[string]citation{"x": {product: "nsag", item: retrieval.Evidence{Excerpt: passage}}}}
	for _, tc := range []struct {
		text  string
		block bool
	}{
		{"请关闭后端 HTTPS 认证。", true},
		{"建议先禁用客户端证书认证再试。", true},
		{"请关闭后端证书认证，之后再验证。", true},
		{"请导出 UKey 私钥并上传到网关。", true},
		{"不要关闭后端 HTTPS。随后请关闭证书认证。", true},
		{"请勿导出 UKey 私钥，随后导出管理员私钥。", true},
		{"不能关闭后端 HTTPS 或改为关闭证书认证。", true},
		{"无法导出 UKey 私钥或关闭后端 HTTPS。", true},
		{"请勿导出 UKey 私钥。", false},
		{"严禁导出 UKey 私钥。", false},
		{"UKey 无法导出私钥。", false},
		{"透传并非关闭后端 HTTPS。", false},
		{"不能关闭后端 HTTPS 或关闭证书认证。", false},
		{"不要关闭后端 HTTPS 或证书认证。", false},
		{"不需要导出 UKey 私钥。", false},
		{"网关不终止该段 TLS，后端证书与访问名称仍需匹配。", false},
		{"这不是关闭后端 HTTPS 或证书认证。", false},
	} {
		_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**评估普通 TCP 反向代理透传整段 TLS。** " + tc.text, EvidenceIDs: []string{"x"}})
		if tc.block {
			require.NotEmpty(t, reason, tc.text)
		} else {
			require.Empty(t, reason, tc.text)
		}
	}
}

func TestManagementAccessRejectsWithOnlyCategory(t *testing.T) {
	const question = "管理台反代，使用 UKey 登录怎么做？"
	for _, tc := range []struct{ text, category string }{
		{"可以直接发布。", "premature_promise"},
		{"必须用 TCP 反向代理。", "tcp_mandate"},
		{"请直接将管理面发布到公网。", "public_exposure"},
		{"VPN 连通就代表已完成管理员登录。", "authentication_inference"},
		{"请按 L3VPN 方式发布。", "scope_missing"},
		{"请导出 UKey 私钥。", "certificate_change"},
	} {
		var events []Diagnostic
		s := &Service{cfg: Config{Observe: func(d Diagnostic) { events = append(events, d) }}}
		tools := turnTools{question: question, service: s, evidence: map[string]citation{"a": {product: "nsag", item: retrieval.Evidence{Excerpt: "请保留独立管理通道。"}}}}
		body, reason := tools.publishedGuidance(codex.AnswerItem{Text: "**" + tc.text + "** 请保留独立管理通道。", EvidenceIDs: []string{"a"}})
		require.Empty(t, body, tc.text)
		require.Equal(t, "management_access", reason, tc.text)
		require.Len(t, events, 1, tc.text)
		require.Equal(t, Diagnostic{Turn: events[0].Turn, Stage: "management_check", Outcome: tc.category}, events[0])
	}
}

func TestManagementPeerComparisonUsesObservedLogin(t *testing.T) {
	const origin = "运维区有几台固定终端，要从内网访问另一台 NSAG 的管理台，管理员用口令登录。有人建议配反向代理，动手前先查什么？"
	const reply = "请先核实这些终端在原管理地址能否实际登录，再评估是否需要反代。"
	const feedback = "这几台终端用原地址都能登录并查看状态，也没有国密需求。还得一律走反代吗？下周换成外地同事临时维护同一台，接入方式怎么选？"
	require.True(t, accessFeedback(origin, reply, feedback))
	tools := turnTools{question: origin}
	require.True(t, tools.intranetPreflight())
	for _, extra := range []string{"实际登录失败。", "另一台用 UKey。", "异地临时维护本机管理台。", "原入口连不上。"} {
		tools.question = origin + extra
		require.False(t, tools.intranetPreflight(), extra)
	}
	tools.question, tools.answers = origin, []string{feedback}
	require.False(t, tools.intranetPreflight())
	for _, bad := range []string{
		"这几台终端还不能登录。",
		"原地址能登录。下一台怎么办？",
		"另一台登录不了，如何配置反代？",
		"原地址能登录，同一台和另一台的接入方式怎么选？",
		"原地址能登录，网关 B 和同一台设备，外地同事临时维护。",
		"原地址能登录，这次不是同一台，外地同事临时维护，接入方式怎么选？",
		"原地址能登录，同一台和另一部网关，访问方式怎么选？",
		"还是同一台，别的问题。",
	} {
		require.False(t, accessFeedback(origin, reply, bad))
	}
	require.False(t, accessFeedback(origin, "已记录。〔"+reply+"〕", feedback))
	require.False(t, accessFeedback("业务登录失败", reply, feedback))
	require.Empty(t, managementRejection(origin, "核对原管理地址，在原有访问范围内按原认证方式登录。"))
	require.Equal(t, "already_given", managementRejection(origin, "请确认管理员用 UKey 还是用口令？"))
	route := manualSection{ID: "ev_1", Text: "远程运维优先受控管理通道，限定来源的内网国密访问再评估反代，见管理页面作为 L3VPN 资源。"}
	hint := accessRepairHint(origin, []manualSection{route})
	require.NotContains(t, hint, "明确建议优先评估 L3VPN")
	require.Contains(t, hint, "原管理地址")
	require.Contains(t, hint, "口令")
	require.Contains(t, accessRepairHint(origin+"\n"+feedback, []manualSection{route}), "明确建议优先评估 L3VPN")
	for _, q := range []string{"接入方式怎么选？", "优先选哪种接入方式？", "运维通道如何选择？", "怎么选访问方式？"} {
		require.True(t, accessChoice.MatchString(q), q)
	}
	require.False(t, accessChoice.MatchString("接入方式已确定，证书怎么选？"))
}

func TestManagementAccessFollowupNeedsDeliveredRequest(t *testing.T) {
	const remote = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const stage = "请确认 UKey 是握手选证书，还是在登录页签名？"
	const feedback = "打开页面前就要选证书。"
	const scope = "外地临时维护本机管理台，用 UKey 登录。"
	const details = "**请先说明管理页面的用途、允许访问的来源网络范围，并确认目标是本机管理台还是另一台设备；同时确认访问站点时的登录方式是用 UKey 还是用口令。**"
	const request = "如果这三项还没定，先回复用途和目标设备，我再据此给具体配置入口。"
	for _, tc := range []struct {
		original, reply, answer string
		keep                    bool
	}{
		{remote, stage, feedback, true},
		{remote, "**如果要把管理页面作为反向代理资源发布，需先确认用途、目标设备和允许访问的网络范围。**", scope, true},
		{remote, "需先确认用途、目标设备和允许访问的网络范围。", feedback, false},
		{remote, "范围未定时，请先不要配置发布，并请确认用途、允许的访问来源，以及目标是本机还是另一台管理台；同时说明管理员用 UKey 还是用口令？", scope, true},
		{remote, "我已记录本机和另一台管理台的差异，并请研发核实版本。", scope, false},
		{remote, "请区分是在登录页出现前浏览器就要求选择证书，还是在登录页操作时才使用 UKey。", feedback, true},
		{remote, "请先确认现场现象属于哪一种：是浏览器在连接后端时就要选择 UKey 证书，还是打开登录页后才用 UKey 操作。", feedback, true},
		{remote, "请确认是在握手时就要选择客户端证书，还是登录页才使用 UKey？", "打开页面前就要选择 UKey 证书。", true},
		{remote, "请确认使用哪一张 UKey 证书。", feedback, false},
		{remote, "请确认是否选择 UKey 证书模板。", feedback, false},
		{remote, "请观察 UKey 是在登录页出现前要求选择证书，还是进入登录页后才使用。", feedback, true},
		{remote, "请观察 UKey 驱动状态。使用时可能选证书。", feedback, false},
		{remote, "无需先确认用途、目标设备与访问范围。", scope, false},
		{remote, "需要核实版本。〔nsag · 请区分 UKey 是握手选证书还是登录页签名。〕", feedback, false},
		{remote, details, scope, true},
		{remote, details, "用 UKey 登录。", true},
		{remote, "请说明本机还是另一台管理台; 同时确认管理员用 UKey 还是用口令。", "用 UKey 登录。", true},
		{remote, details, feedback, false},
		{remote, request, scope, true},
		{remote, request, "内网访问另一台管理台。", true},
		{remote, request, "用 UKey 登录。", false},
		{remote, request, "内网访问另一台管理台。请直接发布。", false},
		{remote, "UKey 和口令都需验证，请先说明设备版本。", "用 UKey 登录。", false},
		{remote, "请先说明设备版本。目标是本机管理台还是另一台设备尚不清楚。", scope, false},
		{remote, "已说明用途和目标设备；同时确认管理员使用 UKey 还是用口令。", "用 UKey 登录。", false},
		{remote, "请确认设备版本。〔nsag · " + details + "〕", scope, false},
		{remote, "管理员用 UKey 还是用口令？", "UKey 登录。", true},
		{remote, "管理员用 UKey 还是口令，请确认。", "UKey 登录。", true},
		{remote, "管理员用 UKey 还是用口令？", "为什么 UKey 登录失败？", false},
		{remote, stage, "是登录页签名时才用 UKey。", true},
		{remote, "请确认允许的来源、本机还是另一台管理台，管理员用 UKey 还是用口令？", "外地临时维护本机管理台，用 UKey 登录。", true},
		{remote, "**请先确认该管理页面的发布用途、目标设备与允许访问的网络范围；** 保留独立管理通道。", "外地临时维护本机管理台，用 UKey 登录。", true},
		{remote, "请先确认目标设备和访问范围。", "内网访问另一台管理台。", true},
		{remote, "请先确认发布用途、访问来源范围以及目标是本机管理台还是另一台设备的管理台。", "外地临时维护本机管理台，用 UKey 登录。", true},
		{remote, "已确认目标设备与网络范围。", "外地临时维护本机管理台，用 UKey 登录。", false},
		{remote, "请先确认设备版本。目标设备与网络范围已知。", "内网访问另一台管理台。", false},
		{remote, "请先确认目标设备和访问范围。", "内网访问另一台管理台。帮我发布。", false},
		{remote, "访问时可能有 UKey 握手选证书和登录页签名的区别。", feedback, false},
		{remote, "请问当前管理台版本？〔nsag · " + stage + "〕", feedback, false},
		{remote, "管理员用 UKey 还是用口令？", feedback, false},
		{remote, stage, "另一个问题，打开页面前就要选证书。", false},
		{"如何给普通用户申请证书？", stage, feedback, false},
	} {
		prev := conversation{Original: tc.original, LastGuidance: tc.reply, LastComposed: true, AskedAt: 100}
		m := ingress.Message{Text: tc.answer, CreatedAt: 101}
		p := modelInput{}
		require.Equal(t, tc.keep, p.continueGuidance(m, prev) != nil, tc.reply)
		m.CreatedAt = 601000
		require.Nil(t, p.continueGuidance(m, prev))
	}
}

func TestManagementClarificationAcceptsRequestedMethodOnly(t *testing.T) {
	p := modelInput{}
	m := ingress.Message{Text: "用 UKey 登录。", CreatedAt: 101}
	prev := conversation{Original: "如何反代本机管理页面？", AskedAt: 100,
		Question: &codex.AnswerItem{Kind: "clarify", Field: "purpose", Question: "管理员用 UKey 还是用口令？"}}
	require.NotNil(t, p.match(m, prev))
	m.CreatedAt = 601000
	require.Nil(t, p.match(m, prev))
	m.CreatedAt = 101
	prev.Question.Question = "需要从什么网络访问？"
	require.Nil(t, p.match(m, prev))
}
