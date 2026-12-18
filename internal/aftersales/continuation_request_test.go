package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestContinuationAfterUnverifiedPlanKeepsOnlyRequestedDetails(t *testing.T) {
	const setupPlan = "NSAG 7.0.29.2 两台还没接线，进场前应预留哪些接口？"
	const remote = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const key = "外地临时维护本机管理台，用 UKey 登录，应该用什么接入方式？"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var follow codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message != setupPlan && p.Message != remote && p.Message != key {
			follow = in
			return ask("fault_time", "发生时间？"), nil
		}
		draft := guide(lookup(t, in).ID)
		draft.AnswerItems[0].Text = "**核对诊断日志。** 未核实的草稿声称已支持全部版本。"
		return draft, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		name, original, feedback, status string
		at                               int64
		keep                             bool
	}{
		{"new", setupPlan, "两台都是新设备，暂未承载业务。", "sent", 1100, true},
		{"active", setupPlan, "主机在跑业务，备机还没接线。", "sent", 1100, true},
		{"access", remote, "外地临时维护本机管理台，用 UKey 登录。", "sent", 1100, true},
		{"sign", key, "是登录页签名时才用 UKey。", "sent", 1100, true},
		{"handshake", key, "打开页面前就要选证书。", "sent", 1100, true},
		{"other", key, "需要重新申请证书吗？", "sent", 1100, false},
		{"target", remote, "只从内网访问另一台管理台，口令登录。", "sent", 1100, true},
		{"quoted-topic", remote, "另一个问题，内网访问业务失败。", "sent", 1100, false},
		{"unknown", setupPlan, "主机在跑业务，备机还没接线。", "unknown", 1100, false},
		{"late", remote, "外地临时维护本机管理台，用 UKey 登录。", "sent", 602000, false},
		{"vague", setupPlan, "是的。", "sent", 1100, false},
		{"next", remote, "下一步呢？", "sent", 1100, false},
		{"unrelated", remote, "客户端登录已经失败了，怎么重新安装？", "sent", 1100, false},
		{"repeat", setupPlan, "重复刚才的步骤", "sent", 1100, false},
		{"topic", setupPlan, "主机在跑业务，另一个问题是证书。", "sent", 1100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receive(t, s, message("q"+tc.name, tc.name, tc.original, 900))
			process(t, s)
			first := deliver(t, s, tc.status)
			if tc.original == setupPlan {
				for _, part := range []string{"管理", "业务", "心跳", "实地址", "浮动地址", "同步方向", "备份", "回退", "承载业务"} {
					require.Contains(t, first.Text, part)
				}
				require.NotContains(t, first.Text, "所在页面")
				require.NotContains(t, first.Text, "必须配置")
			}
			if tc.original == key {
				require.Contains(t, first.Text, "选证书")
				require.NotContains(t, first.Text, "登录方式")
			}
			require.False(t, first.Composed)
			require.NotContains(t, first.Text, "未核实的草稿")
			follow = codex.Input{}
			receive(t, s, message("a"+tc.name, tc.name, tc.feedback, tc.at))
			process(t, s)
			deliver(t, s, "sent")
			require.NotEmpty(t, follow.Prompt)
			require.Empty(t, follow.ThreadID)
			require.NotContains(t, follow.Prompt, "未核实的草稿")
			if tc.keep {
				var history struct {
					Previous struct{ Original string } `json:"previous_case"`
					Reply    string                    `json:"last_delivered_reply"`
				}
				require.NoError(t, json.Unmarshal([]byte(follow.Prompt), &history))
				require.Equal(t, tc.original, history.Previous.Original)
				require.Equal(t, first.Text, history.Reply)
			} else {
				require.NotContains(t, follow.Prompt, "previous_case")
				require.NotContains(t, follow.Prompt, "last_delivered_reply")
			}
		})
	}
}
