package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPairedProbeDiscardsWholeDraftOnBadCitation(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var stages []string
	c.Observe = func(d a.Diagnostic) {
		stages = append(stages, d.Stage+"/"+d.Outcome)
	}
	first := true
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.False(t, in.Repair)
		if !first {
			require.Empty(t, in.ThreadID)
			require.Contains(t, in.Prompt, "同一时段")
			require.NotContains(t, in.Prompt, "草稿")
			return ask("fault_time", "何时开始异常？"), nil
		}
		first = false
		draft := guide(lookup(t, in).ID)
		draft.AnswerItems[0].EvidenceIDs = append(draft.AnswerItems[0].EvidenceIDs, "missing")
		draft.AnswerItems[0].Text = "**核对诊断日志。** 草稿错误地建议切换主备。"
		return draft, nil
	})
	s := open(t, c)
	receive(t, s, message("pair", "one", "主机无法 ping 通同一后端资源，备机可以，怎么核对诊断日志？", 900))
	process(t, s)
	d := deliver(t, s, "sent")
	require.False(t, d.Composed)
	require.Contains(t, d.Text, "同一时段")
	require.Contains(t, d.Text, "下一跳")
	require.NotContains(t, d.Text, "草稿")
	require.NotContains(t, d.Text, "〔")
	require.Contains(t, stages, "verification/evidence_format")
	require.Contains(t, stages, "guidance/fallback")
	receive(t, s, message("feedback", "one", "用户经 VPN 访问业务失败。", 1100))
	process(t, s)
	deliver(t, s, "sent")
}

func TestDeliveredProbeRequestKeepsOnlyRelatedResults(t *testing.T) {
	t.Run("fixed", func(t *testing.T) { checkDeliveredProbe(t, false) })
	t.Run("composed", func(t *testing.T) { checkDeliveredProbe(t, true) })
}

func checkDeliveredProbe(t *testing.T, composed bool) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	const original = "NSAG 7.0.29.2 主备探测后端结果不同，诊断日志如何核对？"
	var follow codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			return codex.Result{}, codex.ErrResult
		}
		var m struct{ Message string }
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &m))
		if m.Message != original {
			follow = in
			return ask("fault_time", "发生时间？"), nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请核对诊断日志。** 未经核实的草稿，建议切换主备。"
		if composed {
			r.AnswerItems[0].Text = "**请核对诊断日志。** 先确认主机是否发出请求。"
		}
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		user, feedback, status string
		at                     int64
		keep                   bool
	}{
		{"paired", "主机走 eth0，备机走 eth1，实际业务正常。", "sent", 1100, true},
		{"service", "用户经 VPN 访问业务失败。", "sent", 1100, true},
		{"received", "后端收到了主机的请求，但没看到响应。", "sent", 1100, true},
		{"sent", "后端确认已发出响应，主机没有收到回包。", "sent", 1100, true},
		{"correction", "之前看到的是主机响应。", "sent", 1100, true},
		{"other_reply", "之前看到的是主机日志。", "sent", 1100, false},
		{"unknown", "还不确定后端是否收到请求。", "sent", 1100, false},
		{"duplicate", "请核对后端有没有收到请求。", "sent", 1100, false},
		{"unrelated", "客户端收到了一条通知。", "sent", 1100, false},
		{"related", "查到了，后端收到备机的请求，没有收到主机的。", "sent", 1100, true},
		{"vague", "还是不行", "sent", 1100, false},
		{"another", "另一个问题，业务正常但页面报错", "sent", 1100, false},
		{"stale", "业务正常", "sent", 602000, false},
		{"undelivered", "用户经 VPN 访问业务失败。", "failed", 1100, false},
		{"different", "CA 业务异常", "sent", 1100, false},
	} {
		t.Run(tc.user, func(t *testing.T) {
			receive(t, s, message("q"+tc.user, tc.user, original, 900))
			process(t, s)
			first := deliver(t, s, tc.status)
			require.Equal(t, composed, first.Composed)
			require.Contains(t, first.Text, "同一时段")
			follow = codex.Input{}
			receive(t, s, message("a"+tc.user, tc.user, tc.feedback, tc.at))
			process(t, s)
			deliver(t, s, "sent")
			require.NotEmpty(t, follow.Prompt)
			require.Empty(t, follow.ThreadID)
			require.NotContains(t, follow.Prompt, "未经核实的草稿")
			if tc.keep {
				require.Contains(t, follow.Prompt, original)
				require.Contains(t, follow.Prompt, `"observed_version":"7.0.29.2"`)
				require.Contains(t, follow.Prompt, `"last_delivered_reply"`)
				require.Contains(t, follow.Prompt, "同一时段")
			} else {
				require.NotContains(t, follow.Prompt, `"previous_case"`)
				require.NotContains(t, follow.Prompt, `"last_delivered_reply"`)
			}
		})
	}
}

func TestMixedProbeRetainsVersionAndNarrowsOnlyAfterDelivery(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	const original = "两台 NSAG 7.0.29.2 网关做主备，主备间心跳超时，两台网关 ping 同一个后端 IP 也不通。交换机物理端口状态正常，先查什么？"
	const follow = "两端心跳已恢复正常，后端 ping 还是不通。"
	var repairs int
	var status string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		require.NotContains(t, in.Prompt, "建议断开心跳线")
		if in.Repair {
			repairs++
			require.Nil(t, in.MCP)
			require.Contains(t, in.Prompt, "只读核对")
			return codex.Result{}, codex.ErrResult
		}
		var p struct {
			Message  string
			Target   string                     `json:"probe_target"`
			Previous *struct{ Original string } `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message == original {
			require.Contains(t, p.Target, "心跳和后端")
			require.Contains(t, p.Target, "ICMP")
			r := guide(lookup(t, in).ID)
			r.AnswerItems[0].Text = "**先核对诊断日志。** 建议断开心跳线，修改路由再试。"
			return r, nil
		}
		if status == "unknown" {
			require.Nil(t, p.Previous)
			require.NotContains(t, in.Prompt, "7.0.29.2")
			return ask("version", "请确认网关版本。"), nil
		}
		require.NotNil(t, p.Previous)
		require.Equal(t, original, p.Previous.Original)
		require.Contains(t, in.Prompt, `"observed_version":"7.0.29.2"`)
		require.Contains(t, p.Target, "目标链路是到业务后端")
		if p.Message == follow {
			require.Contains(t, p.Target, "邻居")
		} else {
			require.Contains(t, p.Target, "是否发出响应")
			require.NotContains(t, p.Target, "邻居")
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请核对诊断日志。** 对照主机和后端的同次探测记录。"
		return r, nil
	})
	s := open(t, c)
	for _, status = range []string{"sent", "unknown"} {
		for i, text := range []string{original, follow, "后端已收到请求，但没看到响应。"} {
			now += 1000
			receive(t, s, message(status+strconv.Itoa(i), status, text, now-10))
			process(t, s)
			if i == 0 {
				d := deliver(t, s, status)
				require.False(t, d.Composed)
				require.Contains(t, d.Text, "心跳告警")
				require.Contains(t, d.Text, "同一后端")
				require.NotContains(t, d.Text, "断开")
				continue
			}
			d := deliver(t, s, "sent")
			if status == "unknown" {
				break
			}
			require.True(t, d.Composed)
			require.NotContains(t, d.Text, "心跳")
		}
	}
	require.Equal(t, 2, repairs)
}

func TestComposedProbeFollowsObservationsAndCorrection(t *testing.T) {
	for _, mode := range []string{"guidance", "rejected clarification", "capture clarification", "ingress clarification", "malformed comparison", "correction with next step", "paired ingress"} {
		t.Run(mode, func(t *testing.T) { checkProbeObservations(t, mode) })
	}
}

func checkProbeObservations(t *testing.T, mode string) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = diagnosticDocument(t)
	now := int64(1000)
	c.Clock = func() time.Time { return time.UnixMilli(now) }
	const original = "NSAG 7.0.29.2，两台网关检测同一个后端，主机 ping 不通，备机正常。"
	received := "用户经 VPN 访问业务正常。下一跳邻居解析正常。后端收到了主机的请求，但没看到响应。"
	if mode == "ingress clarification" {
		received = "后端收到了主机的请求。主机实际入口未见回包，能说明后端没发包吗？"
	}
	if mode == "paired ingress" {
		received = "后端收到了主机的请求。备机入口看到了回包，主机入口未见回包。"
	}
	const replied = "后端确认已发出响应，主机没有收到回包。"
	corrected := "之前看到的响应是备机的。"
	if mode == "correction with next step" {
		corrected += "下一步怎么查？"
	}
	const compared = "我在后端看了两台的 ping 请求，主机和备机的 ICMP 标识和序号都不同。怎么确认后端有没有回主机？"
	const across = "我想对照后端出口和主机入口的同一条回包，如果中间有地址转换，两边的源地址和目的地址该怎么比？"
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, in.ThreadID)
		var p struct {
			Message  string
			Target   string `json:"probe_target"`
			Previous *struct {
				Original string
				Answers  []string
			} `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message == original {
			require.Nil(t, p.Previous)
		} else {
			require.NotNil(t, p.Previous)
			require.Equal(t, original, p.Previous.Original)
			require.Contains(t, in.Prompt, `"observed_version":"7.0.29.2"`)
			switch p.Message {
			case received:
				require.Empty(t, p.Previous.Answers)
				require.Contains(t, p.Target, "是否发出响应")
				if mode == "ingress clarification" || mode == "paired ingress" {
					require.Contains(t, in.Prompt, `"response_not_seen_at":"主机入口"`)
					require.NotContains(t, in.Prompt, `"backend_sent_response"`)
				}
				if mode == "capture clarification" || mode == "ingress clarification" {
					return ask("affected_object", "请确认这次没看到响应是在哪个采集点？选“后端出口采集点未见响应”表示后端也未发出回包，选“主机入口未见响应”表示后端已发出。"), nil
				}
				if mode == "rejected clarification" {
					r := ask("affected_object", "点击管理台取证，选主机还是备机？")
					r.AnswerItems[0].Options = []codex.Option{{Label: "主机"}, {Label: "备机"}}
					return r, nil
				}
			case replied:
				require.Equal(t, []string{received}, p.Previous.Answers)
				require.NotContains(t, in.Prompt, "点击管理台取证")
				require.NotContains(t, in.Prompt, "表示后端也未发出")
				require.Contains(t, p.Target, "入口")
				require.NotContains(t, p.Target, "是否发出响应")
			case corrected:
				require.Equal(t, []string{received, replied}, p.Previous.Answers)
				require.NotContains(t, in.Prompt, `"backend_sent_response"`)
				require.Contains(t, p.Target, "之前的回包属于备机")
				require.Contains(t, p.Target, "是否发出响应")
				require.NotContains(t, p.Target, "沿途")
			case compared:
				require.Equal(t, []string{received, replied, corrected}, p.Previous.Answers)
				require.Contains(t, p.Target, "不能只凭")
				require.Contains(t, p.Target, "是否发出响应")
				if mode == "malformed comparison" {
					return codex.Result{}, codex.ErrResult
				}
			case across:
				require.Equal(t, []string{received, replied, corrected, compared}, p.Previous.Answers)
				require.Contains(t, p.Target, "同一条回包")
				require.Contains(t, p.Target, "地址转换")
			}
		}
		answer := guide(lookup(t, in).ID)
		answer.AnswerItems[0].Text = "**请核对诊断日志。** 按同一时间对比主机入口和沿途记录。"
		return answer, nil
	})
	s := open(t, c)
	for _, text := range []string{original, received, replied, corrected, compared, across} {
		now += 1000
		receive(t, s, message(strconv.FormatInt(now, 10), "one", text, now-10))
		if mode == "malformed comparison" && text == compared {
			taken, err := s.Process(t.Context())
			require.True(t, taken)
			require.ErrorIs(t, err, codex.ErrResult)
			d := deliver(t, s, "sent")
			require.False(t, d.Composed)
			require.Empty(t, d.AtUserIDs)
			require.Contains(t, d.Text, "不能只凭")
			require.Contains(t, d.Text, "之前的回包属于备机")
			require.NotContains(t, d.Text, "〔")
			continue
		}
		process(t, s)
		d := deliver(t, s, "sent")
		if (mode == "rejected clarification" || mode == "capture clarification" || mode == "ingress clarification") && text == received {
			require.False(t, d.Composed)
			require.NotContains(t, d.Text, "表示后端")
			require.Contains(t, d.Text, "后端出口是否发出响应")
			require.Contains(t, d.Text, "主机入口")
			if mode == "ingress clarification" {
				require.Contains(t, d.Text, "主机入口未见")
				require.NotContains(t, d.Text, "哪一端")
			}
			require.NotContains(t, d.Text, "截图")
			require.NotContains(t, d.Text, "点击")
			continue
		}
		require.True(t, d.Composed)
		if text == across {
			require.Contains(t, d.Text, "源对源")
			require.Contains(t, d.Text, "目的对目的")
			require.Contains(t, d.Text, "转换前后")
		}
		if text == corrected || text == compared {
			require.Contains(t, d.Text, "之前的回包属于备机")
			require.Contains(t, d.Text, "收到主机的请求")
			require.Contains(t, d.Text, "是否发出响应")
			require.NotContains(t, d.Text, "是否收到请求")
		}
		if text != original {
			require.NotContains(t, d.Text, "同一时段")
			require.NotContains(t, d.Text, "邻居")
		}
	}
}

func TestPairedProbeRejectsInventedPacketComparison(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var repairs int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			repairs++
			r := guide("ev_1")
			r.AnswerItems[0].Text = "**核对诊断日志。** 两台的 ICMP 标识和序号都相同。"
			return r, nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**核对诊断日志。** 主机响应与备机请求的标识符、序号不同，不能互相代替。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("probe", "one", "主备 ping 同一后端，备机不通，主机能通。后端已收到备机请求。之前看到的是主机响应。", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, 1, repairs)
	require.False(t, d.Composed)
	require.Contains(t, d.Text, "备机入口")
	require.NotContains(t, d.Text, "序号不同")
	require.NotContains(t, d.Text, "序号都相同")
}

func TestProbeObservationsSurviveRepair(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance, c.Knowledge = true, diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	const original = "两台 NSAG 7.0.29.2 网关 ping 同一后端，主机不通，备机能通。"
	const follow = "出接口、源地址和路由我都核对过了。后端收到了主机的请求，但我只在后端一块网卡上抓包，没抓到回包。"
	var attempts []bool
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var p struct {
			Message string
			Probe   map[string]any `json:"probe_observations"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &p))
		if p.Message == original {
			r := guide(lookup(t, in).ID)
			r.AnswerItems[0].Text = "**请核对诊断日志。** 对照主机和后端的同次探测记录。"
			return r, nil
		}
		require.Equal(t, follow, p.Message)
		attempts = append(attempts, in.Repair)
		require.Equal(t, "主机", p.Probe["probe_origin"])
		require.Subset(t, p.Probe["path_checks"], map[string]any{"路由": "已核对，未说明结果"})
		require.Equal(t, true, p.Probe["backend_received_request"], "repair=%v probe=%v", in.Repair, p.Probe)
		require.Equal(t, "后端采集点", p.Probe["response_not_seen_at"])
		require.NotContains(t, p.Probe, "backend_sent_response")
		if in.Repair {
			r := guide("ev_1")
			r.AnswerItems[0].Text = "**请核对诊断日志。** 请核实后端出口是否发出响应。"
			return r, nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请核对诊断日志。** 已确认路由正常。"
		return r, nil
	})
	s := open(t, c)
	for i, text := range []string{original, follow} {
		receive(t, s, message(strconv.Itoa(i), "one", text, int64(900+200*i)))
		process(t, s)
		require.True(t, deliver(t, s, "sent").Composed)
	}
	require.Equal(t, []bool{false, true}, attempts)
}

func TestProbeCaptureReviewAppliesToDraftAndRepair(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var stages []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "guidance" || d.Stage == "repair" {
			stages = append(stages, d.Outcome)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.Contains(t, in.Prompt, "不能套用网关菜单")
			r := guide("ev_1")
			r.AnswerItems[0].Text = "**请核对诊断日志。** 只见请求、不见同标识符序号的应答：后端未对主机探测发出回包。"
			return r, nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请核对诊断日志。** 到后端出口抓包：用系统管理员 sys 登录管理台，进入「网络配置 → 网络诊断 → 数据包捕获」。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("capture", "one", "主备 ping 同一后端，主机不通，备机能通。后端收到了主机的请求，但没看到响应。诊断日志如何核对？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, []string{"probe_capture", "probe_capture", "fallback"}, stages)
	require.False(t, d.Composed)
	require.Contains(t, d.Text, "ICMP 标识和序号")
	require.Contains(t, d.Text, "先开始采集")
	require.NotContains(t, d.Text, "管理台")
	require.NotContains(t, d.Text, "未对主机探测发出回包")
}

func TestGatewayEchoOriginReviewAppliesToDraftAndRepair(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	var stages []string
	c.Observe = func(d a.Diagnostic) {
		if d.Stage == "guidance" || d.Stage == "repair" {
			stages = append(stages, d.Outcome)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			require.Contains(t, in.Prompt, "本机发起")
			r := guide("ev_1")
			r.AnswerItems[0].Text = "**请核对诊断日志。** 请求源为经网关转发时的实际源地址。"
			return r, nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请核对诊断日志。** 请求的源地址是主机经网关转发时的实际源地址。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("origin", "one", "主备 ping 同一后端，主机不通，备机能通。后端收到了主机的请求，但没看到响应。诊断日志如何核对？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, []string{"probe_origin", "probe_origin", "fallback"}, stages)
	require.False(t, d.Composed)
	require.NotContains(t, d.Text, "经网关转发")
}

func TestPairedProbeCaptureRejectsUnrequestedActions(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Knowledge = diagnosticDocument(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var repairs int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if in.Repair {
			repairs++
			require.Contains(t, in.Prompt, "上传抓包文件")
			require.Contains(t, in.Prompt, "进入容器")
			r := guide("ev_1")
			r.AnswerItems[0].Text = "**请核对诊断日志。** 可进入 netman 容器确认是否可抓。"
			return r, nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请核对诊断日志。** pcap 请上传后回传链接。"
		return r, nil
	})
	s := open(t, c)
	receive(t, s, message("pair-capture", "one", "主备 ping 同一后端，备机不通，主机能通。后端确认已发出响应，备机没有收到回包。诊断日志如何核对？", 100))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, 1, repairs)
	require.False(t, d.Composed)
	require.Contains(t, d.Text, "备机入口")
	require.Contains(t, d.Text, "接口、时段和过滤条件")
	require.NotContains(t, d.Text, "上传")
	require.NotContains(t, d.Text, "容器")
	require.Empty(t, d.AtUserIDs)
}

func TestImageAfterDeliveredGuidanceRetainsQuestionWithoutAssumingDevice(t *testing.T) {
	c := setup(t)
	c.Products, c.ComposeGuidance = pair(t), true
	c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	c.Knowledge = fixture(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Image = func(_ context.Context, code string) ([]byte, error) { return pngData(t, code[0]), nil }
	const original = "NSAG 7.0.29.2 登录失败，诊断日志在哪？"
	var got codex.Input
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if len(in.Images) > 0 {
			got = in
			return ask("affected_object", "截图是哪台设备的？"), nil
		}
		r := guide(lookup(t, in).ID)
		r.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**"
		return r, nil
	})
	s := open(t, c)
	for _, tc := range []struct {
		user, text, quote string
		keep              bool
	}{
		{"one", "按刚才要求补充截图", "", true},
		{"quote", "", "out-qquote", true},
		{"unknown", "", "unknown", false},
		{"other", "另一个问题，截图如下", "", false},
		{"unrelated", "截图", "", false},
	} {
		receive(t, s, message("q"+tc.user, tc.user, original, 900))
		process(t, s)
		require.True(t, deliver(t, s, "sent").Composed)
		m := message("a"+tc.user, tc.user, tc.text, 1100)
		m.Images = []ingress.Image{{Number: 1, Code: "photo"}}
		m.Quoted, m.ReplyToBot, m.QuotedID = tc.quote != "", true, tc.quote
		got = codex.Input{}
		receive(t, s, m)
		process(t, s)
		deliver(t, s, "sent")
		require.Len(t, got.Images, 1)
		require.Empty(t, got.ThreadID)
		require.NotContains(t, got.Prompt, `"observed_version"`)
		if tc.keep {
			require.Contains(t, got.Prompt, original)
			require.Contains(t, got.Prompt, "系统诊断页")
		} else {
			require.NotContains(t, got.Prompt, `"previous_case"`)
		}
	}
}
