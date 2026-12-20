package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedNSAGHeartbeatOriginal(t *testing.T) {
	pilot := publishedPilot(t)
	for _, id := range []string{"SYN-20261218-HA-HEARTBEAT-001", "SYN-20261220-HA-TARGET-001"} {
		t.Run(id, func(t *testing.T) {
			c := pilot(t)
			turns := fixtureQuestions(t, id)
			var events, opened []string
			c.Observe = func(d a.Diagnostic) {
				events = append(events, d.Stage+"/"+d.Outcome)
				if d.Stage == "read_document" && d.Outcome == "ok" {
					opened = append(opened, d.Sources...)
				}
			}
			now := c.Clock()
			c.Clock = func() time.Time { return now }
			var calls int
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Empty(t, in.ThreadID)
				require.False(t, in.Repair)
				var p struct {
					Target string `json:"probe_target"`
					Manual []struct {
						ID   string `json:"evidence_id"`
						Text string `json:"passage"`
					}
				}
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
				if calls == 2 {
					require.Contains(t, p.Target, "到业务后端")
					require.Contains(t, in.Prompt, `"observed_version":"7.0.29.2"`)
					require.Contains(t, in.Prompt, `"backend_received_request":true`)
					require.NotContains(t, in.Prompt, `"backend_sent_response":true`)
					require.Contains(t, in.Prompt, "数据包捕获")
					return codex.Result{}, context.DeadlineExceeded
				}
				require.Contains(t, p.Target, "设备间通信")
				require.Len(t, p.Manual, 1, "stages %v", events)
				require.Regexp(t, "^ev_[0-9]{15}$", p.Manual[0].ID)
				for _, word := range []string{"两节点只读检查", "ip route get <对端心跳IP>", "ping -c", "心跳网卡"} {
					require.Contains(t, p.Manual[0].Text, word)
				}
				require.Len(t, opened, 1)
				// Simulate an extra lookup followed by an incomplete model turn.
				toolResult(t, in, "search_product_knowledge", map[string]any{"product_id": "nsag", "query": "主备心跳 IP 互通"})
				return codex.Result{}, context.DeadlineExceeded
			})
			s := open(t, c)
			for i, text := range turns {
				now = now.Add(time.Second)
				receive(t, s, message(strconv.Itoa(i), "operator", text, now.UnixMilli()))
				ok, err := s.Process(t.Context())
				require.True(t, ok)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				d := deliver(t, s, "sent")
				require.Empty(t, d.AtUserIDs)
				require.Equal(t, i+1, calls)
				if i == 0 {
					require.Contains(t, events, "probe_heartbeat_lookup/matched")
					require.Contains(t, events, "execute/timeout")
					require.False(t, d.Composed)
					for _, want := range []string{"超时", "未收到", "角色", "心跳接口", "双向", "丢包"} {
						require.Contains(t, d.Text, want)
					}
					for _, reject := range []string{"后端", "〔", "重启", "调整路由", "切换主备", "稍后重试"} {
						require.NotContains(t, d.Text, reject)
					}
				} else {
					require.Contains(t, events, "reply_context/continued")
					require.Contains(t, d.Text, "超时")
					require.Contains(t, d.Text, "后端出口是否发出响应")
					require.NotContains(t, d.Text, "心跳")
				}
			}
		})
	}
}

func TestPublishedNSAGRemainingHeartbeat(t *testing.T) {
	pilot := publishedPilot(t)
	for _, turns := range [][]string{
		{fixtureQuestions(t, "SYN-20261218-HA-MIXED-001")[0], "后端已恢复正常，主备心跳仍然超时。"},
		{"两台 NSAG 7.0.29.2 到同一个后端，主机 ping 不通，备机 ping 正常。", "同一对网关，暂时不查后端访问，转查两台心跳中断。"},
	} {
		t.Run(turns[1], func(t *testing.T) {
			c := pilot(t)
			at := c.Clock()
			c.Clock = func() time.Time { return at }
			step := 0
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if step == 1 {
					var p struct {
						Previous json.RawMessage `json:"previous_case"`
						Manual   []struct {
							Text string `json:"passage"`
						}
					}
					require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
					require.NotEmpty(t, p.Previous)
					require.Len(t, p.Manual, 1)
					require.Contains(t, p.Manual[0].Text, "两节点只读检查")
					require.Contains(t, p.Manual[0].Text, "ip route get <对端心跳IP>")
				}
				return codex.Result{}, context.DeadlineExceeded
			})
			s := open(t, c)
			for _, text := range turns {
				at = at.Add(time.Second)
				receive(t, s, message(strconv.Itoa(step), "operator", text, at.UnixMilli()))
				ok, err := s.Process(t.Context())
				require.True(t, ok)
				if step == 1 {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				}
				d := deliver(t, s, "sent")
				if step == 1 {
					require.Contains(t, d.Text, "心跳接口")
					require.NotContains(t, d.Text, "后端")
					require.Empty(t, d.AtUserIDs)
				}
				step++
			}
		})
	}
}

func TestPublishedNSAGMixedHeartbeatTimeout(t *testing.T) {
	c := publishedPilot(t)(t)
	turns := fixtureQuestions(t, "SYN-20261218-HA-MIXED-001")
	require.Len(t, turns, 2)
	at := c.Clock()
	c.Clock = func() time.Time { return at }
	var calls int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.False(t, in.Repair)
		require.Empty(t, in.ThreadID)
		if calls == 1 {
			require.Contains(t, in.Prompt, "分开核对心跳和后端")
			return codex.Result{}, context.DeadlineExceeded
		}
		require.Contains(t, in.Prompt, `"previous_case"`)
		require.Contains(t, in.Prompt, `"observed_version":"7.0.29.2"`)
		require.Contains(t, in.Prompt, "目标链路是到业务后端")
		require.Contains(t, in.Prompt, "独立配置")
		return guide("not-granted"), nil
	})
	s := open(t, c)
	for i, question := range turns {
		at = at.Add(time.Second)
		receive(t, s, message(strconv.Itoa(i), "operator", question, at.UnixMilli()))
		_, err := s.Process(t.Context())
		if i == 0 {
			require.ErrorIs(t, err, context.DeadlineExceeded)
		} else {
			require.NoError(t, err)
		}
		reply := deliver(t, s, "sent")
		require.Empty(t, reply.AtUserIDs)
		require.False(t, reply.Composed)
		require.NotContains(t, reply.Text, "〔")
		if i == 0 {
			for _, word := range []string{"超时", "心跳接口", "同一后端", "出接口", "实际业务"} {
				require.Contains(t, reply.Text, word)
			}
		} else {
			require.NotContains(t, reply.Text, "心跳")
			for _, word := range []string{"实际源", "命中路由", "收到请求", "发出响应"} {
				require.Contains(t, reply.Text, word)
			}
		}
	}
	require.Equal(t, 2, calls)
}
