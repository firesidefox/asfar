package aftersales_test

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/clientkb"
	"github.com/firesidefox/asfar/internal/aftersales/clientsource"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

type testClientKB struct{}

func (testClientKB) Search(_ context.Context, product, query string, _ int) ([]clientkb.Hit, error) {
	if product == "" || query == "错库" {
		product = "sslclient"
	}
	hits := []clientkb.Hit{{ID: "manual", Product: product, Kind: "support", Answerable: true}, {ID: "hint", Product: product, Kind: "history"}}
	switch query {
	case "无匹配":
		return nil, nil
	case "仅历史":
		return hits[1:], nil
	case "连接 ERR_DEMO_36":
		hits[0].MatchStart = 3
		hits[1].MatchStart = 3
	case "客户端连接状态", "错误页面":
		hits[0].MatchStart, hits[0].Excerpt = 3, query
	case "客户端 连接状态", "客户端 连接 状态", "客户 端 连接状态":
		hits[0].MatchStart, hits[0].Excerpt = 3, "客户端连接状态"
	case "多个页面":
		hits[0].MatchStart, hits[0].Excerpt = 3, query
		hits[1] = hits[0]
		hits[1].ID = "second"
	}
	return hits, nil
}
func (s testClientKB) Read(ctx context.Context, product, id string, start int) (clientkb.Page, error) {
	hits, _ := s.Search(ctx, product, "", 2)
	h := hits[0]
	if id == "hint" {
		h = hits[1]
	}
	h.Title = "客户端现场检查"
	if start == 3 {
		return clientkb.Page{Hit: h, Text: "检查客户端连接状态。", Next: 4}, nil
	}
	if start > 4 {
		return clientkb.Page{}, context.Canceled
	}
	return clientkb.Page{Hit: h, Text: "先检查客户端的实际连接状态。请在二次认证时检查提示。"}, nil
}

func scopedClient(t *testing.T) a.Config {
	return scopedClientWithScope(t, catalog.Scope{Include: []string{"7.0.29.2"}})
}

func scopedClientWithScope(t *testing.T, scope catalog.Scope) a.Config {
	t.Helper()
	c := setup(t)
	c.ComposeGuidance = true
	c.ClientKnowledge = testClientKB{}
	c.Products = pair(t)
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "kb", Scope: scope}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{
		KBID: "kb", Scope: scope, GitReferences: map[string]string{"AGENTS.md": "指南"},
		Items: []retrieval.Item{{ID: "chunk", DocumentID: "doc", Approved: true, Revision: "1", Title: "检测", Content: "查证。", Scope: scope, GitPath: "00_产品事实/检测.md", Original: "查证。"}},
	}}}})
	require.NoError(t, err)
	return c
}

func TestClientGuidanceRequiresScopedRead(t *testing.T) {
	c := scopedClient(t)
	var stages []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "client_search" || d.Stage == "client_read" {
			stages = append(stages, d.Origin+"/"+d.Stage+" "+d.Outcome)
		}
	}
	allowed := true
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		read := func(client, id string) string {
			return toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": client, "id": id})
		}
		require.Equal(t, "error", read("sslclient", "manual"))
		search := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "连接"})
		if !allowed {
			require.Equal(t, "error", search)
			return ask("version", "请确认版本。"), nil
		}
		require.Contains(t, search, "manual")
		require.NotContains(t, search, "evidence_id")
		for _, query := range []string{"仅历史", "无匹配"} {
			raw := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": query})
			require.NotContains(t, raw, "evidence_id")
		}
		require.Equal(t, "error", read("oneconnect", "manual"))
		raw := read("sslclient", "hint")
		require.NotContains(t, raw, "evidence_id")
		var lead struct {
			ReferenceOnly bool   `json:"reference_only"`
			NextStep      string `json:"next_step"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &lead))
		require.True(t, lead.ReferenceOnly)
		for _, part := range []string{"answerable=true", "read_client_document", "search_product_knowledge", "read_document", "clarify"} {
			require.Contains(t, lead.NextStep, part)
		}
		var doc struct {
			ID string `json:"evidence_id"`
		}
		raw = read("sslclient", "manual")
		require.NotContains(t, raw, "next_step")
		require.NoError(t, json.Unmarshal([]byte(raw), &doc))
		require.NotEmpty(t, doc.ID)
		r := guide(doc.ID)
		r.AnswerItems[0].Text = "**先检查客户端的实际连接状态。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("first", "one", "NSAG 7.0.29.2 SSLClient 如何检查连接？", 100))
	process(t, s)
	answer := deliver(t, s, "sent")
	require.True(t, answer.Composed)
	require.Contains(t, answer.Text, "客户端现场检查")
	require.Equal(t, []string{"mcp/client_search guidance_found", "mcp/client_search leads_only", "mcp/client_search empty", "mcp/client_read reference_only", "mcp/client_read ok"}, stages)
	allowed = false
	receive(t, s, message("second", "two", "NSAG 7.0.28.2 SSLClient 如何检查连接？", 200))
	process(t, s)
	deliver(t, s, "sent")
}

func TestClientAnswerMustFitOpenedClient(t *testing.T) {
	for _, tc := range []struct {
		subject, label string
		valid          bool
	}{
		{"SSLClient", "OneConnect", false},
		{"SSLClient", "One Connect", false},
		{"SSL Client", "SSLProxy", false},
		{"SSLClient", "SSLClient 和 OneConnect", false},
		{"SSLClient", "SSL Client", true},
		{"SSLClient", "现场核对", true},
		{"SSLClient，不要查 OneConnect。", "OneConnect", false},
		{"SSLClient，不要查 OneConnect。", "现场核对", true},
	} {
		t.Run(tc.label, func(t *testing.T) {
			c := scopedClient(t)
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if in.Repair {
					return codex.Result{}, codex.ErrResult
				}
				search := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "连接"})
				require.Contains(t, search, "manual")
				var doc struct {
					ID string `json:"evidence_id"`
				}
				raw := toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": "sslclient", "id": "manual"})
				require.NoError(t, json.Unmarshal([]byte(raw), &doc))
				require.NotEmpty(t, doc.ID)
				r := guide(doc.ID)
				r.AnswerItems[0].Text = "**" + tc.label + "：先检查客户端的实际连接状态。**"
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("m", "one", "NSAG 7.0.29.2 "+tc.subject+" 如何检查连接？", 100))
			process(t, s)
			reply := deliver(t, s, "sent")
			require.Equal(t, tc.valid, strings.Contains(reply.Text, tc.label+"：先检查客户端"), reply.Text)
			if tc.valid {
				require.Contains(t, reply.Text, "客户端现场检查")
			}
		})
	}
}

func TestClientReferenceIDCannotAuthorizeAnswer(t *testing.T) {
	c := scopedClient(t)
	rejections := verificationLog(&c)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		search := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "连接"})
		require.Contains(t, search, "manual")
		page := toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": "sslclient", "id": "hint"})
		require.Contains(t, page, `"reference_only":true`)
		r := guide("hint")
		r.AnswerItems[0].Text = "**不能发送这条草稿。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("first", "one", "NSAG 7.0.29.2 SSLClient 如何检查连接？", 100))
	_, err := s.Process(t.Context())
	require.ErrorIs(t, err, a.ErrUnverified)
	require.Equal(t, []string{"evidence_format"}, rejections())
	reply := deliver(t, s, "sent")
	require.False(t, reply.Composed)
	require.NotContains(t, reply.Text, "草稿")
	require.NotContains(t, reply.Text, "hint")
}

func TestExplicitClientTopicUsesOnlyExactOriginal(t *testing.T) {
	const report = "NSAG 7.0.29.2 SSLClient 请查客户端知识库里的“客户端连接状态”"
	for _, tc := range []struct {
		subject string
		want    bool
	}{
		{report, true},
		{"NSAG 7.0.29.2 请查客户端知识库里的“SSLClient 客户端连接状态”", true},
		{"NSAG 7.0.29.2 请查客户端知识库里的“ssl Client：客户端 连接状态”", true},
		{"NSAG 7.0.29.2 SSLClient 请查客户端知识库里的“OneConnect 客户端连接状态”", false},
		{"NSAG 7.0.29.2 只查 SSLClient，请查客户端知识库里的“OneConnect 客户端连接状态”", false},
		{"NSAG 7.0.29.2 不要查 SSLClient。请查客户端知识库里的“SSLClient 客户端连接状态”", false},
		{"NSAG 7.0.29.2 SSLClient 请查客户端知识库里的“SSLClient_客户端连接状态”", false},
		{"NSAG 7.0.29.2 请查客户端知识库里的“SSLClient 错误页面”", false},
		{"NSAG 7.0.29.2 请查客户端知识库里的“SSLClient 多个页面”", false},
		{strings.Replace(report, "客户端连接状态", "客户端 连接状态", 1), true},
		{strings.Replace(report, "客户端连接状态", "客户端 连接 状态", 1), true},
		{strings.Replace(report, "客户端连接状态", "客户 端 连接状态", 1), false},
		{strings.Replace(report, "客户端连接状态", "错误页面", 1), false},
		{strings.Replace(report, "客户端连接状态", "多个页面", 1), false},
		{strings.Replace(report, "客户端连接状态", "仅历史", 1), false},
		{strings.Replace(report, "7.0.29.2", "7.0.28.2", 1), false},
		{strings.Replace(report, "请查", "不用查", 1), false},
		{report + "，One Connect 先别查", true},
		{report + "；日志中的 OneConnect 2.2.0 只是对照环境。", true},
		{report + "，再对比 SSLProxy", false},
		{report + "，请转研", false},
		{report + "，看工单 #321", false},
	} {
		t.Run(tc.subject, func(t *testing.T) {
			c := scopedClient(t)
			var stages []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "client_read" {
					stages = append(stages, d.Origin+"/"+d.Outcome)
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				var p struct {
					Manual []struct {
						ID   string `json:"evidence_id"`
						Text string `json:"passage"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				if !tc.want {
					require.Empty(t, p.Manual)
					return ask("purpose", "请提供具体现场现象。"), nil
				}
				require.Len(t, p.Manual, 1)
				require.NotEmpty(t, p.Manual[0].ID)
				require.Equal(t, "检查客户端连接状态。", p.Manual[0].Text)
				r := guide(p.Manual[0].ID)
				r.AnswerItems[0].Text = "**检查客户端连接状态。**"
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("q", "one", tc.subject, 100))
			process(t, s)
			d := deliver(t, s, "sent")
			if tc.want {
				require.Equal(t, []string{"host/ok"}, stages)
				require.Contains(t, d.Text, "sslclient · 客户端现场检查")
			} else if strings.Contains(tc.subject, "错误页面") {
				require.Equal(t, []string{"host/unavailable"}, stages)
			} else {
				require.Empty(t, stages)
			}
		})
	}
}

func TestClientRepairKeepsClientPageAndOmitsMenuInstructions(t *testing.T) {
	for _, bad := range []string{"请执行 `ip rule`。", "\n\n```text\nip rule\n```", "来源：现场。", "客户端版本为 7.0.29.2。"} {
		t.Run(bad, func(t *testing.T) {
			c := scopedClient(t)
			c.Timeout = time.Minute
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				var p struct {
					Manual []struct {
						ID   string `json:"evidence_id"`
						Text string `json:"passage"`
					}
					Hint string `json:"repair_hint"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Len(t, p.Manual, 1)
				require.Equal(t, "检查客户端连接状态。", p.Manual[0].Text)
				r := guide(p.Manual[0].ID)
				r.AnswerItems[0].Text = "**检查客户端连接状态。**"
				if in.Repair {
					require.Contains(t, p.Hint, "客户端")
					require.Contains(t, p.Hint, "网关版本")
					require.NotContains(t, p.Hint, "菜单路径")
				} else {
					r.AnswerItems[0].Text += " " + bad
				}
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("q", "one", "NSAG 7.0.29.2 SSLClient 请查客户端手册里的“客户端连接状态”", 100))
			process(t, s)
			d := deliver(t, s, "sent")
			require.Contains(t, d.Text, "检查客户端连接状态。")
			require.NotContains(t, d.Text, bad)
		})
	}
}

func TestClientMatchedPageRequiresScopedRead(t *testing.T) {
	c := scopedClient(t)
	var recommended, opened, selected []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage + "/" + d.Outcome {
		case "client_match/later_page":
			recommended = append(recommended, d.Sources...)
		case "client_read/ok":
			opened = append(opened, d.Sources...)
		case "guidance/accepted":
			selected = append(selected, d.Sources...)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		args := map[string]any{"product_id": "nsag", "client": "sslclient", "id": "manual", "start": 3}
		read := func() string { return toolResult(t, in, "read_client_document", args) }
		require.Equal(t, "error", read())
		search := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "连接 ERR_DEMO_36"})
		require.NotContains(t, search, "evidence_id")
		var hits []clientkb.Hit
		require.NoError(t, json.Unmarshal([]byte(search), &hits))
		require.Len(t, hits, 2)
		require.Equal(t, 3, hits[0].MatchStart)
		args["version"] = "7.0.28.2"
		require.Equal(t, "error", read())
		delete(args, "version")
		for _, start := range []any{0, 3.5, "invalid", 5} {
			args["start"] = start
			require.Equal(t, "error", read())
		}
		args["id"], args["start"] = hits[1].ID, hits[1].MatchStart
		lead := read()
		require.Contains(t, lead, `"reference_only":true`)
		require.NotContains(t, lead, "evidence_id")
		args["id"], args["start"] = hits[0].ID, hits[0].MatchStart
		type result struct {
			ID   string `json:"evidence_id"`
			Page clientkb.Page
		}
		var match, next, first result
		raw := read()
		require.NoError(t, json.Unmarshal([]byte(raw), &match))
		require.NotEmpty(t, match.ID)
		require.Equal(t, "检查客户端连接状态。", match.Page.Text)
		require.Equal(t, 4, match.Page.Next)
		require.Equal(t, raw, read())
		args["start"] = match.Page.Next
		require.NoError(t, json.Unmarshal([]byte(read()), &next))
		require.Zero(t, next.Page.Next)
		require.NotEmpty(t, next.ID)
		require.NotEqual(t, match.ID, next.ID)
		delete(args, "start")
		require.NoError(t, json.Unmarshal([]byte(read()), &first))
		require.NotEqual(t, match.ID, first.ID)
		args["start"] = 1
		require.Contains(t, read(), first.ID)
		r := guide(match.ID)
		r.AnswerItems[0].Text = "**检查客户端连接状态。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("q", "one", "NSAG 7.0.29.2 SSLClient 连接 ERR_DEMO_36 如何检查？", 100))
	process(t, s)
	require.True(t, deliver(t, s, "sent").Composed)
	require.Len(t, recommended, 1, "skip the lead even though it also matched page three")
	require.Equal(t, recommended, selected)
	require.Equal(t, recommended[0], opened[0])
	require.Equal(t, opened[0], opened[1])
	require.NotEqual(t, opened[0], opened[2])
	require.NotEqual(t, opened[0], opened[3])
}

// Exercise the actual publication, page boundaries, citation and delivery.
// The runtime double is given only the question and the MCP responses.
func TestPublishedNSAGClientPages(t *testing.T) {
	path := os.Getenv("WEKNORA_CLIENTKB_TEST_DB")
	if path == "" {
		t.Skip("set WEKNORA_CLIENTKB_TEST_DB to inspect client pages")
	}
	pilot := publishedPilot(t)
	kb, err := clientkb.Open(path)
	require.NoError(t, err)
	defer kb.Close()
	for _, name := range []string{"SSLClient", "OneConnect"} {
		t.Run("quoted-client-"+name, func(t *testing.T) {
			var pages, sources []string
			for _, report := range []string{
				"NSAG 7.0.29.2 " + name + " 请查客户端资料里的“客户端连接状态”",
				"NSAG 7.0.29.2 请查客户端资料里的“" + name + " 客户端连接状态”",
			} {
				c := pilot(t)
				c.ClientKnowledge = kb
				c.Observe = func(d a.Diagnostic) {
					if d.Origin == "host" && d.Stage == "client_read" && d.Outcome == "ok" {
						sources = append(sources, d.Sources...)
					}
				}
				c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
					require.False(t, in.Repair)
					var p struct {
						Manual []struct {
							ID   string `json:"evidence_id"`
							Text string `json:"passage"`
						}
					}
					require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
					require.Len(t, p.Manual, 1)
					m := p.Manual[0]
					require.NotEmpty(t, m.ID)
					require.True(t, strings.Contains(m.Text, "客户端连接状态"))
					pages = append(pages, m.Text)
					r := guide(m.ID)
					r.AnswerItems[0].Text = "**客户端连接状态。**"
					return r, nil
				})
				s := open(t, c)
				receive(t, s, message("q", "one", report, c.Clock().UnixMilli()))
				process(t, s)
				d := deliver(t, s, "sent")
				require.Contains(t, d.Text, "〔nsag · "+strings.ToLower(name)+" · ")
			}
			require.Len(t, sources, 2)
			require.Equal(t, sources[0], sources[1])
			require.Len(t, pages, 2)
			require.True(t, pages[0] == pages[1], "expected the same original page")
		})
	}
	t.Run("scoped-catalog", func(t *testing.T) {
		c := pilot(t)
		c.ClientKnowledge = kb
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			require.False(t, in.Repair)
			var p struct {
				Manual []struct {
					ID   string `json:"evidence_id"`
					Text string `json:"passage"`
				}
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
			require.Len(t, p.Manual, 1)
			require.Contains(t, p.Manual[0].Text, "证书验证记录")
			require.Contains(t, p.Manual[0].Text, "TCP/TLS 成功不等于用户认证成功")
			r := guide(p.Manual[0].ID)
			r.AnswerItems[0].Text = "**TCP/TLS 成功不等于用户认证成功。** 请核对准确认证方式、错误和时间，对照会话或证书验证记录。"
			return r, nil
		})
		s := open(t, c)
		receive(t, s, message("catalog", "one", "NSAG 7.0.29.2，OneConnect 请查客户端资料里的“证书 验证”。TCP/TLS 成功就说明认证成功吗？", c.Clock().UnixMilli()))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, "TCP/TLS 成功不等于用户认证成功")
		require.Contains(t, d.Text, "〔nsag · oneconnect · NSAG对接与客户端服务端边界")
		require.Empty(t, d.AtUserIDs)
	})
	t.Run("log-example", func(t *testing.T) {
		c := pilot(t)
		c.ClientKnowledge = kb
		const report = "NSAG 7.0.29.2 SSLClient 请查客户端知识库里的“客户端连接状态”；日志中的 OneConnect 2.2.0 只是对照环境。"
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			require.False(t, in.Repair)
			var p struct {
				Message string
				Manual  []struct {
					ID   string `json:"evidence_id"`
					Text string `json:"passage"`
				}
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
			require.Equal(t, report, p.Message)
			require.Len(t, p.Manual, 1)
			require.Contains(t, p.Manual[0].Text, "客户端连接状态")
			r := guide(p.Manual[0].ID)
			r.AnswerItems[0].Text = "**客户端连接状态。**"
			return r, nil
		})
		s := open(t, c)
		receive(t, s, message("q", "one", report, c.Clock().UnixMilli()))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, "〔nsag · sslclient · ")
		require.NotContains(t, d.Text, "oneconnect")
	})
	const matrix = "网关版本与客户端版本分别记录"
	for _, tc := range []struct{ client, topic string }{
		{"OneConnect", matrix}, {"SSLClient", matrix}, {"SSLProxy", matrix}, {"SCP", matrix}, {"TBSG", matrix},
		{"OneConnect", "整理双方版本、入口、时间、状态及服务端证据缺口"},
	} {
		t.Run(tc.client, func(t *testing.T) {
			c := pilot(t)
			c.ClientKnowledge = kb
			var suggested, opened, accepted []string
			c.Observe = func(d a.Diagnostic) {
				switch d.Stage + "/" + d.Outcome {
				case "client_match/later_page":
					suggested = append(suggested, d.Sources...)
				case "client_read/ok":
					opened = append(opened, d.Sources...)
				case "guidance/accepted":
					accepted = append(accepted, d.Sources...)
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.False(t, in.Repair)
				var hits []clientkb.Hit
				result := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": tc.topic + " " + tc.client})
				require.NoError(t, json.Unmarshal([]byte(result), &hits))
				i := slices.IndexFunc(hits, func(h clientkb.Hit) bool {
					return h.Answerable && h.MatchStart > 1 && strings.Contains(h.Excerpt, tc.topic)
				})
				require.GreaterOrEqual(t, i, 0)
				h := hits[i]
				require.Equal(t, strings.ToLower(tc.client), h.Product)
				var page struct {
					ID   string `json:"evidence_id"`
					Page clientkb.Page
				}
				raw := toolResult(t, in, "read_client_document", map[string]any{
					"product_id": "nsag", "client": h.Product, "id": h.ID, "start": h.MatchStart,
				})
				require.NoError(t, json.Unmarshal([]byte(raw), &page))
				require.NotEmpty(t, page.ID)
				require.True(t, strings.Contains(page.Page.Text, tc.topic))
				t.Logf("match_start=%d", h.MatchStart)
				r := guide(page.ID)
				r.AnswerItems[0].Text = "**" + tc.topic + "。**"
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("q", "one", "NSAG 7.0.29.2 对接 "+tc.client+" 客户端，现场需要记录哪些信息？", c.Clock().UnixMilli()))
			process(t, s)
			d := deliver(t, s, "sent")
			require.True(t, d.Composed)
			require.Contains(t, d.Text, tc.topic)
			require.Contains(t, d.Text, "〔nsag · "+strings.ToLower(tc.client)+" · ")
			require.Len(t, opened, 1)
			require.Contains(t, suggested, opened[0])
			require.Equal(t, opened, accepted)
			require.Empty(t, d.AtUserIDs)
		})
	}
}

// The client snapshot has only leads for DNS. Check the fallback from a
// scoped client query to the current gateway publication on both turns.
func TestPublishedNSAGClientDNS(t *testing.T) {
	path := os.Getenv("WEKNORA_CLIENTKB_TEST_DB")
	if path == "" {
		t.Skip("set WEKNORA_CLIENTKB_TEST_DB to inspect the client snapshot")
	}
	c := publishedPilot(t)(t)
	kb, err := clientkb.Open(path)
	require.NoError(t, err)
	defer kb.Close()
	c.ClientKnowledge = kb
	turns := fixtureQuestions(t, "SYN-20261220-CLIENT-DNS-001")
	require.Len(t, turns, 2)
	var turn, calls int
	var opened, accepted []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage + "/" + d.Outcome {
		case "read_document/ok":
			opened = append(opened, d.Sources...)
		case "guidance/accepted":
			accepted = append(accepted, d.Sources...)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.False(t, in.Repair)
		var p struct {
			Message  string
			Previous *struct{ Original string } `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Equal(t, turns[turn], p.Message)
		if turn > 0 {
			require.NotNil(t, p.Previous)
			require.Equal(t, turns[0], p.Previous.Original)
		}
		raw := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "DNS"})
		var hits []clientkb.Hit
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.NotEmpty(t, hits)
		for _, h := range hits {
			require.Equal(t, "oneconnect", h.Product)
			require.False(t, h.Answerable)
		}
		raw = toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": "oneconnect", "id": hits[0].ID, "start": max(1, hits[0].MatchStart)})
		require.Contains(t, raw, `"reference_only":true`)
		require.NotContains(t, raw, `"evidence_id"`)
		require.Contains(t, raw, "search_product_knowledge")
		raw = toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "OneConnect DNS"})
		var result retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &result))
		for _, h := range result.Evidence {
			if !h.Readable || h.MatchStart < 1 || !strings.Contains(h.Title, "网关DNS使用指南") {
				continue
			}
			raw = toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": h.DocumentID, "start": h.MatchStart})
			var doc struct {
				Passages []struct {
					ID   string `json:"evidence_id"`
					Text string
				}
			}
			require.NoError(t, json.Unmarshal([]byte(raw), &doc))
			for _, page := range doc.Passages {
				if !strings.Contains(page.Text, "OneConnect") || !strings.Contains(page.Text, "L3VPN") ||
					!strings.Contains(page.Text, "策略") || !strings.Contains(page.Text, "DNS") {
					continue
				}
				if turn == 0 && (!strings.Contains(page.Text, "CIDR") || !strings.Contains(page.Text, "下发自定义地址")) ||
					turn == 1 && (!strings.Contains(page.Text, "实际 DNS") || !strings.Contains(page.Text, "日常查询失败")) {
					continue
				}
				require.NotEmpty(t, page.ID)
				t.Logf("turn %d client_leads=%d Git start=%d", turn+1, len(hits), h.MatchStart)
				answer := guide(page.ID)
				answer.AnswerItems[0].Text = "**只发布 CIDR 资源还不够。** 核对网关 DNS 地址绑定及服务、资源授权，再核对终端策略是否向 OneConnect 下发同一个 DNS 地址。接入 L3VPN 后确认策略应用并实际查询。"
				if turn == 1 {
					answer.AnswerItems[0].Text = "**先检查终端实际 DNS 和策略应用。** 在同一台电脑上对同一域名比较指定网关 DNS 与默认查询的结果，先不要修改本地记录。"
				}
				return answer, nil
			}
		}
		t.Fatal("no applicable original in the published gateway guide")
		return codex.Result{}, nil
	})
	s := open(t, c)
	for i, text := range turns {
		turn, opened, accepted = i, nil, nil
		receive(t, s, message([]string{"first", "follow"}[i], "one", text, c.Clock().UnixMilli()+int64(i)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, []string{"只发布 CIDR 资源还不够", "先检查终端实际 DNS"}[i])
		require.Contains(t, d.Text, "网关DNS使用指南")
		require.Empty(t, d.AtUserIDs)
		require.Len(t, accepted, 1)
		require.Contains(t, opened, accepted[0])
		none(t, s)
	}
	require.Equal(t, 2, calls)
}

func TestPublishedNSAGClientIdentity(t *testing.T) {
	path := os.Getenv("WEKNORA_CLIENTKB_TEST_DB")
	if path == "" {
		t.Skip("set WEKNORA_CLIENTKB_TEST_DB to inspect client pages")
	}
	pilot := publishedPilot(t)
	kb, err := clientkb.Open(path)
	require.NoError(t, err)
	defer kb.Close()
	for _, tc := range []struct {
		client, question, wrong string
		want                    []string
	}{
		{"oneconnect", fixtureQuestions(t, "SYN-20261220-ONECONNECT-IDENTITY-001")[0], "据此现场一定是 OneConnect。",
			[]string{"不唯一对应 OneConnect", "客户端", "平台", "网关版本"}},
		{"tbsg", fixtureQuestions(t, "SYN-20261220-TBSG-GCH-001")[0], "客户端类型为 GCH SSLProxy，由 TBSG 发行。",
			[]string{"不是一个固定版本号或发布渠道", "保留 TBSG 身份", "网关版本"}},
		{"tbsg", "NSAG 7.0.29.2，TBSG 客户端交付单里写的是 GCH。请查客户端知识库里的“GCH 与产品身份”，这是版本号吗？实施记录应该怎么写？", "客户端类型为 GCH SSLProxy，由 TBSG 发行。",
			[]string{"不是一个固定版本号或发布渠道", "保留 TBSG 身份", "网关版本"}},
	} {
		t.Run(tc.client, func(t *testing.T) {
			c := pilot(t)
			c.ClientKnowledge = kb
			var suggested, read, cited []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "client_match" && d.Outcome == "later_page" {
					suggested = append(suggested, d.Sources...)
				}
				if d.Stage == "client_read" && d.Outcome == "ok" {
					read = append(read, d.Sources...)
				}
				if d.Stage == "client_identity" && d.Outcome == "accepted" {
					cited = append(cited, d.Sources...)
				}
			}
			c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
				t.Error("the verified catalog statement should not require the model")
				return codex.Result{}, codex.ErrResult
			})
			s := open(t, c)
			receive(t, s, message("q", "one", tc.question, c.Clock().UnixMilli()))
			process(t, s)
			d := deliver(t, s, "sent")
			require.NotContains(t, d.Text, tc.wrong)
			for _, term := range tc.want {
				require.Contains(t, d.Text, term)
			}
			require.Contains(t, d.Text, "〔nsag · "+tc.client+" · 产品发行平台与对接服务端矩阵〕")
			require.Len(t, read, 1)
			require.Equal(t, suggested, read)
			for _, term := range []string{"实际交付包", "客户端完整产品名", "运行平台", "实际安装版本", "发行渠道", "客户端版本"} {
				require.Contains(t, d.Text, term)
			}
			require.Len(t, cited, 1)
			require.Contains(t, read, cited[0])
			require.True(t, d.Composed)
			require.Empty(t, d.AtUserIDs)
		})
	}
}

type matrixKB struct{ body string }

func (kb matrixKB) Search(_ context.Context, product, _ string, _ int) ([]clientkb.Hit, error) {
	return []clientkb.Hit{{ID: "matrix", Product: product, Title: "产品发行平台与对接服务端矩阵", Kind: "catalog", Answerable: true, MatchStart: 1, Excerpt: kb.body}}, nil
}

func (kb matrixKB) Read(ctx context.Context, product, _ string, _ int) (clientkb.Page, error) {
	hits, _ := kb.Search(ctx, product, "", 1)
	return clientkb.Page{Hit: hits[0], Text: kb.body}, nil
}

func TestClientIdentityKeepsTheActualRequest(t *testing.T) {
	const prefix = "NSAG 7.0.29.2 "
	const identity = "## EDU 与产品身份\n在当前客户端语境中，“EDU/教育版 SSLProxy”指向 SSLProxy 实现与产品资料，不是一个固定版本号或发布渠道。仅有 EDU 字样时结合上下文；TBSG EDU 保留 TBSG 身份，不能改写为 SSLProxy。"
	const relation = "## NSAG 服务端不唯一对应 OneConnect\n不能从“NSAG 网关报错”反推现场使用 OneConnect。\n- 网关版本与客户端版本分别记录。"
	const page = identity + "\n" + relation
	const tagQuestion = "客户端交付包写的是 TBSG EDU。EDU 是版本号吗？"
	const serverQuestion = "只凭网关报错能确定是 OneConnect 客户端吗？"
	const recordQuestion = "交付包标注为 TBSG EDU，能否按 SSL Proxy 登记？"
	for _, tc := range []struct{ question, source, want string }{
		{recordQuestion, page, "不能改写为 SSLProxy"},
		{recordQuestion + "请分别记录网关和客户端版本。", page, "保留 TBSG 身份"},
		{recordQuestion, strings.Replace(page, "不能改写为", "能改写为", 1), ""},
		{recordQuestion, strings.Replace(page, "不能改写为", "仅在试用时不能改写为", 1), ""},
		{strings.Replace(recordQuestion, "SSL Proxy", "SSLClient", 1), page, ""},
		{strings.Replace(recordQuestion, "TBSG EDU", "TBSG EDU2", 1), page, ""},
		{recordQuestion + "如何安装？", page, ""},
		{recordQuestion + "请转研发。", page, ""},
		{tagQuestion, page, "保留 TBSG 身份"},
		{"TBSG EDU 是版本号吗？", page, "保留 TBSG 身份"},
		{"TBSG 客户端交付包不是 TBSG EDU。EDU 是版本号吗？", page, ""},
		{"TBSG 客户端交付包写的是 EDU。最新版本号是什么？", page, ""},
		{"OneConnect 客户端已经确认，网关报错，怎么收集日志？", page, ""},
		{"TBSG 客户端交付包写的是 EDU。能安装在哪些平台？", page, ""},
		{tagQuestion + "怎么安装？", page, ""},
		{tagQuestion + "支持哪个平台？", page, ""},
		{tagQuestion + "请转研。", page, ""},
		{tagQuestion + "和 SSLClient 兼容吗？", page, ""},
		{serverQuestion, strings.Replace(relation, "“NSAG 网关报错”", "网关错误提示", 1), "不唯一对应 OneConnect"},
		{serverQuestion, "## NSAG 服务端不唯一对应 OneConnect\n- 网关版本与客户端版本分别记录。", ""},
		{"已确定用的是 OneConnect 客户端，网关管理台如何修改密码？", page, ""},
		{serverQuestion + "证书到期怎么续签？", page, ""},
		{tagQuestion + "证书到期怎么续签？", page, ""},
		{"使用 TBSG 客户端，不是 EDU。产品身份怎么写？", page, ""},
		{"EDU 只是对照项目，现场 TBSG 客户端的产品身份还没确认。", page, ""},
		{"TBSG 网关的客户端是 EDU 吗？怎么确认产品身份？", page, ""},
		{tagQuestion + "还涉及 OneConnect。", page, ""},
		{tagQuestion, strings.Replace(page, "在当前客户端语境中", "仅在旧版测试包的示例中", 1), ""},
		{tagQuestion, strings.Replace(page, "保留 TBSG 身份", "保留其他产品身份", 1), ""},
		{tagQuestion, page + "\n" + identity, ""},
	} {
		t.Run(tc.question, func(t *testing.T) {
			c := scopedClient(t)
			c.ClientKnowledge = matrixKB{tc.source}
			c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
				return ask("purpose", "请确认现场的具体需求。"), nil
			})
			s := open(t, c)
			receive(t, s, message("m", "one", prefix+tc.question, 100))
			process(t, s)
			d := deliver(t, s, "sent")
			if tc.want == "" {
				require.Contains(t, d.Text, "请确认现场的具体需求。")
				return
			}
			require.Contains(t, d.Text, tc.want)
			require.Contains(t, d.Text, "产品发行平台与对接服务端矩阵")
		})
	}
}

func TestClientIdentityFollowupUsesReportedClient(t *testing.T) {
	c := scopedClient(t)
	c.ClientKnowledge = matrixKB{"## NSAG 服务端不唯一对应 OneConnect\n不能从网关错误提示反推现场使用 OneConnect。"}
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	const question = "NSAG 7.0.29.2 网关报错，能确定是 OneConnect 客户端吗？"
	const reply = "核对了交付包，实际用的是 SSLClient 客户端。日志怎么收集？"
	continued := false
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var p struct {
			Previous *struct {
				Original string `json:"original"`
			} `json:"previous_case"`
			Manual []json.RawMessage
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Empty(t, p.Manual)
		if !continued {
			require.Nil(t, p.Previous)
			return ask("product", "请说明现场使用的网关。"), nil
		}
		require.NotNil(t, p.Previous)
		require.Equal(t, question, p.Previous.Original)
		var hits []clientkb.Hit
		raw := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "日志"})
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.Len(t, hits, 1)
		require.Equal(t, "sslclient", hits[0].Product)
		return ask("time", "请补充报错时间。"), nil
	})
	s := open(t, c)
	send := func(id, who, body, want string) {
		t.Helper()
		now += 1000
		receive(t, s, message(id, who, body, now-10))
		process(t, s)
		require.Contains(t, deliver(t, s, "sent").Text, want)
	}
	send("a", "one", question, "不唯一对应")
	send("b", "other", reply, "请说明现场使用的网关。")
	continued = true
	send("c", "one", reply, "请补充报错时间。")
	continued = false
	send("d", "two", question, "不唯一对应")
	send("e", "two", "新问题，"+reply, "请说明现场使用的网关。")
	send("f", "three", question, "不唯一对应")
	now += 11 * time.Minute.Milliseconds()
	send("g", "three", reply, "请说明现场使用的网关。")
}

func TestClientRecoveryRequiresOneOpenedSource(t *testing.T) {
	c := scopedClientWithScope(t, catalog.Scope{All: true})
	c.Groups = map[string][]string{"room": {"nsag"}, "mixed-default": {"nsag", "ca"}, "wrong-default": {"ca"}}
	c.Timeout = time.Minute
	var mode string
	var repairs int
	var opened, selected, accepted []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "read_document", "client_read":
			if d.Outcome == "ok" {
				opened = append(opened, d.Sources...)
			}
		case "repair_passages":
			selected = d.Sources
		case "guidance":
			if d.Outcome == "accepted" {
				accepted = d.Sources
			}
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			repairs++
			require.Nil(t, in.MCP)
			require.Empty(t, in.ThreadID)
			require.NotContains(t, in.Prompt, "无效草稿")
			r := guide("ev_1")
			if mode == "git-after-leads" {
				require.Contains(t, in.Prompt, "查证。")
				require.NotContains(t, in.Prompt, "客户端现场检查")
				r.AnswerItems[0].Text = "**请先查证。**"
			} else {
				require.Contains(t, in.Prompt, "客户端现场检查")
				r.AnswerItems[0].Text = "**先检查客户端的实际连接状态。**"
				if mode == "assertion" {
					r.AnswerItems[0].Text += "所有版本均支持。"
				}
			}
			return r, nil
		}
		search := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "连接", "client": "oneconnect"})
		require.Contains(t, search, "manual")
		if mode == "git-after-leads" || mode == "search-only" || mode == "mixed" {
			var result retrieval.Result
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "查证"})
			require.NoError(t, json.Unmarshal([]byte(raw), &result))
			require.Len(t, result.Evidence, 1)
			if mode != "search-only" {
				original := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": result.Evidence[0].DocumentID})
				require.Contains(t, original, "查证。")
			}
		}
		doc := "manual"
		if mode == "git-after-leads" || mode == "search-only" || mode == "history" {
			doc = "hint"
		}
		page := toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": "oneconnect", "id": doc})
		require.Contains(t, page, "客户端现场检查")
		if mode == "unissued" || mode == "default-unissued" {
			r := guide("ev_000000000000000")
			r.AnswerItems[0].Text = "**无效草稿。**"
			return r, nil
		}
		return codex.Result{}, codex.ErrResult
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, subject string
		retry         bool
	}{
		{"client", "OneConnect", true},
		{"unissued", "OneConnect", true},
		{"default", "OneConnect", true},
		{"default-unissued", "OneConnect", true},
		{"no-default", "OneConnect", false},
		{"mixed-default", "OneConnect", false},
		{"wrong-default", "OneConnect", false},
		{"git-after-leads", "OneConnect", true},
		{"assertion", "OneConnect", true},
		{"mixed", "OneConnect", false},
		{"search-only", "OneConnect", false},
		{"history", "OneConnect", false},
		{"ambiguous", "OneConnect 和 SSLClient", false},
		{"unnamed", "客户端", false},
		{"compatibility", "OneConnect 兼容", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, repairs, opened, selected, accepted = tc.name, 0, nil, nil, nil
			question := tc.subject + " 如何查证连接状态？"
			msg := message(mode, mode, question, 100)
			switch mode {
			case "default", "default-unissued":
				// Only the client was named. Never infer a gateway version.
			case "no-default", "mixed-default", "wrong-default":
				msg.ChatID = mode
			default:
				msg.Text = "NSAG 7.0.29.2 " + question
			}
			receive(t, s, msg)
			taken, err := s.Process(t.Context())
			require.True(t, taken)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.NotContains(t, d.Text, "所有版本均支持")
			if !tc.retry {
				require.Zero(t, repairs)
				require.ErrorIs(t, err, codex.ErrResult)
				require.Empty(t, selected)
				require.False(t, d.Composed)
				return
			}
			require.Equal(t, 1, repairs)
			require.NoError(t, err)
			require.Len(t, opened, 1)
			require.Equal(t, opened, selected)
			require.Equal(t, mode != "assertion", d.Composed)
			if d.Composed {
				require.Equal(t, opened, accepted)
			}
		})
	}
}

type clientAccessLog struct {
	testClientKB
	calls []string
}

func (kb *clientAccessLog) Search(ctx context.Context, client, query string, limit int) ([]clientkb.Hit, error) {
	kb.calls = append(kb.calls, "search/"+client)
	return kb.testClientKB.Search(ctx, client, query, limit)
}

func (kb *clientAccessLog) Read(ctx context.Context, client, id string, start int) (clientkb.Page, error) {
	kb.calls = append(kb.calls, "read/"+client)
	return kb.testClientKB.Read(ctx, client, id, start)
}

func TestClientLookupExcludesDeclinedLibrary(t *testing.T) {
	c := scopedClient(t)
	kb := &clientAccessLog{}
	c.ClientKnowledge = kb
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		search := func(name string) string {
			return toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "client": name, "query": "连接"})
		}
		read := func(name string) string {
			return toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": name, "id": "manual"})
		}
		require.Equal(t, "error", search("sslclient"))
		require.Contains(t, search(""), "oneconnect")
		require.Equal(t, "error", read("sslclient"))
		var doc struct {
			ID string `json:"evidence_id"`
		}
		require.NoError(t, json.Unmarshal([]byte(read("oneconnect")), &doc))
		require.NotEmpty(t, doc.ID)
		r := guide(doc.ID)
		r.AnswerItems[0].Text = "**先检查客户端的实际连接状态。**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("q", "one", "NSAG 7.0.29.2 只查 OneConnect，不要查 SSLClient。怎么核对连接状态？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Contains(t, d.Text, "oneconnect · 客户端现场检查")
	require.Equal(t, []string{"search/oneconnect", "read/oneconnect"}, kb.calls)
}

func TestClientExclusionAloneDoesNotAllowDiscovery(t *testing.T) {
	c := scopedClient(t)
	kb := &clientAccessLog{}
	c.ClientKnowledge = kb
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		for _, client := range []string{"", "sslclient"} {
			args := map[string]any{"product_id": "nsag", "client": client, "query": "连接"}
			require.Equal(t, "error", toolResult(t, in, "search_client_knowledge", args))
		}
		return ask("purpose", "请提供客户端名称。"), nil
	})
	s := open(t, c)
	for _, text := range []string{
		"NSAG 7.0.29.2 不要查 SSLClient。请查客户端手册“客户端连接状态”。",
		"NSAG 7.0.29.2，日志对照样例来自 SSL Client。请查客户端手册“客户端连接状态”。",
		`NSAG 7.0.29.2，配置样例：{"client":"SSLClient"}。请查客户端手册“客户端连接状态”。`,
		`NSAG 7.0.29.2，配置示例：<config client="SSL Client"/>。请查客户端手册“客户端连接状态”。`,
	} {
		receive(t, s, message(text, text, text, 100))
		process(t, s)
		deliver(t, s, "sent")
	}
	require.Empty(t, kb.calls)
}

func TestClientComparisonLookup(t *testing.T) {
	c := scopedClient(t)
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		search := func(client, query string) string {
			return toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": query, "client": client})
		}
		read := func(client string) string {
			return toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": client, "id": "manual"})
		}
		for _, query := range []string{"连接", "错库"} {
			require.Equal(t, "error", search("sslproxy", query))
			require.Equal(t, "error", read("sslproxy"))
		}
		require.Equal(t, "error", search("", "错库"))
		require.Equal(t, "error", read("sslclient"), "partial results must not grant access")
		var hits []clientkb.Hit
		require.NoError(t, json.Unmarshal([]byte(search("", "连接")), &hits))
		require.Len(t, hits, 4)
		require.Equal(t, "oneconnect", hits[0].Product)
		require.Equal(t, "sslclient", hits[1].Product)
		for _, client := range []string{"sslclient", "oneconnect"} {
			require.Contains(t, read(client), "evidence_id")
			require.Contains(t, search(client, "连接"), client)
		}
		require.Equal(t, "error", read("sslproxy"))
		return ask("fault_time", "何时发生？"), nil
	})
	s := open(t, c)
	receive(t, s, message("compare", "one", "NSAG 7.0.29.2 OneConnect、SSL Client 和 One Connect 怎么核对连接？", 100))
	process(t, s)
	deliver(t, s, "sent")
}

func TestClientSearchUsesNamedClientBeforeRanking(t *testing.T) {
	c := scopedClient(t)
	var want string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		args := map[string]any{"product_id": "nsag", "query": "连接"}
		raw := toolResult(t, in, "search_client_knowledge", args)
		var hits []clientkb.Hit
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.NotEmpty(t, hits)
		if want == "" {
			// Both discovery and a comparison allow looking up each candidate.
			require.True(t, slices.ContainsFunc(hits, func(h clientkb.Hit) bool { return h.Product == "sslclient" }))
			args["client"] = "oneconnect"
			require.Contains(t, toolResult(t, in, "search_client_knowledge", args), "oneconnect")
		} else {
			require.Equal(t, want, hits[0].Product)
			args["query"] = "错库"
			require.Equal(t, "error", toolResult(t, in, "search_client_knowledge", args))
			args["query"], args["client"] = "连接", "sslclient"
			require.Equal(t, "error", toolResult(t, in, "search_client_knowledge", args))
			require.Equal(t, "error", toolResult(t, in, "read_client_document", map[string]any{
				"product_id": "nsag", "client": "sslclient", "id": "manual",
			}))
		}
		return ask("fault_time", "何时发生？"), nil
	})
	s := open(t, c)
	for _, tc := range []struct{ subject, client string }{
		{"OneConnect", "oneconnect"},
		{"One Connect", "oneconnect"},
		{"SSL Proxy", "sslproxy"},
		{"更正，不是 SSL Client，是 One Connect。", "oneconnect"},
		{"SSLProxy（sslproxy）", "sslproxy"},
		{"SCP", "scp"},
		{"TBSG", "tbsg"},
		{"TBSG 客户端", "tbsg"},
		{"TBSG 网关", ""},
		{"TBSG-A", ""},
		{"OneConnect 经由 TBSG-A 连接", "oneconnect"},
		{"OneConnect 经由 TBSG 网关连接", "oneconnect"},
		{"tbsg网关作为后端，SSLProxy", "sslproxy"},
		{"客户端", ""},
		{`客户端。配置示例：{"mode":"auto"}`, ""},
		{`经由 TBSG 网关。配置示例：{"mode":"auto"}`, ""},
		{"OneConnect 和 SSLClient", ""},
		{"OneConnect，日志对照样例来自 SSL Client。", "oneconnect"},
		{"OneConnect，日志对照样例来自 SSL Client。再对比 SSLClient。", ""},
		{`OneConnect 连接失败。附上一段配置样例：{"client":"SSLClient"}`, "oneconnect"},
		{`OneConnect 认证失败，怎么查？附上一段配置样例：{"client":"SSLClient"}`, "oneconnect"},
		{`OneConnect。配置样例：{"password":"fake-test-value","client":"SSLClient"}`, "oneconnect"},
		{`OneConnect。配置样例：<config password="fake-test-value" client="SSLClient"/>`, "oneconnect"},
		{`OneConnect。配置示例：<config client="SSL Client"/>。再对比 SSLClient。`, ""},
		{`对比 OneConnect 和 SSLClient。配置示例：{"说明":"更正，不是 SSLClient，是 OneConnect。"}`, ""},
		{`OneConnect。配置样例：{"client":"SSLClient"`, ""},
		{"OneConnect，日志中的 SSLClient 也要核对。", ""},
		{"不要查 SSL Client、SSL Proxy，核对 One Connect", "oneconnect"},
		{"OneConnect 和 SSLClient 都在现场，SSL Client 手册先别查。", "oneconnect"},
		{"OneConnect，不要查 One Connect 的源码。", "oneconnect"},
		{"不要查 One Connect 的源码，只查手册。", "oneconnect"},
		{"不查 TBSG 网关，TBSG 客户端", "tbsg"},
		{"OneConnect 和 SSLClient 都有，只查 OneConnect", "oneconnect"},
		{"只查 OneConnect 和 SSLClient", ""},
		{"只对比 OneConnect 和 SSLClient", ""},
		{"能不能查 OneConnect 和 SSLClient 的登录区别？", ""},
		{"要不要查 OneConnect 的手册？", "oneconnect"},
		{"更正，不是 SSLClient，是 OneConnect，短信是主认证还是二次认证？", "oneconnect"},
		{"更正，不是 SSLClient，是 OneConnect 吗？", ""},
		{"如果不是 SSLClient，是 OneConnect，怎么比较？", ""},
		{"更正，不是 SSLClient，是 OneConnect，再对比 SSLProxy", ""},
		{"ERR_SCP_RUN", ""},
	} {
		want = tc.client
		receive(t, s, message(tc.subject, tc.subject, "NSAG 7.0.29.2 "+tc.subject+" 怎么检查连接？", 100))
		process(t, s)
		deliver(t, s, "sent")
	}
}

func TestClientCorrectionAppliesToSearchAndLoginGuidance(t *testing.T) {
	c := scopedClient(t)
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	var client string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		raw := toolResult(t, in, "search_client_knowledge", map[string]any{"product_id": "nsag", "query": "连接"})
		if client == "" {
			require.Equal(t, "error", raw)
			return ask("purpose", "请提供客户端名称。"), nil
		}
		var hits []clientkb.Hit
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.NotEmpty(t, hits)
		require.Equal(t, client, hits[0].Product)
		raw = toolResult(t, in, "read_client_document", map[string]any{"product_id": "nsag", "client": client, "id": hits[0].ID})
		var doc struct {
			ID string `json:"evidence_id"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &doc))
		r := guide(doc.ID)
		r.AnswerItems[0].Text = "**" + client + " 登录。** 请在二次认证时检查提示。"
		return r, nil
	})
	s := open(t, c)
	for _, step := range []struct{ id, previous, text, want string }{
		{"a", "", "NSAG 7.0.29.2 OneConnect 登录怎么排查？", "oneconnect"},
		{"b", "a", "更正，实际使用的是 SSLClient。", "sslclient"},
		{"c", "b", "怎么验证？", "sslclient"},
		{"stop", "c", "先不查 SSLClient。", ""},
		{"d", "stop", "更正，不是 SSLClient，是 OneConnect，短信是主认证还是二次认证？", "oneconnect"},
		{"e", "d", "日志中的 SSLClient 只是对照环境。再说一下怎么验证。", "oneconnect"},
		{"f", "e", "经由 TBSG 网关连接，怎么验证？", "oneconnect"},
		{"g", "f", "经由 TBSG-A 连接，怎么验证？", "oneconnect"},
		{"h", "g", "先别查 SSLClient，怎么验证？", "oneconnect"},
		{"config", "", "NSAG 7.0.29.2 OneConnect 登录失败，怎么排查？", "oneconnect"},
		{"sample", "config", `附上一段配置样例：{"client":"SSLClient"}。怎么验证？`, "oneconnect"},
		{"switch", "sample", `配置示例：<config client="One Connect"/>。更正，实际使用的是 SSLClient。`, "sslclient"},
	} {
		now += 1000
		client = step.want
		m := message(step.id, "one", step.text, now-10)
		if step.previous != "" {
			m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "out-"+step.previous
		}
		receive(t, s, m)
		process(t, s)
		reply := deliver(t, s, "sent")
		if client != "" {
			require.Contains(t, reply.Text, client+" 登录")
		}
	}
}

func TestClientSourceFollowsLatestNamedClients(t *testing.T) {
	c := scopedClientSources(t)
	c.ClientKnowledge = nil
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	c.ClientSource = func(_ context.Context, client, term string) ([]clientsource.Hit, error) {
		return []clientsource.Hit{{Repo: client, File: "client.cpp", Line: 7, Commit: "abc123def456"}}, nil
	}
	var want []string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var got []string
		for _, client := range []string{"sslclient", "oneconnect", "sslproxy", "scp"} {
			raw := toolResult(t, in, "query_client_source", map[string]any{"product_id": "nsag", "client": client, "query": "ERR_SCP_RUN"})
			if raw != "error" {
				require.Contains(t, raw, `"status":"matched"`)
				got = append(got, client)
			}
		}
		if !slices.Equal(want, got) {
			t.Errorf("expected client sources %v, got %v", want, got)
		}
		return ask("purpose", "请确认本次需要定位的客户端和使用场景。"), nil
	})
	s := open(t, c)
	for _, step := range []struct {
		id, replyTo, text string
		clients           []string
	}{
		{"a", "", "NSAG 7.0.29.2，请在 SSLClient 源码定位 ERR_SCP_RUN。", []string{"sslclient"}},
		{"b", "a", "更正，实际使用的是 OneConnect。", []string{"oneconnect"}},
		{"c", "b", "登录时出现。", []string{"oneconnect"}},
		{"d", "c", "再对比 OneConnect 和 SSLProxy。", []string{"oneconnect", "sslproxy"}},
		{"e", "d", "更正，不是 SSLClient，是 OneConnect，短信是主认证还是二次认证？", []string{"oneconnect"}},
		{"f", "e", "还是 ERR_SCP_RUN。", []string{"oneconnect"}},
		{"g", "f", "不是 oneconnect, 是 SSLClient。", []string{"sslclient"}},
		{"log", "g", "日志对照样例来自 One Connect。", []string{"sslclient"}},
		{"config", "", "NSAG 7.0.29.2，在 SSLClient 源码定位 ERR_SCP_RUN。", []string{"sslclient"}},
		{"example", "config", `配置示例：<config client="One Connect"/>`, []string{"sslclient"}},
		{"switch", "example", `配置样例：{"client":"SSLClient"}。实际用的是 One Connect。`, []string{"oneconnect"}},
		{"sample-only", "", `NSAG 7.0.29.2，请查客户端源码定位 ERR_SCP_RUN。配置样例：{"client":"SSLClient"}`, nil},
		{"module-only", "", "NSAG 7.0.29.2，OneConnect 报 ERR_SCP_RUN，只查 SPA 和 PPS 模块的源码快照。", nil},
		{"client", "", "NSAG 7.0.29.2，SPA 模块相关，查 OneConnect 源码定位 ERR_SCP_RUN。", []string{"oneconnect"}},
	} {
		now += 1000
		want = step.clients
		m := message(step.id, "one", step.text, now-10)
		if step.replyTo != "" {
			m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "out-"+step.replyTo
		}
		receive(t, s, m)
		process(t, s)
		deliver(t, s, "sent")
	}
}

func TestSourceSnapshotsNeverSubstituteForARelease(t *testing.T) {
	c := scopedClientSources(t)
	c.ClientKnowledge = nil
	c.ClientCoverage = func(name string) (clientsource.Coverage, error) {
		return clientsource.Coverage{Available: []string{"PMEngine"}, PrimaryMissing: true}, nil
	}
	c.ClientSource = func(ctx context.Context, name, term string) ([]clientsource.Hit, error) {
		require.Equal(t, "sslclient", name)
		require.Equal(t, "ERR_SSL_RUN", term)
		return []clientsource.Hit{{Repo: "PMEngine", File: "helper.cpp", Line: 9, Commit: "abc123def456"}}, nil
	}
	c.ModuleSource = func(ctx context.Context, module, term string) ([]clientsource.Hit, error) {
		t.Fatal("versioned request should not reach auxiliary gateway sources")
		return nil, nil
	}
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		for _, tool := range []string{"search_client_knowledge", "read_client_document"} {
			raw, status := callTool(t, in.MCP, in.MCP.Token, tool, map[string]any{"product_id": "nsag"})
			require.Equal(t, 200, status)
			require.Contains(t, raw, "tool not found")
		}
		query := func(name, term string) string {
			return toolResult(t, in, "query_client_source", map[string]any{"product_id": "nsag", "client": name, "query": term})
		}
		require.Equal(t, "error", query("oneconnect", "ERR_SSL_RUN"))
		require.Equal(t, "error", query("sslclient", "GENERATED_TERM"))
		require.Equal(t, "error", toolResult(t, in, "query_module_source", map[string]any{"product_id": "nsag", "module": "vpn", "query": "ERR_SSL_RUN"}))
		var result struct {
			Status   string
			Evidence []struct {
				ID    string `json:"evidence_id"`
				Scope string
			}
		}
		require.NoError(t, json.Unmarshal([]byte(query("sslclient", "ERR_SSL_RUN")), &result))
		require.Equal(t, "matched", result.Status)
		require.Len(t, result.Evidence, 1)
		require.Equal(t, "companion", result.Evidence[0].Scope)
		return guide(result.Evidence[0].ID), nil
	})
	s := open(t, c)
	receive(t, s, message("source", "one", "NSAG 7.0.29.2 VPN，帮忙在 SSLClient 源码定位 ERR_SSL_RUN", 100))
	process(t, s)
	text := deliver(t, s, "sent").Text
	require.Contains(t, text, "helper.cpp")
	require.Contains(t, text, "专属组件快照")
	require.NotContains(t, text, "缺少主仓")
	require.Contains(t, text, "未关联发布版")
	require.NotContains(t, text, "7.0.29.2")
}

func scopedClientSources(t *testing.T) a.Config {
	t.Helper()
	c := scopedClient(t)
	for _, ref := range []string{"nsag-client-sources", "nsag-module-sources"} {
		c.Products[0].Resources = append(c.Products[0].Resources, catalog.Resource{Kind: "repository", Ref: ref, Scope: catalog.Scope{All: true}})
	}
	return c
}

func TestClientSourceRequiresInScopeProductPublication(t *testing.T) {
	c := scopedClientSources(t)
	c.ClientKnowledge = nil
	c.ClientSource = func(context.Context, string, string) ([]clientsource.Hit, error) {
		t.Error("reader reached outside the published Git scope")
		return nil, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		// The source binding covers all releases, the NSAG publication only 7.0.29.2.
		raw := toolResult(t, in, "query_client_source", map[string]any{"product_id": "nsag", "client": "sslclient", "query": "ERR_RUN"})
		require.Equal(t, "error", raw)
		return ask("version", "请确认当前安装版本。"), nil
	})
	s := open(t, c)
	receive(t, s, message("q", "one", "NSAG 7.0.28.2，在 SSLClient 源码中定位 ERR_RUN", 100))
	process(t, s)
}

func TestConfiguredSourcesRequireTheMatchingProductBinding(t *testing.T) {
	for _, tc := range []string{"not-configured", "disabled", "disabled-product", "other-product", "unrelated-repository", "wrong-version", "no-reader", "ordinary", "release-only"} {
		t.Run(tc, func(t *testing.T) {
			c := scopedClientSources(t)
			p := &c.Products[0]
			question := "NSAG 7.0.29.2，在 SSLClient 和 VPN 源码快照中定位 ERR_RUN"
			switch tc {
			case "ordinary":
				question = "NSAG 7.0.29.2，SSLClient 连接 VPN 时出现 ERR_RUN"
			case "release-only":
				question = "NSAG 7.0.29.2，SSLClient 连接 VPN 报 ERR_RUN，只看现场版本对应的源码。"
			case "disabled-product":
				p.Enabled = false
			case "not-configured":
				c.ClientKnowledge = nil
				p.Resources = p.Resources[:1]
			case "disabled":
				c.ClientKnowledge = nil
				p.Resources[1].SourceDisabled = true
				p.Resources[2].SourceDisabled = true
			case "other-product":
				c.Products[1].Resources = p.Resources[1:]
				p.Resources = p.Resources[:1]
			case "unrelated-repository":
				p.Resources[1].Ref = "console"
				p.Resources = p.Resources[:2]
			case "wrong-version":
				p.Resources[1].Scope = catalog.Scope{Include: []string{"7.0.28"}}
				p.Resources[2].Scope = p.Resources[1].Scope
			}
			c.ClientSource = func(context.Context, string, string) ([]clientsource.Hit, error) {
				t.Error("unbound reader reached")
				return nil, nil
			}
			c.ModuleSource = c.ClientSource
			if tc == "no-reader" {
				c.ClientSource, c.ModuleSource = nil, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				for tool, args := range map[string]map[string]any{
					"query_client_source": {"product_id": "nsag", "client": "sslclient", "query": "ERR_RUN"},
					"query_module_source": {"product_id": "nsag", "module": "vpn", "query": "ERR_RUN"},
				} {
					raw, status := callTool(t, in.MCP, in.MCP.Token, tool, args)
					require.Equal(t, 200, status)
					require.Contains(t, raw, "tool not found")
				}
				return ask("time", "何时发生？"), nil
			})
			s := open(t, c)
			receive(t, s, message("q", "one", question, 100))
			process(t, s)
		})
	}
}

func TestClientSourceScopeFollowsHitNotInventory(t *testing.T) {
	for _, tc := range []struct{ repo, scope, label string }{
		{"sslclient", "main", "主仓快照"},
		{"PMEngine", "companion", "专属组件快照"},
		{"cmake-base", "shared", "共用组件快照"},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			c := scopedClientSources(t)
			c.ClientCoverage = func(string) (clientsource.Coverage, error) {
				return clientsource.Coverage{Primary: "sslclient", Available: []string{"sslclient", "PMEngine"}, Shared: []string{"cmake-base"}}, nil
			}
			c.ClientSource = func(context.Context, string, string) ([]clientsource.Hit, error) {
				return []clientsource.Hit{{Repo: tc.repo, File: "client.cpp", Line: 7, Commit: "abc123def456"}}, nil
			}
			c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
				raw := toolResult(t, in, "query_client_source", map[string]any{"product_id": "nsag", "client": "sslclient", "query": "ERR_RUN"})
				var result struct {
					Evidence []struct {
						ID    string `json:"evidence_id"`
						Scope string
					}
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &result))
				require.NotContains(t, raw, "status_evidence_id")
				require.Len(t, result.Evidence, 1)
				require.Equal(t, tc.scope, result.Evidence[0].Scope)
				return guide(result.Evidence[0].ID), nil
			})
			s := open(t, c)
			receive(t, s, message("source", "one", "NSAG 7.0.29.2，请在 SSLClient 源码定位 ERR_RUN", 100))
			process(t, s)
			text := deliver(t, s, "sent").Text
			require.Contains(t, text, tc.label)
			require.Contains(t, text, "未关联发布版")
			require.NotContains(t, text, "缺少主仓")
		})
	}
}

func TestClientSourceUnreadableMirrorsDoNotCountAsSearches(t *testing.T) {
	for _, tc := range []struct {
		status    string
		available []string
	}{
		{"unavailable", nil},
		{"no_match", []string{"PMEngine"}},
		{"matched", []string{"PMEngine"}},
	} {
		t.Run(tc.status, func(t *testing.T) {
			c := scopedClientSources(t)
			c.ClientCoverage = func(string) (clientsource.Coverage, error) {
				return clientsource.Coverage{Primary: "sslclient", Available: tc.available, Unavailable: []string{"sslclient"}, Missing: []string{"unused"}}, nil
			}
			c.ClientSource = func(context.Context, string, string) ([]clientsource.Hit, error) {
				require.NotEmpty(t, tc.available)
				if tc.status == "matched" {
					return []clientsource.Hit{{Repo: "PMEngine", File: "client.cpp", Line: 7, Commit: "abc123def456"}}, nil
				}
				return nil, nil
			}
			c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
				raw := toolResult(t, in, "query_client_source", map[string]any{"product_id": "nsag", "client": "sslclient", "query": "ERR_RUN"})
				require.Contains(t, raw, `"unavailable":["sslclient"]`)
				require.NotContains(t, raw, "unused")
				var result struct {
					Status   string
					StatusID string `json:"status_evidence_id"`
					Evidence []struct {
						ID string `json:"evidence_id"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &result))
				require.Equal(t, tc.status, result.Status)
				if tc.status == "matched" {
					require.Len(t, result.Evidence, 1)
					return guide(result.Evidence[0].ID), nil
				}
				require.NotEmpty(t, result.StatusID)
				return guide(result.StatusID), nil
			})
			s := open(t, c)
			receive(t, s, message("source", "one", "NSAG 7.0.29.2，请在 SSLClient 源码定位 ERR_RUN", 100))
			process(t, s)
			text := deliver(t, s, "sent").Text
			require.Contains(t, text, "主仓已配置但当前不可读")
			require.NotContains(t, text, "unused")
			require.Equal(t, tc.status == "no_match", strings.Contains(text, "未找到可显示的匹配位置"))
			require.Equal(t, tc.status == "matched", strings.Contains(text, "专属组件快照"))
		})
	}
}

func TestClientSourceMissingAndNoMatchAreSeparate(t *testing.T) {
	for _, tc := range []struct {
		name                string
		available, shared   []string
		status, explanation string
	}{
		{"none", nil, nil, "missing_snapshot", "当前配置没有可查的专属源码快照"},
		{"shared-only", nil, []string{"cmake-base"}, "missing_snapshot", "仅有共用组件"},
		{"partial", []string{"PMEngine"}, nil, "no_match", "未找到可显示的匹配位置"},
		{"main", []string{"sslclient"}, nil, "no_match", "未找到可显示的匹配位置"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := scopedClientSources(t)
			c.ClientCoverage = func(string) (clientsource.Coverage, error) {
				return clientsource.Coverage{Primary: "sslclient", PrimaryMissing: tc.name != "main", Missing: []string{"unconfigured"}, Available: tc.available, Shared: tc.shared, SharedOnly: tc.name == "shared-only"}, nil
			}
			queried := false
			c.ClientSource = func(context.Context, string, string) ([]clientsource.Hit, error) {
				queried = true
				return nil, nil
			}
			c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
				raw := toolResult(t, in, "query_client_source", map[string]any{"product_id": "nsag", "client": "sslclient", "query": "ERR_RUN"})
				var result struct {
					Status   string
					StatusID string `json:"status_evidence_id"`
					Evidence []json.RawMessage
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &result))
				require.NotContains(t, raw, "unconfigured")
				require.NotContains(t, raw, "primary_missing")
				require.Equal(t, tc.status, result.Status)
				require.Empty(t, result.Evidence)
				require.NotEmpty(t, result.StatusID)
				r := guide(result.StatusID)
				r.AnswerItems[0].Text = "源码证实故障原因。"
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("q", "one", "NSAG 7.0.29.2，定位 SSLClient 源码 ERR_RUN", 100))
			process(t, s)
			text := deliver(t, s, "sent").Text
			require.Equal(t, tc.status == "no_match", queried)
			require.Contains(t, text, "SSLCLIENT")
			require.Contains(t, text, tc.explanation)
			for _, bad := range []string{"提交", "关键词命中", "源码证实", "7.0.29.2", "缺少主仓"} {
				require.NotContains(t, text, bad)
			}
		})
	}
}
