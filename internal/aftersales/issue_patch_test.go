package aftersales_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/issueindex"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func patchIndex(t *testing.T) *issueindex.Index {
	t.Helper()
	// A ticket can appear in several patch lists. Exercise the real
	// index without binding a live status or attachment reader.
	const rows = `[{"id":321,"role":"support"},
		{"id":321,"version":"7.0.29.2-patch001","kind":"fix"},
		{"id":321,"version":"7.0.29.2-patch005","kind":"change"},
		{"id":321,"version":"7.0.29.1-patch005","kind":"feature"}]`
	path := filepath.Join(t.TempDir(), "tmp-20261220-issue-patches.json")
	require.NoError(t, os.WriteFile(path, []byte(fmt.Sprintf(`{"sha256":"%x","rows":%s}`, sha256.Sum256([]byte(rows)), rows)), 0600))
	idx, err := issueindex.Open(path)
	require.NoError(t, err)
	return idx
}

func TestNSAGIssuePatchProductCorrection(t *testing.T) {
	questions := fixtureQuestions(t, "SYN-20261220-ISSUE-PRODUCT-001")
	require.Len(t, questions, 2)
	for _, input := range []string{"7.0.29.2-patch005", "7.0.29.2-patch006", "7.0.29.2 patch005", "7.0.29.2 patch006"} {
		t.Run(input, func(t *testing.T) {
			patch := strings.Replace(input, " ", "-", 1)
			cfg := setup(t)
			cfg.Clock = func() time.Time { return time.UnixMilli(150) }
			cfg.Products, cfg.ComposeGuidance = pair(t), true
			cfg.Groups = map[string][]string{"room": {"nsag"}}
			cfg.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: issueindex.Project, Scope: catalog.Scope{All: true}}}
			idx := patchIndex(t)
			var reads []string
			cfg.ReadIssues = func(ctx context.Context, q a.IssueQuery) ([]a.Issue, error) {
				reads = append(reads, q.Version)
				require.Equal(t, "nsag", q.ProductID)
				require.Equal(t, issueindex.Project, q.Project)
				require.False(t, q.Explicit || q.ReadBody)
				require.Empty(t, q.Attachment)
				return idx.Read(ctx, q)
			}
			turn := 0
			cfg.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				turn++
				search := toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": "#321"})
				if turn == 1 {
					require.Equal(t, "error", search)
					return ask("purpose", "本轮无法核实 CA 索引是否收录，能补充工单标题吗？"), nil
				}
				if patch == "7.0.29.2-patch005" {
					require.Contains(t, search, "变更项")
					require.NotContains(t, search, "patch001")
					toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
				} else {
					require.Equal(t, "[]", search, "scope membership does not prove patch membership")
				}
				return ask("purpose", "工单已关闭，补丁已生效，还要排查吗？"), nil
			})
			s := open(t, cfg)
			receive(t, s, message("first", "one", questions[0], 100))
			process(t, s)
			first := deliver(t, s, "sent")
			require.Empty(t, reads)
			require.Contains(t, first.Text, "无法核实")
			receive(t, s, message("second", "one", strings.ReplaceAll(questions[1], "7.0.29.2-patch005", input), 200))
			process(t, s)
			next := deliver(t, s, "sent")
			require.Equal(t, 2, turn)
			require.Contains(t, next.Text, "#321")
			require.Contains(t, next.Text, patch)
			require.NotContains(t, next.Text, "已关闭")
			require.NotContains(t, next.Text, "patch001")
			require.NotContains(t, next.Text, "已生效")
			if patch == "7.0.29.2-patch005" {
				require.Equal(t, []string{patch, patch}, reads)
				require.Contains(t, next.Text, "收录")
				require.Contains(t, next.Text, "现场")
			} else {
				require.Equal(t, []string{patch}, reads)
				require.Contains(t, next.Text, "未匹配")
			}
			none(t, s)
		})
	}
}

func TestNSAGIssuePatchOriginal(t *testing.T) {
	idx := patchIndex(t)
	cfg := setup(t)
	cfg.Products, cfg.ComposeGuidance = pair(t), true
	cfg.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: issueindex.Project, Scope: catalog.Scope{All: true}}}
	var reads []a.IssueQuery
	cfg.ReadIssues = func(ctx context.Context, q a.IssueQuery) ([]a.Issue, error) {
		reads = append(reads, q)
		return idx.Read(ctx, q)
	}
	cfg.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		check := func(query string) string {
			return toolResult(t, in, "search_issues", map[string]any{"product_id": "nsag", "query": query})
		}
		require.Equal(t, "error", check("7.0.29.2-patch001"))
		require.Empty(t, reads)
		require.Contains(t, check("7.0.29.2-patch005"), "变更项")
		require.NotContains(t, check("#321"), "patch001")
		raw := toolResult(t, in, "get_issue", map[string]any{"product_id": "nsag", "issue_id": "nsag-redmine/321"})
		var reply struct {
			ID string `json:"evidence_id"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &reply))
		require.NotEmpty(t, reply.ID)
		return guide(reply.ID), nil
	})
	s := open(t, cfg)
	receive(t, s, message("lookup", "one", "NSAG 7.0.29.2-patch005，请查工单 #321 的状态。", 100))
	process(t, s)
	text := deliver(t, s, "sent").Text
	require.Contains(t, text, "7.0.29.2-patch005（变更项）")
	require.Contains(t, text, "非实时")
	require.NotContains(t, text, "patch001")
	require.NotContains(t, text, "7.0.29.1")
	require.Len(t, reads, 3)
	for _, q := range reads {
		require.Equal(t, "7.0.29.2-patch005", q.Version)
		require.Equal(t, q.ID == "321", q.Explicit)
	}
}

func TestNSAGIssuePatchSelection(t *testing.T) {
	const first, latest = "7.0.29.2-patch001", "7.0.29.2-patch005"
	const comparison = "NSAG 请比较 " + first + " 和 " + latest + " 的工单目录。"
	const mixed = "NSAG 请比较 " + first + " 和 7.0.29.2 PATCH005 的工单目录。"
	const upgrade = "NSAG 从 7.0.29.1 已升级至 7.0.29.2。请核对 " + latest + " 的记录。"
	for _, tc := range []struct {
		name, message, query, role, want string
	}{
		{"comparison-first", comparison, first, "", first},
		{"comparison-second", comparison, latest, "", latest},
		{"comparison-unlisted", comparison, "7.0.29.2-patch003", "", ""},
		{"comparison-ambiguous-ticket", comparison, "#321", "", ""},
		{"mixed-ticket", mixed, "#321", "", ""},
		{"mixed-directory", mixed, "V7.0.29.2 PATCH005", "", latest},
		{"spaced-repeated", "NSAG 请核对 V7.0.29.2  PATCH005 和 " + latest, "#321", "", latest},
		{"spaced-wrong-base", "NSAG 7.0.29.1 请核对 7.0.29.2 patch005 的工单。", "#321", "", ""},
		{"spaced-unlisted", "NSAG 请核对 7.0.29.2 patch005 的工单。", first, "", ""},
		{"incomplete-number", "NSAG 请核对 7.0.29.2 patch05 的工单。", "#321", "", ""},
		{"incomplete-base", "NSAG 请核对 7.0.29 patch005 的工单。", "#321", "", ""},
		{"partial-list", "NSAG 请核对 7.0.29.2 patch005 和 patch001 的工单。", "#321", "", ""},
		{"spaced-package", "NSAG 请核对 7.0.29.2 patch005.zip 的工单。", "#321", "", ""},
		{"spaced-package-and-directory", "NSAG 日志中有 7.0.29.2 patch001.zip，请查 " + latest, "#321", "", latest},
		{"current", upgrade, "#321", "current", latest},
		{"previous", upgrade, "#321", "previous", ""},
		{"standard", "NSAG 7.0.29.2 请查工单 #321。", "#321", "", "7.0.29.2"},
		{"restricted-binding", "NSAG " + latest + " 请查记录。", latest, "", ""},
		{"sample", `NSAG，配置示例：{"版本":"7.0.29.2-patch001"}。请查 7.0.29.2-patch005 的工单。`, "#321", "", latest},
		{"file", "NSAG 日志中有 7.0.29.2-patch001.zip，请查 " + latest + " 的记录。", "#321", "", latest},
		{"punctuation", "NSAG 请查 " + latest + ".", first, "", ""},
		{"repeat", "NSAG V7.0.29.2-PATCH005，请核对 " + latest + " 的记录。", "#321", "", latest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := setup(t)
			cfg.Products, cfg.ComposeGuidance = pair(t), true
			scope := catalog.Scope{All: true}
			if tc.name == "restricted-binding" {
				scope = catalog.Scope{Include: []string{"7.0.29.2"}}
			}
			cfg.Products[0].Resources = []catalog.Resource{{Kind: "issue", Ref: issueindex.Project, Scope: scope}}
			var reads []string
			cfg.ReadIssues = func(_ context.Context, q a.IssueQuery) ([]a.Issue, error) {
				reads = append(reads, q.Version)
				return nil, nil
			}
			var result string
			cfg.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				args := map[string]any{"product_id": "nsag", "query": tc.query}
				if tc.role != "" {
					args["version_role"] = tc.role
				}
				result = toolResult(t, in, "search_issues", args)
				return ask("time", "故障时间？"), nil
			})
			s := open(t, cfg)
			receive(t, s, message("input", "one", tc.message, 100))
			process(t, s)
			deliver(t, s, "sent")
			if tc.want == "" {
				require.Empty(t, reads)
				require.Equal(t, "error", result)
			} else {
				require.Equal(t, []string{tc.want}, reads)
				require.Equal(t, "[]", result)
			}
		})
	}
}
