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
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestIssueLinkFollowupIsAnIndexHintOnly(t *testing.T) {
	const link = "https://dev.koal.com/issues/321"
	for _, tc := range []struct {
		reply        string
		late, linked bool
	}{
		{"NSAG", false, true},
		{"NSAG，客户端登录失败。", false, true},
		{"产品是 NSAG，客户端登录失败。", false, true},
		{"NSAG，请查看正文和附件 a.log", false, true},
		{`NSAG，客户端登录失败。配置示例：{"说明":"不要查工单 #567"}`, false, true},
		{"NSAG，另一个问题，登录失败。", false, false},
		{"NSAG 和 CA，登录失败。", false, false},
		{"NSAG，先不要查了。", false, false},
		{"NSAG，查 #123 和 #456。", false, false},
		{"NSAG，客户端登录失败。", true, false},
	} {
		t.Run(tc.reply, func(t *testing.T) {
			c := setup(t)
			c.Clock = func() time.Time { return time.UnixMilli(1000) }
			c.Products, c.ComposeGuidance = pair(t), true
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			calls := 0
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				calls++
				require.False(t, q.Explicit || q.ReadBody)
				require.Empty(t, q.Attachment)
				return []a.Issue{{ID: "321", Summary: "索引快照", StatusState: "index_only"}}, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.NotContains(t, in.Prompt, "dev.koal.com")
				require.Equal(t, tc.linked, strings.Contains(in.Prompt, "工单 #321"), in.Prompt)
				if tc.linked {
					raw := toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
					require.Contains(t, raw, "索引快照")
					require.NotContains(t, raw, "evidence_id")
				}
				return ask("time", "故障时间？"), nil
			})
			s := open(t, c)
			receive(t, s, message("first", "one", link, 900))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "产品")
			require.Zero(t, calls)
			at := int64(1100)
			if tc.late {
				at += (10 * time.Minute).Milliseconds()
			}
			receive(t, s, message("second", "one", tc.reply, at))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "故障时间")
			require.Equal(t, tc.linked, calls == 1)
		})
	}
}

func TestIssueProductListPreservesOnlyAnUnexpiredIndexHint(t *testing.T) {
	for _, tc := range []struct {
		name, followup, receipt string
		late, linked            bool
	}{
		{"selected", "NSAG，客户端登录失败，请读正文和附件 a.log。", "sent", false, true},
		{"expired", "NSAG", "sent", true, false},
		{"cancelled", "NSAG，不用查了。", "sent", false, false},
		{"unconfirmed", "NSAG", "unknown", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			now := int64(1000)
			c.Clock = func() time.Time { return time.UnixMilli(now) }
			c.Products, c.ComposeGuidance = pair(t), true
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			c.Products = append(c.Products, catalog.Product{ID: "retired", Code: "RETIRED", Name: "停用产品"})
			reads := 0
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				reads++
				require.Equal(t, "321", q.ID)
				require.False(t, q.Explicit || q.ReadBody)
				require.Empty(t, q.Attachment)
				return []a.Issue{{ID: "321", Summary: "索引快照", StatusState: "index_only"}}, nil
			}
			available := false
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if !available {
					return codex.Result{}, codex.ErrProviderUsageLimit
				}
				require.Equal(t, tc.linked, strings.Contains(in.Prompt, "工单 #321"))
				require.NotContains(t, in.Prompt, `"original":"产品列表"`)
				if tc.linked {
					raw := toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
					require.NotContains(t, raw, "evidence_id")
				}
				return ask("time", "故障时间？"), nil
			})
			s := open(t, c)
			exchange := func(id, text, receipt string) string {
				receive(t, s, message(id, "one", text, now-1))
				process(t, s)
				return deliver(t, s, receipt).Text
			}
			require.Contains(t, exchange("first", "https://dev.koal.com/issues/321", "sent"), "产品列表")
			for i, receipt := range []string{"sent", tc.receipt} {
				now += (4 * time.Minute).Milliseconds()
				list := exchange(strconv.Itoa(i+1), "产品列表", receipt)
				require.Contains(t, list, "NSAG · 网关\nCA · 证书服务")
				require.NotContains(t, list, "停用产品")
				require.NotContains(t, list, "RETIRED")
				require.NotContains(t, list, "321")
				require.Zero(t, reads)
			}
			available = true
			now += (2 * time.Minute).Milliseconds() + 1
			if tc.late {
				now++
			}
			require.Contains(t, exchange("next", tc.followup, "sent"), "故障时间")
			require.Equal(t, tc.linked, reads == 1)
		})
	}
}

func TestIssueProductListIsScopedToThePendingUser(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products, c.ComposeGuidance = pair(t), true
	for i := range c.Products {
		c.Products[i].Enabled = false
	}
	c.ReadIssues = func(context.Context, a.IssueQuery) ([]a.Issue, error) {
		t.Fatal("unexpected issue lookup")
		return nil, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.NotContains(t, in.Prompt, "#321")
		return ask("purpose", "请补充问题。"), nil
	})
	s := open(t, c)
	receive(t, s, message("first", "one", "#321", 900))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "产品列表")
	receive(t, s, message("other", "two", "产品列表", 1100))
	process(t, s)
	other := deliver(t, s, "sent").Text
	require.Contains(t, other, "没有已启用")
	require.NotContains(t, other, "工单")
	require.NotContains(t, other, "321")
	receive(t, s, message("list", "one", "产品列表", 1200))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "没有已启用")
}

func TestIssueLinkClarifiesGroupCandidatesBeforeAnyLookup(t *testing.T) {
	const link = "https://dev.koal.com/issues/321"
	for _, tc := range []struct {
		name, text string
		defaults   []string
		want       string
	}{
		{"no-candidate", link + " 看一下这个问题", nil, "产品名称"},
		{"single", link + " 请帮忙看看", []string{"nsag"}, "是否涉及 NSAG"},
		{"multiple", link, []string{"nsag", "ca"}, "NSAG、CA"},
		{"prefix", "请看 " + link, []string{"retired", "nsag", "nsag"}, "是否涉及 NSAG"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Clock = func() time.Time { return time.UnixMilli(1000) }
			c.Products, c.ComposeGuidance = pair(t), true
			c.Products = append(c.Products, catalog.Product{ID: "retired", Code: "RETIRED", Name: "停用产品"})
			c.Groups = map[string][]string{"room": tc.defaults}
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			reads, runs := 0, 0
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				reads++
				require.Equal(t, "321", q.ID)
				require.False(t, q.Explicit || q.ReadBody)
				require.Empty(t, q.Attachment)
				return []a.Issue{{ID: "321", Summary: "索引快照"}}, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				runs++
				require.NotContains(t, in.Prompt, "dev.koal.com")
				require.Contains(t, in.Prompt, "管理页登录后一直转圈")
				require.Contains(t, in.Prompt, "工单 #321")
				raw := toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
				require.Contains(t, raw, "索引快照")
				require.NotContains(t, raw, "evidence_id")
				return ask("time", "故障时间？"), nil
			})
			s := open(t, c)
			receive(t, s, message("first", "alice", tc.text, 900))
			process(t, s)
			first := deliver(t, s, "sent")
			require.Zero(t, runs)
			require.Zero(t, reads)
			require.Empty(t, first.AtUserIDs)
			for _, part := range []string{tc.want, "简述", "链接", "产品列表"} {
				require.Contains(t, first.Text, part)
			}
			for _, part := range []string{"dev.koal.com", "321", "RETIRED"} {
				require.NotContains(t, first.Text, part)
			}
			receive(t, s, message("second", "alice", "是 NSAG，管理页登录后一直转圈。", 1100))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "故障时间")
			require.Equal(t, 1, runs)
			require.Equal(t, 1, reads)
		})
	}
}

func TestIssueLinkDoesNotLoosenURLRedaction(t *testing.T) {
	const link = "https://dev.koal.com/issues/321"
	for _, enabled := range []bool{false, true} {
		c := setup(t)
		c.Products, c.ComposeGuidance = pair(t), true
		if enabled {
			c.ReadIssues = func(context.Context, a.IssueQuery) ([]a.Issue, error) {
				t.Error("unexpected lookup")
				return nil, nil
			}
		}
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			var prompt struct{ Message string }
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
			require.Contains(t, prompt.Message, "【已隐藏】")
			require.NotContains(t, prompt.Message, "321")
			require.NotContains(t, in.Prompt, "dev.koal.com")
			return ask("purpose", "请补充问题。"), nil
		})
		s := open(t, c)
		urls := []string{link, "请看 " + link, link + " 请帮忙看看"}
		if enabled {
			urls = []string{link + "?token=test", link + "#a", link + "/", link + " " + link,
				"请看 " + link + "?token=test", "请看 " + link + "#a", link + " 请帮忙看看正文",
				"不要看 " + link, link + " 请帮忙看看，不要查了。", link + " 请帮忙看看 " + link,
				"NSAG 登录转圈，工单 " + link, "请看 " + link + "/details", link + "0x 请帮忙看看",
				"http://dev.koal.com/issues/321", "https://dev.koal.com.invalid/issues/321", "https://dev.koal.com/issues/0321"}
		}
		for i, url := range urls {
			id := strconv.Itoa(i + 1)
			receive(t, s, message(id, id, url, int64(i+100)))
			process(t, s)
			require.Equal(t, "请补充问题。", deliver(t, s, "sent").Text)
		}
	}
}

// router-agent/evals/cases/direct.yaml, redmine-link-with-product.
func TestNSAGIssueLinkBesideSymptom(t *testing.T) {
	const link = "https://dev.koal.com/issues/321"
	const problem = "NSAG 管理页面登录后转圈，工单 "
	for _, tc := range []struct {
		name, text        string
		use, search, skip bool
	}{
		{name: "detail", text: problem + link, use: true},
		{name: "search", text: problem + link, use: true, search: true},
		{name: "sample-before-link", text: `NSAG 管理页面登录后转圈。配置示例：{"备注":"#222"}。工单 ` + link, use: true},
		{name: "skipped", text: problem + link, use: true, skip: true},
		{name: "unbound", text: problem + link},
		{name: "untrusted", text: problem + "https://dev.koal.com.invalid/issues/321"},
		{name: "query", text: problem + link + "?token=private"},
		{name: "second link", text: "NSAG 对照 " + link + "，工单 " + link},
		{name: "another ticket", text: "NSAG 对照 #222，工单 " + link},
		{name: "withdrawn", text: "NSAG 登录转圈，不要查工单，工单 " + link},
		{name: "mixed", text: "NSAG 和 CA 登录失败，工单 " + link},
		{name: "no product", text: "管理页面登录后转圈，工单 " + link},
		{name: "quoted", text: problem + link},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			c.Groups = map[string][]string{"room": {"nsag"}}
			if tc.name != "unbound" {
				c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			}
			reads := 0
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				reads++
				require.Equal(t, "nsag-redmine", q.Project)
				require.False(t, q.Explicit || q.ReadBody)
				require.Empty(t, q.Attachment)
				require.Equal(t, "321", q.ID+q.IndexTicketID())
				return []a.Issue{{ID: "321", Summary: "本地快照"}}, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				var p struct {
					Message string
					Hint    string `json:"issue_index_hint"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.NotContains(t, in.Prompt, "dev.koal.com")
				require.NotContains(t, p.Message, "321")
				require.NotContains(t, in.Prompt, "private")
				if !tc.use {
					require.Empty(t, p.Hint)
					return ask("time", "请补充故障时间。"), nil
				}
				require.Contains(t, p.Message, "管理页面登录后转圈")
				require.Contains(t, p.Hint, "nsag-redmine/321")
				require.Contains(t, p.Hint, "本地索引")
				if !tc.skip {
					name, args := "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"}
					if tc.search {
						name, args = "search_issues", map[string]any{"product_id": "nsag", "query": "321"}
					}
					raw := toolResult(t, in, name, args)
					require.Contains(t, raw, "本地快照")
					require.NotContains(t, raw, "evidence_id")
				}
				return ask("time", "工单已关闭，附件已读，几点开始转圈？"), nil
			})
			s := open(t, c)
			m := message("link", "one", tc.text, 100)
			m.Quoted = tc.name == "quoted"
			receive(t, s, m)
			process(t, s)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.NotContains(t, d.Text, "已关闭")
			require.NotContains(t, d.Text, "附件已读")
			if tc.use && !tc.skip {
				require.Equal(t, 1, reads)
				require.Contains(t, d.Text, "工单 #321")
				require.Contains(t, d.Text, "本地索引已匹配")
			} else {
				require.Zero(t, reads)
				if tc.skip {
					require.Contains(t, d.Text, "未核实")
				}
			}
		})
	}
}

func TestNSAGIssueReadsIgnoreConfigurationExamples(t *testing.T) {
	const sample = `配置示例：{"说明":"请查看工单 #321 的正文和附件 example.log。"}`
	const site = "故障时间？"
	for _, tc := range []struct {
		name, text string
		live, body bool
		file       string
	}{
		{"sample-only", "NSAG 登录失败，怎么查？" + sample, false, false, ""},
		{"redacted-sample", `NSAG 登录失败，怎么查？配置示例：{"password":"mock-value","说明":"请查看工单 #321 的正文和附件 example.log。"}`, false, false, ""},
		{"status", `NSAG 工单 #321 的进度？配置示例：{"说明":"请查看正文和附件 example.log。"}`, true, false, ""},
		{"sample-cancellation", `NSAG 工单 #321 的状态？配置示例：<query>不查工单 #456</query>`, true, false, ""},
		{"real-attachment", "NSAG，" + sample + "。请查看工单 #321 的正文和附件 site.log。", true, true, "site.log"},
		{"mixed-case", "NSAG，" + sample + "。请查看工单 #321 的附件 Site.LoG。", true, false, "Site.LoG"},
		{"archive", "NSAG，" + sample + "。请查看工单 #321 的附件 Site.LoG.ZIP。", true, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := issueProviderConfig(t)
			var reads []a.IssueQuery
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				reads = append(reads, q)
				return []a.Issue{{ID: q.ID, Summary: "工单查证回执", StatusState: "read"}}, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.Contains(t, in.Prompt, "配置示例")
				require.NotContains(t, in.Prompt, "mock-value")
				raw := toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
				require.Equal(t, tc.live, strings.Contains(raw, "evidence_id"))
				return ask("fault_time", site), nil
			})
			s := open(t, c)
			receive(t, s, message("ticket", "one", tc.text, c.Clock().UnixMilli()))
			process(t, s)
			reply := deliver(t, s, "sent").Text
			require.Len(t, reads, 1)
			require.Equal(t, tc.live, reads[0].Explicit)
			require.Equal(t, tc.body, reads[0].ReadBody)
			require.Equal(t, tc.file, reads[0].Attachment)
			require.Equal(t, tc.live, strings.Contains(reply, "#321"))
			require.Contains(t, reply, site)
		})
	}
}

func TestNSAGIssueSearchRejectsInvalidStartBeforeLookup(t *testing.T) {
	c := issueProviderConfig(t)
	c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
		t.Error("an invalid page must not reach the reader")
		return nil, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		for _, start := range []any{nil, 0, -1, 1.5, true, "1", "bad"} {
			raw := toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "#321", "start": start})
			require.Equal(t, "error", raw)
		}
		return ask("fault_time", "故障时间？"), nil
	})
	s := open(t, c)
	receive(t, s, message("ticket", "one", "NSAG 查工单 #321 的进度。", c.Clock().UnixMilli()))
	process(t, s)
	require.Equal(t, "故障时间？", deliver(t, s, "sent").Text)
}

func TestNSAGNamedTicketAndPatchList(t *testing.T) {
	c := setup(t)
	c.Products = pair(t)
	c.ComposeGuidance = true
	var lookups []string
	c.Observe = func(d a.Diagnostic) {
		if strings.HasPrefix(d.Stage, "issue_") {
			lookups = append(lookups, d.Stage+"/"+d.Outcome)
		}
	}
	c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
	c.ReadIssues = func(ctx context.Context, q a.IssueQuery) ([]a.Issue, error) {
		require.Equal(t, q.ID == "321", q.Explicit)
		if q.ID != "" {
			return []a.Issue{{ID: q.ID, Summary: "NSAG 索引快照（非实时）售后范围收录", Details: "未核验正文或附件。", StatusState: "index_only"}}, nil
		}
		var out []a.Issue
		for i := 1; i <= 28; i++ {
			out = append(out, a.Issue{ID: strconv.Itoa(i)})
		}
		return out, nil
	}
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		var tickets []a.Issue
		require.NoError(t, json.Unmarshal([]byte(toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "7.0.29.2-patch005"})), &tickets))
		require.Len(t, tickets, 28)
		get := func(id string) string {
			return toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/" + id})
		}
		for _, other := range []string{"32", "3210", "443"} {
			raw := get(other)
			require.NotContains(t, raw, "evidence_id")
			require.NotContains(t, raw, "status_state")
		}
		var ticket struct {
			EvidenceID string `json:"evidence_id"`
		}
		require.NoError(t, json.Unmarshal([]byte(get("321")), &ticket))
		require.NotEmpty(t, ticket.EvidenceID)
		return guide(ticket.EvidenceID), nil
	})
	s := open(t, c)
	receive(t, s, message("ticket", "one", "NSAG 工单 #321 的状态，涉及 443 端口", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Contains(t, d.Text, "#321")
	require.Contains(t, d.Text, "未核验正文或附件")
	require.NotContains(t, d.Text, "任意生成")
	require.Equal(t, []string{"issue_status/index_only", "issue_reply/notice"}, lookups)
}

func TestNSAGIssueLookupNoMatch(t *testing.T) {
	const request = "NSAG 工单 #321 请查看处理记录和附件 a.log"
	for _, tc := range []struct {
		name, message, want string
	}{
		{"empty", request, "当前可查范围未匹配"},
		{"disabled", request, "tool not found"},
		{"failed", request, "未能完整查询工单"},
		{"different-row", request, "没有适用的工单项目或工单"},
		{"wrong-project", request, "没有适用的工单项目或工单"},
		{"wrong-version", "NSAG 7.0.28 工单 #321", "没有适用的工单项目或工单"},
		{"other-product", "CA 工单 #321", "请先确认这张工单所属的产品"},
		{"multiple", "NSAG 工单 #321 和 #123", "没有适用的工单项目或工单"},
		{"unrequested", "NSAG 工单 #123", "没有适用的工单项目或工单"},
		{"cancelled", "NSAG #321 不要再查状态，先排查配置。", "用户已取消工单查询"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			scope := catalog.Scope{All: true}
			if tc.name == "wrong-version" {
				scope = catalog.Scope{Series: []string{"5.x"}}
			}
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: scope}}
			var events []string
			c.Observe = func(d a.Diagnostic) {
				if strings.HasPrefix(d.Stage, "issue_") {
					require.Empty(t, d.Sources)
					events = append(events, d.Stage+"/"+d.Outcome)
				}
			}
			if tc.name != "disabled" {
				c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
					switch tc.name {
					case "failed":
						return nil, context.DeadlineExceeded
					case "different-row":
						return []a.Issue{{ID: "123"}}, nil
					case "wrong-project", "wrong-version", "other-product":
						t.Error("unexpected reader call")
					case "cancelled":
						t.Error("withdrawn request reached the issue reader")
					}
					return nil, nil
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if tc.name == "empty" {
					require.Equal(t, "[]", toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "#321"}))
				}
				id := "nsag-redmine/321"
				if tc.name == "wrong-project" {
					id = "other/321"
				}
				raw, _ := callTool(t, in.MCP, in.MCP.Token, "get_issue", map[string]any{"product_id": "nsag", "issue_id": id})
				require.Contains(t, raw, tc.want)
				for _, text := range []string{"evidence_id", "status_state", "离线索引", "无权限", "不存在"} {
					require.NotContains(t, raw, text)
				}
				return ask("time", "故障时间？"), nil
			})
			s := open(t, c)
			receive(t, s, message("ticket", "one", tc.message, 100))
			process(t, s)
			if tc.name == "empty" || tc.name == "failed" {
				var want []string
				if tc.name == "empty" {
					want = append(want, "issue_index/no_match", "issue_lookup/no_match")
				} else {
					want = append(want, "issue_lookup/unavailable")
				}
				require.Equal(t, append(want, "issue_reply/notice"), events)
				text := deliver(t, s, "sent").Text
				require.Contains(t, text, tc.want)
				require.Contains(t, text, "故障时间？")
				return
			}
			if tc.name == "cancelled" {
				require.Equal(t, []string{"issue_status/withdrawn"}, events)
				return
			}
			require.Empty(t, events)
		})
	}
}

func TestNSAGIssueSkippedLookupCannotClaimAResult(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
	c.ReadIssues = func(context.Context, a.IssueQuery) ([]a.Issue, error) {
		t.Error("unexpected lookup")
		return nil, nil
	}
	var draft string
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		return ask("time", draft), nil
	})
	s := open(t, c)
	const safe = "请补充发生时间。"
	for i, question := range []string{"工单已关闭，现场何时恢复的？", "附件已读，什么时候重试过？", "这张工单没有权限，请反馈时间。", safe} {
		id := strconv.Itoa(i)
		draft = question
		receive(t, s, message(id, id, "NSAG 7.0.29.2 登录转圈，请查工单 #321。", 100))
		process(t, s)
		reply := deliver(t, s, "sent")
		require.Empty(t, reply.AtUserIDs)
		if draft == safe {
			require.Equal(t, safe, reply.Text)
		} else {
			require.NotContains(t, reply.Text, draft)
			require.Contains(t, reply.Text, "未核实")
		}
	}
	draft = "工单 #321 已关闭，现场几点恢复的？"
	receive(t, s, message("sample", "new", `NSAG 登录转圈，配置示例：{"说明":"工单 #321"}`, 100))
	process(t, s)
	reply := deliver(t, s, "sent")
	require.NotContains(t, reply.Text, draft)
	require.Contains(t, reply.Text, "未核实")
}

func TestNSAGIssueClarificationCannotClaimReadOrResolution(t *testing.T) {
	for _, tc := range []struct {
		state, details, question string
		citeFirst                bool
	}{
		{"forbidden", "当前查询身份没有核验实时工单状态的权限。", "已读取工单 #321 附件 a.log，请回复现场是否已重启？", false},
		{"index_only", "未读取工单正文、附件或实时状态。", "工单 #321 已关闭，请问还需要排查吗？", false},
		{"no_match", "当前可查范围未匹配该工单", "工单 #321 不存在，请核对工单号？", false},
		{"failed", "未能完整查询工单", "当前无权限，请联系管理员？", false},
		{"read", "指定文本附件暂不可用，未取得内容。", "附件已经读过，请问问题解决了吗？", true},
	} {
		t.Run(tc.state, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				if q.Query == "#321" {
					return []a.Issue{{ID: "321", Summary: "索引快照"}}, nil
				}
				require.True(t, q.Explicit && q.ReadBody)
				require.Equal(t, "a.log", q.Attachment)
				if tc.state == "no_match" {
					return nil, nil
				}
				if tc.state == "failed" {
					return nil, context.DeadlineExceeded
				}
				return []a.Issue{{ID: q.ID, Summary: "索引快照", Details: tc.details, StatusState: tc.state, AttachmentState: "unavailable"}}, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				raw := toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
				if tc.state == "forbidden" {
					// A lower-quality search result cannot supersede the actual refusal.
					require.Contains(t, toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "#321"}), "索引快照")
				}
				r := ask("purpose", tc.question)
				if tc.citeFirst {
					var ticket struct {
						EvidenceID string `json:"evidence_id"`
					}
					require.NoError(t, json.Unmarshal([]byte(raw), &ticket))
					r.AnswerItems = append(guide(ticket.EvidenceID).AnswerItems, r.AnswerItems...)
				}
				return r, nil
			})
			s := open(t, c)
			receive(t, s, message("ticket", "one", "NSAG 工单 #321 请查看正文和附件 a.log", 100))
			process(t, s)
			text := deliver(t, s, "sent").Text
			require.Contains(t, text, "#321")
			require.Equal(t, 1, strings.Count(text, tc.details), text)
			require.NotContains(t, text, tc.question)
		})
	}
}

func TestNSAGRepeatedIssueLookupUsesLatestReceipt(t *testing.T) {
	const stale = "上次状态为「已关闭」。"
	for _, tc := range []struct{ state, want string }{
		{"read", "本次状态为「已重开」。"},
		{"forbidden", "当前查询身份没有核验实时工单状态的权限。"},
		{"no_match", "当前可查范围未匹配该工单"},
		{"failed", "本次未能完整查询工单"},
	} {
		t.Run(tc.state, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			gets := 0
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				if q.Query == "#321" {
					return []a.Issue{{ID: "321", Summary: "本地索引"}}, nil
				}
				if q.ID == "322" {
					require.False(t, q.Explicit)
					return []a.Issue{{ID: "322", Summary: "其他工单"}}, nil
				}
				require.True(t, q.Explicit)
				require.Equal(t, "321", q.ID)
				gets++
				if gets == 1 {
					return []a.Issue{{ID: q.ID, StatusState: "read", Details: stale}}, nil
				}
				switch tc.state {
				case "no_match":
					return nil, nil
				case "failed":
					return nil, context.DeadlineExceeded
				}
				return []a.Issue{{ID: q.ID, StatusState: tc.state, Details: tc.want}}, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				get := func(id string) string {
					return toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/" + id})
				}
				var first struct {
					ID string `json:"evidence_id"`
				}
				require.NoError(t, json.Unmarshal([]byte(get("321")), &first))
				require.NotEmpty(t, first.ID)
				get("321")
				require.NotContains(t, get("322"), "evidence_id")
				toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "#321"})
				return guide(first.ID), nil
			})
			s := open(t, c)
			receive(t, s, message("ticket", "one", "NSAG 工单 #321 当前状态？", 100))
			process(t, s)
			text := deliver(t, s, "sent").Text
			require.Equal(t, 2, gets)
			require.NotContains(t, text, stale)
			require.NotContains(t, text, "其他工单")
			require.Equal(t, 1, strings.Count(text, "#321"))
			require.Contains(t, text, tc.want)
		})
	}
}

func TestNSAGIssueIndexThenWithdrawal(t *testing.T) {
	turns := fixtureQuestions(t, "SYN-20261220-ISSUE-WITHDRAW-001")
	require.Len(t, turns, 3)
	checkIndexThenWithdrawal(t, turns)
}

func TestNSAGIssueLocalThenCancel(t *testing.T) {
	turns := fixtureQuestions(t, "SYN-20261220-ISSUE-LOCAL-001")
	require.Len(t, turns, 2)
	checkIndexThenWithdrawal(t, turns)
}

func checkIndexThenWithdrawal(t *testing.T, turns []string) {
	t.Helper()
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
	callCount := 0
	c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
		callCount++
		require.False(t, q.Explicit || q.ReadBody || q.Attachment != "")
		return []a.Issue{{ID: "321", Summary: "本地索引", StatusState: "index_only"}}, nil
	}
	var status []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "issue_status" {
			require.Empty(t, d.Sources)
			status = append(status, d.Outcome)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		raw := toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "#321"})
		require.NotContains(t, raw, "evidence_id")
		return ask("time", "工单 #321 已关闭，故障时间？"), nil
	})
	s := open(t, c)
	for i, question := range turns {
		status = nil
		receive(t, s, message(strconv.Itoa(i), "one", question, c.Clock().UnixMilli()+int64(i)+1))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		require.NotContains(t, d.Text, "已关闭")
		require.Equal(t, 1, callCount)
		require.Contains(t, d.Text, "仅凭本地索引无法确认工单是否关闭")
		if i == 0 {
			require.Equal(t, []string{"index_only"}, status)
			require.Contains(t, d.Text, "未读取工单正文、附件或实时状态")
		} else {
			require.Equal(t, []string{"withdrawn"}, status)
			require.Contains(t, d.Text, "本轮未查询工单")
		}
		none(t, s)
	}
}

func TestNSAGIssueWithdrawalStopsBothTools(t *testing.T) {
	const (
		withdraw = "NSAG 工单 #321，先不要查这张工单，只看产品手册。"
		skipped  = "本轮未查询工单，未核实状态、正文或附件。"
	)
	for _, tc := range []struct{ name, msg, question, want string }{
		{"site", withdraw, "故障时间？", "故障时间？"},
		{"cancel_short", "NSAG 工单 #321，请不要查单，先看看配置。", "故障时间？", "故障时间？"},
		{"cancel_local", "NSAG 工单 #321，只看本地记录。算了，先别查单了。", "故障时间？", "故障时间？"},
		{"cancel_after_online", "NSAG 工单 #321，暂时别在线查，本地记录也不要查了。", "故障时间？", "故障时间？"},
		{"cancel_before_local", "NSAG 工单 #321，别在线查，也不要在本地查。", "故障时间？", "故障时间？"},
		{"cancel_after_sample", `NSAG 工单 #321，配置示例：{"说明":"只看本地索引"}。取消本次查询。`, "故障时间？", "故障时间？"},
		{"cancel_index", "NSAG 工单 #321，只查本地索引。算了，先别查这张工单。", "故障时间？", "故障时间？"},
		{"cancel_cache", "NSAG 工单 #321，仅查本地缓存。取消本次查询。", "故障时间？", "故障时间？"},
		{"decline_index", "NSAG 工单 #321，请不要查本地索引。", "故障时间？", "故障时间？"},
		{"decline_issue_index", "NSAG 工单 #321，只查本地工单索引。现在取消本次索引查询。", "故障时间？", "故障时间？"},
		{"decline_specific", "NSAG 工单 #321，只查索引。算了，别查工单 #321 了。", "故障时间？", "故障时间？"},
		{"decline_offline", "NSAG 工单 #321，只查索引。算了，离线也别查了。", "故障时间？", "故障时间？"},
		{"unverified_status", withdraw, "这单已关闭，现场恢复了吗？", skipped},
		{"implicit_status", withdraw, "已受理，请确认故障时间？", skipped},
		{"closure", "NSAG 工单 #321，先别查。只凭上次结果能确认它已经关闭了吗？", "故障时间？", "仅凭本地索引无法确认工单是否关闭。" + skipped},
		{"site_status", withdraw, "浏览器已关闭后重新打开过吗？", "浏览器已关闭后重新打开过吗？"},
		{"site_action", withdraw, "已关闭浏览器并重新打开过吗？", "已关闭浏览器并重新打开过吗？"},
		{"pronoun", "NSAG 工单 #321，请读取正文和附件 a.log。这次先别查它的状态。", "故障时间？", "故障时间？"},
		{"permission", withdraw, "哪个页面提示无权限？", "哪个页面提示无权限？"},
		{"invented", withdraw, "工单 #321 已关闭，已读附件 a.log，现场恢复了吗？", skipped},
		{"no_tool", withdraw, "已读取附件 a.log，请确认故障时间？", skipped},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				t.Errorf("unexpected issue lookup, live=%v", q.Explicit)
				return nil, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if tc.name == "no_tool" {
					return ask("time", tc.question), nil
				}
				get, _ := callTool(t, in.MCP, in.MCP.Token, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
				require.NotContains(t, get, "evidence_id")
				require.Contains(t, get, "用户已取消工单查询")
				require.Equal(t, "error", toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "#321"}))
				return ask("time", tc.question), nil
			})
			s := open(t, c)
			receive(t, s, message("withdrawn", "one", tc.msg, 100))
			process(t, s)
			require.Equal(t, tc.want, deliver(t, s, "sent").Text)
		})
	}
}

func TestNSAGIndexOnlyLookupNeverConfirmsLiveState(t *testing.T) {
	const unverified = "工单 #321 已关闭，已读取附件 a.log，请问还需要排查吗？"
	for _, tc := range []struct{ name, message string }{
		{"index", "NSAG 工单 #321 请只查本地索引。"},
		{"records", "NSAG 工单 #321，只看本地记录。"},
		{"local_ticket", "NSAG 工单 #321，仅查看本地工单。"},
		{"no_online", "NSAG 工单 #321，暂时不要在线查，先看本地。"},
		{"no_online_only", "NSAG 工单 #321，先别在线查询。"},
		{"no_online_details", "NSAG 工单 #321，查看正文和附件 a.log，先别去线上查。"},
		{"local_miss", "NSAG 工单 #321，先别在线查，能确认已关闭吗？"},
		{"local_failed", "NSAG 工单 #321，只看本地记录。"},
		{"no_network", "NSAG 工单 #321，别查实时工单，只查本地缓存。"},
		{"cancel_live", "NSAG 工单 #321，只查索引，取消本次实时查询。"},
		{"local", "NSAG 工单 #321 只查本地，先别查它的实时状态。"},
		{"offline", "NSAG 工单 #321 请离线查询，不要调用 KWS。"},
		{"clarified", "NSAG，客户端登录异常。"},
		{"search", "NSAG 工单 #321 当前进度？"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Clock = func() time.Time { return time.UnixMilli(1000) }
			c.Products, c.ComposeGuidance = pair(t), true
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			var lookups []string
			c.Observe = func(d a.Diagnostic) {
				if strings.HasPrefix(d.Stage, "issue_") {
					lookups = append(lookups, d.Stage+"/"+d.Outcome)
				}
			}
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				if q.Explicit || q.ReadBody || q.Attachment != "" {
					t.Error("index request must not enable a live reader")
				}
				switch tc.name {
				case "local_miss":
					return nil, nil
				case "local_failed":
					return nil, context.DeadlineExceeded
				}
				if q.Query == "#321" {
					return []a.Issue{{ID: "321", Summary: "工单索引快照"}}, nil
				}
				return []a.Issue{{ID: q.ID, Summary: "索引快照", Details: "未读取工单正文、附件或实时状态。", StatusState: "index_only"}}, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				tool, args := "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"}
				if tc.name == "search" {
					tool, args = "search_issues", map[string]any{"product_id": "nsag", "query": "#321"}
				}
				raw := toolResult(t, in, tool, args)
				require.NotContains(t, raw, "evidence_id")
				return ask("purpose", unverified), nil
			})
			s := open(t, c)
			if tc.name == "clarified" {
				receive(t, s, message("first", "one", "#321", 900))
				process(t, s)
				require.Contains(t, deliver(t, s, "sent").Text, "产品")
			}
			receive(t, s, message("lookup", "one", tc.message, 1100))
			process(t, s)
			text := deliver(t, s, "sent").Text
			require.NotContains(t, text, unverified)
			require.Contains(t, text, "#321")
			if tc.name == "local_miss" || tc.name == "local_failed" {
				require.Contains(t, text, "本地索引")
				require.NotContains(t, text, "已关闭")
				require.Contains(t, text, "实时状态")
				require.Equal(t, tc.name == "local_miss", strings.Contains(text, "未匹配"))
				return
			}
			require.Contains(t, text, "未读取工单正文、附件或实时状态")
			want := []string{"issue_status/index_only", "issue_reply/notice"}
			if tc.name == "search" {
				want = append([]string{"issue_index/matched"}, want...)
			}
			require.Equal(t, want, lookups)
		})
	}
}

func TestNSAGIssueSearchOnlyNotice(t *testing.T) {
	const (
		request = "NSAG 工单 #321 的当前进度？"
		claim   = "工单 #321 已关闭，已读取附件 a.log，请问还需要排查吗？"
		site    = "请问故障几点发生？"
		miss    = "本地索引未匹配"
		failed  = "未能完整查询本地索引"
		live    = "当前查询身份没有核验实时工单状态的权限。"
	)
	for _, tc := range []struct{ name, message, query, want string }{
		{"empty", request, "#321", miss},
		{"unexpected_id", request, "#321", failed},
		{"timeout", request, "321", failed},
		{"offline", "NSAG 工单 #321 只查本地索引。", "工单 #321", miss},
		{"site_question", request, "Redmine 321", miss},
		{"status_only", "NSAG 工单 #321 请只查状态，不要读这张工单的附件。", "#321", miss},
		{"clarified", "NSAG，客户端登录异常。", "#321", miss},
		{"other_user", "NSAG，客户端登录异常。", "#321", ""},
		{"earlier_get", request, "#321", live},
		{"later_get", request, "#321", live},
		{"different_id", request, "#3210", ""},
		{"sample-id", `NSAG 登录失败，配置示例：{"工单":"#321"}`, "#321", ""},
		{"real-id", request + `配置示例：["#654"]`, "#321", miss},
		{"patch", request, "7.0.29.2-patch005", ""},
		{"non_exact", request, "请查 #321", ""},
		{"later_page", request, "#321", ""},
		{"later_page_multiple_projects", request, "#321", ""},
		{"cancelled", "NSAG 工单 #321 不要查了。", "#321", ""},
		{"multiple", "NSAG 工单 #321、#456 的进度？", "#321", ""},
		{"other_product", "CA 工单 #321 的进度？", "#321", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			c.Clock = func() time.Time { return time.UnixMilli(1000) }
			if tc.name == "later_page_multiple_projects" {
				c.Products[0].Resources = append([]catalog.Resource{{Kind: "issue", Ref: "extra", Scope: catalog.Scope{All: true}}}, c.Products[0].Resources...)
			}
			var attempts []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "issue_index" {
					attempts = append(attempts, d.Outcome)
				}
			}
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				require.NotEqual(t, "cancelled", tc.name, "withdrawn search reached the index")
				require.NotEqual(t, "other_product", tc.name, "unrelated product reached the index")
				if q.ID != "" {
					require.Equal(t, "321", q.ID)
					require.True(t, q.Explicit)
					return []a.Issue{{ID: "321", Summary: "索引快照", Details: live, StatusState: "forbidden"}}, nil
				}
				require.False(t, q.Explicit || q.ReadBody)
				require.Empty(t, q.Attachment)
				if tc.name == "timeout" {
					return nil, context.DeadlineExceeded
				}
				if tc.name == "unexpected_id" {
					return []a.Issue{{ID: "322", Summary: "其他工单的状态"}}, nil
				}
				if q.Project == "extra" {
					return []a.Issue{{ID: "321", Summary: "另一个项目"}}, nil
				}
				return nil, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				get := func() {
					raw := toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
					require.Contains(t, raw, live)
				}
				if tc.name == "earlier_get" {
					get()
				}
				args := map[string]any{"product_id": "nsag", "query": tc.query}
				if strings.HasPrefix(tc.name, "later_page") {
					args["start"] = 2
				}
				raw := toolResult(t, in, "search_issues", args)
				if tc.name == "timeout" || tc.name == "unexpected_id" || tc.name == "cancelled" || tc.name == "other_product" {
					require.Equal(t, "error", raw)
				} else {
					require.Equal(t, "[]", raw)
				}
				if tc.name == "later_get" {
					get()
				}
				if tc.name == "site_question" || tc.want == "" {
					return ask("fault_time", site), nil
				}
				return ask("purpose", claim), nil
			})
			s := open(t, c)
			if tc.name == "clarified" || tc.name == "other_user" {
				user := "one"
				if tc.name == "other_user" {
					user = "two"
				}
				receive(t, s, message("first", user, "#321", 900))
				process(t, s)
				require.Contains(t, deliver(t, s, "sent").Text, "产品")
			}
			receive(t, s, message("ticket", "one", tc.message, 1100))
			process(t, s)
			text := deliver(t, s, "sent").Text
			require.NotContains(t, text, claim)
			if tc.want == "" {
				require.Equal(t, site, text)
				require.Empty(t, attempts)
				return
			}
			if tc.want == failed {
				require.Equal(t, []string{"unavailable"}, attempts)
			} else {
				require.Equal(t, []string{"no_match"}, attempts)
			}
			require.Contains(t, text, "#321")
			require.Contains(t, text, tc.want)
			if tc.want == live {
				require.NotContains(t, text, miss)
			}
			if tc.name == "site_question" {
				require.Contains(t, text, site)
			}
		})
	}
}

func TestNSAGIssueNoticeWaitsForProductScope(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
	c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
		require.True(t, q.Explicit)
		return []a.Issue{{ID: q.ID, Summary: "索引快照（非实时）", Details: "未核实现场状态。", StatusState: "index_only"}}, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		raw := toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
		require.Contains(t, raw, "evidence_id")
		return ask("version", "请提供现场版本。"), nil
	})
	s := open(t, c)
	receive(t, s, message("ticket", "one", "NSAG 工单 #321，现场要怎么排查？", 100))
	process(t, s)
	text := deliver(t, s, "sent").Text
	require.NotContains(t, text, "索引快照")
	require.Contains(t, text, "版本")
}

func TestNSAGIssueDiagnosticsRespectRequestedScope(t *testing.T) {
	for _, tc := range []struct {
		request, status, body, file string
		want                        []string
	}{
		{"只查状态，不要读正文和附件 a.log", "forbidden", "private", "private", []string{"issue_status/forbidden"}},
		{"只查状态，不要读这张工单的附件 a.log。", "read", "private", "private", []string{"issue_status/read"}},
		{"读取正文和附件 a.log", "read", "read", "unverified", []string{"issue_status/read", "issue_body/read", "issue_attachment/unverified"}},
		{"查看处理记录", "forbidden", "forbidden", "", []string{"issue_status/forbidden", "issue_body/forbidden"}},
		{"请查询实时状态、正文和公开处理记录。如果当前无法读取，请明确说明失败原因。", "login_required", "login_required", "", []string{"issue_status/login_required", "issue_body/login_required"}},
		{"只查状态", "unavailable", "", "", []string{"issue_status/unavailable"}},
		{"读取附件 a.log", "read", "", "unavailable", []string{"issue_status/read", "issue_attachment/unavailable"}},
		{"读取正文和附件 a.log", "read", "", "", []string{"issue_status/read", "issue_body/not_read", "issue_attachment/not_read"}},
		{"读取正文和附件 a.log", "private", "private", "private", []string{"issue_status/index_only", "issue_body/not_read", "issue_attachment/not_read"}},
	} {
		t.Run(tc.request, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			var lookups []string
			c.Observe = func(d a.Diagnostic) {
				if strings.HasPrefix(d.Stage, "issue_") {
					require.Empty(t, d.Sources)
					lookups = append(lookups, d.Stage+"/"+d.Outcome)
				}
			}
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				require.True(t, q.Explicit)
				return []a.Issue{{ID: q.ID, Summary: "索引快照", Details: "工单查询范围说明",
					StatusState: tc.status, BodyState: tc.body, AttachmentState: tc.file}}, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				raw := toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
				require.NotContains(t, raw, "private")
				var ticket struct {
					EvidenceID string `json:"evidence_id"`
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &ticket))
				require.NotEmpty(t, ticket.EvidenceID)
				return guide(ticket.EvidenceID), nil
			})
			s := open(t, c)
			receive(t, s, message("ticket", "one", "NSAG 工单 #321 "+tc.request, 100))
			process(t, s)
			d := deliver(t, s, "sent")
			require.Equal(t, append(tc.want, "issue_reply/notice"), lookups)
			require.Contains(t, d.Text, "工单查询范围说明")
			require.NotContains(t, d.Text, "任意生成")
		})
	}
}
