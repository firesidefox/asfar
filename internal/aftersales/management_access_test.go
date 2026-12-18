package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestManagementAccessRepairAndFeedback(t *testing.T) {
	const original = "接着问 NSAG 管理页面反代。外地临时维护本机管理台，用 UKey 登录，应该优先用什么接入方式？"
	const feedback = "是登录页签名时才用 UKey。"
	const passage = "远程运维优先受控管理通道，限定来源的内网访问再评估反代。"
	const checked = "**远程运维优先受控管理通道。** 请确认 UKey 是打开页面前选证书，还是在登录页签名？"
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Timeout = time.Minute
	all := retrieval.Scope{All: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{{
		ID: "a", Title: "管理面", Content: passage, Original: passage, DocumentID: "d", GitPath: "ops.md", Revision: "1", Approved: true, Scope: all,
	}}}}}})
	require.NoError(t, err)
	var mode, next, execution string
	var calls int
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "execute" {
			execution = d.Outcome
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if in.Repair {
			require.Nil(t, in.MCP)
			require.Empty(t, in.ThreadID)
			require.NotContains(t, in.Prompt, "只能改用")
			require.Contains(t, in.Prompt, passage)
			switch mode {
			case "invalid", "unknown":
				return codex.Result{}, codex.ErrResult
			case "forged":
				return guide("outside"), nil
			}
			r := guide("ev_1")
			r.AnswerItems[0].Text = checked
			return r, nil
		}
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message == feedback {
			next = in.Prompt
			require.Empty(t, in.ThreadID)
			return ask("version", "请补充设备版本。"), nil
		}
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "受控管理通道"})
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.Len(t, hits.Evidence, 1)
		if mode == "overclaim" {
			r := guide(hits.Evidence[0].ID)
			r.AnswerItems[0].Text = "**可以发布，但只能改用 TCP 反向代理。** 远程运维优先受控管理通道。"
			return r, nil
		}
		return codex.Result{}, codex.ErrResult
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, status             string
		tries                    int
		composed, specific, keep bool
	}{
		{"overclaim", "sent", 2, true, true, true},
		{"recovered", "sent", 2, true, true, true},
		{"invalid", "sent", 2, false, true, true},
		{"unknown", "unknown", 2, false, true, false},
		{"forged", "sent", 2, false, false, false},
		{"handoff", "sent", 1, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, next, execution, calls = tc.name, "", "", 0
			q := original
			if mode == "handoff" {
				q += "请转研发。"
			}
			receive(t, s, message("q"+mode, mode, q, 900))
			taken, err := s.Process(context.Background())
			require.True(t, taken)
			require.Equal(t, tc.tries, calls)
			if tc.composed {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, codex.ErrResult)
				require.Equal(t, "invalid_model_result", execution)
			}
			d := deliver(t, s, tc.status)
			require.Equal(t, tc.composed, d.Composed)
			require.NotContains(t, d.Text, "只能改用")
			require.Empty(t, d.AtUserIDs)
			if tc.specific {
				require.Contains(t, d.Text, "选证书")
				require.NotContains(t, d.Text, "登录方式")
			} else {
				require.Contains(t, d.Text, "稍后重试")
			}
			if !tc.composed {
				require.NotContains(t, d.Text, "〔")
			}
			receive(t, s, message("a"+mode, mode, feedback, 1100))
			process(t, s)
			deliver(t, s, "sent")
			require.NotEmpty(t, next)
			if tc.keep {
				require.Contains(t, next, original)
				require.Contains(t, next, "选证书")
			} else {
				require.NotContains(t, next, "previous_case")
			}
		})
	}
}
