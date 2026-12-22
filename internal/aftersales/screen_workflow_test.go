package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestMonitorImagesDirect(t *testing.T) {
	const standby = `{"image_no":1,"role":"备机","tabs":["代理服务","认证服务"]}`
	const primary = `{"image_no":2,"role":"主机","tabs":["认证服务","移动接入VPN","代理服务"]}`
	for _, tc := range []struct {
		name, other string
		valid       bool
	}{
		{"reverse", primary, true},
		{"unconfirmed-role", primary, true},
		{"undelivered", primary, true},
		{"expired", primary, true},
		{"same-role", strings.Replace(primary, "主机", "备机", 1), false},
		{"unknown-tab", strings.Replace(primary, "移动接入VPN", "请安装补丁", 1), false},
		{"same-number", strings.Replace(primary, "2", "1", 1), false},
		{"duplicate-tab", strings.Replace(primary, "移动接入VPN", "认证服务", 1), false},
		{"two-differences", strings.Replace(primary, "代理服务", "策略服务", 1), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			now := time.UnixMilli(1000)
			c.Clock = func() time.Time { return now }
			c.Image = func(_ context.Context, code string) ([]byte, error) { return pngData(t, code[0]), nil }
			calls := 0
			fresh := tc.valid && tc.name != "reverse"
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Empty(t, in.ThreadID)
				if calls == 2 && fresh {
					require.Empty(t, in.Images)
					require.NotContains(t, in.Prompt, `"previous_case"`)
					require.NotContains(t, in.Prompt, "移动接入VPN")
					return ask("product", "请确认您要查的设备。"), nil
				}
				require.True(t, in.MCP == nil)
				switch calls {
				case 1:
					require.Contains(t, in.Prompt, `"screen_task":"compare_monitor"`)
					require.Len(t, in.Images, 2)
					r := ask("affected_object", "请确认要查哪张图。")
					require.NoError(t, json.Unmarshal([]byte(`{"monitor_rows":[`+tc.other+","+standby+`]}`), &r.AnswerItems[0]))
					return r, nil
				default:
					require.Contains(t, in.Prompt, `"screen_task":"verify_monitor"`)
					require.Len(t, in.Images, 1)
					require.Contains(t, in.Prompt, `"image_no":1`)
					require.NotContains(t, in.Prompt, `"monitor_rows"`)
					require.NotContains(t, in.Prompt, "第二张（主机）")
					require.NotContains(t, in.Prompt, "请安装补丁")
					return ask("version", "请确认设备版本。"), nil
				}
			})
			s := open(t, c)
			for i, text := range []string{"NSAG 两台热备设备的服务监控页签不一样，我要定位其中一台，先给你看什么？", "这是刚才的截图。", "第一张"} {
				now = now.Add(time.Second)
				if i == 2 {
					switch tc.name {
					case "unconfirmed-role":
						text = "备机"
					case "expired":
						now = now.Add(time.Hour)
					}
				}
				m := message(string(rune('a'+i)), "alice", text, now.UnixMilli())
				if i == 1 {
					m.Images = []ingress.Image{{Number: 1, Code: "a"}, {Number: 2, Code: "b"}}
				}
				receive(t, s, m)
				process(t, s)
				status := "sent"
				if i == 1 && tc.name == "undelivered" {
					status = "unknown"
				}
				d := deliver(t, s, status)
				require.Empty(t, d.AtUserIDs)
				if i == 2 && fresh {
					require.Equal(t, 2, calls)
					require.NotContains(t, d.Text, "移动接入VPN")
					continue
				}
				if i == 0 {
					require.Zero(t, calls)
					require.Contains(t, d.Text, "主备")
					require.Contains(t, d.Text, "服务监控")
					require.Contains(t, d.Text, "页签")
					require.Contains(t, d.Text, "这是刚才的截图")
					require.Contains(t, d.Text, "同时")
				}
				require.NotContains(t, d.Text, "请安装补丁")
				if i == 1 && !tc.valid {
					require.NotContains(t, d.Text, "移动接入VPN")
					require.NotContains(t, d.Text, "备机")
					require.Contains(t, d.Text, "只回复")
					require.NotContains(t, d.Text, "并说明")
					break
				}
				if i > 0 {
					require.Contains(t, d.Text, "第一张（备机）")
					require.Contains(t, d.Text, "未读到「移动接入VPN」")
				}
				if i == 2 {
					require.NotContains(t, d.Text, "主机")
					require.Contains(t, d.Text, "补丁")
				}
			}
		})
	}
}

func TestScreenCaptureRequestBoundaries(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"f12", "NSAG 7.0.29.2 反向代理页面样式和脚本加载不出来，F12 里要截什么给你看？", "状态码"},
		{"also-how", "NSAG 反代脚本缺失，怎么配置路径？F12 要截什么？", ""},
		{"outage", "NSAG 反代页面脚本缺失，生产业务已中断，F12 要截什么？", ""},
		{"source", "NSAG 反代样式异常，请查源码。F12 要截什么？", ""},
		{"other", "AISG 反代样式异常，F12 要截什么？", ""},
		{"two-products", "NSAG 和 AISG 反代脚本缺失，F12 截什么？", ""},
		{"negative", "NSAG 两台热备设备的服务监控页签不一样，我要定位其中一台，不要截图，先给你看什么？", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			calls := 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				var p struct {
					Task string `json:"screen_task"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Empty(t, p.Task)
				require.True(t, in.MCP != nil)
				return ask("screenshot", "请提供脱敏截图。"), nil
			})
			s := open(t, c)
			receive(t, s, message("ask", "alice", tc.text, 1000))
			process(t, s)
			d := deliver(t, s, "sent")
			if tc.want != "" {
				require.Zero(t, calls)
				require.Contains(t, d.Text, tc.want)
				require.Contains(t, d.Text, "路径")
				require.Contains(t, d.Text, "响应类型")
				require.Contains(t, d.Text, "脱敏截图")
			} else {
				require.Equal(t, 1, calls)
			}
		})
	}
}
