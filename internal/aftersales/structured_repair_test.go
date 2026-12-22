package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestRecoverMalformedPublishedAnswer(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(100) }
	c.Timeout = 60 * time.Second
	all := retrieval.Scope{All: true}
	const excerpt = "远程维护前先核对管理通道与实际授权范围。"
	const good = "**远程维护前先核对管理通道与实际授权范围。**"
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{{
		ID: "a", Title: "运维", Content: excerpt, Original: excerpt, DocumentID: "d", GitPath: "ops.md", Revision: "1", Approved: true, Scope: all,
	}}}}}})
	require.NoError(t, err)
	var mode, ref string
	var calls int
	var phases []string
	var diagnosis []string
	var selected, retrieved []string
	var form string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "retrieval":
			retrieved = d.Sources
		case "model_result", "repair_result":
			require.Empty(t, d.Sources)
			diagnosis = append(diagnosis, d.Stage+"/"+d.Outcome)
		case "repair_passages":
			require.Equal(t, "selected", d.Outcome)
			selected = d.Sources
		}
		if d.Stage == "repair_id_form" {
			form = d.Outcome
			require.Empty(t, d.Sources)
		}
		if d.Stage == "structure_repair" || d.Stage == "repair_citations" {
			phases = append(phases, d.Outcome)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.LessOrEqual(t, calls, 2)
		if !in.Repair {
			if mode == "empty" {
				return codex.Result{}, codex.ErrResult
			}
			raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "远程维护"})
			var hits retrieval.Result
			require.NoError(t, json.Unmarshal([]byte(raw), &hits))
			require.Len(t, hits.Evidence, 1)
			ref = hits.Evidence[0].ID
			if mode == "transport" {
				return codex.Result{}, codex.ErrTurn
			}
			if mode == "invalid" {
				return codex.Result{ThreadID: "thread"}, nil
			}
			return codex.Result{}, codex.ErrResult
		}
		require.Nil(t, in.MCP)
		require.Empty(t, in.ThreadID)
		require.True(t, in.ComposeGuidance)
		require.Contains(t, in.Prompt, "远程维护如何准备")
		require.Contains(t, in.Prompt, "现场部署")
		var p struct {
			Manual []struct {
				ID      string `json:"evidence_id"`
				Passage string `json:"passage"`
			} `json:"manual"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Len(t, p.Manual, 1)
		require.NotContains(t, in.Prompt, ref)
		require.Equal(t, "ev_1", p.Manual[0].ID)
		require.Contains(t, p.Manual[0].Passage, "管理通道")
		r := guide(p.Manual[0].ID)
		r.AnswerItems[0].Text = good
		switch mode {
		case "repeat":
			return codex.Result{}, codex.ErrResult
		case "forged":
			return guide("stale"), nil
		case "original":
			return guide(ref), nil
		case "unselected":
			return guide("ev_2"), nil
		case "zero", "padded":
			return guide(map[string]string{"zero": "ev_0", "padded": "ev_01"}[mode]), nil
		case "duplicate":
			r.AnswerItems[0].EvidenceIDs = []string{"ev_1", "ev_1"}
		case "escalate":
			r.Escalations = []json.RawMessage{json.RawMessage(`{"event_id":"x","product_id":"nsag","confirm_refs":["a"],"cancel_refs":[]}`)}
		case "unsafe":
			r.AnswerItems[0].Text = good + " 请立即重启服务。"
		}
		return r, nil
	})
	s := open(t, c)
	for i, tc := range []struct {
		mode    string
		calls   int
		problem error
		ok      bool
	}{
		{"good", 2, nil, true}, {"invalid", 2, nil, true}, {"repeat", 2, codex.ErrResult, false},
		{"forged", 2, codex.ErrResult, false}, {"escalate", 2, codex.ErrResult, false}, {"unsafe", 2, nil, false},
		{"original", 2, codex.ErrResult, false}, {"unselected", 2, codex.ErrResult, false}, {"duplicate", 2, codex.ErrResult, false},
		{"zero", 2, codex.ErrResult, false}, {"padded", 2, codex.ErrResult, false},
		{"empty", 1, codex.ErrResult, false}, {"transport", 1, codex.ErrTurn, false},
		{"transfer", 1, codex.ErrResult, false}, {"issuer", 1, codex.ErrResult, false},
	} {
		mode, calls, phases, form = tc.mode, 0, nil, ""
		diagnosis, selected, retrieved = nil, nil, nil
		question := "远程维护如何准备？"
		switch mode {
		case "transfer":
			question = "远程维护遇到故障，请转研发"
		case "issuer":
			question = "远程维护能否用 CA 签发的证书？"
		}
		receive(t, s, message(mode, mode, question, int64(100+i)))
		taken, err := s.Process(context.Background())
		require.True(t, taken)
		require.Equal(t, tc.calls, calls, tc.mode)
		require.ErrorIs(t, err, tc.problem)
		if tc.calls == 2 {
			require.Len(t, retrieved, 1)
			require.Equal(t, retrieved, selected)
		} else {
			require.Empty(t, selected)
		}
		switch mode {
		case "invalid":
			require.Equal(t, []string{"model_result/missing_lists"}, diagnosis)
		case "repeat":
			require.Equal(t, []string{"model_result/unknown", "repair_result/unknown"}, diagnosis)
		case "escalate":
			require.Equal(t, []string{"model_result/unknown", "repair_result/unexpected_shape"}, diagnosis)
		case "transport":
			require.Empty(t, diagnosis)
		}
		d := deliver(t, s, "sent")
		require.Equal(t, tc.ok, d.Composed)
		require.Empty(t, d.AtUserIDs)
		require.NotContains(t, d.Text, "重启")
		if tc.ok {
			require.Contains(t, d.Text, good)
			require.Equal(t, []string{"valid_structure"}, phases)
		} else {
			require.NotContains(t, d.Text, excerpt)
			if mode == "transfer" || mode == "issuer" {
				require.Equal(t, []string{"skipped"}, phases)
			}
			if want := map[string]string{"forged": "other", "original": "long_handle", "unselected": "out_of_range", "zero": "zero", "padded": "padded"}[mode]; want != "" {
				require.Equal(t, want, form)
				require.Equal(t, []string{"outside_selection", "invalid_citations"}, phases)
			} else {
				require.Empty(t, form)
			}
			if mode == "duplicate" {
				require.Equal(t, []string{"duplicate", "invalid_citations"}, phases)
			}
		}
	}
}

func TestReadOnlyTimeoutFinishesFromOpenedOriginal(t *testing.T) {
	for _, opened := range []bool{true, false} {
		t.Run(map[bool]string{true: "opened_original", false: "search_only"}[opened], func(t *testing.T) {
			c := setup(t)
			c.ComposeGuidance = true
			c.Timeout = 120 * time.Second
			all := retrieval.Scope{All: true}
			c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: all}}}}
			const excerpt = "远程维护前先核对管理通道与实际授权范围。"
			var err error
			c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true,
				Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{{
					ID: "a", Title: "运维", Content: excerpt, Original: excerpt, DocumentID: "d", GitPath: "ops.md", GitPart: 1, Revision: "1", Approved: true, Scope: all,
				}}}}}})
			require.NoError(t, err)
			calls := 0
			var recovery string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "timeout_recovery" {
					recovery = d.Outcome
				}
			}
			c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
				calls++
				deadline, ok := ctx.Deadline()
				require.True(t, ok)
				if !in.Repair {
					require.LessOrEqual(t, time.Until(deadline), 96*time.Second)
					require.Greater(t, time.Until(deadline), 75*time.Second)
					toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "远程维护"})
					if opened {
						raw := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "d"})
						require.Contains(t, raw, excerpt)
					}
					return codex.Result{}, context.DeadlineExceeded
				}
				require.Nil(t, in.MCP)
				require.Empty(t, in.ThreadID)
				require.LessOrEqual(t, time.Until(deadline), 30*time.Second)
				require.Contains(t, in.Prompt, excerpt)
				res := guide("ev_1")
				res.AnswerItems[0].Text = "**" + excerpt + "**"
				return res, nil
			})
			s := open(t, c)
			receive(t, s, message("timeout", "person", "NSAG 远程维护如何准备？", 100))
			taken, err := s.Process(t.Context())
			require.True(t, taken)
			if opened {
				require.NoError(t, err)
				require.Equal(t, 2, calls)
				require.Equal(t, "valid_structure", recovery)
				d := deliver(t, s, "sent")
				require.True(t, d.Composed)
				require.Contains(t, d.Text, excerpt)
			} else {
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.Equal(t, 1, calls)
				require.Equal(t, "no_eligible_passages", recovery)
				require.NotContains(t, deliver(t, s, "sent").Text, excerpt)
			}
		})
	}
}

func TestReadOnlyRepairRetriesOneTimeoutWithinTurn(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Timeout = 120 * time.Second
	all := retrieval.Scope{All: true}
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: all}}}}
	const excerpt = "远程维护前先核对管理通道与实际授权范围。"
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{{
			ID: "a", Title: "运维", Content: excerpt, Original: excerpt, DocumentID: "d", GitPath: "ops.md", GitPart: 1, Revision: "1", Approved: true, Scope: all,
		}}}}}})
	require.NoError(t, err)
	var calls, retries int
	var repairPrompt string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "repair_retry" {
			require.Equal(t, "timeout", d.Outcome)
			retries++
		}
	}
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if !in.Repair {
			toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "远程维护"})
			toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "d"})
			return codex.Result{}, codex.ErrResult
		}
		require.Nil(t, in.MCP)
		require.Empty(t, in.ThreadID)
		deadline, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(deadline), 30*time.Second)
		if calls == 2 {
			repairPrompt = in.Prompt
			return codex.Result{}, context.DeadlineExceeded
		}
		require.Equal(t, 3, calls)
		require.Equal(t, repairPrompt, in.Prompt)
		r := guide("ev_1")
		r.AnswerItems[0].Text = "**" + excerpt + "**"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("repair-timeout", "person", "NSAG 远程维护如何准备？", 100))
	taken, err := s.Process(t.Context())
	require.True(t, taken)
	require.NoError(t, err)
	require.Equal(t, 3, calls)
	require.Equal(t, 1, retries)
	d := deliver(t, s, "sent")
	require.True(t, d.Composed)
	require.Contains(t, d.Text, excerpt)
}
