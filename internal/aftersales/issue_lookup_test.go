package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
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
	c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
	c.ReadIssues = func(ctx context.Context, q a.IssueQuery) ([]a.Issue, error) {
		require.Equal(t, q.ID == "321", q.Explicit)
		if q.ID != "" {
			return []a.Issue{{ID: q.ID, Summary: "NSAG 索引快照（非实时）售后范围收录", Details: "未核验正文或附件。"}}, nil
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
			require.NotContains(t, get(other), "evidence_id")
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
}
