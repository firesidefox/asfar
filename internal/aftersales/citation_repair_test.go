package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestCitationRepairRequiresCurrentOriginalAndNewValidation(t *testing.T) {
	const question = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const opened = "管理端页面作为反向代理资源时先确认目标和范围。远程运维优先受控管理通道，内网限定来源再评估。"
	const searchOnly = "管理端页面反向代理资源。未打开资料的专有内容。"
	const checked = "**先确认访问范围与目标。** 远程运维优先受控管理通道。目标是本机还是另一台管理台？"
	const invalid = "ev_000000000000000"
	all := catalog.Scope{All: true}
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Timeout = time.Minute
	c.Groups = map[string][]string{"room": {"nsag"}}
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: all}}}}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{
		{ID: "a", Title: "接入", Content: opened, Original: opened, DocumentID: "d", GitPath: "ops.md", Revision: "1", Approved: true, Scope: all},
		{ID: "b", Title: "搜索", Content: searchOnly, Original: searchOnly, DocumentID: "s", GitPath: "lead.md", Revision: "1", Approved: true, Scope: all},
	}}}}})
	require.NoError(t, err)
	var mode, handle string
	var calls int
	var trace []a.Diagnostic
	c.Observe = func(d a.Diagnostic) { trace = append(trace, d) }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if in.Repair {
			require.Equal(t, 2, calls)
			require.Empty(t, in.ThreadID)
			require.Nil(t, in.MCP)
			require.Contains(t, in.Prompt, opened)
			for _, private := range []string{invalid, handle, "错误的原始草稿", "未打开资料的专有内容"} {
				require.NotContains(t, in.Prompt, private)
			}
			r := guide("ev_1")
			r.AnswerItems[0].Text = checked
			switch mode {
			case "swap":
				return guide("ev_2"), nil
			case "second-error":
				return codex.Result{}, codex.ErrResult
			case "unsafe":
				r.AnswerItems[0].Text = "**可以发布。** 远程运维优先受控管理通道。"
			}
			return r, nil
		}
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "管理端页面反向代理资源"})
		require.Contains(t, raw, "未打开资料的专有内容")
		require.Contains(t, raw, "受控管理通道")
		if mode != "search" {
			raw = toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "d"})
			var page struct {
				Passages []struct {
					ID string `json:"evidence_id"`
				}
			}
			require.NoError(t, json.Unmarshal([]byte(raw), &page))
			require.Len(t, page.Passages, 1)
			handle = page.Passages[0].ID
		}
		r := guide(invalid)
		r.AnswerItems[0].Text = "**错误的原始草稿。** 请删除配置。"
		switch mode {
		case "mixed":
			r.AnswerItems[0].EvidenceIDs = []string{handle, invalid}
		case "non-handle":
			r.AnswerItems[0].EvidenceIDs = []string{invalid, "d"}
		case "short":
			r.AnswerItems[0].EvidenceIDs = []string{"ev_1"}
		case "image":
			r.Images = []string{"image-1"}
		case "combined":
			r.AnswerItems = append(r.AnswerItems, ask("version", "版本？").AnswerItems[0])
		case "escalate":
			r.Escalations = []json.RawMessage{json.RawMessage(`{"event_id":"x","product_id":"nsag","confirm_refs":["a"],"cancel_refs":[]}`)}
		}
		return r, nil
	})
	s := open(t, c)
	for i, tc := range []struct {
		name     string
		attempts int
		ok       bool
	}{
		{"unknown", 2, true}, {"mixed", 2, true}, {"unsafe", 2, false}, {"swap", 2, false}, {"second-error", 2, false},
		{"search", 1, false}, {"non-handle", 1, false}, {"short", 1, false}, {"image", 1, false}, {"combined", 1, false}, {"escalate", 1, false}, {"handoff", 1, false},
	} {
		mode, calls, trace = tc.name, 0, nil
		msg := question
		if mode == "handoff" {
			msg += "请转研发。"
		}
		receive(t, s, message(mode, mode, msg, int64(1001+i)))
		done, err := s.Process(t.Context())
		require.True(t, done)
		require.Equal(t, tc.attempts, calls, mode)
		if tc.ok || mode == "unsafe" {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, a.ErrUnverified, mode)
		}
		d := deliver(t, s, "sent")
		require.Equal(t, tc.ok, d.Composed, mode)
		require.Empty(t, d.AtUserIDs)
		require.NotContains(t, d.Text, "错误的原始草稿")
		require.NotContains(t, d.Text, "可以发布")
		if tc.ok {
			require.Contains(t, d.Text, checked)
			require.NotContains(t, d.Text, "搜索")
		}
		buf, err := json.Marshal(trace)
		require.NoError(t, err)
		require.NotContains(t, string(buf), invalid)
		require.NotContains(t, string(buf), "错误的原始草稿")
		require.Equal(t, tc.attempts == 2, strings.Contains(string(buf), "repair_passages"), mode)
		if mode == "search" {
			require.Contains(t, string(buf), "no_eligible_passages")
		}
		if tc.attempts == 2 {
			require.Contains(t, string(buf), "citation_repair")
			require.Contains(t, string(buf), "unknown_evidence")
		}
	}
}
