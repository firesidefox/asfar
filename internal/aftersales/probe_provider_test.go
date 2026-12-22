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

const probeUpgradeQuestion = "两台NSAG网关由7.0.29.1升级至7.0.29.2版本后，对后端同一个资源进行网络检测时发现，主机无法ping通，但是备机可ping通"

func TestProbeProviderFailurePreservesVerifiedComparison(t *testing.T) {
	checkProviderProbe(t, probePublication(t), probeUpgradeQuestion)
}

func TestProbeProviderFailureAfterRequestCorrection(t *testing.T) {
	checkCorrectedRequest(t, probePublication(t))
}

func TestPublishedNSAGProbeRequestCorrection(t *testing.T) {
	checkCorrectedRequest(t, publishedProbeWithoutDefault(t))
}

// A general support chat must still exercise the runtime and its provider
// error handling. The dedicated NSAG room is covered by TestPublishedNSAGVerifiedGateway.
func publishedProbeWithoutDefault(t *testing.T) a.Config {
	c := publishedPilot(t)(t)
	c.CorpID = ""
	c.Groups = nil
	return c
}

func checkCorrectedRequest(t *testing.T, c a.Config) {
	t.Helper()
	turns := fixtureQuestions(t, "SYN-20261220-HA-REQUEST-OWNER-001")
	require.Len(t, turns, 4)
	now := time.Now()
	c.Clock = func() time.Time { return now }
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if calls == 3 {
			require.Contains(t, in.Prompt, `"corrected_request_owner":"备机"`)
			require.NotContains(t, in.Prompt, `"backend_received_request"`)
			require.Contains(t, in.Prompt, "数据包捕获")
		} else if calls == 4 {
			require.NotContains(t, in.Prompt, `"corrected_request_owner"`)
			require.Contains(t, in.Prompt, `"backend_received_request":true`)
		}
		return codex.Result{}, codex.ErrProviderUnavailable
	})
	s := open(t, c)
	for i, text := range turns {
		now = now.Add(time.Second)
		receive(t, s, message(strconv.Itoa(i), "me", text, now.UnixMilli()))
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, codex.ErrProviderUnavailable)
		require.Equal(t, i+1, calls)
		d := deliver(t, s, "sent")
		t.Logf("turn %d, %s", i+1, d.Text)
		require.Empty(t, d.AtUserIDs)
		switch i {
		case 0:
			require.Contains(t, d.Text, "独立配置")
		case 1, 3:
			require.Contains(t, d.Text, "后端已收到主机的请求")
			require.Contains(t, d.Text, "是否发出响应")
		case 2:
			require.NotContains(t, d.Text, "后端已收到主机的请求")
			for _, key := range []string{"备机", "主机出口", "后端入口", "时间", "地址", "ICMP", "序号", "过滤"} {
				require.Contains(t, d.Text, key)
			}
		}
		none(t, s)
	}
}

func checkProviderProbe(t *testing.T, c a.Config, question string) {
	t.Helper()
	now := c.Clock
	if now == nil {
		now = time.Now
	}
	instant := now()
	c.Clock = func() time.Time { return instant }
	var events, opened, accepted []string
	c.Observe = func(d a.Diagnostic) {
		events = append(events, d.Stage+"/"+d.Outcome)
		if d.Stage == "read_document" && d.Outcome == "ok" {
			opened = append(opened, d.Sources...)
		}
		if d.Stage == "probe_check" && d.Outcome == "accepted" {
			accepted = append(accepted, d.Sources...)
		}
	}
	calls := 0
	cause := codex.ErrProviderUsageLimit
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.False(t, in.Repair)
		require.Empty(t, in.ThreadID)
		return codex.Result{}, cause
	})
	s := open(t, c)
	for i, turn := range []string{question, "后端收到了主机的请求，后端确认已发出响应，主机没有收到回包。", "之前看到的响应是备机的。"} {
		instant = instant.Add(time.Second)
		events = nil
		receive(t, s, message(strconv.Itoa(i), "me", turn, instant.UnixMilli()))
		done, err := s.Process(t.Context())
		require.True(t, done)
		require.ErrorIs(t, err, cause)
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		require.Equal(t, i+1, calls)
		if i == 0 {
			require.Contains(t, events, "execute/provider_usage_limit")
			require.Contains(t, events, "failure_reply/probe_check")
			require.True(t, d.Composed)
			require.Len(t, opened, 1)
			require.Equal(t, opened, accepted)
			for _, v := range []string{"独立配置", "规划", "同一时段", "同一后端 IP", "完整结果", "实际源", "出接口", "下一跳", "邻居", "响应", "VPN", "补丁", "〔"} {
				require.Contains(t, d.Text, v)
			}
			cause = codex.ErrProviderUnavailable
		} else {
			require.Contains(t, events, "execute/provider_unavailable")
			require.Contains(t, events, "failure_reply/packet")
			require.Contains(t, events, "reply_context/continued")
			require.False(t, d.Composed)
			require.NotContains(t, d.Text, "〔")
			if i == 1 {
				require.Contains(t, d.Text, "主机入口")
			} else {
				require.Contains(t, d.Text, "备机")
				require.Contains(t, d.Text, "不能确认")
			}
		}
		t.Logf("turn %d, %s", i+1, d.Text)
		none(t, s)
	}
}

func TestProbeProviderFailureDoesNotGuessScopeOrReuseOutput(t *testing.T) {
	c := probePublication(t)
	const q = "两台 NSAG 7.0.29.2 到同一后端，主机 ping 不通，备机正常。"
	var mode string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		switch mode {
		case "partial":
			return ask("fault_time", "错误输出"), codex.ErrProviderUsageLimit
		case "tool":
			toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})
		case "generic":
			return codex.Result{}, codex.ErrTurn
		}
		return codex.Result{}, codex.ErrProviderUsageLimit
	})
	s := open(t, c)
	for _, tc := range []struct{ name, text string }{
		{"peer-unchecked", strings.Replace(q, "备机正常", "备机还没测", 1)},
		{"different", strings.Replace(q, "同一后端", "不同后端", 1)},
		{"negated", strings.Replace(q, "到同一后端", "测的不是同一后端", 1)},
		{"corrected", q + "更正，备机这次也不通。"},
		{"ambiguous", q + "只是猜测，备机还没测。"},
		{"request", q + "请查相关工单。"},
		{"handoff", q + "请转研发。"},
		{"mixed", q + "同时心跳中断。"},
		{"conditional", "如果" + q},
		{"other-source", q + "请查源码。"},
		{"ticket", q + "请结合工单 #12345。"},
		{"change", q + "现在可以切换主备吗？"},
		{"no-original", strings.Replace(q, "7.0.29.2", "7.0.29.3", 1)},
		{"other-target", q + "备机测的是另一个后端。"},
		{"user-ping", strings.Replace(q, "主机 ping", "主机的客户端 ping", 1)},
		{"already-observed", q + "后端收到了主机的请求。"},
		{"partial", q}, {"tool", q}, {"generic", q},
	} {
		mode = tc.name
		receive(t, s, message(mode, mode, tc.text, 100))
		_, err := s.Process(t.Context())
		require.ErrorIs(t, err, codex.ErrTurn, mode)
		reply := deliver(t, s, "sent")
		require.False(t, reply.Composed, mode)
		require.NotContains(t, reply.Text, "错误输出", mode)
		require.NotContains(t, reply.Text, "独立配置", mode)
		require.Contains(t, reply.Text, "本轮未", mode)
	}
}

func TestProviderFailureRequiresDeliveryBeforePacketFollowup(t *testing.T) {
	for _, receipt := range []string{"sent", "unknown", "failed"} {
		t.Run(receipt, func(t *testing.T) {
			c := probePublication(t)
			now := time.UnixMilli(100)
			c.Clock = func() time.Time { return now }
			c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
				return codex.Result{}, codex.ErrProviderUnavailable
			})
			s := open(t, c)
			receive(t, s, message("one", "me", "两台 NSAG 7.0.29.2 到同一后端，主机 ping 正常，备机 ping 超时。", now.UnixMilli()))
			_, err := s.Process(t.Context())
			require.ErrorIs(t, err, codex.ErrProviderUnavailable)
			require.True(t, deliver(t, s, receipt).Composed)
			now = now.Add(time.Minute)
			receive(t, s, message("two", "me", "后端收到了备机的请求，后端确认已发出响应，备机没有收到回包。", now.UnixMilli()))
			_, err = s.Process(t.Context())
			require.ErrorIs(t, err, codex.ErrProviderUnavailable)
			d := deliver(t, s, "sent")
			require.Equal(t, receipt == "sent", strings.Contains(d.Text, "备机入口"), d.Text)
			require.NotContains(t, d.Text, "主机入口")
		})
	}
}
