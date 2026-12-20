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

func TestScreenFailureCannotSelectPicturesAcrossFailedUpload(t *testing.T) {
	c := demoFixture(t, "", nil)
	now := time.UnixMilli(1000)
	c.Clock = func() time.Time { return now }
	c.Image = func(_ context.Context, code string) ([]byte, error) { return pngData(t, code[0]), nil }
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		switch calls {
		case 1:
			return ask("screenshot", "请提供两台设备的截图。"), nil
		case 2:
			return codex.Result{}, codex.ErrResult
		case 3:
			return codex.Result{}, codex.ErrProviderAuth
		}
		require.Empty(t, in.Images)
		require.NotContains(t, in.Prompt, "previous_case")
		require.NotContains(t, in.Prompt, "热备设备的监控")
		return ask("affected_object", "请说明要查的设备。"), nil
	})
	s := open(t, c)
	for i, txt := range []string{"NSAG 两台热备设备的监控不同，先查其中一台。", "这是刚才的截图。", "新问题，两台其他设备登录失败。", "第二张"} {
		now = now.Add(time.Second)
		m := message(string(rune('a'+i)), "alice", txt, now.UnixMilli())
		if i == 1 || i == 2 {
			m.Images = []ingress.Image{{Number: 1, Code: string(rune('a' + i*2))}, {Number: 2, Code: string(rune('b' + i*2))}}
		}
		receive(t, s, m)
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, []error{nil, codex.ErrResult, codex.ErrProviderAuth, nil}[i])
		d := deliver(t, s, "sent")
		if i == 1 {
			require.Contains(t, d.Text, "第二张")
		}
	}
	require.Equal(t, 4, calls)
}

func TestScreenFailureDoesNotRequestUnrelatedImages(t *testing.T) {
	for _, text := range []string{
		"NSAG 7.0.29.2 在 F12 网络面板排查加载失败，需要提供哪些日志？",
		"NSAG 7.0.29.2 F12 不便截图，发什么给你？",
		"NSAG 两台设备想查其中一台，先提供什么配置？",
		"NSAG 7.0.29.2 F12 里如何看响应时间？",
	} {
		t.Run(text, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
				return codex.Result{}, codex.ErrResult
			})
			s := open(t, c)
			receive(t, s, message("first", "alice", text, 1000))
			_, err := s.Process(t.Context())
			require.ErrorIs(t, err, codex.ErrResult)
			require.NotContains(t, deliver(t, s, "sent").Text, "截图")
		})
	}
}

func TestScreenFailureKeepsOnlyConfirmedUpload(t *testing.T) {
	for _, tc := range []struct {
		name string
		ocr  bool
		fail error
		want string
	}{
		{"ocr_timeout", true, context.DeadlineExceeded, "超时"},
		{"direct_invalid", false, codex.ErrResult, "产品名称"},
		{"ocr_bad_citation", true, a.ErrUnverified, "产品名称"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			now := time.UnixMilli(1000)
			c.Clock = func() time.Time { return now }
			raw := pngData(t, 64)
			var downloads, calls int
			c.Image = func(context.Context, string) ([]byte, error) { downloads++; return raw, nil }
			if tc.ocr {
				c.ImageOCR = func(context.Context, []byte) (string, error) { return "main.js 403", nil }
			}
			var screen codex.Option
			const original = "反代页面加载资源失败，见截图，怎么查？"
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				var p struct {
					Images   []codex.Option             `json:"images"`
					Site     catalog.Observations       `json:"observations"`
					Previous *struct{ Original string } `json:"previous_case"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Empty(t, in.ThreadID)
				require.Len(t, p.Images, 1)
				if tc.ocr {
					require.Contains(t, in.Prompt, "main.js 403")
				} else {
					require.Len(t, in.Images, 1)
				}
				if calls == 1 {
					screen = p.Images[0]
					if tc.fail == a.ErrUnverified {
						return guide("ev_999"), nil
					}
					return codex.Result{ThreadID: "rejected-thread"}, tc.fail
				}
				require.Equal(t, screen, p.Images[0])
				require.NotNil(t, p.Previous)
				require.Equal(t, original, p.Previous.Original)
				require.Len(t, p.Site, 1)
				require.Equal(t, screen.ObjectRef, p.Site[0].ObjectRef)
				require.Equal(t, "7.0.29.2", p.Site[0].Version)
				return ask("time", "发生在什么时间？"), nil
			})
			s := open(t, c)
			m := message("screen", "alice", original, now.UnixMilli())
			m.Images = []ingress.Image{{Code: "one", Number: 1}}
			receive(t, s, m)
			ok, err := s.Process(t.Context())
			require.True(t, ok)
			require.ErrorIs(t, err, tc.fail)
			d := deliver(t, s, "sent")
			require.Contains(t, d.Text, tc.want)
			require.Contains(t, d.Text, "无需重发截图")
			require.Empty(t, d.AtUserIDs)
			now = now.Add(time.Second)
			receive(t, s, message("confirm", "alice", "是 NSAG 7.0.29.2，刚才的图就是这台设备。", now.UnixMilli()))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "时间")
			require.Equal(t, 1, downloads)
			require.Equal(t, 2, calls)
		})
	}
}

func TestScreenFailureCollectsOnlyRequestedEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, original, expect, caption string
		pair                            bool
	}{
		{"requests", "NSAG 7.0.29.2 反向代理页面加载不全，F12 要截哪些内容？", "状态码", "同一台设备，补发截图。", false},
		{"pair", "NSAG 两台热备设备的监控显示不同，想查其中一台，先给你看什么？", "主备", "这是刚才的截图。", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := demoFixture(t, "", nil)
			now := time.UnixMilli(1000)
			c.Clock = func() time.Time { return now }
			c.Image = func(_ context.Context, code string) ([]byte, error) {
				if code == "a" {
					return pngData(t, 64), nil
				}
				return pngData(t, 80), nil
			}
			calls := 0
			var second codex.Option
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				var p struct {
					Images   []codex.Option             `json:"images"`
					Site     catalog.Observations       `json:"observations"`
					Previous *struct{ Original string } `json:"previous_case"`
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				require.Empty(t, in.ThreadID)
				if calls == 1 {
					return guide("ev_999"), nil
				}
				require.NotNil(t, p.Previous)
				require.Equal(t, tc.original, p.Previous.Original)
				if tc.pair && calls == 2 {
					require.Len(t, p.Images, 2)
					second = p.Images[1]
					return codex.Result{ThreadID: "rejected-thread"}, codex.ErrResult
				}
				require.Len(t, p.Images, 1)
				if tc.pair {
					require.Equal(t, second, p.Images[0])
				} else {
					require.Len(t, p.Site, 1)
					require.Equal(t, "7.0.29.2", p.Site[0].Version)
					require.Equal(t, p.Images[0].ObjectRef, p.Site[0].ObjectRef)
				}
				return ask("time", "发生在什么时间？"), nil
			})
			s := open(t, c)
			receive(t, s, message("first", "alice", tc.original, now.UnixMilli()))
			_, err := s.Process(t.Context())
			require.ErrorIs(t, err, a.ErrUnverified)
			d := deliver(t, s, "sent")
			require.Contains(t, d.Text, tc.expect)
			require.Contains(t, d.Text, "截图")
			now = now.Add(time.Second)
			m := message("upload", "alice", tc.caption, now.UnixMilli())
			m.Images = []ingress.Image{{Number: 1, Code: "a"}}
			if tc.pair {
				m.Images = append(m.Images, ingress.Image{Number: 2, Code: "b"})
			}
			receive(t, s, m)
			if tc.pair {
				_, err = s.Process(t.Context())
				require.ErrorIs(t, err, codex.ErrResult)
				d = deliver(t, s, "sent")
				require.Contains(t, d.Text, "第二张")
				require.Empty(t, d.AtUserIDs)
				now = now.Add(time.Second)
				receive(t, s, message("pick", "alice", "第二张", now.UnixMilli()))
			}
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, "时间")
		})
	}
}
