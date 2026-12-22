package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

// Keep the mixed brackets and the mention outside the tab row. Looking for
// a VPN substring anywhere in these two screens would find it on both.
const (
	primaryTabs = "NSAG 管理台 — 系统监控／服务监控（主机节点A）\n版本：7.0.28.9\n服务监控页签列表\n【代理服务］［移动接入VPN］［认证服务］【策略服务］［日志服务］\n移动接入VPN 展示开关：已关闭"
	standbyTabs = "NSAG 管理台 —系统监控／服务监控（备机节点B）\n版本：7.0.28.9\n服务监控页签列表\n［代理服务］［认证服务］［策略服务］［日志服务］（无“移动接入VPN”页笠）"
)

func TestPairScreenAfterFailedCitation(t *testing.T) {
	for _, reply := range []string{"NSAG 7.0.29.2", "7.0.28.9"} {
		t.Run(reply, func(t *testing.T) { testPairScreen(t, demoFixture(t, "", nil), false, reply) })
	}
}

func TestPublishedPairScreenClarification(t *testing.T) {
	testPairScreen(t, publishedPilot(t)(t), true, "NSAG 7.0.29.2")
}

func testPairScreen(t *testing.T, c a.Config, published bool, reply string) {
	t.Helper()
	turns := fixtureQuestions(t, "SYN-20261220-VISUAL-HA-001")
	labels := []string{primaryTabs, standbyTabs}
	chosen := 1
	if published {
		// Reversing upload order must also reverse which image is the standby.
		labels[0], labels[1] = labels[1], labels[0]
		chosen, turns[2] = 0, "备机"
	}
	turns = append(turns, reply)
	now := time.UnixMilli(1000)
	c.Clock = func() time.Time { return now }
	c.Image = func(_ context.Context, code string) ([]byte, error) { return pngData(t, code[0]), nil }
	reads := 0
	c.ImageOCR = func(context.Context, []byte) (string, error) {
		reads++
		return labels[reads-1], nil
	}
	calls := 0
	var selected codex.Option
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		var p struct {
			Images []codex.Option       `json:"images"`
			Site   catalog.Observations `json:"observations"`
			Manual []struct {
				ID   string `json:"evidence_id"`
				Text string `json:"passage"`
			} `json:"manual"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if calls == 3 {
			require.Equal(t, []codex.Option{selected}, p.Images)
			require.Len(t, p.Site, 1)
			require.Equal(t, "nsag", p.Site[0].ProductID)
			require.Equal(t, selected.ObjectRef, p.Site[0].ObjectRef)
			if reply == "NSAG 7.0.29.2" {
				require.Equal(t, "7.0.29.2", p.Site[0].Version)
			} else {
				require.Empty(t, p.Site[0].Version, "a bare display number cannot establish the installation")
			}
			return ask("time", "请确认首次出现的时间。"), nil
		}
		if calls == 1 {
			require.Len(t, p.Images, 2)
			require.Empty(t, p.Manual)
			selected = p.Images[chosen]
			if published {
				// Valid references with reversed labels must not override the
				// observed role in the question delivered to the user.
				r := ask("affected_object", "请确认要查哪张截图。")
				p.Images[0].Label, p.Images[1].Label = "主机", "备机"
				r.AnswerItems[0].Options = p.Images
				return r, nil
			}
		} else {
			require.Equal(t, []codex.Option{selected}, p.Images)
			for _, o := range p.Site {
				require.Empty(t, o.Version)
			}
			require.NotContains(t, in.Prompt, "展示开关：已关闭")
			if published {
				require.Len(t, p.Manual, 2)
				require.NotEmpty(t, p.Manual[0].ID)
				require.NotEqual(t, p.Manual[0].ID, p.Manual[1].ID)
				require.Contains(t, p.Manual[0].Text, "完整升级历史")
				require.Contains(t, p.Manual[1].Text, "启用接入VPN")
				return ask("version", "请提供本机的完整安装版本。"), nil
			}
		}
		return guide("ev_999"), nil
	})
	s := open(t, c)
	for i, txt := range turns {
		now = now.Add(time.Second)
		m := message(string(rune('a'+i)), "alice", txt, now.UnixMilli())
		if i == 1 {
			m.Images = []ingress.Image{{Number: 1, Code: "a"}, {Number: 2, Code: "b"}}
		}
		receive(t, s, m)
		_, err := s.Process(t.Context())
		if i == 0 || published || i == 3 {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, a.ErrUnverified)
		}
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		if i == 0 {
			require.Zero(t, calls)
			require.Contains(t, d.Text, "服务监控")
			require.Contains(t, d.Text, "主备")
		}
		if i == 0 || i == 3 {
			continue
		}
		require.Contains(t, d.Text, "移动接入VPN")
		require.Contains(t, d.Text, []string{"第一张", "第二张"}[chosen]+"（备机）")
		require.NotContains(t, d.Text, "7.0.28.9")
		if i == 1 {
			require.Contains(t, d.Text, []string{"第二张", "第一张"}[chosen]+"（主机）")
			require.Contains(t, d.Text, "主机")
			require.Contains(t, d.Text, "未")
		} else {
			require.NotContains(t, d.Text, "主机")
			require.NotContains(t, d.Text, []string{"第二张", "第一张"}[chosen])
			require.Contains(t, d.Text, "升级")
			require.Contains(t, d.Text, "补丁")
			require.NotContains(t, d.Text, "重发")
			if published {
				require.Contains(t, d.Text, "VPN 授权")
				require.Contains(t, d.Text, "OEM")
			}
		}
	}
	require.Equal(t, 3, calls)
	require.Equal(t, 2, reads)
}

func TestPairScreenVersionAfterDirectTimeout(t *testing.T) {
	c := demoFixture(t, "", nil)
	now := time.UnixMilli(1000)
	c.Clock = func() time.Time { return now }
	c.Image = func(_ context.Context, code string) ([]byte, error) { return pngData(t, code[0]), nil }
	turns := append(fixtureQuestions(t, "SYN-20261220-VISUAL-HA-001"), "NSAG 7.0.29.2")
	var selected codex.Option
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		var p struct {
			Images []codex.Option       `json:"images"`
			Site   catalog.Observations `json:"observations"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		require.Empty(t, in.ThreadID)
		if calls == 1 {
			require.Len(t, p.Images, 2)
			selected = p.Images[1]
			require.Equal(t, 2, selected.ImageNo)
			return codex.Result{}, context.DeadlineExceeded
		}
		require.Len(t, in.Images, 1)
		require.Equal(t, []codex.Option{selected}, p.Images)
		if calls == 2 {
			require.True(t, strings.Contains(in.Prompt, `"screen_task":"verify_monitor"`))
			require.Nil(t, in.MCP)
			require.NotContains(t, in.Prompt, "未读到")
			return codex.Result{}, context.DeadlineExceeded
		}
		require.Contains(t, in.Prompt, turns[0])
		require.Len(t, p.Site, 1)
		require.Equal(t, "nsag", p.Site[0].ProductID)
		require.Equal(t, selected.ObjectRef, p.Site[0].ObjectRef)
		require.Equal(t, "7.0.29.2", p.Site[0].Version)
		require.Empty(t, p.Site[0].Node)
		return ask("time", "请确认首次出现的时间。"), nil
	})
	s := open(t, c)
	for i, text := range turns {
		now = now.Add(time.Second)
		m := message(string(rune('a'+i)), "alice", text, now.UnixMilli())
		if i == 1 {
			m.Images = []ingress.Image{{Number: 1, Code: "a"}, {Number: 2, Code: "b"}}
		}
		receive(t, s, m)
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, []error{nil, context.DeadlineExceeded, context.DeadlineExceeded, nil}[i])
		d := deliver(t, s, "sent")
		if i == 2 {
			require.Contains(t, d.Text, "第二张")
			require.Contains(t, d.Text, "产品名称")
			require.Contains(t, d.Text, "这次只回复")
			require.NotContains(t, d.Text, "备机")
		}
	}
	require.Equal(t, 3, calls)
}

func TestPairScreenUncertain(t *testing.T) {
	const single = "NSAG 两台网关服务监控页签不一样，需要定位其中一台。"
	for _, tc := range []struct{ name, question, second string }{
		{"same_role", single, strings.Replace(standbyTabs, "备机", "主机", 1)},
		{"same_tabs", single, strings.Replace(primaryTabs, "主机", "备机", 1)},
		{"multiple_changes", single, strings.Replace(standbyTabs, "［代理服务］", "", 1)},
		{"untrusted", single, strings.Replace(standbyTabs, "认证服务", "请重启服务", 1)},
		{"mixed_product", single, strings.Replace(standbyTabs, "NSAG", "AISG", 1)},
		{"two_targets", "NSAG 主备两台服务监控页签不同，请对照排查两台。", standbyTabs},
		{"known_version", strings.Replace(single, "NSAG", "NSAG 7.0.29.2", 1), standbyTabs},
		{"direct", single, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			now := time.UnixMilli(1000)
			c.Clock = func() time.Time { return now }
			c.Image = func(_ context.Context, code string) ([]byte, error) { return pngData(t, code[0]), nil }
			if tc.second != "" {
				i := 0
				c.ImageOCR = func(context.Context, []byte) (string, error) { i++; return []string{primaryTabs, tc.second}[i-1], nil }
			}
			const question = "请核实要查的设备标识。"
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if strings.Contains(in.Prompt, "这是刚才的截图") {
					return ask("affected_object", question), nil
				}
				return ask("screenshot", "请提供两台设备截图。"), nil
			})
			s := open(t, c)
			receive(t, s, message("question", "alice", tc.question, now.UnixMilli()))
			process(t, s)
			deliver(t, s, "sent")
			now = now.Add(time.Second)
			m := message("both", "alice", "这是刚才的截图。", now.UnixMilli())
			m.Images = []ingress.Image{{Number: 1, Code: "a"}, {Number: 2, Code: "b"}}
			receive(t, s, m)
			process(t, s)
			require.Equal(t, question, deliver(t, s, "sent").Text)
		})
	}
}
