package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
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
	t.Run("fixed", func(t *testing.T) { checkDeliveredProbe(t, false) })
	t.Run("composed", func(t *testing.T) { checkDeliveredProbe(t, true) })
}

func checkDeliveredProbe(t *testing.T, composed bool) {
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
		if composed {
			r.AnswerItems[0].Text = "**请核对诊断日志。** 先确认主机是否发出请求。"
		}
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
		{"received", "后端收到了主机的请求，但没看到响应。", "sent", 1100, true},
		{"sent", "后端确认已发出响应，主机没有收到回包。", "sent", 1100, true},
		{"unknown", "还不确定后端是否收到请求。", "sent", 1100, false},
		{"duplicate", "请核对后端有没有收到请求。", "sent", 1100, false},
		{"unrelated", "客户端收到了一条通知。", "sent", 1100, false},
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
			require.Equal(t, composed, first.Composed)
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

func TestComposedProbeFollowsObservationsAcrossThreeTurns(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	const original = "NSAG 7.0.29.2，两台网关检测同一个后端，主机 ping 不通，备机正常。"
	const received = "用户经 VPN 访问业务正常。下一跳邻居解析正常。后端收到了主机的请求，但没看到响应。"
	const replied = "后端确认已发出响应，主机没有收到回包。"
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		var p struct {
			Message  string
			Target   string `json:"probe_target"`
			Previous *struct {
				Original string
				Answers  []string
			} `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message == original {
			require.Nil(t, p.Previous)
		} else {
			require.NotNil(t, p.Previous)
			require.Equal(t, original, p.Previous.Original)
			require.Contains(t, in.Prompt, `"observed_version":"7.0.29.2"`)
			switch p.Message {
			case received:
				require.Empty(t, p.Previous.Answers)
				require.Contains(t, p.Target, "是否发出响应")
			case replied:
				require.Equal(t, []string{received}, p.Previous.Answers)
				require.Contains(t, p.Target, "入口")
				require.NotContains(t, p.Target, "是否发出响应")
			}
		}
		answer := guide(lookup(t, in).ID)
		answer.AnswerItems[0].Text = "**请核对诊断日志。** 按同一时间对比主机入口和沿途记录。"
		return answer, nil
	})
	s := open(t, c)
	for _, text := range []string{original, received, replied} {
		now += 1000
		receive(t, s, message(strconv.FormatInt(now, 10), "one", text, now-10))
		process(t, s)
		d := deliver(t, s, "sent")
		require.True(t, d.Composed)
		if text != original {
			require.NotContains(t, d.Text, "同一时段")
			require.NotContains(t, d.Text, "邻居")
		}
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
