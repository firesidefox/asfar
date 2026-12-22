package aftersales_test

import (
	"context"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// Redmine ticket numbers are not product identifiers. Make the fake reader
// return a matching row even for the wrong product, so merely hiding a
// receipt or relying on a miss cannot make this test pass.
func TestNSAGIssueReaderScope(t *testing.T) {
	const request = "工单 #321，请查看正文和附件 local.log。"
	for _, tc := range []struct {
		name, text string
		allowed    bool
	}{
		{"other", "CA " + request, false},
		{"other-version", "CA 1.2 " + request, false},
		{"other-name", "证书服务 " + request, false},
		{"other-alias", "CertCenter " + request, false},
		{"mixed", "NSAG 与 CA 的" + request, false},
		{"mixed-version", "NSAG 7.0.29.2 和 CA 1.2 的" + request, false},
		{"unconfigured", "AISG " + request, false},
		{"unconfigured-mixed", "NSAG 与 AISG 的" + request, false},
		{"unconfigured-ca", "NSAG 与 CA 的" + request, false},
		{"named", "NSAG " + request, true},
		{"details-default", request, true},
		{"patch-default", "请核对 7.0.29.2-patch005 的" + request, true},
		{"alias", "NSAG706 " + request, true},
		{"sample", "NSAG " + request + `配置样例：{"product":"CA 1.2","ticket":"#567"}`, true},
		{"status-default", "请查询工单 #321 的当前状态。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := setup(t)
			c.ComposeGuidance = true
			c.Groups = map[string][]string{"room": {"nsag"}}
			c.Products = pair(t)
			c.Products[0].Aliases = []string{"NSAG706"}
			c.Products[1].Aliases = []string{"CertCenter"}
			if strings.HasPrefix(tc.name, "unconfigured") {
				c.Products = c.Products[:1]
			}
			c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
			var reads []a.IssueQuery
			c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				reads = append(reads, q)
				return []a.Issue{{ID: "321", Summary: "仅限目标产品的索引", Details: "仅限目标产品的详情", StatusState: "read"}}, nil
			}
			var results []string
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				results = append(results,
					toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "#321"}),
					toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"}))
				return ask("time", "请提供发生时间。"), nil
			})
			s := open(t, c)
			receive(t, s, message("m", "one", tc.text, 100))
			process(t, s)
			d := deliver(t, s, "sent")
			none(t, s)
			require.Empty(t, d.AtUserIDs)
			if !tc.allowed {
				require.Empty(t, reads)
				require.NotContains(t, d.Text, "仅限目标产品")
				require.NotContains(t, d.Text, "未匹配")
				require.NotContains(t, d.Text, "无权限")
				for _, result := range results {
					require.Equal(t, "error", result)
				}
				return
			}
			require.Len(t, reads, 2)
			require.False(t, reads[0].Explicit)
			require.True(t, reads[1].Explicit)
			if tc.name == "patch-default" {
				require.Equal(t, "7.0.29.2-patch005", reads[1].Version)
			}
			if tc.name == "status-default" {
				require.False(t, reads[1].ReadBody)
				require.Empty(t, reads[1].Attachment)
			} else {
				require.True(t, reads[1].ReadBody)
				require.Equal(t, "local.log", reads[1].Attachment)
			}
			require.Contains(t, results[1], "evidence_id")
			require.Contains(t, d.Text, "仅限目标产品的详情")
		})
	}
}

func TestNSAGIssueAmbiguousStatusKeepsOnlyIndex(t *testing.T) {
	for _, defaults := range [][]string{nil, {"nsag", "ca"}} {
		c := setup(t)
		c.Clock = func() time.Time { return time.UnixMilli(150) }
		c.ComposeGuidance = true
		c.Groups = map[string][]string{"room": defaults}
		c.Products = pair(t)
		c.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: "nsag-redmine", Scope: catalog.Scope{All: true}}}
		var reads []a.IssueQuery
		c.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
			reads = append(reads, q)
			return []a.Issue{{ID: "321", Summary: "索引快照"}}, nil
		}
		runs := 0
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			runs++
			require.Contains(t, in.Prompt, "工单 #321")
			toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
			return ask("time", "请提供发生时间。"), nil
		})
		s := open(t, c)
		receive(t, s, message("first", "one", "请查询工单 #321 的进度。", 100))
		process(t, s)
		first := deliver(t, s, "sent")
		require.Empty(t, reads)
		require.Zero(t, runs)
		require.Contains(t, first.Text, "产品")
		receive(t, s, message("second", "one", "NSAG", 200))
		process(t, s)
		next := deliver(t, s, "sent")
		require.Len(t, reads, 1)
		require.False(t, reads[0].Explicit || reads[0].ReadBody)
		require.Contains(t, next.Text, "#321")
		require.Contains(t, next.Text, "本地索引")
		none(t, s)
	}
}
