package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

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

func TestNSAGIssueDiagnosticsRespectRequestedScope(t *testing.T) {
	for _, tc := range []struct {
		request, status, body, file string
		want                        []string
	}{
		{"只查状态，不要读正文和附件 a.log", "forbidden", "private", "private", []string{"issue_status/forbidden"}},
		{"读取正文和附件 a.log", "read", "read", "unverified", []string{"issue_status/read", "issue_body/read", "issue_attachment/unverified"}},
		{"查看处理记录", "forbidden", "forbidden", "", []string{"issue_status/forbidden", "issue_body/forbidden"}},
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
