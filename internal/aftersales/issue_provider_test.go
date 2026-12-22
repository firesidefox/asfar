package aftersales_test

import (
	"context"
	"strings"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func issueProviderConfig(t *testing.T) a.Config {
	t.Helper()
	c := nsagPilotConfig(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
	return c
}

func TestNSAGIssueProviderFailurePreservesLatestReceipt(t *testing.T) {
	const (
		progress = "NSAG 工单 #321 当前进度？"
		local    = "NSAG 工单 #321，请只查本地索引，能确认它已经关闭了吗？"
		current  = "本次状态为「已重开」。"
		denied   = "当前查询身份没有核验实时工单状态的权限。"
		stale    = "上次状态为「已关闭」。"
	)
	for _, tc := range []struct {
		name, question, want string
		cause                error
	}{
		{"status", progress, current, codex.ErrProviderUnavailable},
		{"status-with-sample", progress + `附上一段配置样例：{"说明":"请查看工单 #567 的正文和附件 a.log。"}`, current, codex.ErrProviderUsageLimit},
		{"forbidden", "NSAG 工单 #321 当前状态？", denied, codex.ErrProviderUsageLimit},
		{"miss", progress, "当前可查范围未匹配该工单", codex.ErrProviderUnavailable},
		{"reader-error", progress, "本次未能完整查询工单", codex.ErrProviderUsageLimit},
		{"local", local, "仅凭本地索引无法确认工单是否关闭", codex.ErrProviderUsageLimit},
		{"local-search", local, "仅凭本地索引无法确认工单是否关闭", codex.ErrProviderUnavailable},
		{"updated", progress, current, codex.ErrProviderUsageLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := issueProviderConfig(t)
			var reads []a.IssueQuery
			var trace []string
			c.Observe = func(d a.Diagnostic) { trace = append(trace, d.Stage+"/"+d.Outcome) }
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				reads = append(reads, q)
				row := a.Issue{ID: "321", StatusState: "read", Details: current}
				switch tc.name {
				case "updated":
					if len(reads) == 1 {
						row.Details = stale
					}
				case "forbidden":
					row.StatusState, row.Details = "forbidden", denied
				case "miss":
					return nil, nil
				case "reader-error":
					return nil, context.DeadlineExceeded
				case "local", "local-search":
					row = a.Issue{ID: "321", StatusState: "index_only", Summary: "索引快照"}
				}
				return []a.Issue{row}, nil
			}
			count := 1
			if tc.name == "updated" {
				count = 2
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if tc.name == "local-search" {
					toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "#321"})
				} else {
					for range count {
						toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
					}
				}
				return codex.Result{}, tc.cause
			})
			s := open(t, c)
			receive(t, s, message("ticket", "one", tc.question, c.Clock().UnixMilli()))
			_, err := s.Process(t.Context())
			require.ErrorIs(t, err, tc.cause)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.Len(t, reads, count)
			for _, q := range reads {
				require.Equal(t, tc.question != local, q.Explicit)
				require.False(t, q.ReadBody)
				require.Empty(t, q.Attachment)
			}
			want := "execute/provider_unavailable"
			if tc.cause == codex.ErrProviderUsageLimit {
				want = "execute/provider_usage_limit"
			}
			require.Contains(t, trace, want)
			require.Contains(t, trace, "issue_reply/notice")
			require.Contains(t, trace, "failure_reply/issue_reply")
			if tc.name == "reader-error" {
				require.Contains(t, trace, "issue_lookup/unavailable")
			}
			require.Contains(t, d.Text, tc.want)
			require.NotContains(t, d.Text, stale)
			require.Equal(t, 1, strings.Count(d.Text, "#321"))
			none(t, s)
		})
	}
}

func TestNSAGIssueProviderFailureRequiresCurrentStandaloneLookup(t *testing.T) {
	const (
		request = "NSAG 工单 #321 当前进度？"
		status  = "本次状态为「处理中」。"
	)
	for _, tc := range []struct {
		name, question string
		reads          int
	}{
		{"withdrawn", "NSAG 工单 #321，先别查单。", 0},
		{"no-lookup", request, 0},
		{"change-request", "NSAG 请关闭工单 #321", 1},
		{"other-tool", request, 1},
		{"other-user", request, 1},
		{"mixed", request + "现场登录后跳回首页，怎么排查？", 1},
		{"handoff", "NSAG 请查工单 #321 的状态。请转研发。", 1},
		{"body", "NSAG 请查工单 #321 的正文和附件 a.log。", 1},
		{"stale", request, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := issueProviderConfig(t)
			reads := 0
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				reads++
				return []a.Issue{{ID: q.ID, StatusState: "read", Details: status}}, nil
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if tc.name != "no-lookup" && (tc.name != "other-user" || reads == 0) {
					toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
					if tc.name == "other-user" {
						return ask("fault_time", "故障时间？"), nil
					}
					if tc.name == "other-tool" {
						toolResult(t, in, "get_version", map[string]any{"product_id": "nsag", "version": "7.0.29.2"})
					}
				}
				return codex.Result{}, codex.ErrProviderUnavailable
			})
			s := open(t, c)
			if tc.name == "other-user" {
				receive(t, s, message("seed", "another", request, c.Clock().UnixMilli()))
				process(t, s)
				require.Contains(t, deliver(t, s, "sent").Text, status)
			}
			receive(t, s, message("ticket", "one", tc.question, c.Clock().UnixMilli()))
			_, err := s.Process(t.Context())
			require.ErrorIs(t, err, codex.ErrProviderUnavailable)
			if tc.name == "stale" {
				c.Snapshot = "other-publication"
				s = open(t, c)
			}
			d := deliver(t, s, "sent")
			require.Equal(t, tc.reads, reads)
			require.Empty(t, d.AtUserIDs)
			require.NotContains(t, d.Text, status)
			if tc.name == "handoff" {
				require.Contains(t, d.Text, "未通知研发")
			} else if tc.name != "stale" {
				require.Contains(t, d.Text, "模型服务暂时不可用")
			}
			none(t, s)
		})
	}
}
