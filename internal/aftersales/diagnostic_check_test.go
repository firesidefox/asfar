package aftersales

import (
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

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
