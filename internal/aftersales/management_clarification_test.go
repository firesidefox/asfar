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

func TestManagementClarificationKeepsScopeWithoutSelectingAnOption(t *testing.T) {
	const original = "NSAG 管理端页面能否作为反向代理资源发布出去？"
	const question = "请确认发布管理端页面的用途、访问来源，以及目标是本机还是另一台管理台；用途未明确前不能确定该走受控管理通道还是受限反向代理。"
	const scope = "外地临时维护本机管理台，用 UKey 登录。"
	const stage = "打开页面前就要选证书。"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var p struct {
			Message      string
			Observations catalog.Observations
			Previous     *struct {
				Original string
				Selected *codex.Option
				Answers  []string
			} `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message == original {
			r := ask("purpose", question)
			r.AnswerItems[0].Options = []codex.Option{{Label: "本机"}, {Label: "另一台管理台"}}
			return r, nil
		}
		require.NotNil(t, p.Previous)
		require.Equal(t, original, p.Previous.Original)
		require.Nil(t, p.Previous.Selected)
		require.Len(t, p.Observations, 1)
		require.Equal(t, "nsag-1", p.Observations[0].ObjectRef)
		require.Empty(t, p.Observations[0].Version)
		if p.Message == scope {
			return ask("authentication_stage", "请确认 UKey 是打开页面前选证书，还是在登录页签名？"), nil
		}
		require.Equal(t, stage, p.Message)
		require.Equal(t, []string{scope}, p.Previous.Answers)
		return ask("version", "请提供网关的当前版本。"), nil
	})
	s := open(t, c)
	for i, turn := range []struct{ id, text string }{{"question", original}, {"scope", scope}, {"stage", stage}} {
		receive(t, s, message(turn.id, "one", turn.text, int64(1001+i)))
		process(t, s)
		d := deliver(t, s, "sent")
		if i == 0 {
			require.Equal(t, question, d.Text)
		}
	}
}

func TestManagementClarificationRespectsSelectionAndTopicBoundaries(t *testing.T) {
	const original = "NSAG 如何反代管理页面？"
	const q = "请确认访问来源，目标是本机还是另一台管理台？"
	const scope = "异地临时维护本机管理台，用 UKey 登录。"
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Image = func(context.Context, string) ([]byte, error) { return pngData(t, 1), nil }
	var pending codex.Result
	var prompt string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		prompt = in.Prompt
		return pending, nil
	})
	s := open(t, c)
	for _, tc := range []struct{ name, field, question, answer string }{
		{"exact", "affected_object", q, "本机"},
		{"version", "version", q, scope},
		{"product", "product", q, scope},
		{"time", "fault_time", q, scope},
		{"device", "affected_object", "请确认网关 A 的访问来源，目标是本机还是另一台管理台？", scope},
		{"device-options", "affected_object", q, scope},
		{"image", "purpose", q, scope},
		{"stale", "purpose", q, scope},
		{"intervening", "purpose", q, scope},
		{"unrequested", "purpose", "管理员用 UKey 还是用口令？", scope},
		{"independent", "purpose", q, "异地临时维护本机管理台，用 UKey 登录，如何配置白名单？"},
		{"new-version", "purpose", q, scope + "版本为 7.0.29.2。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pending = ask(tc.field, tc.question)
			pending.AnswerItems[0].Options = []codex.Option{{Label: "本机"}, {Label: "另一台管理台"}}
			if tc.name == "device-options" {
				pending.AnswerItems[0].Options = []codex.Option{{Label: "设备 A"}, {Label: "设备 B"}}
			}
			receive(t, s, message("first-"+tc.name, tc.name, original, 900))
			process(t, s)
			require.Equal(t, tc.question, deliver(t, s, "sent").Text)
			pending = ask("purpose", "请确认维护时段。")
			m := message("next-"+tc.name, tc.name, tc.answer, 1100)
			switch tc.name {
			case "stale":
				m.CreatedAt += (10 * time.Minute).Milliseconds()
			case "intervening":
				receive(t, s, message("other", tc.name, "查看其他资料", 1050))
				process(t, s)
				deliver(t, s, "unknown")
			case "image":
				m.Images = []ingress.Image{{Number: 1, Code: "picture"}}
			}
			receive(t, s, m)
			process(t, s)
			deliver(t, s, "sent")
			if tc.name == "exact" {
				require.Contains(t, prompt, `"selected":{"label":"本机"}`)
			} else {
				require.NotContains(t, prompt, `"previous_case"`)
			}
		})
	}
}
