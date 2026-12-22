package aftersales_test

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedNSAGVerifiedGateway(t *testing.T) {
	checkVerifiedGateway(t, publishedPilot(t)(t), false)
}

func TestVerifiedGatewayComparison(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		c := probePublication(t)
		c.Groups = map[string][]string{"room": {"nsag"}}
		checkVerifiedGateway(t, c, reverse)
	}
}

func checkVerifiedGateway(t *testing.T, c a.Config, reverse bool) {
	t.Helper()
	turns := fixtureQuestions(t, "SYN-20261220-HA-REQUEST-OWNER-001")
	failed, peer := "主机", "备机"
	if reverse {
		failed, peer = peer, failed
		swap := strings.NewReplacer("主机", "备机", "备机", "主机")
		for i := range turns {
			turns[i] = swap.Replace(turns[i])
		}
	}
	now := c.Clock
	at := time.Now()
	if now != nil {
		at = now()
	}
	c.Clock = func() time.Time { return at }
	var opened, accepted []string
	var direct, continued bool
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "read_document":
			if d.Outcome == "ok" {
				opened = append(opened, d.Sources...)
			}
		case "probe_check":
			if d.Outcome == "accepted" {
				accepted = append(accepted, d.Sources...)
			}
		case "answer_path":
			direct = d.Outcome == "host_direct"
		case "reply_context":
			continued = d.Outcome == "continued"
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, _ codex.Input) (codex.Result, error) {
		t.Error("expected only a verified original and the user's confirmed observations")
		return codex.Result{}, codex.ErrProviderUnavailable
	})
	s := open(t, c)
	for i, question := range turns {
		if i == 2 {
			s = open(t, c)
		}
		at = at.Add(time.Second)
		opened, accepted, direct, continued = nil, nil, false, false
		receive(t, s, message(strconv.Itoa(i), "me", question, at.UnixMilli()))
		process(t, s)
		r := deliver(t, s, "sent")
		t.Logf("turn %d %s", i+1, r.Text)
		require.True(t, direct)
		require.Equal(t, i > 0, continued)
		require.True(t, r.Composed)
		require.Empty(t, r.AtUserIDs)
		require.Len(t, opened, 1)
		require.Equal(t, opened, accepted)
		require.Contains(t, r.Text, "〔")
		switch i {
		case 0:
			for _, want := range []string{"独立配置", "实际源", "完整结果", "下一跳", "邻居", "VPN", "补丁"} {
				require.Contains(t, r.Text, want)
			}
		case 2:
			for _, want := range []string{peer, failed + "出口", "后端入口", "ICMP", "过滤"} {
				require.Contains(t, r.Text, want)
			}
			require.NotContains(t, r.Text, "后端已收到"+failed+"的请求")
		default:
			require.Contains(t, r.Text, "后端已收到"+failed+"的请求")
			require.Contains(t, r.Text, "是否发出响应")
		}
		if i > 0 {
			require.Contains(t, r.Text, "网络接口")
			require.Contains(t, r.Text, "反馈")
		}
		none(t, s)
	}
}

func TestVerifiedGatewayNeedsUnambiguousReport(t *testing.T) {
	c := probePublication(t)
	c.Groups = map[string][]string{"room": {"nsag"}}
	var calls int
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		calls++
		return ask("fault_time", "请补充发生时间。"), nil
	})
	s := open(t, c)
	for i, q := range []string{
		"如果" + probeUpgradeQuestion,
		probeUpgradeQuestion + "。请查工单 #12345。",
		probeUpgradeQuestion + "。给我具体的排查命令。",
		probeUpgradeQuestion + "。还有心跳超时。",
		probeUpgradeQuestion + "。可以直接重启吗？",
		probeUpgradeQuestion + "。同时 AISG 登录失败。",
		probeUpgradeQuestion + "。后端已收到主机的请求。",
		strings.Replace(probeUpgradeQuestion, "7.0.29.2", "7.0.29.3", 1),
		strings.Replace(probeUpgradeQuestion, "同一个资源", "不同资源", 1),
		strings.Replace(probeUpgradeQuestion, "备机可ping通", "备机还没测", 1),
	} {
		id := strconv.Itoa(i)
		receive(t, s, message(id, id, q, 100))
		process(t, s)
		reply := deliver(t, s, "sent")
		require.Equal(t, i+1, calls, q)
		require.NotContains(t, reply.Text, "独立配置", q)
	}
}

func TestVerifiedGatewayStartsNewCapture(t *testing.T) {
	c := probePublication(t)
	at := time.UnixMilli(100)
	c.Clock = func() time.Time { return at }
	c.Groups = map[string][]string{"room": {"nsag"}}
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Error("expected a read-only check of this packet report")
		return codex.Result{}, codex.ErrProviderUnavailable
	})
	s := open(t, c)
	turns := fixtureQuestions(t, "SYN-20261220-HA-RETEST-001")
	require.Len(t, turns, 3)
	for i, q := range turns {
		at = at.Add(time.Second)
		receive(t, s, message(strconv.Itoa(i), "me", q, at.UnixMilli()))
		process(t, s)
		r := deliver(t, s, "sent")
		t.Logf("turn %d %s", i+1, r.Text)
		require.True(t, r.Composed)
		require.Empty(t, r.AtUserIDs)
		switch i {
		case 1:
			require.Contains(t, r.Text, "备机入口未见回包")
			require.Contains(t, r.Text, "后端出口")
		case 2:
			require.Contains(t, r.Text, "后端已收到备机的请求")
			require.Contains(t, r.Text, "是否发出响应")
			require.NotContains(t, r.Text, "备机入口未见回包")
			require.NotContains(t, r.Text, "后端已确认发出响应")
		}
	}
}

func TestVerifiedGatewayRetestMissingRequest(t *testing.T) {
	checkMissingRequest(t, probePublication(t))
}

func TestPublishedNSAGRetestMissingRequest(t *testing.T) {
	checkMissingRequest(t, publishedPilot(t)(t))
}

func checkMissingRequest(t *testing.T, c a.Config) {
	t.Helper()
	turns := fixtureQuestions(t, "SYN-20261220-HA-RETEST-MISS-001")
	require.Len(t, turns, 4)
	c.Groups = map[string][]string{"room": {"nsag"}}
	now := time.UnixMilli(100)
	c.Clock = func() time.Time { return now }
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Error("expected the current retest report to use the opened capture original")
		return codex.Result{}, codex.ErrProviderUsageLimit
	})
	var opened, accepted []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "read_document" && d.Outcome == "ok" {
			opened = append(opened, d.Sources...)
		}
		if d.Stage == "probe_check" && d.Outcome == "accepted" {
			accepted = append(accepted, d.Sources...)
		}
	}
	s := open(t, c)
	for i, report := range []string{turns[2], "备机复测，后端没收到备机请求。", "备机入口没看到回包，后端没收到备机请求。", "前面说错了，后端没收到备机请求。"} {
		for step, q := range []string{turns[0], turns[1], report, turns[3]} {
			opened, accepted = nil, nil
			now = now.Add(time.Second)
			receive(t, s, message(strconv.Itoa(i*10+step), strconv.Itoa(i), q, now.UnixMilli()))
			process(t, s)
			r := deliver(t, s, "sent")
			t.Logf("turn %d %.120s", step+1, r.Text)
			require.True(t, r.Composed)
			require.Empty(t, r.AtUserIDs)
			require.Len(t, opened, 1)
			require.Equal(t, opened, accepted)
			require.Contains(t, r.Text, "〔")
			if step < 2 {
				if step == 1 {
					require.Contains(t, r.Text, "后端已确认发出响应，备机入口未见回包")
				}
				continue
			}
			require.NotContains(t, r.Text, "后端已确认发出响应")
			if step == 2 {
				require.NotContains(t, r.Text, "后端已收到备机的请求")
				for _, want := range []string{"后端未见备机的请求", "备机出口", "后端入口", "ICMP", "序号", "过滤"} {
					require.Contains(t, r.Text, want)
				}
				require.Equal(t, i == 2, strings.Contains(r.Text, "是否同一次探测"))
				require.Equal(t, i < 2, strings.Contains(r.Text, "本次复测"))
				if i < 2 {
					require.Equal(t, i == 0, strings.Contains(r.Text, "备机入口未见回包"))
				}
			} else {
				require.Contains(t, r.Text, "后端已收到备机的请求")
				require.Contains(t, r.Text, "是否发出响应")
				require.NotContains(t, r.Text, "备机入口未见回包")
			}
		}
	}
}

func TestVerifiedGatewayDoesNotSkipQuestionsOrDelivery(t *testing.T) {
	c := probePublication(t)
	c.Groups = map[string][]string{"room": {"nsag"}}
	at := time.UnixMilli(100)
	c.Clock = func() time.Time { return at }
	var calls int
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		calls++
		return ask("fault_time", "请补充发生时间。"), nil
	})
	s := open(t, c)
	for _, tc := range []struct{ name, receipt, report string }{
		{"unknown", "unknown", "后端收到了主机的请求。"},
		{"failed", "failed", "后端收到了主机的请求。"},
		{"query", "sent", "后端收到了主机的请求吗？"},
		{"retest-with-request", "sent", "这次只让主机复测，后端收到了主机的请求。还需要哪些排查命令？"},
		{"same-packet", "sent", "后端收到了主机的请求，请提供抓包命令。"},
		{"other-intent", "sent", "请给出排查命令，之前看到的响应是备机的。"},
		{"other-owner", "sent", "后端收到了备机的请求。"},
		{"hypothesis", "sent", "假如后端收到了主机的请求，可以直接改路由吗？"},
		{"mixed", "sent", "主机入口未见回包，另一个后端也失败。"},
		{"late", "sent", "后端收到了主机的请求。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls = 0
			at = at.Add(time.Second)
			receive(t, s, message("start-"+tc.name, tc.name, probeUpgradeQuestion, at.UnixMilli()))
			process(t, s)
			require.True(t, deliver(t, s, tc.receipt).Composed)
			if tc.name == "other-intent" {
				at = at.Add(time.Second)
				receive(t, s, message("capture-"+tc.name, tc.name, "后端收到了主机的请求，后端确认向主机发出响应，主机入口未见回包。", at.UnixMilli()))
				process(t, s)
				require.True(t, deliver(t, s, "sent").Composed)
			}
			require.Zero(t, calls)
			at = at.Add(time.Second)
			if tc.name == "late" {
				at = at.Add(10 * time.Minute)
			}
			receive(t, s, message("reply-"+tc.name, tc.name, tc.report, at.UnixMilli()))
			process(t, s)
			d := deliver(t, s, "sent")
			require.Equal(t, 1, calls, d.Text)
			require.NotContains(t, d.Text, "按你的反馈")
		})
	}
}
