package aftersales

import (
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestClientGatewayScope(t *testing.T) {
	const dns = "OneConnect 经 L3VPN 用网关 DNS，怎么核对？"
	site := catalog.Observations{{ProductID: "nsag", ObjectRef: "gateway", Role: "current", Version: "7.0.29.2"}}
	topic := func(question string, replies ...string) diagnosticTopic {
		tools := turnTools{question: question, message: question, answers: replies, site: site}
		var p modelInput
		if len(replies) > 0 {
			p.Previous = &previousCase{Original: question}
			tools.message = replies[len(replies)-1]
		}
		return tools.clientGatewayTopic(&p)
	}
	require.NotEmpty(t, topic(dns).query)
	require.NotEmpty(t, topic(dns, "再查一次 DNS").query)
	for _, q := range []string{
		"OneConnect 登录失败", "OneConnect 和 SSLClient 经 L3VPN 用网关 DNS",
		"OneConnect 不走 L3VPN，用网关 DNS", "OneConnect 经 L3VPN 用其他 DNS",
		"OneConnect 只查客户端手册，经 L3VPN 用网关 DNS", "请查源码。" + dns,
		"不要查网关原文。" + dns, "工单 #123 提到了 " + dns,
		"配置示例：{\"text\":\"OneConnect 经 L3VPN 用网关 DNS\"}",
		"OneConnect 门户可见，反向代理握手报错", "OneConnect 反向代理在客户端列表里，已能打开",
	} {
		require.Empty(t, topic(q).query, q)
	}
	require.Empty(t, topic(dns, "先不查网关", "DNS 再看下").query)
	require.Empty(t, topic(dns, "SSLClient 呢，DNS 也一样吗").query)
	require.Empty(t, topic(dns, "现在登录不上了").query)
	site[0].Role = "target"
	require.Empty(t, topic(dns).query)
	site[0].Role, site[0].Version = "current", ""
	require.Empty(t, topic(dns).query)
}

func TestBrowserErrorLookupScope(t *testing.T) {
	const code = "ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS"
	const report = "浏览器访问反向代理，选个人证书后报 " + code
	for _, text := range []string{report, "HTTP 反代用 UKey 提示 " + code + "，先查什么？"} {
		require.Equal(t, code, diagnosticLookup(text).query)
	}
	for _, text := range []string{
		code, report + "_OTHER", report + " 和 ERR_CERT_INVALID",
		"代理后端 SSL 握手报 " + code, "UKey 登录管理台报 " + code,
		"反向代理使用个人证书，未出现 " + code, report + "，实际是后端 SSL",
		"UKey 访问反代没报 " + code + "，只有空白页。",
		report + "，另外是管理台登录", report + "，再查一下 SPA 没装客户端 telnet 端口能通",
	} {
		require.NotEqual(t, code, diagnosticLookup(text).query, text)
	}
	hit := retrieval.Evidence{Readable: true, SourceType: "document", ReviewStatus: "approved", ApplicableTo: "all", Title: code + "排查",
		Excerpt: "适用场景 HTTP 反向代理 前端 TLS 个人证书 " + code}
	q := retrieval.Query{ProductID: "nsag"}
	topic := diagnosticLookup(report)
	require.True(t, topic.matches(q, &hit))
	hit.Title = "其他报错速查"
	require.False(t, topic.matches(q, &hit))
	hit.Title = code + "排查"
	hit.Excerpt = code + " 其他资料"
	require.False(t, topic.matches(q, &hit))
}

func TestBrowserErrorRejectsUnverifiedHandshakeEvenWithoutPreload(t *testing.T) {
	const report = "反代个人证书访问，浏览器报 ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS"
	const check = "业务时段不能改配置。"
	const opening = "先核对同次握手。"
	for _, tc := range []struct {
		name, question, reply, draft string
		reject                       bool
	}{
		{"device", report, "", "错误码说明 UKey 坏了。", true},
		{"device_implied", report, "", "仅凭该报错，可以认定是 UKey 硬件故障。", true},
		{"version", report, "", "该报错意味着本次握手使用了 TLSv1.3。", true},
		{"allowed", report, "", "前端已开启 TLS 1.3，证明本次协商了 TLS 1.3。", true},
		{"later_limit", report, check, "请先取消勾选前端 TLSv1.3。", true},
		{"later_check", report + check, "在哪里看？", "不要关闭 TLS 1.3，再将 TLS 1.3 设置为关闭。", true},
		{"separate_change", report, check, "不要关闭 TLS 1.3，请先关闭前端 TLS 1.3。", true},
		{"warning", report, check, "不要关闭 TLS 1.3。仅凭报错无法确定 UKey 损坏。", false},
		{"negated", report, check, "不能因为该报错就断定 UKey 损坏。", false},
		{"unknown", report, check, "该报错可能是签名算法问题，不能断定实际使用 TLS 1.3。", false},
		{"status", report, check, "请核对前端 TLS 1.3 开启状态。", false},
		{"caveat", report, check, "开启 TLS 1.3 不代表实际协商了此协议。", false},
		{"confirmed", report + check, "同次抓包确认 TLS 1.3，前端刚才已关闭 TLS 1.3。", "你反馈同次抓包已确认使用 TLS 1.3，前端刚才已关闭 TLS 1.3。", false},
		{"past", report, check, "如果此前已关闭 TLS 1.3，核对握手时间。", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := turnTools{question: tc.question, message: tc.reply, answers: []string{tc.reply}, evidence: map[string]citation{
				"a": {product: "nsag", item: retrieval.Evidence{Excerpt: opening}},
			}}
			_, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: "**" + opening + "** " + tc.draft, EvidenceIDs: []string{"a"}})
			if tc.reject {
				require.Equal(t, "handshake_inference", reason)
			} else {
				require.Empty(t, reason)
			}
		})
	}
	require.False(t, unsupportedBrowserHandshake("站点证书如何配置？"+check, "该报错说明 UKey 已损坏。"))
	require.False(t, unsupportedBrowserHandshake(report+"，能不能改配置？", "先关闭前端 TLS 1.3。"))
}

func TestBrowserErrorReviewNeedsReadOnlyRequestAndBothLimits(t *testing.T) {
	const code = "ERR_SSL_CLIENT_AUTH_NO_COMMON_ALGORITHMS"
	const request = "个人证书访问反代，出现 " + code
	const first = "浏览器访问 NSAG HTTP 反向代理入口，浏览器名称不能代替个人证书算法或实际协议的确认。处置对象是浏览器到网关的前端 TLS。"
	const second = "TLS 1.3 RSA 握手规则，CertificateVerify 使用 RSA-PSS。不能仅凭报错归责于某个 UKey、浏览器或网关组件。"
	topic := diagnosticLookup(request)
	ask := request + "，目前只能只读核对。"
	require.Contains(t, topic.comparison(ask, first, second, "", true), "RSA-PSS")
	require.Empty(t, topic.comparison(request+"，怎么调整配置？", first, second, "", true))
	require.Empty(t, topic.comparison(request+"，能不能改配置？", first, second, "", true))
	require.Empty(t, topic.comparison(request+"，不要只读检查，怎么改？", first, second, "", true))
	require.Empty(t, topic.comparison(ask, strings.ReplaceAll(first, "不能", "可以"), second, "", true))
	require.Empty(t, topic.comparison(ask, first, strings.ReplaceAll(second, "使用", "禁止使用"), "", true))
	require.Empty(t, topic.comparison(ask, first, strings.ReplaceAll(second, "不能", "可以"), "", true))
	require.Empty(t, topic.comparison(ask, first, second, "可信的有效答复", false))
}

func TestClientGatewayReviewRequiresBothInstructions(t *testing.T) {
	const first = "绑定计划中的 DNS IP，UDP/TCP 53，VPN CIDR，配套授权。下发自定义地址，同一个 DNS IP，收到并应用策略。GW_DNS"
	const boundary = "下发的是网关系统上游列表，不等于网关自己的 CoreDNS。已绑定且可达的网关 DNS IP。"
	const question = "只发布 CIDR 资源够吗？"
	topic := diagnosticTopic{query: "OneConnect DNS"}
	require.NotEmpty(t, topic.comparison(question, first, boundary, "", true))
	require.Empty(t, topic.comparison(question, first, boundary, "有效回答", false))
	require.Empty(t, topic.comparison(question, first, strings.Replace(boundary, "不等于", "等于", 1), "", true))
	require.Empty(t, topic.comparison(question, strings.Replace(first, "配套授权", "", 1), boundary, "", true))
	require.Empty(t, topic.comparison("指定网关 DNS 也失败了", first, boundary, "", true))
	require.Empty(t, topic.comparison("修改后只发布 CIDR 资源够吗？", first, boundary, "", true))
}

func TestDiagnosticReviewRequiresTwoCurrentOriginals(t *testing.T) {
	const question = "未安装 SPA 客户端，telnet 资源端口能通，如何验收？"
	const first = "telnet 到目标端口成功只证明客户端到某个 TCP 监听或转发入口能建连。同一客户端、同一时间点的真实业务访问结果。缺省同网段放行名单，在线终端。"
	const second = "| 网关实际看到的源地址及 NAT 前后对照 | 对齐放行名单、在线终端和日志时间窗 |"
	part := func(id, text string, num, start int) citation {
		return citation{product: "nsag", role: "current", original: true, item: retrieval.Evidence{
			ID: id, DocumentID: "doc", Title: "SPA", ApplicableTo: "all", SourceType: "document",
			Readable: true, ReviewStatus: "approved", Excerpt: text, SourceRevision: id,
			OriginalSpan: &retrieval.OriginalSpan{Source: "kb/doc", Text: first + second, Start: start, End: start + len(text), Part: num},
		}}
	}
	for _, tc := range []string{
		"valid", "missing", "search", "other_grant", "other_object", "other_product", "other_role",
		"other_document", "other_source", "other_text", "other_version", "overlap", "ambiguous", "unapproved", "no_rule", "no_boundary",
		"withdrawn", "negative", "different_task", "changed", "handoff", "clarify", "images", "different_material", "format", "private", "url", "receipt",
		"brackets", "mixed_markup", "unlinked_brackets",
	} {
		t.Run(tc, func(t *testing.T) {
			a, b := part("a", first, 1, 0), part("b", second, 2, len(first))
			p := modelInput{Defaults: []string{"nsag"}, DiagnosticFocus: "查证", Manual: []manualSection{{ID: "a", DocumentID: "doc"}, {ID: "b", DocumentID: "doc"}}}
			d := codex.AnswerItem{Kind: "guidance", Text: "**请先查登录页面。**", EvidenceIDs: []string{"a"}}
			tools := turnTools{service: &Service{}, question: question, message: question}
			reason := ""
			switch tc {
			case "missing":
				p.Manual = p.Manual[:1]
			case "search":
				b.original = false
			case "other_grant":
				d.EvidenceIDs = append(d.EvidenceIDs, "c")
			case "other_object":
				b.object = "standby"
			case "other_product":
				a.product = "other"
			case "other_role":
				b.role = "target"
			case "other_document":
				b.item.DocumentID = "elsewhere"
			case "other_source":
				b.item.OriginalSpan.Source = "other/doc"
			case "other_text":
				b.item.OriginalSpan.Text = "different"
			case "other_version":
				b.item.ApplicableTo = "7.0.29.2"
			case "overlap":
				b.item.OriginalSpan.Start--
			case "ambiguous":
				require.Nil(t, diagnosticBoundary("nsag", []retrieval.Evidence{a.item, b.item, b.item}, diagnosticLookup(question).boundary))
				return
			case "unapproved":
				b.item.ReviewStatus = "draft"
			case "no_rule":
				a.item.Excerpt = "telnet TCP 真实业务访问 放行名单 在线终端"
			case "no_boundary":
				b.item.Excerpt = "网关源地址"
			case "withdrawn":
				b.item.Excerpt = strings.Replace(second, "对齐", "无需对齐", 1)
			case "different_task":
				tools.message += "另一个问题，怎么修改放行名单？"
			case "negative":
				tools.message = strings.Replace(question, "能通", "未连通", 1)
			case "changed":
				tools.message += "后来安装了客户端。"
			case "handoff":
				tools.message += "请转研发。"
			case "clarify":
				d.Kind = "ask"
			case "images":
				tools.imageText = map[string]string{"a": "image"}
			case "different_material":
				tools.otherCall = true
			case "format":
				reason = "restricted_markup"
			case "brackets", "mixed_markup", "unlinked_brackets":
				d.Text = "**[现场草稿]** 核对真实业务访问结果。"
				if tc == "mixed_markup" {
					d.Text += "版本 <7.0"
				}
				tools.evidence = map[string]citation{"a": a, "b": b}
				_, reason = tools.draftGuidance(d)
				require.Equal(t, "restricted_markup", reason)
				if tc == "unlinked_brackets" {
					b.original = false
				}
			case "receipt":
				d.Text, reason = "**已通知研发。**", "private_or_invalid"
			case "private", "url":
				d.Text = "**请访问 192.168.66.45 核对真实业务访问结果。**"
				if tc == "url" {
					d.Text = "**请访问 https://example.invalid/internal 核对真实业务访问结果。**"
				}
				tools.evidence = map[string]citation{"a": a, "b": b}
				_, reason = tools.draftGuidance(d)
				require.Equal(t, "private_or_invalid", reason)
			}
			tools.evidence = map[string]citation{"a": a, "b": b}
			body, handled := tools.diagnosticCheck(p, d, reason, "guidance")
			require.Equal(t, tc == "valid" || tc == "private" || tc == "url" || tc == "brackets", handled)
			if handled {
				require.Contains(t, body, "受保护")
				require.NotContains(t, body, "现场草稿")
				require.NotContains(t, body, "[")
				require.NotContains(t, body, "192.168.66.45")
				require.NotContains(t, body, "example.invalid")
			} else {
				require.Empty(t, body)
			}
		})
	}
}

func TestDiagnosticReviewLoadAcceptanceNeedsOneTraceableRequest(t *testing.T) {
	const question = "自负载还没有流量数据。看转发地址和包数怎样确认备节点收到请求？"
	const first = "集群自负载状态页历史读图参考。开关启用或计数变化不单独证明备节点在真实业务接口收到同一请求、完成响应或业务恢复。零计数也不单独定位故障。"
	const limit = "首轮只完成主从同一时间窗抓包。先锁定业务 VIP、业务 PORT、主机真实业务网卡和从机真实业务网卡。"
	const repeated = "在负载状态看转发地址、连接数和包数。按访问时间、VIP 和端口核对备节点的入向流量。还要看响应。"
	topic := diagnosticLookup(question)
	require.Contains(t, topic.comparison(question, first, limit, repeated, false), "选一次业务访问")
	require.Empty(t, topic.comparison(question, first, limit, repeated+"选一条实际请求，记录发起时间和客户端来源，核对同次访问。", false))
	require.Empty(t, topic.comparison(question+"已查到备节点收到请求但不返回。", first, limit, repeated, false))
}

func TestDiagnosticReviewProtectedRequestNeedsAnExample(t *testing.T) {
	const question = "未安装 SPA 客户端，telnet 端口能通，接下来用什么业务请求对照？"
	const first = "telnet 到目标端口成功只证明客户端到某个 TCP 监听或转发入口能建连。同一客户端、同一时间点的真实业务访问结果。缺省同网段放行名单，在线终端。"
	const limit = "| 网关实际看到的源地址及 NAT 前后对照 | 对齐放行名单、在线终端和日志时间窗 |"
	topic := diagnosticLookup(question)
	opening := topic.comparison("未安装 SPA 客户端，telnet 端口能通，是否已放行？", first, limit, "", true)
	require.NotEmpty(t, opening)
	answer := topic.comparison(question, first, limit, opening, false)
	require.Contains(t, answer, "打开一个受保护的只读页面")
	require.Empty(t, topic.comparison(question, first, limit, answer, false))
	for _, observation := range []string{"原地址没有返回登录页。", "原站点返回登录界面，后来登录成功。", "如果原站点返回登录页怎么办？"} {
		result := topic.comparison(question+observation, first, limit, "", true)
		require.NotContains(t, result, "收到登录页只能确认", observation)
	}
}
