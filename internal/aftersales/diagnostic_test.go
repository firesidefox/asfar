package aftersales_test

import (
	"context"
	"encoding/json"
	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
	"sync"
	"testing"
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
