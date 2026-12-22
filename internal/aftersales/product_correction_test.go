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

// router-agent/evals/cases/multi-turn.yaml, including corrections that
// contradict the group's default and supply a new product's version.
func TestCorrectProductKeepsOnlyReportedFault(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Products = []catalog.Product{
		{Code: "AISG", Name: "AISG 网关", Enabled: true},
		{Code: "NSAG", Name: "NSAG 网关", Enabled: true},
		{Code: "SSL-5", Name: "安全认证网关", Aliases: []string{"5 系列"}, Enabled: true},
		{Code: "LEGACY", Name: "停用产品"},
	}
	c.Groups = map[string][]string{"room": {"aisg"}}
	at := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(at) }
	png := pngData(t, 1)
	c.Image = func(context.Context, string) ([]byte, error) { return png, nil }
	var calls []codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls = append(calls, in)
		res := ask("fault_time", "请说明这个 502 的出现时间。")
		if len(calls) == 2 {
			res.ThreadID = "corrected-thread"
		}
		return res, nil
	})
	s := open(t, c)
	const first = "AISG 7.0.6，访问应用时返回 502。"
	const correction = "纠正一下，同一个故障其实是 NSAG。"
	for _, tc := range []struct {
		name, report, reply string
		product, version    string
		oldImage, late      bool
	}{
		{name: "correct-nsag", report: first, reply: correction, product: "nsag"},
		{name: "correct-5", report: first, reply: "同一个故障，现场确认其实是 5 系列。", product: "ssl-5"},
		{name: "correct-product-and-version", report: first, reply: "纠正一下，同一个故障是 5 系列，确认版本是 5.2.5。", product: "ssl-5", version: "5.2.5"},
		{name: "explicit-version", report: first, reply: "同一故障是 NSAG 7.0.29.2。", product: "nsag", version: "7.0.29.2"},
		{name: "switch-nsag", report: first, reply: "另外一个问题，NSAG 管理页打不开。"},
		{name: "no-continuation", report: first, reply: "现场确认其实是 NSAG。"},
		{name: "unconfirmed", report: first, reply: "同一个故障可能是 NSAG。"},
		{name: "mixed", report: first, reply: "同一个故障其实是 NSAG 或 5 系列。"},
		{name: "conflicting-versions", report: first, reply: "同一个故障是 NSAG 7.0.29.1，确认版本是 7.0.29.2。"},
		{name: "disabled", report: first, reply: "同一个故障其实是 LEGACY。"},
		{name: "ticket", report: "AISG 7.0.6，工单 #123456，访问应用时返回 502。", reply: correction},
		{name: "handoff", report: "AISG 7.0.6，访问应用时返回 502，请转研发。", reply: correction},
		{name: "picture", report: first, reply: correction, oldImage: true},
		{name: "late", report: first, reply: correction, late: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls = nil
			m := message(tc.name+"-first", tc.name, tc.report, at)
			if tc.oldImage {
				m.Images = []ingress.Image{{Number: 1, Code: "screen"}}
			}
			receive(t, s, m)
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "出现时间")
			at += 1000
			if tc.late {
				at += (11 * time.Minute).Milliseconds()
			}
			receive(t, s, message(tc.name+"-second", tc.name, tc.reply, at))
			process(t, s)
			require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			require.Len(t, calls, 2)
			if tc.oldImage {
				require.Len(t, calls[0].Images, 1)
			}
			in := calls[1]
			require.Empty(t, in.ThreadID)
			require.Empty(t, in.Images)
			require.NotContains(t, in.Prompt, "7.0.6")
			require.NotContains(t, in.Prompt, "出现时间")
			var prompt struct {
				Message  string
				Ref      string               `json:"message_ref"`
				Defaults []string             `json:"group_default_products"`
				Previous json.RawMessage      `json:"previous_case"`
				Site     catalog.Observations `json:"observations"`
			}
			require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
			require.Equal(t, tc.reply, prompt.Message)
			if tc.product == "" {
				require.Empty(t, prompt.Previous)
				require.NotContains(t, in.Prompt, "访问应用时返回 502")
				return
			}
			require.JSONEq(t, `{"original":"访问应用时返回 502。"}`, string(prompt.Previous))
			require.Equal(t, []string{tc.product}, prompt.Defaults)
			require.Len(t, prompt.Site, 1)
			require.Equal(t, tc.product, prompt.Site[0].ProductID)
			require.Equal(t, tc.product+"-1", prompt.Site[0].ObjectRef)
			require.Equal(t, "current", prompt.Site[0].Role)
			require.Equal(t, tc.version, prompt.Site[0].Version)
			require.Equal(t, prompt.Ref, prompt.Site[0].Source)
			require.Equal(t, at, prompt.Site[0].At)

			// The next clarification must resume the corrected session.
			at += 1000
			receive(t, s, message(tc.name+"-third", tc.name, "今天上午十点左右", at))
			process(t, s)
			require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			require.Len(t, calls, 3)
			require.Equal(t, "corrected-thread", calls[2].ThreadID)
			require.NotContains(t, calls[2].Prompt, "7.0.6")
			require.Contains(t, calls[2].Prompt, "访问应用时返回 502")
			var follow struct {
				Site catalog.Observations `json:"observations"`
			}
			require.NoError(t, json.Unmarshal([]byte(calls[2].Prompt), &follow))
			require.Equal(t, prompt.Site, follow.Site)
		})
	}
}
