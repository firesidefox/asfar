package aftersales_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestDiagnosticsNeverIncludeInputOrDraft(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	var mu sync.Mutex
	var events []a.Diagnostic
	c.Observe = func(d a.Diagnostic) { mu.Lock(); defer mu.Unlock(); events = append(events, d) }
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.Contains(t, in.Prompt, "目标链路")
			require.NotContains(t, in.Prompt, "私有草稿")
			return codex.Result{}, codex.ErrResult
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**查看诊断日志。** 私有草稿先核对心跳 IP 的选路。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("test", "one", "后端服务器无法 ping 通，诊断日志怎么看？访客编号 secret-765。", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.NotContains(t, d.Text, "心跳")
	mu.Lock()
	defer mu.Unlock()
	raw, err := json.Marshal(events)
	require.NoError(t, err)
	for _, k := range []string{"retrieval", "target_mismatch", "repair_failed", "delivery", "sent"} {
		require.Contains(t, string(raw), k)
	}
	for _, k := range []string{"secret-765", "访客", "心跳", "私有草稿", "系统诊断页"} {
		require.NotContains(t, string(raw), k)
	}
}

func TestSDKFailureDiagnostic(t *testing.T) {
	c := setup(t)
	var outcome string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "execute" {
			outcome = d.Outcome
		}
	}
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		return codex.Result{}, codex.ErrTurn
	})
	s := open(t, c)
	receive(t, s, message("failed", "one", "无法登录", 100))
	_, err := s.Process(context.Background())
	require.ErrorIs(t, err, codex.ErrTurn)
	require.Equal(t, "sdk_turn_failed", outcome)
}

func TestProbeCannotRecommendPatchEvenDuringRepair(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = fixture(t)
	var id string
	c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			id = lookup(t, in).ID
		} else {
			require.Contains(t, in.Prompt, "只读核对")
			require.Nil(t, in.MCP)
		}
		r := guide(id)
		r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。** 接着在两台设备上逐台串行安装。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("probe", "one", "升级后探测后端超时，诊断日志怎么看？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.NotContains(t, d.Text, "安装")
	require.False(t, d.Composed)
}

func TestProbeFallbackCollectsOnlyRelevantEvidence(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	all := retrieval.Scope{All: true}
	var err error
	c.Knowledge, err = retrieval.New([]retrieval.Product{{ID: "nsag", Name: "网关", Enabled: true,
		Bindings: []retrieval.Binding{{KBID: "manual", Scope: all, Items: []retrieval.Item{{
			ID: "chunk", DocumentID: "doc", GitPath: "docs/check.md", Title: "诊断日志",
			Content: "请核对诊断日志。", Original: "请核对诊断日志。", Scope: all, Approved: true, Revision: "1",
		}}}}}})
	require.NoError(t, err)
	var id string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if !in.Repair {
			id = lookup(t, in).ID
			r := guide(id)
			r.AnswerItems[0].Text = "**请核对诊断日志。** 建议切换主备。"
			return r, nil
		}
		r := guide(id)
		r.AnswerItems[0].Text = "**请核对诊断日志。** 已知缺陷已修复。"
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, question string
		want, avoid    []string
	}{
		{"endpoint", "升级后两台探测上游服务时一台超时", []string{"后端", "源 IP", "出接口", "路由", "邻居", "下一跳", "VPN", "升级包", "补丁号"}, []string{"心跳"}},
		{"peer", "心跳口间歇丢包，后端检测正常。", []string{"心跳", "角色", "双向", "源地址", "丢包", "告警"}, []string{"后端", "VPN", "升级包", "补丁号"}},
		{"planned", "两台网关心跳超时，计划升级后再排查", []string{"心跳", "角色"}, []string{"升级包", "补丁号"}},
		{"changed", "升到 2.0.1 后心跳地址不通", []string{"心跳", "升级包", "补丁号"}, []string{"后端"}},
	} {
		receive(t, s, message(tc.name, tc.name, tc.question, 100))
		process(t, s)
		d := deliver(t, s, "sent")
		require.False(t, d.Composed)
		for _, word := range tc.want {
			require.Contains(t, d.Text, word, tc.question)
		}
		for _, word := range append(tc.avoid, "已修复", "建议切换", "诊断日志") {
			require.NotContains(t, d.Text, word, tc.question)
		}
	}
}
