package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestContinuationReviewSelectedDeviceWithoutOCR(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Image = func(_ context.Context, code string) ([]byte, error) { return pngData(t, code[0]), nil }
	var selected codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if len(in.Images) != 2 {
			selected = in
			return ask("version", "第二台现场版本是什么？"), nil
		}
		var p struct{ Images []codex.Option }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Len(t, p.Images, 2)
		p.Images[0].Label, p.Images[1].Label = "第一台", "第二台"
		res := ask("affected_object", "登录失败的是第一台还是第二台？")
		res.AnswerItems[0].Options = p.Images
		return res, nil
	})
	s := open(t, c)
	m := message("two", "sender", "第一台是 NSAG 7.0.28，第二台版本不清楚，有一台登录失败。", 900)
	m.Images = []ingress.Image{{Number: 1, Code: "a"}, {Number: 2, Code: "b"}}
	receive(t, s, m)
	process(t, s)
	deliver(t, s, "sent")
	receive(t, s, message("second", "sender", "第二台", 1100))
	process(t, s)
	require.Len(t, selected.Images, 1)
	var p struct{ Observations catalog.Observations }
	require.NoError(t, json.Unmarshal([]byte(selected.Prompt), &p))
	if got, err := p.Observations.Resolve(catalog.Selection{ProductID: "nsag"}); err == nil {
		require.Empty(t, got.Version, "selected image #2 must not inherit device #1's text version")
	}
	require.Empty(t, selected.ThreadID, "the original thread still contains both images")
}

func TestMenuFollowupPreservesDisplayValueAsClueOnly(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Knowledge = fixture(t)
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var got string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message != "系统管理员看不到诊断菜单，它在什么位置？" {
			got = in.Prompt
			return ask("version", "请核对完整版本。"), nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**"
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		user, text string
		keep       bool
	}{
		{"display", "右上角显示的是 7.0。", true},
		{"display2", "页面右上角显示为 v8.1", true},
		{"other", "另一台网关右上角显示的是 7.0。", false},
		{"change", "右上角显示的是 7.0，刚升级到 7.0.29.2。", false},
		{"bare", "7.0", false},
	} {
		receive(t, s, message("q-"+tc.user, tc.user, "系统管理员看不到诊断菜单，它在什么位置？", 900))
		process(t, s)
		require.True(t, deliver(t, s, "sent").Composed)
		receive(t, s, message("follow-"+tc.user, tc.user, tc.text, 1100))
		process(t, s)
		deliver(t, s, "sent")
		if tc.keep {
			require.Contains(t, got, `"previous_case"`)
			require.Contains(t, got, "系统管理员看不到诊断菜单")
			require.NotContains(t, got, `"observed_version"`)
		} else {
			require.NotContains(t, got, `"previous_case"`)
		}
	}
}

func TestContinuationReviewGuidanceWindowAndTopic(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Knowledge = fixture(t)
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	const original = "NSAG 主机 7.0.28 登录失败，如何导出诊断日志？"
	var got codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var p struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message != original {
			got = in
			return ask("fault_time", "故障发生时间？"), nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**"
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		user, text string
		at         int64
		keep       bool
	}{
		{"stale", "按上述步骤排查后仍报错", 602000, false},
		{"device", "现在换到备机，登录还是失败。", 1100, false},
		{"topic", "另外一个问题，VPN 登录还是失败。", 1100, false},
		{"upgrade", "已经升级到 7.0.29.2，登录还是失败。", 1100, false},
		{"downgrade", "降级至 v7.0.27，登录还是失败。", 1100, false},
		{"version", "现场版本号是 7.0.29，登录还是失败。", 1100, false},
		{"display-after-version", "右上角显示的是 8.1。", 1100, false},
		{"ip", "后端地址改为 192.0.2.8，登录还是失败。", 1100, true},
		{"status", "登录还是失败，HTTP/1.1 502。", 1100, true},
	} {
		t.Run(tc.user, func(t *testing.T) {
			receive(t, s, message("q-"+tc.user, tc.user, original, 900))
			process(t, s)
			require.True(t, deliver(t, s, "sent").Composed)
			receive(t, s, message("a-"+tc.user, tc.user, tc.text, tc.at))
			process(t, s)
			deliver(t, s, "sent")
			if tc.keep {
				require.Contains(t, got.Prompt, `"observed_version":"7.0.28"`)
				require.Contains(t, got.Prompt, `"previous_case"`)
				return
			}
			require.NotContains(t, got.Prompt, `"observed_version":`)
			require.NotContains(t, got.Prompt, `"previous_case"`)
		})
	}
}
