package aftersales_test

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestHandoffAfterDeliveredGuidanceReusesOneCase(t *testing.T) {
	checkHandoff(t)
}

func TestDirectHandoffFailureIsNotANotification(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ProductDB = nil
	p.c.Products = pair(t)
	p.c.ComposeGuidance = true
	var prompt string
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		prompt = in.Prompt
		return codex.Result{}, codex.ErrResult
	})
	s := open(t, p.c)
	for i, tc := range []struct {
		text   string
		direct bool
	}{
		{"NSAG 管理台打不开。请转研发。", true},
		{`配置示例：{"备注":"先别转研发。"}
NSAG 管理台打不开。请转研发。`, true},
		{`NSAG 管理台打不开。配置示例：{"备注":"请转研发。"}`, false},
		{`NSAG 管理台打不开。配置示例：{"备注":"请转研发。"}
不要转研发。`, false},
		{"NSAG 管理台打不开，请转研发。", true},
		{"NSAG 管理台打不开\n请转研发。", true},
		{"NSAG 管理台打不开，请研发介入。", true},
		{"NSAG 管理台打不开。请转给研发看看。", true},
		{"NSAG 管理台打不开，帮忙转研。", true},
		{"NSAG 管理台打不开。如果还没恢复，请转研发。", false},
		{"NSAG 管理台打不开，若再次出现\n请转研发。", false},
		{"NSAG 管理台打不开，如果还没恢复，请研发介入。", false},
		{"NSAG 管理台打不开，不用请研发介入。", false},
		{"NSAG 管理台打不开，如何转研？", false},
		{"NSAG 管理台打不开，请转给研发看看了吗？", false},
		{"NSAG 刚才这个问题，帮忙转研。", false},
		{"NSAG 管理台打不开，不要通知研发，请转研发。", false},
		{"NSAG 刚才这个问题，请转研发。", false},
		{"NSAG 管理台打不开。不用转研发。", false},
		{"NSAG 管理台打不开。请转研发了吗？", false},
		{"NSAG 和 CA 都打不开。请转研发。", false},
		{"NSAG 管理台打不开；日志对照样例来自 CA。请转研发。", true},
		{"NSAG 管理台打不开；日志对照样例来自 CA。CA 也打不开。请转研发。", false},
	} {
		id := strconv.Itoa(i)
		prompt = ""
		receive(t, s, message(id, id, tc.text, int64(100+i)))
		worked, err := s.Process(t.Context())
		require.True(t, worked)
		require.ErrorIs(t, err, codex.ErrResult)
		d := deliver(t, s, "sent")
		require.NotEmpty(t, prompt)
		require.Empty(t, d.AtUserIDs)
		require.Empty(t, d.ProductID)
		if tc.direct {
			require.Contains(t, d.Text, "未完成转研")
			require.Contains(t, prompt, "先调用 escalate")
		} else {
			require.NotContains(t, prompt, "先调用 escalate", tc.text)
		}
		none(t, s)
	}
}

func TestHandoffKeepsOnlyLatestReportedResult(t *testing.T) {
	checkHandoff(t, "按刚才的步骤操作后还是报错。", "刚才第 2 步做了，还是 502")
}

func checkHandoff(t *testing.T, updates ...string) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ProductDB = nil
	p.c.Products = pair(t)
	p.c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	p.c.Knowledge = fixture(t)
	p.c.ComposeGuidance = true
	const question = "NSAG 7.0.29.2 登录失败，怎么导出诊断日志"
	const follow = "刚才这个问题还没解决，请转研发。"
	calls := 0
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if calls <= 1+len(updates) {
			answer := guide(lookup(t, in).ID)
			answer.AnswerItems[0].Text = "**请在系统诊断页导出诊断日志。**"
			return answer, nil
		}
		require.Equal(t, 2+len(updates), calls, "repeated handoff must only show the existing status")
		var input struct {
			Site     catalog.Observations `json:"observations"`
			Previous *struct {
				Original string
				Answers  []string
			} `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &input))
		require.NotNil(t, input.Previous)
		require.Equal(t, question, input.Previous.Original)
		require.Equal(t, updates, input.Previous.Answers)
		require.Len(t, input.Site, 1)
		require.Equal(t, "7.0.29.2", input.Site[0].Version)
		require.Empty(t, in.ThreadID)
		r := register(t, in, "nsag", "")
		require.Equal(t, "nsag-1", r.ObjectRef)
		dec := decision(r)
		detail := dec.Details[r.MatterRef]
		detail.Summary = "按指引导出日志后仍无法登录"
		detail.Checked = []string{"已导出日志"}
		detail.Pending = append(detail.Pending, "已导出日志但仍未恢复，请分析原因")
		dec.Details[r.MatterRef] = detail
		return final(t, dec), nil
	})
	s := open(t, p.c)
	send := func(id, text string) {
		p.now = p.now.Add(10 * time.Millisecond)
		receive(t, s, message(id, "member", text, p.now.UnixMilli()))
		process(t, s)
	}
	send("question", question)
	require.Contains(t, deliver(t, s, "sent").Text, "诊断日志")
	for i, update := range updates {
		send("update"+strconv.Itoa(i), update)
		require.Contains(t, deliver(t, s, "sent").Text, "诊断日志")
	}
	send("handoff", follow)
	sent := deliver(t, s, "sent")
	require.Equal(t, []string{"a"}, sent.AtUserIDs)
	require.Contains(t, sent.Text, "NSAG 7.0.29.2 登录失败")
	if n := len(updates); n > 0 {
		require.Contains(t, sent.Text, "提问人补充「"+updates[n-1]+"」")
		for _, old := range updates[:n-1] {
			require.NotContains(t, sent.Text, old)
		}
	} else {
		require.NotContains(t, sent.Text, "提问人补充")
	}
	require.NotContains(t, sent.Text, "系统诊断页")
	require.Contains(t, sent.Text, "尚未解决")
	require.Contains(t, sent.Text, "请检查策略")
	require.NotContains(t, sent.Text, "导出日志后")
	require.NotContains(t, sent.Text, "已导出日志")
	require.NotContains(t, sent.Text, "已查")
	send("duplicate", follow)
	status := deliver(t, s, "sent")
	require.Contains(t, status.Text, "钉钉已受理")
	require.Empty(t, status.AtUserIDs)
	send("with-product", "NSAG "+follow)
	same := deliver(t, s, "sent")
	require.Equal(t, status.Text, same.Text)
	require.Empty(t, same.AtUserIDs)
	send("query", "NSAG 转研进度")
	require.Equal(t, status.Text, deliver(t, s, "sent").Text)
	require.Equal(t, 2+len(updates), calls)
	none(t, s)
}

func TestBlockedHandoffReportsNoNotificationAndReopensOriginalEvent(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ComposeGuidance = true
	var event string
	var failure string
	p.c.Observe = func(d a.Diagnostic) {
		if d.Stage == "handoff_check" {
			failure = d.Outcome
		}
	}
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		reg := register(t, in, "nsag", "")
		d := decision(reg)
		if event == "" {
			event = reg.EventID
			detail := d.Details[reg.MatterRef]
			detail.VerificationRefs = nil
			d.Details[reg.MatterRef] = detail
		} else {
			require.Equal(t, event, reg.EventID)
		}
		return final(t, d), nil
	})
	s := open(t, p.c)
	m := message("t1", "me", "NSAG 7.0.29.2 管理台登录后又回到登录页，换浏览器复测也一样。请转研发。", p.now.UnixMilli())
	receive(t, s, m)
	worked, err := s.Process(t.Context())
	require.True(t, worked)
	require.Error(t, err)
	require.Equal(t, "invalid_decision", deliveries(t, p)["reason"])
	require.Equal(t, "verification_refs", failure)

	notice := deliver(t, s, "sent")
	require.Empty(t, notice.AtUserIDs)
	require.Contains(t, notice.Text, "已登记")
	require.Contains(t, notice.Text, "未通知研发")
	require.Contains(t, notice.Text, event)
	require.NotContains(t, notice.Text, "已通知研发")
	none(t, s)

	p.call(t, "POST", "/deliveries/"+event+"/action", map[string]any{"channel_id": "channel", "attempt_no": 0, "decision_revision": 1, "action": "reopen", "reason": "已核对未发送"}, 200)
	process(t, s)
	notification := deliver(t, s, "sent")
	require.Equal(t, []string{"a"}, notification.AtUserIDs)
	require.Contains(t, notification.Text, event)
	none(t, s)
}

func TestHandoffRequestForAvailableStepsIsNotACapabilityClaim(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	const question = "NSAG 7.0.29.2 管理台登录后又回到登录页，换浏览器复测也一样。请转研发。"
	checkHandoffAvailableSteps(t, p.c, []string{question, "转研进度？", question})
}

func TestHandoffStatusAndRestatement(t *testing.T) {
	const report = "NSAG 7.0.29.2 管理台登录后又回到登录页，换浏览器复测也一样。"
	for receipt, want := range map[string]string{"unknown": "渠道回执未知", "sent": "钉钉已受理", "failed": "发送失败"} {
		t.Run(receipt, func(t *testing.T) {
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": {"a"}})
			p.c.ComposeGuidance = true
			var events []string
			p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				reg := register(t, in, "nsag", "")
				events = append(events, reg.EventID)
				return final(t, decision(reg)), nil
			})
			s := open(t, p.c)
			send := func(text, status string) a.Delivery {
				t.Helper()
				p.now = p.now.Add(time.Millisecond)
				receive(t, s, message(strconv.FormatInt(p.now.UnixMilli(), 10), "me", text, p.now.UnixMilli()))
				process(t, s)
				return deliver(t, s, status)
			}
			first := send(report+"请转研发。", receipt)
			require.Equal(t, []string{"a"}, first.AtUserIDs)
			if receipt == "failed" {
				require.Empty(t, deliver(t, s, "sent").AtUserIDs) // separate failure notice
			}
			if receipt == "unknown" {
				d := send(report+"请再次转给研发。", "sent")
				require.Empty(t, d.AtUserIDs)
				require.Contains(t, d.Text, events[0])
				require.Contains(t, d.Text, want)
				none(t, s)
			}
			for _, text := range []string{
				"转研进度？", report + "请转研发", report + "麻烦帮忙转给研发。",
				report + "请研发介入。", report + "请转给研发看看。", report + "帮忙转研。",
				"NSAG 刚才这个问题，请转研发。",
				"NSAG 转研进度如何？", "转研发的进度？", "NSAG 转研进度怎么样了？", "请问转研有进展吗？",
				"刚才那个问题转研发了吗？", "NSAG 暂时不用转研发了。", report + "请问转研发了吗？", report + "请转研发。",
				"已经转研发处理了吗？", "NSAG 转给研发跟进了没？", report + "请问转研发处理了吗？",
				report + "请通知研发。", "NSAG 是否已通知研发？", report + "请问是否已通知研发？",
				"刚才这个问题暂不转研。", "请不要再次通知研发。",
				"NSAG 请通知研发。", "NSAG，麻烦帮忙转给研发。", "请转研发", "请研发介入。",
				report + "请再次转给研发了吗？",
			} {
				d := send(text, "sent")
				require.Empty(t, d.AtUserIDs, text)
				require.Contains(t, d.Text, events[0], text)
				require.Contains(t, d.Text, "NSAG · "+want, text)
				require.NotContains(t, d.Text, "nsag-1", text)
				none(t, s)
			}
			require.Len(t, events, 1)
			// A changed observation is not a restatement of the same report.
			d := send("NSAG 7.0.29.2 另一台管理台证书登录失败。请转研发。", "sent")
			require.Len(t, events, 2)
			require.NotEqual(t, events[0], events[1])
			require.Contains(t, d.Text, events[1])
		})
	}
}

func TestHandoffReadOnlyIntent(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ComposeGuidance = true
	var calls int
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		// Even a model that attempts to register must leave the roster alone.
		calls++
		raw := toolResult(t, in, "escalate", map[string]any{
			"product_id": "nsag", "reason": "未解决", "summary": "登录异常", "pending": []string{"请核实原因"},
		})
		require.Equal(t, "error", raw)
		return ask("time", "请提供报错时间。"), nil
	})
	s := open(t, p.c)
	for i, text := range []string{
		"NSAG 管理台打不开。不用转研发。",
		"NSAG 管理台打不开，先别通知研发，我自己怎么查？",
		"NSAG 管理台打不开。请问转研发了吗？",
		"NSAG 管理台打不开。请转研发了吗？",
		"NSAG 管理台打不开，请先帮忙排查，不需要联系研发。",
		"NSAG 登录失败，暂时不用转研发处理。",
		"NSAG 登录失败，先不要转给研发跟进。",
		"NSAG 登录失败，不用请研发介入。",
		"NSAG 登录失败，已经转研发处理了吗？",
		"NSAG 管理台打不开，先不要再次通知研发，我自己怎么查？",
		"NSAG 管理台打不开，暂不转研，我自己怎么查？",
		"NSAG 管理台打不开。请问是否已通知研发？",
		"NSAG 管理台打不开，先不转给研发处理。",
		"NSAG 管理台打不开，请不要重新申请转研。",
		`AISG 不用转研，NSAG 管理台也打不开。配置示例：{"备注":"示例，NSAG 请转研。"}`,
	} {
		id := strconv.Itoa(i)
		receive(t, s, message(id, id, text, p.now.UnixMilli()))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		require.NotContains(t, d.Text, "已登记")
		none(t, s)
	}
	require.Positive(t, calls, "technical questions must still reach the runtime")
}

func TestShortHandoffWithoutAnIncidentCannotRegister(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ComposeGuidance = true
	p.c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Error("a product and a transfer verb do not identify an incident")
		return codex.Result{}, codex.ErrResult
	})
	s := open(t, p.c)
	for i, text := range []string{"NSAG 请转研发。", "NSAG，请研发介入。", "NSAG，帮忙转研。"} {
		receive(t, s, message(strconv.Itoa(i), "other-sender", text, int64(100+i)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
		require.Contains(t, d.Text, "现象")
		require.NotContains(t, d.Text, "哪个产品")
		none(t, s)
	}
}

func TestHandoffMultipleProductsKeepTheirOwnStatus(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}, "aisg": {"b"}})
	p.c.ComposeGuidance = true
	const both = "NSAG 和 AISG 管理台都打不开，请分别转研。"
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if strings.Contains(in.Prompt, both) {
			return final(t, decision(register(t, in, "nsag", "")), decision(register(t, in, "aisg", ""))), nil
		}
		require.Equal(t, "error", toolResult(t, in, "escalate", map[string]any{
			"product_id": "nsag", "reason": "未解决", "summary": "登录异常", "pending": []string{"请核实原因"},
		}))
		return final(t, decision(register(t, in, "aisg", ""))), nil
	})
	s := open(t, p.c)
	receive(t, s, message("both", "me", both, 100))
	process(t, s)
	deliver(t, s, "sent")
	deliver(t, s, "sent")
	receive(t, s, message("same", "me", both, 101))
	process(t, s)
	d := deliver(t, s, "sent")
	require.Empty(t, d.AtUserIDs)
	require.Contains(t, d.Text, "NSAG")
	require.Contains(t, d.Text, "AISG")
	receive(t, s, message("one", "me", "AISG 刚才这个问题请转研发。", 102))
	process(t, s)
	d = deliver(t, s, "sent")
	require.Empty(t, d.AtUserIDs)
	require.Contains(t, d.Text, "AISG")
	require.NotContains(t, d.Text, "NSAG")
	receive(t, s, message("short", "me", "NSAG 请通知研发。", 103))
	process(t, s)
	d = deliver(t, s, "sent")
	require.Empty(t, d.AtUserIDs)
	require.Contains(t, d.Text, "NSAG")
	require.NotContains(t, d.Text, "AISG")
	receive(t, s, message("mixed", "someone", "NSAG 不用转研，AISG 请转研发。", 103))
	process(t, s)
	require.Equal(t, []string{"b"}, deliver(t, s, "sent").AtUserIDs)
	receive(t, s, message("example", "another", `NSAG 不用转研，AISG 请转研发。配置样例：{"说明":"示例，AISG 不用转研。"}`, 104))
	process(t, s)
	require.Equal(t, []string{"b"}, deliver(t, s, "sent").AtUserIDs)
	none(t, s)
}

func checkHandoffAvailableSteps(t *testing.T, c a.Config, turns []string) {
	t.Helper()
	require.Len(t, turns, 3)
	c.ComposeGuidance = true
	var event string
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, event)
		reg := register(t, in, "nsag", "")
		event = reg.EventID
		d := decision(reg)
		detail := d.Details[reg.MatterRef]
		detail.Pending = []string{"核对是否已有修复版本", "请协助定位登录回跳原因", "给出可用的临时规避或恢复步骤"}
		d.Details[reg.MatterRef] = detail
		return final(t, d), nil
	})
	s := open(t, c)
	for i, text := range turns {
		receive(t, s, message(strconv.Itoa(i), "me", text, c.Clock().UnixMilli()+int64(i)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.NotEmpty(t, event)
		require.Contains(t, d.Text, event)
		if i == 0 {
			require.Equal(t, []string{"a"}, d.AtUserIDs)
			require.Contains(t, d.Text, "换浏览器复测也一样")
			require.Contains(t, d.Text, "请协助　定位登录回跳原因；给出临时规避或恢复步骤")
			require.Equal(t, 1, strings.Count(d.Text, "请协助"))
			require.NotContains(t, d.Text, "已有修复")
		} else {
			require.Empty(t, d.AtUserIDs)
			require.Contains(t, d.Text, "钉钉已受理，尚未登记解决")
		}
		none(t, s)
	}
}

func TestBlockedHandoffNeverPassesAnAttachedClaimOrNotifiesOnRepeat(t *testing.T) {
	for _, receipt := range []string{"sent", "failed", "unknown"} {
		t.Run(receipt, func(t *testing.T) {
			checkBlockedHandoff(t, receipt)
		})
	}
}

func checkBlockedHandoff(t *testing.T, receipt string) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ComposeGuidance = true
	var event, previous string
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.Empty(t, event)
		reg := register(t, in, "nsag", "")
		if previous == "" {
			previous = reg.EventID
			return final(t, decision(reg)), nil
		}
		event = reg.EventID
		d := decision(reg)
		detail := d.Details[reg.MatterRef]
		detail.Pending = []string{"请协助给出可用的方案并承诺支持登录"}
		d.Details[reg.MatterRef] = detail
		return final(t, d), nil
	})
	s := open(t, p.c)
	receive(t, s, message("previous", "me", "NSAG 7.0.29.2 业务资源连接超时。请转研发。", p.now.UnixMilli()-1))
	process(t, s)
	require.NotEmpty(t, deliver(t, s, "sent").AtUserIDs)
	const question = "NSAG 7.0.29.2 管理台登录后又回到登录页。请转研发。"
	for i, text := range []string{question, "转研进度？", question, "NSAG 刚才这个问题，请转研发。", "NSAG 请转给研发。"} {
		receive(t, s, message(strconv.Itoa(i), "me", text, p.now.UnixMilli()+int64(i)))
		worked, err := s.Process(t.Context())
		require.True(t, worked)
		if i == 0 {
			require.ErrorIs(t, err, a.ErrUnverified)
		} else {
			require.NoError(t, err)
		}
		status := "sent"
		if i == 0 {
			status = receipt
		}
		d := deliver(t, s, status)
		require.Contains(t, d.Text, event)
		require.NotContains(t, d.Text, previous)
		require.Contains(t, d.Text, "管理员")
		require.NotContains(t, d.Text, "支持登录")
		if i > 0 {
			require.Contains(t, d.Text, "尚未通知研发")
			require.Contains(t, d.Text, "原编号")
			require.Contains(t, d.Text, "取消")
			require.Contains(t, d.Text, "/clear")
		}
		require.Empty(t, d.AtUserIDs)
		none(t, s)
	}
}

func TestExplicitHandoffWithoutRegistrationNeverEchoesModelEvent(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ComposeGuidance = true
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		return final(t, decision(duty.Registration{EventID: "forged-event", MatterRef: "fake", ProductID: "nsag"})), nil
	})
	s := open(t, p.c)
	receive(t, s, message("t1", "me", "NSAG 管理台登录失败。请转研发。", p.now.UnixMilli()))
	_, err := s.Process(t.Context())
	require.ErrorIs(t, err, a.ErrUnverified)
	d := deliver(t, s, "sent")
	require.Empty(t, d.AtUserIDs)
	require.Contains(t, d.Text, "未完成转研")
	require.NotContains(t, d.Text, "已登记")
	require.NotContains(t, d.Text, "forged-event")
	none(t, s)
}

func TestHandoffClarificationCannotInventReceipt(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ComposeGuidance = true
	var draft string
	p.c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		return ask("time", draft+"，请补充报错时间。"), nil
	})
	s := open(t, p.c)
	for i, claim := range []string{"已转给研发", "转研成功", "已为您通知研发", "已登记转研", "研发已收到通知"} {
		t.Run(claim, func(t *testing.T) {
			draft = claim
			id := strconv.Itoa(i)
			receive(t, s, message(id, id, "NSAG 管理台登录失败。请转研发。", p.now.UnixMilli()))
			_, err := s.Process(t.Context())
			require.ErrorIs(t, err, a.ErrUnverified)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.Contains(t, d.Text, "未完成转研")
			require.NotContains(t, d.Text, claim)
			none(t, s)
		})
	}
}

func TestHandoffProviderFailureDoesNotReportPriorIncident(t *testing.T) {
	const first = "NSAG 7.0.29.2 业务资源超时。请转研发。"
	for _, tc := range []struct {
		name, receipt, request string
		cause                  error
		registered             bool
	}{
		{"down", "sent", "。请转研发。", codex.ErrProviderUnavailable, false},
		{"limit", "sent", "。请转研发。", codex.ErrProviderUsageLimit, false},
		{"comma", "sent", "，请转研发。", codex.ErrProviderUsageLimit, false},
		{"newline", "sent", "\n请转研发。", codex.ErrProviderUnavailable, false},
		{"intervene", "sent", "，请研发介入。", codex.ErrProviderUsageLimit, false},
		{"review", "sent", "。请转给研发看看。", codex.ErrProviderUnavailable, false},
		{"help", "sent", "，帮忙转研。", codex.ErrProviderUsageLimit, false},
		{"lost", "unknown", "。请转研发。", codex.ErrProviderUnavailable, false},
		{"failed", "failed", "。请转研发。", codex.ErrProviderUnavailable, false},
		{"after-registration", "sent", "。请转研发。", codex.ErrProviderUnavailable, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			second := "NSAG 7.0.29.2 管理台登录后又回到登录页，换浏览器复测也一样" + tc.request
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": {"a"}})
			p.c.ComposeGuidance = true
			var original, blocked string
			p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if original == "" {
					reg := register(t, in, "nsag", "")
					original = reg.EventID
					return final(t, decision(reg)), nil
				}
				var input struct{ Message string }
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &input))
				require.Equal(t, second, input.Message)
				if tc.registered {
					blocked = register(t, in, "nsag", "").EventID
					require.NotEqual(t, original, blocked)
				}
				return codex.Result{}, tc.cause
			})
			s := open(t, p.c)
			receive(t, s, message("first", "me", first, 100))
			process(t, s)
			require.Contains(t, deliver(t, s, "sent").Text, original)
			receive(t, s, message("second", "me", second, 101))
			_, err := s.Process(t.Context())
			require.ErrorIs(t, err, tc.cause)
			failure := deliver(t, s, tc.receipt)
			require.Empty(t, failure.AtUserIDs)
			none(t, s)
			receive(t, s, message("status", "me", "NSAG 转研进度？", 102))
			process(t, s)
			status := deliver(t, s, "sent")
			require.Empty(t, status.AtUserIDs)
			require.NotContains(t, status.Text, original)
			require.NotContains(t, status.Text, "已受理")
			none(t, s)
			if tc.registered {
				require.Contains(t, failure.Text, "已登记，尚未通知研发")
				require.Contains(t, failure.Text, blocked)
				require.Contains(t, status.Text, blocked)
			} else {
				require.Contains(t, failure.Text, "模型服务")
				require.Equal(t, tc.cause == codex.ErrProviderUsageLimit, strings.Contains(failure.Text, "用量已达上限"))
				require.Contains(t, failure.Text, "未登记")
				require.Contains(t, failure.Text, "未通知研发")
				require.Contains(t, status.Text, "没有可查询的转研记录")
			}
		})
	}
}

func TestReopenedHandoffTimeoutBeforeRegistrationKeepsOriginalProgress(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ComposeGuidance = true
	var event string
	calls := 0
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		if calls == 1 {
			event = register(t, in, "nsag", "").EventID
		}
		return codex.Result{}, context.DeadlineExceeded
	})
	s := open(t, p.c)
	const question = "NSAG 7.0.29.2 管理台登录后又回到登录页。请转研发。"
	receive(t, s, message("t1", "me", question, p.now.UnixMilli()))
	_, err := s.Process(t.Context())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Contains(t, deliver(t, s, "sent").Text, event)
	p.call(t, "POST", "/deliveries/"+event+"/action", map[string]any{"channel_id": "channel", "attempt_no": 0, "decision_revision": 1, "action": "reopen", "reason": "重新核实原事项"}, 200)
	_, err = s.Process(t.Context())
	require.ErrorIs(t, err, context.DeadlineExceeded)
	none(t, s)
	require.Equal(t, true, deliveries(t, p)["can_reopen"])
	for i, text := range []string{"转研进度？", question} {
		receive(t, s, message(strconv.Itoa(i), "me", text, p.now.UnixMilli()+int64(i+1)))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, event)
		require.Contains(t, d.Text, "尚未通知研发")
		require.Empty(t, d.AtUserIDs)
	}
	require.Equal(t, 2, calls)
}
