package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPairedProbeDiscardsWholeDraftOnBadCitation(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var stages []string
	c.Observe = func(d a.Diagnostic) {
		stages = append(stages, d.Stage+"/"+d.Outcome)
	}
	first := true
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		if !first {
			require.Empty(t, in.ThreadID)
			require.Contains(t, in.Prompt, "同一时段")
			require.NotContains(t, in.Prompt, "草稿")
			return ask("fault_time", "何时开始异常？"), nil
		}
		first = false
		draft := guide(lookup(t, in).ID)
		draft.AnswerItems[0].EvidenceIDs = append(draft.AnswerItems[0].EvidenceIDs, "missing")
		draft.AnswerItems[0].Text = "**核对诊断日志。** 草稿错误地建议切换主备。"
		return draft, nil
	})
	s := open(t, c)
	receive(t, s, message("pair", "one", "主机无法 ping 通同一后端资源，备机可以，怎么核对诊断日志？", 900))
	process(t, s)
	d := deliver(t, s, "sent")
	require.False(t, d.Composed)
	require.Contains(t, d.Text, "同一时段")
	require.Contains(t, d.Text, "下一跳")
	require.NotContains(t, d.Text, "草稿")
	require.NotContains(t, d.Text, "〔")
	require.Contains(t, stages, "verification/evidence_format")
	require.Contains(t, stages, "guidance/fallback")
	receive(t, s, message("feedback", "one", "用户经 VPN 访问业务失败。", 1100))
	process(t, s)
	deliver(t, s, "sent")
}

func TestDeliveredProbeRequestKeepsOnlyRelatedResults(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	const original = "NSAG 7.0.29.2 主备探测后端结果不同，诊断日志如何核对？"
	var follow codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		var m struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &m))
		if m.Message != original {
			follow = in
			return ask("fault_time", "发生时间？"), nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请核对诊断日志。** 未经核实的草稿，建议切换主备。"
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		user, feedback, status string
		at                     int64
		keep                   bool
	}{
		{"paired", "主机走 eth0，备机走 eth1，实际业务正常。", "sent", 1100, true},
		{"service", "用户经 VPN 访问业务失败。", "sent", 1100, true},
		{"related", "查到了，后端收到备机的请求，没有收到主机的。", "sent", 1100, true},
		{"vague", "还是不行", "sent", 1100, false},
		{"another", "另一个问题，业务正常但页面报错", "sent", 1100, false},
		{"stale", "业务正常", "sent", 602000, false},
		{"undelivered", "用户经 VPN 访问业务失败。", "failed", 1100, false},
		{"different", "CA 业务异常", "sent", 1100, false},
	} {
		t.Run(tc.user, func(t *testing.T) {
			receive(t, s, message("q"+tc.user, tc.user, original, 900))
			process(t, s)
			first := deliver(t, s, tc.status)
			require.False(t, first.Composed)
			require.Contains(t, first.Text, "同一时段")
			follow = codex.Input{}
			receive(t, s, message("a"+tc.user, tc.user, tc.feedback, tc.at))
			process(t, s)
			deliver(t, s, "sent")
			require.NotEmpty(t, follow.Prompt)
			require.Empty(t, follow.ThreadID)
			require.NotContains(t, follow.Prompt, "未经核实的草稿")
			if tc.keep {
				require.Contains(t, follow.Prompt, original)
				require.Contains(t, follow.Prompt, `"observed_version":"7.0.29.2"`)
				require.Contains(t, follow.Prompt, `"last_delivered_reply"`)
				require.Contains(t, follow.Prompt, "同一时段")
			} else {
				require.NotContains(t, follow.Prompt, `"previous_case"`)
				require.NotContains(t, follow.Prompt, `"last_delivered_reply"`)
			}
		})
	}
}

func TestImageAfterDeliveredGuidanceRetainsQuestionWithoutAssumingDevice(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = fixture(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Image = func(_ context.Context, code string) ([]byte, error) { return pngData(t, code[0]), nil }
	const original = "NSAG 7.0.29.2 登录失败，诊断日志在哪？"
	var got codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if len(in.Images) > 0 {
			got = in
			return ask("affected_object", "截图是哪台设备的？"), nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**"
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		user, text, quote string
		keep              bool
	}{
		{"one", "按刚才要求补充截图", "", true},
		{"quote", "", "out-qquote", true},
		{"unknown", "", "unknown", false},
		{"other", "另一个问题，截图如下", "", false},
		{"unrelated", "截图", "", false},
	} {
		receive(t, s, message("q"+tc.user, tc.user, original, 900))
		process(t, s)
		require.True(t, deliver(t, s, "sent").Composed)
		m := message("a"+tc.user, tc.user, tc.text, 1100)
		m.Images = []ingress.Image{{Number: 1, Code: "photo"}}
		m.Quoted, m.ReplyToBot, m.QuotedID = tc.quote != "", true, tc.quote
		got = codex.Input{}
		receive(t, s, m)
		process(t, s)
		deliver(t, s, "sent")
		require.Len(t, got.Images, 1)
		require.Empty(t, got.ThreadID)
		require.NotContains(t, got.Prompt, `"observed_version"`)
		if tc.keep {
			require.Contains(t, got.Prompt, original)
			require.Contains(t, got.Prompt, "系统诊断页")
		} else {
			require.NotContains(t, got.Prompt, `"previous_case"`)
		}
	}
}
