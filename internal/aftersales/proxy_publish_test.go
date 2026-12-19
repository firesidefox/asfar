package aftersales_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedNSAGProxyPublication(t *testing.T) {
	pilot := publishedPilot(t)
	turns := fixtureQuestions(t, "SYN-20261218-HOST-LIVE-001")
	require.Len(t, turns, 4)
	t.Run("saved-to-running", func(t *testing.T) {
		c := pilot(t)
		var opened, verified []string
		var continued bool
		c.Observe = func(d a.Diagnostic) {
			switch d.Stage {
			case "read_document":
				if d.Outcome == "ok" {
					opened = append(opened, d.Sources...)
				}
			case "diagnostic_check":
				if d.Outcome == "accepted" {
					verified = append(verified, d.Sources...)
				}
			case "reply_context":
				continued = d.Outcome == "continued"
			}
		}
		c.Runtime = runtimeFunc(func(_ context.Context, _ codex.Input) (codex.Result, error) {
			return codex.Result{}, codex.ErrProviderUnavailable
		})
		want := [][]string{
			{"保存成功", "重新打开", "原入口", "后端", "Host", "200", "验证码", "响应"},
			{"回读", "旧", "命中", "节点", "下发", "加载"},
			{"发布成功", "加载", "原入口", "后端", "Host", "验证码"},
			{"新 Host", "仍", "HTML", "原值", "重新发布", "复测", "跳转"},
		}
		s := open(t, c)
		for i, text := range turns {
			opened, verified, continued = nil, nil, false
			receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+int64(i)+1))
			process(t, s)
			d := deliver(t, s, "sent")
			t.Logf("turn %d %s", i+1, d.Text)
			require.Len(t, opened, 2, "turn %d", i+1)
			require.ElementsMatch(t, opened, verified)
			require.Equal(t, i > 0, continued)
			require.Empty(t, d.AtUserIDs)
			require.Contains(t, d.Text, "反向代理请求头配置与发布")
			for _, part := range want[i] {
				require.Contains(t, d.Text, part)
			}
			require.NotContains(t, d.Text, "已恢复")
			require.NotContains(t, d.Text, "重启")
			none(t, s)
		}
	})
	t.Run("earlier-read-only-limit", func(t *testing.T) {
		c := pilot(t)
		c.Runtime = runtimeFunc(func(_ context.Context, _ codex.Input) (codex.Result, error) {
			return codex.Result{}, codex.ErrProviderUnavailable
		})
		s := open(t, c)
		for i, text := range []string{turns[0], turns[1], turns[2] + "从现在起现场只读。", turns[3]} {
			receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+int64(i)+1))
			process(t, s)
			reply := deliver(t, s, "sent")
			require.Contains(t, reply.Text, "反向代理请求头配置与发布")
			if i == 3 {
				require.Contains(t, reply.Text, "暂不改动")
				require.NotContains(t, reply.Text, "只还原")
				require.NotContains(t, reply.Text, "重新发布")
			}
		}
	})
	for _, tc := range []struct{ name, text string }{
		{"prior-release", strings.Replace(turns[0], "7.0.29.2", "7.0.28.0", 1)},
		{"mixed", turns[0] + "另外还要核对后端证书链和 SNI。"},
		{"different-field", strings.Replace(turns[0], "自定义 Host", "代理超时", 1)},
		{"customized", strings.Replace(turns[0], "7.0.29.2", "7.0.29.2 定制版", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pilot(t)
			called := false
			c.Runtime = runtimeFunc(func(_ context.Context, _ codex.Input) (codex.Result, error) {
				called = true
				return ask("time", "请求时间？"), nil
			})
			s := open(t, c)
			receive(t, s, message("q", "me", tc.text, c.Clock().UnixMilli()+1))
			process(t, s)
			require.NotContains(t, deliver(t, s, "sent").Text, "反向代理请求头配置与发布")
			require.True(t, called)
		})
	}
}
