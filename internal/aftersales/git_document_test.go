package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/gitlinks"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

const probeCaptureText = "管理台数据包捕获\n网络接口：选择业务接口。抓取时间：覆盖一次复现。过滤表达式：限定目标。"

func TestDiagnosticOriginalNeedsSingleScopeAndCompletePassage(t *testing.T) {
	const spa = "没安装 SPA 客户端，telnet 资源端口通。"
	const cert = "浏览器握手收到 RSA，SM2 站点证书有问题吗？"
	const body = "SPA telnet TCP 真实业务访问 放行名单 在线终端"
	for _, tc := range []struct {
		name, question, original, outcome string
	}{
		{"single_default", spa, body, "matched"},
		{"no_default", spa, body, ""},
		{"other_product", "AISG " + spa, body, ""},
		{"mixed_products", "NSAG、AISG 都" + spa, body, ""},
		{"other_catalog_product", "CA 证书服务 " + spa, body, ""},
		{"multi_topic", spa + cert, body, ""},
		{"ticket", spa + "请看工单记录。", body, ""},
		{"installed", spa + "后来安装了客户端。", body, ""},
		{"named_client", spa + "请查 OneConnect。", body, ""},
		{"overlap_only", spa, "真实业务访问 放行名单 在线终端", "no_exact_row"},
		{"not_approved", spa, body, "unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := probePublication(t)
			if tc.name != "no_default" {
				c.Groups = map[string][]string{"room": {"nsag"}}
			}
			all := catalog.Scope{All: true}
			doc := retrieval.Item{ID: "part", Kind: "document", DocumentID: "doc", GitPath: "spa.md", GitPart: 1, Title: "SPA",
				Content: body, Original: tc.original, Approved: tc.name != "not_approved", Scope: all, Revision: "1"}
			var err error
			c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
				{KBID: "kb", Scope: all, Items: []retrieval.Item{doc}},
			}}})
			require.NoError(t, err)
			var outcome string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "diagnostic_lookup" {
					outcome = d.Outcome
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				var p struct {
					Manual []json.RawMessage
					Focus  string `json:"diagnostic_focus"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Equal(t, tc.outcome == "matched", len(p.Manual) == 1 && p.Focus != "")
				if tc.outcome != "matched" {
					require.Empty(t, p.Manual)
					require.Empty(t, p.Focus)
				}
				return ask("fault_time", "请问发生时间？"), nil
			})
			s := open(t, c)
			receive(t, s, message("test", "me", tc.question, 100))
			process(t, s)
			require.Equal(t, tc.outcome, outcome)
		})
	}
}

func probePublication(t *testing.T) a.Config {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	const network = "| 网络配置全量 | 已核 `7.0.28.2`–`7.0.29.2`/源码标签 `7.0.29.3`；主备机网卡/IP/路由/诊断需各自独立配置 |"
	doc := func(id, body string) retrieval.Item {
		return retrieval.Item{ID: id, Kind: "document", DocumentID: id, GitPath: id + ".md", GitPart: 1,
			Title: id, Content: body, Original: body, Approved: true, Scope: all, Revision: "1"}
	}
	other := doc("other", strings.Replace(network, "7.0.29.2", "7.0.29.20", 1))
	adjacent := strings.Replace(network, "7.0.29.2", "7.0.29.3", 1)
	private := doc("unapproved", adjacent)
	private.Approved = false
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: []retrieval.Item{doc("proxy", "代理源地址透传"), doc("network", network), doc("capture", probeCaptureText), other, private}},
		{KBID: "unbound", Scope: all, Items: []retrieval.Item{doc("outside", adjacent)}},
	}}})
	require.NoError(t, err)
	return c
}

func TestProbeTimeoutRetainsOnlyCurrentObservations(t *testing.T) {
	c := probePublication(t)
	c.Timeout = time.Second
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	const original = "两台 NSAG 7.0.29.2 到同一后端，主机 ping 不通，备机正常。"
	const observed = "后端收到了主机的请求，后端确认已发出响应，主机没有收到回包。"
	const correction = "之前看到的响应是备机的。"
	var outcome string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "execute" {
			outcome = d.Outcome
		}
	}
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		switch p.Message {
		case original:
			var hits retrieval.Result
			require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "网卡"})), &hits))
			r := guide(hits.Evidence[0].ID)
			r.AnswerItems[0].Text = "**请分别核对主备机网卡和路由。**"
			return r, nil
		case observed:
			require.Contains(t, in.Prompt, "数据包捕获")
			<-ctx.Done()
			return ask("fault_time", "过期的模型回答"), ctx.Err()
		case correction:
			require.Contains(t, in.Prompt, observed)
			require.Contains(t, in.Prompt, "之前的回包属于备机")
			require.NotContains(t, in.Prompt, "过期的模型回答")
			return ask("fault_time", "何时开始异常？"), nil
		default:
			return codex.Result{}, context.DeadlineExceeded
		}
	})
	s := open(t, c)
	for i, question := range []string{original, observed, correction, "新问题，如何配置登录页面？"} {
		now += 1000
		receive(t, s, message(strconv.Itoa(i), "one", question, now-10))
		ok, err := s.Process(t.Context())
		require.True(t, ok)
		d := deliver(t, s, "sent")
		switch question {
		case observed:
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.Equal(t, "timeout", outcome)
			require.Contains(t, d.Text, "主机入口")
			require.NotContains(t, d.Text, "过期的模型回答")
			require.NotContains(t, d.Text, "〔")
			require.False(t, d.Composed)
			require.Empty(t, d.AtUserIDs)
		case original, correction:
			require.NoError(t, err)
		default:
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.NotContains(t, d.Text, "主机入口")
		}
	}
}

func TestGatewayProbeOpensVerifiedNetworkRowBeforeFirstDraft(t *testing.T) {
	for _, damaged := range []bool{false, true} {
		c := probePublication(t)
		now := time.UnixMilli(1000)
		c.Clock = func() time.Time { return now }
		image := a.PublishedImage{ID: "network-picture", ProductID: "nsag", SourceRef: "kb/network", Revision: "1",
			Data: pngData(t, 3), Expires: now.Add(time.Minute)}
		expired, different, outdated, other := image, image, image, image
		expired.ID, expired.Expires = "expired", now
		different.ID, different.SourceRef = "other-passage", "kb/capture"
		outdated.ID, outdated.Revision = "old", "0"
		other.ID, other.ProductID = "unrelated", "aisg"
		c.ReplyImages = []a.PublishedImage{expired, different, image, outdated, other}
		var searches, reads, calls int
		c.Observe = func(d a.Diagnostic) {
			if d.Stage == "retrieval" {
				searches++
			}
			if d.Stage == "read_document" && d.Outcome == "ok" {
				reads++
			}
		}
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			calls++
			var p struct {
				Target string              `json:"probe_target"`
				Images map[string][]string `json:"images_by_evidence"`
				Manual []struct {
					ID   string `json:"evidence_id"`
					Text string `json:"passage"`
				} `json:"manual"`
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
			require.Len(t, p.Manual, 1)
			require.Contains(t, p.Manual[0].Text, "独立配置")
			if !in.Repair {
				require.Equal(t, map[string][]string{p.Manual[0].ID: {"network-picture"}}, p.Images)
				require.Empty(t, in.Images, "published illustrations are not customer attachments")
				require.Contains(t, p.Target, "原文未给出完整命令时")
				require.Contains(t, p.Target, "各自的网络规划")
				require.Contains(t, p.Target, "本轮先做")
				require.NotContains(t, p.Target, "抓包菜单")
			}
			require.NotContains(t, p.Manual[0].Text, "7.0.29.20")
			if damaged && !in.Repair {
				return codex.Result{}, codex.ErrResult
			}
			if in.Repair {
				require.Nil(t, in.MCP)
				require.Empty(t, p.Images)
				require.Equal(t, "ev_1", p.Manual[0].ID)
			}
			answer := guide(p.Manual[0].ID)
			answer.Images = p.Images[p.Manual[0].ID]
			answer.AnswerItems[0].Text = "**主备机网卡和路由需各自独立配置。** 请逐台核对。"
			return answer, nil
		})
		s := open(t, c)
		receive(t, s, message("paired", "one", "两台NSAG网关由7.0.29.1升级至7.0.29.2版本后，对后端同一个资源进行网络检测时发现，主机无法ping通，但是备机可ping通", 100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.True(t, d.Composed)
		require.Contains(t, d.Text, "network")
		require.Equal(t, 1, searches)
		require.Equal(t, 1, reads)
		if damaged {
			require.Empty(t, d.Images)
			require.Equal(t, 2, calls)
		} else {
			require.Equal(t, [][]byte{image.Data}, d.Images)
			require.Equal(t, 1, calls)
		}
	}
}

func TestGatewayProbeUsesOnlyOpenedBasisAfterRejectedRevision(t *testing.T) {
	for _, outcome := range []string{"probe_change", "timeout", "canceled", "invalid_citations"} {
		t.Run(outcome, func(t *testing.T) { checkRejectedProbeRevision(t, outcome) })
	}
}

func checkRejectedProbeRevision(t *testing.T, outcome string) {
	c := probePublication(t)
	c.Timeout = 120 * time.Second
	var opened, accepted []string
	var stages []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "read_document":
			opened = append(opened, d.Sources...)
		case "guidance", "repair", "repair_retry", "probe_check":
			stages = append(stages, d.Stage+"/"+d.Outcome)
			if d.Outcome == "accepted" {
				accepted = d.Sources
			}
		}
	}
	var calls int
	var repairPrompt string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		var p struct {
			Manual []struct {
				ID string `json:"evidence_id"`
			} `json:"manual"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Len(t, p.Manual, 1)
		answer := guide(p.Manual[0].ID)
		answer.AnswerItems[0].Text = "**核对网卡和路由。** 三项任一与备机不同，就能解释本机不通。"
		if in.Repair {
			require.Nil(t, in.MCP)
			if repairPrompt == "" {
				repairPrompt = in.Prompt
			} else {
				require.Equal(t, repairPrompt, in.Prompt)
			}
			switch outcome {
			case "timeout":
				return codex.Result{}, context.DeadlineExceeded
			case "canceled":
				return codex.Result{}, context.Canceled
			case "invalid_citations":
				return guide("ev_99"), nil
			}
			answer.AnswerItems[0].Text = "**核对网卡和路由。** 建议切换主备。"
		}
		return answer, nil
	})
	s := open(t, c)
	receive(t, s, message("pair", "one", "两台 NSAG 从 7.0.29.1 升级至 7.0.29.2 后到同一后端，主机 ping 不通，备机正常。", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	if outcome == "timeout" {
		require.Equal(t, 3, calls)
		require.Contains(t, stages, "repair_retry/timeout")
	} else {
		require.Equal(t, 2, calls)
		require.NotContains(t, stages, "repair_retry/timeout")
	}
	require.Len(t, opened, 1)
	require.NotContains(t, d.Text, "切换主备")
	require.NotContains(t, d.Text, "就能解释")
	require.Empty(t, d.AtUserIDs)
	if outcome == "canceled" || outcome == "invalid_citations" {
		require.Contains(t, stages, "repair/"+outcome)
		require.Empty(t, accepted)
		require.False(t, d.Composed)
		require.NotContains(t, d.Text, "network")
		return
	}
	require.Contains(t, stages, "guidance/probe_inference")
	require.Contains(t, stages, "repair/"+outcome)
	require.Equal(t, "probe_check/accepted", stages[len(stages)-1])
	require.Equal(t, opened, accepted)
	require.True(t, d.Composed)
	for _, word := range []string{"独立配置", "各自", "规划", "同一时段", "完整结果", "实际源", "出接口", "下一跳", "邻居", "响应", "VPN", "补丁", "network"} {
		require.Contains(t, d.Text, word)
	}
}

func TestGitProbePassageFollowsReportedStage(t *testing.T) {
	c := probePublication(t)
	const probe = "两台 NSAG 7.0.29.2 到同一后端，主机 ping 不通，备机正常。"
	var want string
	var calls int
	var lastCapture string
	var opened int
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "read_document" && d.Outcome == "ok" {
			opened++
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		var prompt struct {
			Manual []struct {
				ID       string `json:"evidence_id"`
				Document string `json:"document_id"`
				Passage  string `json:"passage"`
			} `json:"manual"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
		if want == "follow" || want == "repair" {
			require.Len(t, prompt.Manual, 1)
			section := prompt.Manual[0]
			require.Equal(t, probeCaptureText, section.Passage)
			if !in.Repair {
				require.Equal(t, "capture", section.Document)
				require.Regexp(t, "^ev_[0-9]{15}$", section.ID)
				require.NotEqual(t, lastCapture, section.ID)
				lastCapture = section.ID
				if want == "repair" {
					return codex.Result{}, codex.ErrResult
				}
			} else {
				require.Equal(t, "repair", want)
				require.Nil(t, in.MCP)
				require.Equal(t, "ev_1", section.ID)
				require.NotContains(t, in.Prompt, lastCapture)
			}
			// No model tool call. The service must have opened the approved
			// original for this turn before either answer can be accepted.
			r := guide(section.ID)
			r.AnswerItems[0].Text = "**请先核对数据包捕获的网络接口。** 抓取时间应覆盖一次复现。"
			return r, nil
		}
		require.False(t, in.Repair)
		var hit retrieval.Evidence
		first := want
		if want == "network" {
			require.Len(t, prompt.Manual, 1)
			require.Equal(t, "network", prompt.Manual[0].Document)
			require.Contains(t, prompt.Manual[0].Passage, "独立配置")
			hit.ID = prompt.Manual[0].ID
			first = "proxy" // the single supplemental lookup was already spent
		} else {
			require.Empty(t, prompt.Manual)
		}
		for _, expected := range []string{first, "proxy"} {
			var res retrieval.Result
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "代理源地址透传"})
			require.NoError(t, json.Unmarshal([]byte(raw), &res))
			require.NotEmpty(t, res.Evidence)
			require.Equal(t, expected, res.Evidence[0].DocumentID)
			require.Equal(t, "proxy", res.Evidence[len(res.Evidence)-1].DocumentID)
			if expected != "proxy" {
				hit = res.Evidence[0]
				page := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": hit.DocumentID, "start": hit.MatchStart})
				require.Contains(t, page, hit.ID)
			}
		}
		if want == "network" {
			answer := guide(hit.ID)
			answer.AnswerItems[0].Text = "**请分别核对主备机网卡和路由。**"
			return answer, nil
		}
		return ask("fault_time", "何时开始异常？"), nil
	})
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	s := open(t, c)
	for _, tc := range []struct{ user, message, doc string }{
		{"upgrade", "两台NSAG网关由7.0.29.1升级至7.0.29.2版本后，对后端同一个资源进行网络检测时发现，主机无法ping通，但是备机可ping通", "network"},
		{"upgrade", "后端已收到主机的请求，没看到响应。", "follow"},
		{"upgrade", "后端确认已发出响应，主机没有收到回包。", "repair"},
		{"plan", "两台NSAG从7.0.29.2计划升级至7.0.30.1，主机 ping 同一后端不通，备机正常。", "proxy"},
		{"pair", probe, "network"},
		{"pair", "后端已收到主机的请求，没看到响应。", "follow"},
		{"pair", "后端确认已发出响应，主机没有收到回包。", "repair"},
		{"first", probe + "后端已收到主机的请求，没看到响应。", "capture"},
		{"mixed", probe + "两台的心跳也超时。", "proxy"},
		{"forwarded", "VPN 用户在客户端经两台 NSAG 7.0.29.2 网关 ping 同一后端，主机不通，备机能通。", "proxy"},
		{"tcp", probe + "还需要检查 TCP 握手。", "proxy"},
		{"unknown", strings.Replace(probe, "7.0.29.2", "", 1), "proxy"},
		{"adjacent", strings.Replace(probe, "7.0.29.2", "7.0.29.3", 1), "proxy"},
	} {
		now += 1000
		want, calls, opened = tc.doc, 0, 0
		receive(t, s, message(tc.user+tc.doc, tc.user, tc.message, now-10))
		process(t, s)
		d := deliver(t, s, "sent")
		if want == "repair" {
			require.Equal(t, 2, calls)
		} else {
			require.Equal(t, 1, calls, tc.user)
		}
		if want == "network" || want == "follow" || want == "repair" {
			require.True(t, d.Composed)
			require.Equal(t, 1, opened)
		}
	}
}

func TestPairedProbeRepairMustUseDeviceNetworkEvidence(t *testing.T) {
	for _, corrected := range []bool{false, true} {
		c := probePublication(t)
		calls := 0
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			calls++
			var unrelated string
			if in.Repair {
				require.Nil(t, in.MCP)
				var prompt struct {
					Manual []struct {
						ID   string `json:"evidence_id"`
						Text string `json:"passage"`
					} `json:"manual"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
				require.Len(t, prompt.Manual, 2)
				require.Contains(t, prompt.Manual[1].Text, "独立配置")
				if corrected {
					r := guide(prompt.Manual[1].ID)
					r.AnswerItems[0].Text = "**主备机网卡和路由需各自独立配置。** 请分别核对。"
					return r, nil
				}
				unrelated = prompt.Manual[0].ID
			} else {
				var res retrieval.Result
				raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "代理源地址透传"})
				require.NoError(t, json.Unmarshal([]byte(raw), &res))
				require.Contains(t, in.Prompt, "独立配置")
				require.Len(t, res.Evidence, 1)
				require.Equal(t, "proxy", res.Evidence[0].DocumentID)
				unrelated = res.Evidence[0].ID
			}
			r := guide(unrelated)
			r.AnswerItems[0].Text = "**请分别核对主备机的网卡和路由。** 业务侧另查代理源地址透传。"
			return r, nil
		})
		s := open(t, c)
		receive(t, s, message("upgrade", "one", "两台 NSAG 从 7.0.29.1 升级至 7.0.29.2 后 ping 同一后端，主机不通，备机正常。", 100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Equal(t, 2, calls)
		require.Equal(t, corrected, d.Composed)
		require.NotContains(t, d.Text, "代理源地址透传")
		require.NotContains(t, d.Text, "proxy")
		if corrected {
			require.Contains(t, d.Text, "network")
		}
	}
}

func TestGitDocumentHighlightsOnlyRequestedModeInCurrentPage(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Products = pair(t)
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	const roles = "| 热备 `HOTSPARE` | 一台承载业务，另一台待命 | VRRP |"
	const vip = "| 热备 | 心跳 Redis VIP 和业务 VIP 由 VRRP 接管，不建立自负载 LVS |"
	var focused []a.Diagnostic
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "deployment_rows" {
			focused = append(focused, d)
		}
	}
	var docs []retrieval.Item
	for i, s := range []string{
		"双机部署\n| 热备准备 | 不应命中 |\n" + roles + "\n| 自负载 | 主备同时承载业务 |",
		vip + "\n| 外部负载 | 后端转发 |",
		"| 热备 | 未批准的行 |",
	} {
		docs = append(docs, retrieval.Item{ID: []string{"a", "b", "c"}[i], Kind: "document", DocumentID: "ha", Title: "双机部署",
			Content: s, Original: s, GitPath: "ha.md", Approved: i < 2, Scope: all, Revision: "1"})
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: docs}}}})
	require.NoError(t, err)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var res retrieval.Result
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "双机部署"})
		require.NoError(t, json.Unmarshal([]byte(raw), &res))
		require.NotEmpty(t, res.Evidence)
		type passage struct {
			ID   string `json:"evidence_id"`
			Text string `json:"text"`
		}
		for _, start := range []int{1, 2} {
			var doc struct {
				Passages []passage
				Rows     []passage `json:"matching_rows"`
			}
			raw = toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": res.Evidence[0].DocumentID, "start": start})
			require.NoError(t, json.Unmarshal([]byte(raw), &doc))
			require.NotContains(t, raw, "images_by_evidence")
			require.Len(t, doc.Passages, 3-start)
			require.NotContains(t, raw, "未批准")
			if strings.Contains(in.Prompt, "准备首次组热备") {
				require.Less(t, strings.Index(raw, `"matching_rows"`), strings.Index(raw, `"passages"`))
				require.Len(t, doc.Rows, 3-start)
				for j, row := range doc.Rows {
					require.Equal(t, doc.Passages[j].ID, row.ID)
					require.Equal(t, []string{roles, vip}[start-1+j], row.Text)
					require.Contains(t, doc.Passages[j].Text, row.Text)
				}
			} else {
				require.Empty(t, doc.Rows)
			}
		}
		return ask("purpose", "要核对哪台设备？"), nil
	})
	s := open(t, c)
	for user, q := range map[string]string{
		"install": "两台 NSAG 还没接线，准备首次组热备，业务口该怎么安排？",
		"compare": "NSAG 还没接线，热备与自负载怎么选？",
		"fault":   "NSAG 热备已建，VIP 不漂移，怎么办？",
		"negated": "NSAG 还没接线，这次不做热备，需要备几根线？",
		"repair":  "NSAG 热备已建，备用节点还没接线，有故障如何恢复？",
	} {
		receive(t, s, message("q"+user, user, q, 100))
		process(t, s)
		deliver(t, s, "sent")
	}
	require.Len(t, focused, 2)
	require.Len(t, focused[0].Sources, 2)
	require.Equal(t, focused[0].Sources[1:], focused[1].Sources)
	for _, digest := range focused[0].Sources {
		require.Regexp(t, "^[a-f0-9]{16}$", digest)
	}
}

func TestDeploymentEmptyQuestionRetriesOnlyInCurrentScope(t *testing.T) {
	const question = "两台 NSAG 7.0.28.9 还没接线，目标是首次组热备。进场前要留哪些接口和地址？怎样避免组建时影响原有业务？"
	const topic = "热备模式 部署介绍 首次组建"
	const management = "| 管理口 | 管理 | 否 | 管理口 IP 必须是真实网卡 IP，不应配置为 VRRP VIP |"
	c := setup(t)
	c.ComposeGuidance, c.Products = true, pair(t)
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	doc := func(id, version string) retrieval.Item {
		return retrieval.Item{ID: id, DocumentID: id, GitPath: id + ".md", Title: topic, Content: topic, Original: topic,
			Revision: "r", Approved: true, Scope: catalog.Scope{Include: []string{version}}}
	}
	first := doc("on-site", "7.0.28.9")
	first.Original += "\n| 热备 `HOTSPARE` | 一台承载业务，另一台待命 | VRRP + VIP 漂移 |\n| 热备 | 心跳 Redis VIP 和业务 VIP 由 VRRP 接管 |\n" + strings.Repeat(" ", 14900)
	second := first
	second.ID, second.Original, second.Content = "interfaces", management, management
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: []retrieval.Item{first, second, doc("other-version", "7.0.21.27")}},
		{KBID: "other", Scope: all, Items: []retrieval.Item{doc("other-kb", "7.0.28.9")}},
	}}})
	require.NoError(t, err)
	var lookups []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "deployment_lookup" || d.Stage == "interface_lookup" {
			lookups = append(lookups, d.Stage+"/"+d.Outcome)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		search := func(term, purpose string) []retrieval.Evidence {
			var result retrieval.Result
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": term, "purpose": purpose})
			require.NoError(t, json.Unmarshal([]byte(raw), &result))
			return result.Evidence
		}
		require.Empty(t, search("另一个故障的定位词", "answer"))
		require.Empty(t, search(question, "identify"))
		require.Empty(t, lookups)
		hits := search(question, "answer")
		require.Len(t, hits, 1)
		require.Equal(t, "on-site", hits[0].DocumentID)
		require.True(t, hits[0].Readable)
		require.Len(t, search(topic, "answer"), 1)
		var page struct {
			Interface struct {
				ID   string `json:"evidence_id"`
				Text string
			} `json:"interface_passage"`
		}
		raw := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": hits[0].DocumentID, "start": 1})
		require.NoError(t, json.Unmarshal([]byte(raw), &page))
		require.Equal(t, management, page.Interface.Text)
		r := guide(page.Interface.ID)
		r.AnswerItems[0].Text = "**管理口 IP 必须是真实网卡 IP，不应配置为 VRRP VIP。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("q", "u", question, 100))
	process(t, s)
	require.Equal(t, []string{"deployment_lookup/matched", "interface_lookup/matched"}, lookups)
	require.True(t, deliver(t, s, "sent").Composed)
}

func TestDeploymentInterfaceSupplementPreservesPageAndScope(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance, c.Products = true, pair(t)
	now := time.UnixMilli(1000)
	c.Clock = func() time.Time { return now }
	picture := func(id, part string) a.PublishedImage {
		return a.PublishedImage{ID: id, ProductID: "nsag", SourceRef: "kb/" + part, Revision: "r", Expires: now.Add(time.Minute), Data: pngData(t, 5)}
	}
	expired, stale, foreign := picture("expired", "b"), picture("stale", "b"), picture("foreign", "b")
	expired.Expires, stale.Revision, foreign.ProductID = now, "previous", "aisg"
	c.ReplyImages = []a.PublishedImage{
		picture("roles", "a"), picture("address", "b"), picture("interface", "b"),
		picture("other-section", "c"), picture("other-version", "d"), expired, stale, foreign,
	}
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	const table = "双机部署\n| 热备 `HOTSPARE` | 一台承载业务，另一台待命 | VRRP + VIP 漂移 |\n| 热备 | 心跳 Redis VIP 和业务 VIP 由 VRRP 接管 |\n"
	const mgmt = "| 管理口 | 管理 | 否 | 管理口 IP 必须是真实网卡 IP，不应配置为 VRRP VIP |"
	var docs []retrieval.Item
	for i, text := range []string{table + strings.Repeat(" ", 15000-len(table)), mgmt, "下一页其他段落", "不在当前版本范围"} {
		scope := all
		if i == 3 {
			scope = catalog.Scope{Include: []string{"7.0.21.27"}}
		}
		docs = append(docs, retrieval.Item{ID: string(rune('a' + i)), DocumentID: "ha", GitPath: "ha.md", Title: "双机部署", Content: strings.TrimSpace(text), Original: text, Revision: "r", Approved: true, Scope: scope})
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: docs}}}})
	require.NoError(t, err)
	var lookups int
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "interface_lookup" {
			require.Equal(t, "matched", d.Outcome)
			lookups++
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "双机部署"})), &hits))
		require.NotEmpty(t, hits.Evidence)
		type part struct {
			ID   string `json:"evidence_id"`
			Text string
		}
		var extraID string
		var selected []string
		for _, start := range []int{1, 1, 2} {
			var page struct {
				Next      int    `json:"next_start"`
				Rows      []part `json:"matching_rows"`
				Passages  []part
				Interface *part               `json:"interface_passage"`
				Images    map[string][]string `json:"images_by_evidence"`
			}
			raw := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": hits.Evidence[0].DocumentID, "start": start})
			require.NoError(t, json.Unmarshal([]byte(raw), &page))
			require.NotContains(t, raw, "不在当前版本范围")
			want := map[string][]string{}
			if start == 1 {
				require.Len(t, page.Rows, 2)
				require.Len(t, page.Passages, 1)
				want[page.Passages[0].ID] = []string{"roles"}
				require.Equal(t, 2, page.Next)
				require.NotContains(t, raw, "下一页其他段落")
				if extraID == "" {
					require.NotNil(t, page.Interface)
					require.Equal(t, mgmt, page.Interface.Text)
					extraID = page.Interface.ID
					require.NotEmpty(t, extraID)
					want[extraID] = []string{"address", "interface"}
				} else {
					require.Nil(t, page.Interface)
				}
			} else {
				require.Nil(t, page.Interface)
				require.Len(t, page.Passages, 2)
				require.Equal(t, extraID, page.Passages[0].ID)
				want[extraID] = []string{"address", "interface"}
				want[page.Passages[1].ID] = []string{"other-section"}
				selected = page.Images[extraID]
			}
			require.Equal(t, want, page.Images)
		}
		r := guide(extraID)
		r.Images = selected
		r.AnswerItems[0].Text = "**管理口 IP 必须是真实网卡 IP，不应配置为 VRRP VIP。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("q", "u", "两台 NSAG 7.0.28.9 首次组热备，接线和地址怎么安排？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.True(t, d.Composed)
	require.Len(t, d.Images, 2)
	require.Equal(t, 1, lookups)
}

func TestDeploymentInterfaceFromSearchPositionStaysInChapter(t *testing.T) {
	const role = "| 热备 `HOTSPARE` | 一台承载业务，另一台待命 | VRRP + VIP 漂移 |\n"
	const vip = "| 热备 | 心跳 Redis VIP 和业务 VIP 由 VRRP 接管 |\n"
	const mgmt = "| 管理口 | 管理 | 否 | 管理口 IP 必须是真实网卡 IP，不应配置为 VRRP VIP |"
	for _, tc := range []struct {
		name, betweenRows, next string
		want                    bool
	}{
		{"same chapter", "### 2.3.3 模式变更\n", "```bash\n# 宿主机路径\n```\n### 2.4 端口边界\n", true},
		{"another chapter after rows", "", "## 3. 故障处理\n", false},
		{"another chapter between rows", "## 3. 其他部署\n", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.ComposeGuidance, c.Products = true, pair(t)
			all := catalog.Scope{All: true}
			c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
			body := "## 2. 核心组件\n### 2.3 集群模式\n" + role + tc.betweenRows + vip
			body += strings.Repeat("x", 14999-len(body)) + "\n"
			var docs []retrieval.Item
			for i, original := range []string{"序言\n", "说明\n", "简介\n", "## 1. 概况\n", body, tc.next + mgmt, "\n## 4. 其他章节"} {
				docs = append(docs, retrieval.Item{ID: string(rune('a' + i)), DocumentID: "ha", GitPath: "ha.md", Title: "双机部署", Content: original, Original: original, Approved: true, Scope: all, Revision: "r"})
			}
			var err error
			c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{KBID: "kb", Scope: all, Items: docs}}}})
			require.NoError(t, err)
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				var hits retrieval.Result
				require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "双机部署"})), &hits))
				require.NotEmpty(t, hits.Evidence)
				raw := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": hits.Evidence[0].DocumentID, "start": 5})
				var page struct {
					Next      int                    `json:"next_start"`
					Interface *struct{ Text string } `json:"interface_passage"`
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &page))
				require.Contains(t, raw, `"previous_start":4`)
				require.Equal(t, 6, page.Next)
				require.NotContains(t, raw, "其他章节")
				if tc.want {
					require.NotNil(t, page.Interface)
					require.Contains(t, page.Interface.Text, mgmt)
				} else {
					require.Nil(t, page.Interface)
				}
				return ask("purpose", "哪台在承载业务？"), nil
			})
			s := open(t, c)
			receive(t, s, message("q", "u", "两台 NSAG 7.0.29.2 还没接线，目标是首次组热备。进场前要留哪些接口和地址？怎样避免组建时影响原有业务？", 100))
			process(t, s)
			deliver(t, s, "sent")
		})
	}
}

func TestPublishedGitSearchProjectsHitsAndLeads(t *testing.T) {
	const kb = "11111111-2222-3333-4444-555555555555"
	c := setup(t)
	c.ComposeGuidance, c.Products = true, pair(t)
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: kb, Scope: all}}
	items := make([]retrieval.Item, 10)
	for i := range items {
		n := strconv.Itoa(i)
		text := "核对诊断日志。" + strings.Repeat("日志记录。", 60)
		items[i] = retrieval.Item{ID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeee" + n, Title: "诊断日志" + n,
			DocumentID: "document" + n, GitPath: n + ".md", GitPart: 1, Revision: strings.Repeat(n, 64),
			Content: text, Original: text, Approved: true, Scope: all}
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: kb, Scope: all, Items: items}}}})
	require.NoError(t, err)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "诊断日志"})
		var result retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &result))
		t.Logf("search reply bytes=%d evidence=%d leads=%d", len(raw), len(result.Evidence), len(result.Leads))
		require.NotEmpty(t, result.Evidence)
		require.NotEmpty(t, result.Leads)
		hit := result.Evidence[0]
		require.Regexp(t, "^ev_[0-9]{15}$", hit.ID)
		require.Equal(t, items[0].Content, hit.Excerpt)
		lead := result.Leads[0]
		require.Empty(t, lead.ID)
		require.Empty(t, lead.Excerpt)
		for _, e := range []retrieval.Evidence{hit, lead} {
			require.True(t, e.Readable)
			require.Equal(t, 1, e.MatchStart)
			require.Equal(t, "all", e.ApplicableTo)
			page := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": e.DocumentID, "start": e.MatchStart})
			require.Contains(t, page, "核对诊断日志")
		}
		for _, key := range []string{"source_ref", "source_revision", "matched_by", kb, items[0].ID, items[0].Revision} {
			require.False(t, strings.Contains(raw, key), "internal metadata %s", key)
		}
		r := guide(hit.ID)
		r.AnswerItems[0].Text = "**核对诊断日志。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("project", "one", "NSAG 诊断日志怎么查？", 100))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "核对诊断日志")
}

func TestPublishedDocumentAndLinkedEvidenceInOneTurn(t *testing.T) {
	t.Run("legacy", func(t *testing.T) { checkPublishedLinks(t, false) })
	t.Run("redacted", func(t *testing.T) { checkPublishedLinks(t, true) })
}

func checkPublishedLinks(t *testing.T, redacted bool) {
	c := setup(t)
	c.ReplyImages = []a.PublishedImage{
		{ID: "linked-image", ProductID: "nsag", SourceRef: "kb/other", Revision: "r", Data: pngData(t, 7), Expires: time.Now().Add(time.Hour)},
	}
	var read [][]string
	var cited []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "read_document":
			if d.Outcome == "ok" {
				read = append(read, d.Sources)
			}
		case "guidance":
			if d.Outcome == "accepted" {
				cited = d.Sources
			}
		}
	}
	c.ComposeGuidance = true
	c.Products = pair(t)
	all := catalog.Scope{All: true}
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: all}}
	doc := func(id, doc, path, content string) retrieval.Item {
		return retrieval.Item{ID: id, DocumentID: doc, Title: doc + ".md", Content: content, GitPath: path, Original: content, Scope: all, Approved: true, Revision: "r"}
	}
	menu := doc("first", "console", "Console/menu.md", "进入自定义 Host 字段。\n")
	publish := doc("second", "console", "Console/menu.md", "自定义 Host 字段保存后核对目标节点是否接收。见[运行侧](../TRP/check%20host.md#result)、[不适用](../TRP/old.md)、[外部](https://example.test/x.md)、[跨库](../TRP/cross.md)。")
	linked := doc("other", "trp", "TRP/check host.md", "复测原请求并核对实收 Host。")
	older := doc("old", "deprecated", "TRP/old.md", "旧版内部操作。")
	older.Scope = catalog.Scope{Include: []string{"7.1.0"}}
	extra := doc("extra", "secret", "TRP/cross.md", "别库资料。")
	if redacted {
		menu.GitLinks = []gitlinks.Link{
			{Target: gitlinks.Key(linked.GitPath)},
			{Target: gitlinks.Key(older.GitPath)},
			{Target: gitlinks.Key(extra.GitPath)},
		}
		publish.Content = "自定义 Host 字段保存后核对目标节点是否接收。见[运行侧](../TRP/【已隐藏】、[外部](【已隐藏】。\n另见[完整链接](other.md) 或仅供说明的[示例](example/【已隐藏】.md)。"
		publish.Original = publish.Content
	}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{
		{KBID: "kb", Scope: all, Items: []retrieval.Item{menu, publish, linked, older}}, {KBID: "kb2", Scope: all, Items: []retrieval.Item{extra}},
	}}})
	require.NoError(t, err)
	var oldRef string
	rejectDraft := false
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair && rejectDraft {
			return ask("purpose", "请提供使用场景。"), nil
		}
		require.False(t, in.Repair)
		get := func(id string) string {
			return toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": id})
		}
		if oldRef != "" {
			require.Equal(t, "error", get(oldRef))
			return ask("purpose", "请提供使用场景。"), nil
		}
		var hits retrieval.Result
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "自定义 Host 字段"})
		require.NoError(t, json.Unmarshal([]byte(raw), &hits), raw)
		require.NotEmpty(t, hits.Evidence)
		count := 0
		for _, hit := range hits.Evidence {
			require.Regexp(t, "^ev_[0-9]{15}$", hit.ID, "distinguish a citation from the document handle")
			if hit.DocumentID == "console" {
				count++
			}
		}
		require.Equal(t, 1, count, "search should return one navigation entry per readable Git document")
		oldRef = hits.Evidence[0].DocumentID
		type page struct {
			Images   map[string][]string `json:"images_by_evidence"`
			Passages []struct {
				ID   string `json:"evidence_id"`
				Text string `json:"text"`
			} `json:"passages"`
			Related []struct {
				ID    string `json:"document_id"`
				Title string
			} `json:"related_documents"`
		}
		var first, second page
		raw = get(oldRef)
		require.NoError(t, json.Unmarshal([]byte(raw), &first), raw)
		require.NotContains(t, raw, "images_by_evidence", "a related title is not an opened passage")
		require.Len(t, first.Passages, 2)
		require.Regexp(t, "^ev_[0-9]{15}$", first.Passages[0].ID)
		var repeated page
		require.NoError(t, json.Unmarshal([]byte(get(oldRef)), &repeated))
		require.Equal(t, first.Passages, repeated.Passages)
		require.NotEqual(t, first.Passages[0].ID, first.Passages[1].ID)
		require.Equal(t, menu.Content, first.Passages[0].Text)
		require.Contains(t, first.Passages[1].Text, "核对目标节点是否接收")
		if redacted {
			require.Contains(t, first.Passages[1].Text, "见[运行侧]【已隐藏】、[外部]【已隐藏】。\n另见[完整链接](other.md) 或仅供说明的[示例](example/【已隐藏】.md)。")
			require.NotContains(t, raw, gitlinks.Key(linked.GitPath))
		}
		require.NotContains(t, raw, "https://")
		require.Len(t, first.Related, 1)
		require.Equal(t, "trp.md", first.Related[0].Title)
		raw = get(first.Related[0].ID)
		require.NoError(t, json.Unmarshal([]byte(raw), &second), raw)
		require.Len(t, second.Passages, 1)
		require.Equal(t, map[string][]string{second.Passages[0].ID: {"linked-image"}}, second.Images)
		require.Equal(t, linked.Content, second.Passages[0].Text)
		r := guide(first.Passages[1].ID)
		if rejectDraft {
			r.AnswerItems[0].Text = "**核对目标节点是否接收。** https://example.test/x"
			return r, nil
		}
		r.AnswerItems[0].EvidenceIDs = append(r.AnswerItems[0].EvidenceIDs, second.Passages[0].ID)
		r.AnswerItems[0].Text = "**核对目标节点是否接收。**\n\n复测原请求并核对实收 Host。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("first", "one", "NSAG 7.0.29.2 自定义 Host 配置如何验证？", 100))
	process(t, s)
	msg := deliver(t, s, "sent")
	require.True(t, msg.Composed)
	require.True(t, strings.HasSuffix(msg.Text, "〔nsag · console.md、trp.md〕"), msg.Text)
	require.Len(t, read, 3)
	require.Equal(t, []string{read[0][1], read[2][0]}, cited, "trace only the two cited passages, not every page read")
	for _, ref := range cited {
		require.Regexp(t, "^[0-9a-f]{16}$", ref)
	}
	receive(t, s, message("next", "other", "NSAG 7.0.29.2 后续", 200))
	process(t, s)
	deliver(t, s, "sent")
	oldRef, rejectDraft = "", true
	receive(t, s, message("third", "another", "NSAG 7.0.29.2 自定义 Host 字段在哪里？", 300))
	process(t, s)
	fallback := deliver(t, s, "sent")
	require.False(t, fallback.Composed)
	require.NotEmpty(t, fallback.Text)
	require.NotContains(t, fallback.Text, "https://")
	require.NotContains(t, fallback.Text, "../TRP")
}
