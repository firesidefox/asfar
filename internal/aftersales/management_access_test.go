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

func TestManagementAccessFailureRetainsOnlyRequestedFacts(t *testing.T) {
	const first = "NSAG 管理页面反代。异地临时维护本机管理台，用 UKey 登录，怎么接入？"
	const stage = "登录页才用 UKey。"
	const route = "远程运维优先受控管理通道，限定来源的内网访问再评估反代。"
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Timeout = time.Minute
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: catalog.Scope{All: true}}}}}
	c.Groups = map[string][]string{"room": {"nsag"}}
	all := retrieval.Scope{All: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true, Bindings: []retrieval.Binding{{KBID: "docs", Scope: all, Items: []retrieval.Item{{
		ID: "a", Title: "管理面", Content: route, Original: route, DocumentID: "d", GitPath: "ops.md", Revision: "1", Approved: true, Scope: all,
	}}}}}})
	require.NoError(t, err)
	var repairs int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			repairs++
			require.Nil(t, in.MCP)
			require.Contains(t, in.Prompt, route)
			return codex.Result{}, codex.ErrResult
		}
		var p struct {
			Message      string
			Observations catalog.Observations
			Ref          string `json:"message_ref"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Empty(t, in.ThreadID)
		require.Contains(t, in.Prompt, first)
		require.Len(t, p.Observations, 1)
		if p.Message == "7.0.29.2" {
			require.Contains(t, in.Prompt, stage)
			o := p.Observations[0]
			require.Equal(t, p.Ref, o.Source)
			require.Equal(t, "nsag-1", o.ObjectRef)
			require.Equal(t, "7.0.29.2", o.Version)
			return ask("purpose", "请确认维护时段。"), nil
		}
		require.Empty(t, p.Observations[0].Version)
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": first})
		require.Contains(t, raw, route)
		return codex.Result{}, codex.ErrResult
	})
	s := open(t, c)
	for i, tc := range []struct{ id, text, want string }{{"first", first, "选证书"}, {"stage", stage, "完整版本号"}, {"release", "7.0.29.2", "维护时段"}} {
		receive(t, s, message(tc.id, "m", tc.text, int64(1001+i)))
		taken, err := s.Process(t.Context())
		require.True(t, taken)
		if i < 2 {
			require.ErrorIs(t, err, codex.ErrResult)
		} else {
			require.NoError(t, err)
		}
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, tc.want)
		require.False(t, d.Composed)
		require.Empty(t, d.AtUserIDs)
	}
	require.Equal(t, 2, repairs)
}

func TestManagementAccessRepairAndFeedback(t *testing.T) {
	const original = "接着问 NSAG 管理页面反代。外地临时维护本机管理台，用 UKey 登录，应该优先用什么接入方式？"
	const feedback = "是登录页签名时才用 UKey。"
	const initial = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const scope = "外地实施人员临时维护本机管理台，用 UKey 登录。"
	const passage = "远程运维优先受控管理通道，限定来源的内网访问再评估反代。"
	const checked = "**远程运维优先受控管理通道。** 请确认 UKey 是打开页面前选证书，还是在登录页签名？"
	c := setup(t)
	c.ComposeGuidance = true
	c.Products = []catalog.Product{{Code: "NSAG", Name: "网关", Enabled: true, Resources: []catalog.Resource{{Kind: "document", Ref: "docs", Purpose: "answer", Scope: catalog.Scope{All: true}}}}}
	c.Groups = map[string][]string{"room": {"nsag"}}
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
			if mode == "unpublished" {
				require.Contains(t, in.Prompt, "管理台只读查询")
				require.NotContains(t, in.Prompt, "实测业务访问")
			}
			switch mode {
			case "invalid", "unknown":
				return codex.Result{}, codex.ErrResult
			case "forged", "repair-forged-open":
				return guide("outside"), nil
			case "repair-error-open", "repair-error-search":
				return codex.Result{}, codex.ErrTurn
			case "repair-timeout-open", "repair-timeout-unknown":
				return codex.Result{}, context.DeadlineExceeded
			}
			r := guide("ev_1")
			r.AnswerItems[0].Text = checked
			return r, nil
		}
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message == feedback || p.Message == scope {
			next = in.Prompt
			require.Empty(t, in.ThreadID)
			return ask("version", "请补充设备版本。"), nil
		}
		raw := toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "受控管理通道"})
		var hits retrieval.Result
		require.NoError(t, json.Unmarshal([]byte(raw), &hits))
		require.Len(t, hits.Evidence, 1)
		if strings.HasPrefix(mode, "repair-") && mode != "repair-error-search" {
			doc := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "d"})
			require.Contains(t, doc, passage)
		}
		switch mode {
		case "bad-handle-open", "bad-handle-scope", "bad-handle-search", "bad-handle-handoff":
			if mode != "bad-handle-search" {
				doc := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "d"})
				require.Contains(t, doc, passage)
			}
			r := guide("malformed")
			r.AnswerItems[0].Text = "**只能改用 TCP 反向代理。**"
			return r, nil
		case "sdk-opened", "sdk-unknown", "sdk-transfer", "sdk-search":
			if mode != "sdk-search" {
				doc := toolResult(t, in, "read_document", map[string]any{"product_id": "nsag", "document_id": "d"})
				require.Contains(t, doc, passage)
			}
			return codex.Result{}, codex.ErrTurn
		}
		if mode == "unpublished" {
			r := guide(hits.Evidence[0].ID)
			r.AnswerItems[0].Text = "**远程运维优先受控管理通道。** 该功能可用。"
			return r, nil
		}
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
		{"unpublished", "sent", 2, true, true, true},
		{"recovered", "sent", 2, true, true, true},
		{"invalid", "sent", 2, false, true, true},
		{"unknown", "unknown", 2, false, true, false},
		{"forged", "sent", 2, false, false, false},
		{"repair-forged-open", "sent", 2, false, true, true},
		{"repair-error-open", "sent", 2, false, true, true},
		{"repair-error-search", "sent", 2, false, false, false},
		{"repair-timeout-open", "sent", 2, false, true, true},
		{"repair-timeout-unknown", "unknown", 2, false, true, false},
		{"handoff", "sent", 1, false, false, false},
		{"sdk-opened", "sent", 1, false, true, true},
		{"sdk-unknown", "unknown", 1, false, true, false},
		{"sdk-transfer", "sent", 1, false, false, false},
		{"sdk-search", "sent", 1, false, false, false},
		{"bad-handle-open", "sent", 1, false, true, true},
		{"bad-handle-scope", "sent", 1, false, true, true},
		{"bad-handle-search", "sent", 1, false, false, false},
		{"bad-handle-handoff", "sent", 1, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode, next, execution, calls = tc.name, "", "", 0
			q, answer, want := original, feedback, "选证书"
			if mode == "unpublished" {
				q += "还没发布资源。"
			}
			if mode == "bad-handle-scope" {
				q, answer, want = initial, scope, "访问来源"
			}
			if mode == "handoff" || mode == "sdk-transfer" || mode == "bad-handle-handoff" {
				q += "请转研发。"
			}
			receive(t, s, message("q"+mode, mode, q, 900))
			taken, err := s.Process(context.Background())
			require.True(t, taken)
			require.Equal(t, tc.tries, calls)
			if tc.composed {
				require.NoError(t, err)
			} else if strings.HasPrefix(tc.name, "bad-handle") {
				require.ErrorIs(t, err, a.ErrUnverified)
				require.Equal(t, "unverified_output", execution)
			} else if strings.HasPrefix(tc.name, "sdk-") {
				require.ErrorIs(t, err, codex.ErrTurn)
				require.Equal(t, "sdk_turn_failed", execution)
			} else {
				require.ErrorIs(t, err, codex.ErrResult)
				require.Equal(t, "invalid_model_result", execution)
			}
			d := deliver(t, s, tc.status)
			require.Equal(t, tc.composed, d.Composed)
			require.NotContains(t, d.Text, "只能改用")
			require.Empty(t, d.AtUserIDs)
			if tc.specific {
				require.Contains(t, d.Text, want)
				if mode == "bad-handle-scope" {
					require.Contains(t, d.Text, "用途")
					require.Contains(t, d.Text, "本机还是另一台")
					require.Contains(t, d.Text, "UKey 还是用口令")
				}
				require.NotContains(t, d.Text, "登录方式")
			} else {
				require.Contains(t, d.Text, "稍后重试")
			}
			if !tc.composed {
				require.NotContains(t, d.Text, "〔")
			}
			receive(t, s, message("a"+mode, mode, answer, 1100))
			process(t, s)
			deliver(t, s, "sent")
			require.NotEmpty(t, next)
			if tc.keep {
				require.Contains(t, next, q)
				require.Contains(t, next, want)
			} else {
				require.NotContains(t, next, "previous_case")
			}
		})
	}
}
