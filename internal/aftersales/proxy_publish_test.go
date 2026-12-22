package aftersales_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestProxyPublicationUnavailableIncidentGuidance(t *testing.T) {
	for _, name := range []string{"no-knowledge", "no-policy"} {
		t.Run(name, func(t *testing.T) {
			c := setup(t)
			c.Products, c.ComposeGuidance = pair(t), true
			if name == "no-policy" {
				c.Knowledge = fixture(t)
				c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
			}
			at := int64(1000)
			c.Clock = func() time.Time { return time.UnixMilli(at) }
			c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
				t.Error("incident must not fall through to model advice")
				return codex.Result{}, codex.ErrProviderUnavailable
			})
			var events []string
			c.Observe = func(d a.Diagnostic) { events = append(events, d.Stage+"/"+d.Outcome) }
			s := open(t, c)
			for i, text := range []string{
				"NSAG 7.0.29.2 反向代理只有一个测试资源的验证码不是图片。修改了自定义 Host，保存成功，代理进程崩溃了。",
				"目标节点已经加载了新配置。重试原请求，后端收到新 Host，浏览器依然返回 HTML。原值保留了，其他业务正常。",
			} {
				events = nil
				at += 1000
				receive(t, s, message(strconv.Itoa(i), "me", text, at))
				process(t, s)
				d := deliver(t, s, "sent")
				require.Empty(t, d.AtUserIDs)
				require.Contains(t, d.Text, "停止变更")
				require.Contains(t, d.Text, "未能核实")
				require.NotContains(t, d.Text, "重新发布")
				require.NotContains(t, d.Text, "已通知")
				require.NotContains(t, d.Text, "〔")
				require.Contains(t, events, "diagnostic_check/unavailable")
				require.NotContains(t, events, "answer_path/host_direct")
				if i == 1 {
					require.Contains(t, events, "reply_context/continued")
				}
				none(t, s)
			}
		})
	}
}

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
	incident := fixtureQuestions(t, "SYN-20261220-HOST-INCIDENT-001")
	require.Len(t, incident, 4)
	require.Equal(t, turns[:3], incident[:3])
	for _, tc := range []struct {
		name string
		text string
		at   int
	}{
		{"process-crash", incident[3], 3},
		{"earlier-oom", turns[2] + "补发期间整机发生 OOM。", 2},
		{"new-outage", turns[3] + "补发之后原本正常的业务也中断了。", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := pilot(t)
			var opened, verified []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "read_document" && d.Outcome == "ok" {
					opened = append(opened, d.Sources...)
				}
				if d.Stage == "diagnostic_check" && d.Outcome == "accepted" {
					verified = append(verified, d.Sources...)
				}
			}
			c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
				t.Error("do not ask the model to retry a change after an incident")
				return codex.Result{}, codex.ErrProviderUnavailable
			})
			s := open(t, c)
			for i, text := range turns {
				opened, verified = nil, nil
				if i == tc.at {
					text = tc.text
				}
				receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+int64(i)+1))
				process(t, s)
				d := deliver(t, s, "sent")
				require.Empty(t, d.AtUserIDs)
				none(t, s)
				if i < tc.at {
					require.Contains(t, d.Text, "反向代理请求头配置与发布")
					continue
				}
				t.Logf("turn %d %s", i+1, d.Text)
				require.Len(t, opened, 2)
				require.ElementsMatch(t, opened, verified)
				for _, term := range []string{"重新发布", "还原", "重试", "复测", "已通知", "已转研"} {
					require.NotContains(t, d.Text, term)
				}
				for _, term := range []string{"停止", "保留", "已有", "交接", "升级研发判定规则", "转储", "版本", "时间", "节点", "变更记录"} {
					require.Contains(t, d.Text, term)
				}
			}
		})
	}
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
