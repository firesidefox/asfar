package aftersales_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedNSAGPlanningDuringProviderFailure(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct {
		topic, stage string
		want         [][]string
	}{
		{"HA-SETUP", "deployment_check", [][]string{
			{"7.0.29.2", "一台承载业务", "高可用集群", "实际访问业务", "接管", "回退"},
			{"管理口", "业务口", "心跳", "实地址", "业务 VIP", "同步方向", "备份", "回退"},
		}},
		{"MGMT-UKEY", "access_intake", [][]string{
			{"公网", "本机", "UKey", "L3VPN", "内网"},
			{"本机", "L3VPN", "UKey", "内网", "另一台", "TLS", "回程"},
		}},
	} {
		t.Run(tc.topic, func(t *testing.T) {
			c := pilot(t)
			turns := fixtureQuestions(t, "SYN-20261218-"+tc.topic+"-001")
			require.Len(t, turns, 2)
			var cause error
			var reply, scope string
			var citations []string
			c.Observe = func(d a.Diagnostic) {
				switch d.Stage {
				case "failure_reply":
					reply = d.Outcome
				case "reply_context":
					scope = d.Outcome
				case tc.stage:
					if d.Outcome == "accepted" {
						citations = d.Sources
					}
				}
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				require.Empty(t, in.ThreadID)
				return codex.Result{}, cause
			})
			s := open(t, c)
			for i, msg := range turns {
				cause = []error{codex.ErrProviderUsageLimit, codex.ErrProviderUnavailable}[i]
				reply, scope, citations = "", "", nil
				receive(t, s, message(fmt.Sprint(i), "me", msg, c.Clock().UnixMilli()+int64(i)+1))
				_, err := s.Process(t.Context())
				require.ErrorIs(t, err, cause)
				d := deliver(t, s, "sent")
				t.Log(i+1, d.Text)
				require.True(t, d.Composed)
				require.Empty(t, d.AtUserIDs)
				require.Equal(t, tc.stage, reply)
				require.NotEmpty(t, citations)
				require.Contains(t, d.Text, "〔nsag · ")
				for _, word := range tc.want[i] {
					require.Contains(t, d.Text, word)
				}
				if tc.topic == "MGMT-UKEY" {
					require.Len(t, citations, i+1)
					if i == 1 {
						require.Equal(t, "continued", scope)
					}
				} else if i == 1 {
					require.NotContains(t, d.Text, "进入「")
				}
				if tc.topic == "HA-SETUP" {
					require.Len(t, citations, 6)
				}
				none(t, s)
			}
			// Send just the information requested by the last delivered check.
			answer := "主机"
			if tc.topic == "MGMT-UKEY" {
				answer = "登录页才用 UKey。"
			}
			scope, reply = "", ""
			receive(t, s, message("follow", "me", answer, c.Clock().UnixMilli()+3))
			_, err := s.Process(t.Context())
			d := deliver(t, s, "sent")
			t.Log(3, d.Text)
			require.Empty(t, d.AtUserIDs)
			require.Equal(t, "continued", scope)
			if tc.topic == "HA-SETUP" {
				require.NoError(t, err)
				require.Contains(t, d.Text, "主机承载业务")
				require.Contains(t, d.Text, "配置为准")
			} else {
				require.ErrorIs(t, err, cause)
				require.Equal(t, "access_intake", reply)
				require.Contains(t, d.Text, "原 UKey")
				require.Contains(t, d.Text, "版本")
			}
			none(t, s)
		})
	}
	t.Run("no-check", func(t *testing.T) {
		c := pilot(t)
		plan := fixtureQuestions(t, "SYN-20261218-HA-SETUP-001")[0]
		access := fixtureQuestions(t, "SYN-20261218-MGMT-UKEY-001")[0]
		var mode string
		c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
			switch mode {
			case "thread":
				return codex.Result{ThreadID: "discard"}, codex.ErrProviderUnavailable
			case "partial":
				return ask("fault_time", "错误输出"), codex.ErrProviderUnavailable
			case "tool":
				toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})
			}
			return codex.Result{}, codex.ErrProviderUnavailable
		})
		s := open(t, c)
		for _, tc := range []struct{ name, text string }{
			{"thread", access}, {"partial", plan}, {"tool", access},
			{"mixed", plan + "和 AISG 有什么不同？"}, {"source", plan + "请查源码。"},
			{"ticket", plan + "请结合工单 #123。"}, {"unknown-version", strings.Replace(plan, "7.0.29.2", "7.0.29.4", 1)},
			{"no-version", strings.Replace(plan, "7.0.29.2", "7.0", 1)},
			{"joined", plan + "更正，已组建了。"}, {"quote", access},
			{"existing", "NSAG 管理页面反代已发布，登录失败了。"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				mode = tc.name
				m := message(mode, mode, tc.text, c.Clock().UnixMilli()+1)
				if mode == "quote" {
					m.Quoted, m.QuotedID = true, "other"
				}
				receive(t, s, m)
				_, err := s.Process(t.Context())
				require.ErrorIs(t, err, codex.ErrProviderUnavailable)
				d := deliver(t, s, "sent")
				require.Empty(t, d.AtUserIDs)
				require.False(t, d.Composed, d.Text)
				require.NotContains(t, d.Text, "〔")
				require.NotContains(t, d.Text, "错误输出")
				none(t, s)
			})
		}
	})
}
