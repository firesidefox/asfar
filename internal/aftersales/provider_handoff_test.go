package aftersales_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestPublishedNSAGExplicitHandoffDuringProviderFailure(t *testing.T) {
	pilot := publishedPilot(t)
	for _, tc := range []struct {
		name            string
		err             error
		receipt, status string
	}{
		{"limit", codex.ErrProviderUsageLimit, "sent", "钉钉已受理，尚未登记解决"},
		{"down", codex.ErrProviderUnavailable, "sent", "钉钉已受理，尚未登记解决"},
		{"uncertain", codex.ErrProviderUnavailable, "unknown", "渠道回执未知"},
		{"retyped", codex.ErrProviderUnavailable, "sent", "钉钉已受理，尚未登记解决"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := "SYN-20261219-HANDOFF-001"
			if tc.name == "retyped" {
				id = "SYN-20261220-HANDOFF-PUNCTUATION-001"
			}
			turns := fixtureQuestions(t, id)
			require.Len(t, turns, 3)
			c := pilot(t)
			calls := 0
			var trace []string
			c.Observe = func(d a.Diagnostic) {
				if d.Stage == "direct_handoff" {
					require.Equal(t, "host", d.Origin)
				}
				trace = append(trace, d.Stage+"/"+d.Outcome)
			}
			c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Contains(t, in.Prompt, "先调用 escalate")
				require.Contains(t, in.Prompt, `"handoff_brief":true`)
				require.NotContains(t, in.Prompt, `"product_guide"`)
				require.NotContains(t, in.Prompt, `"product_skills"`)
				return codex.Result{}, tc.err
			})
			s := open(t, c)
			var event string
			for i, msg := range turns {
				receive(t, s, message(strconv.Itoa(i), "me", msg, c.Clock().UnixMilli()+int64(i)))
				process(t, s)
				if i == 0 {
					d := deliver(t, s, tc.receipt)
					require.Equal(t, []string{"a"}, d.AtUserIDs)
					require.Equal(t, "nsag", d.ProductID)
					report, command, ok := strings.Cut(msg, "。")
					require.True(t, ok)
					require.Contains(t, d.Text, report)
					require.NotContains(t, d.Text, command)
					require.Contains(t, d.Text, "请协助")
					var events []string
					require.NoError(t, c.DB.Table("support_matters").Where("status=? AND decision_cipher<>''", tc.receipt).Pluck("event_id", &events).Error)
					require.Len(t, events, 1)
					event = events[0]
					require.Contains(t, d.Text, event)
				} else {
					d := deliver(t, s, "sent")
					require.Empty(t, d.AtUserIDs)
					require.Contains(t, d.Text, event)
					require.Contains(t, d.Text, tc.status)
				}
				none(t, s)
			}
			require.Equal(t, 1, calls)
			require.Contains(t, trace, "runtime/failed")
			outcome := "provider_unavailable"
			if tc.err == codex.ErrProviderUsageLimit {
				outcome = "provider_usage_limit"
			}
			require.Contains(t, trace, "direct_handoff/"+outcome)
			require.Contains(t, trace, "execute/escalation")
			var n int64
			require.NoError(t, c.DB.Table("support_delivery_tasks").Where("kind='escalation' AND attempt_no=1").Count(&n).Error)
			require.EqualValues(t, 1, n)
		})
	}
}

func TestExplicitHandoffDecisionUsesOnlyTheCurrentRegistration(t *testing.T) {
	for _, mode := range []string{"confirm", "wrong-ref", "unconfirmed", "conditional"} {
		t.Run(mode, func(t *testing.T) {
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": {"a"}})
			p.c.ComposeGuidance = true
			var event string
			p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				if mode == "conditional" {
					require.NotContains(t, in.Prompt, `"handoff_brief":true`)
					return ask("purpose", "是否仍然登录失败？"), nil
				}
				raw := toolResult(t, in, "escalate", map[string]any{
					"product_id": "nsag", "reason": "提问人要求介入", "summary": "模型误判网关拒绝",
					"pending": []string{"请协助定位登录回跳原因"},
				})
				var response struct {
					duty.Registration
					Confirmation struct {
						Answers     []codex.AnswerItem `json:"answer_items"`
						Escalations []duty.Decision    `json:"escalations"`
					} `json:"confirmation"`
				}
				require.NoError(t, json.Unmarshal([]byte(raw), &response))
				require.Equal(t, "registered", response.Mode)
				require.Equal(t, []codex.AnswerItem{}, response.Confirmation.Answers)
				require.Len(t, response.Confirmation.Escalations, 1)
				d := response.Confirmation.Escalations[0]
				event = response.EventID
				require.Equal(t, response.ProductID, d.ProductID)
				require.Equal(t, event, d.EventID)
				require.Equal(t, []string{response.MatterRef}, d.ConfirmRefs)
				require.NotContains(t, raw, "模型误判")
				switch mode {
				case "wrong-ref":
					d.ConfirmRefs[0] = "other-matter"
				case "unconfirmed":
					return codex.Result{}, codex.ErrProviderUsageLimit
				}
				return final(t, d), nil
			})
			s := open(t, p.c)
			text := fixtureQuestions(t, "SYN-20261219-HANDOFF-001")[0]
			if mode == "conditional" {
				text = "NSAG 7.0.29.2 管理台登录失败。如果重试仍不行，请转研发。"
			}
			receive(t, s, message("q", "me", text, p.now.UnixMilli()))
			_, err := s.Process(t.Context())
			if mode == "confirm" {
				require.NoError(t, err)
				d := deliver(t, s, "sent")
				require.Equal(t, []string{"a"}, d.AtUserIDs)
				require.Contains(t, d.Text, event)
				require.Contains(t, d.Text, "换浏览器复测也一样")
				require.Contains(t, d.Text, "定位登录回跳原因")
			} else {
				if mode != "conditional" {
					require.Error(t, err)
				}
				require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			}
			none(t, s)
		})
	}
}

func TestExplicitHandoffMissingPendingRequests(t *testing.T) {
	for _, tc := range []struct{ name, report, want string }{
		{"return", "管理台登录后又回到登录页，换浏览器复测也一样", "登录请求与回跳请求"},
		{"timeout", "认证超时，换网络重试后还是失败", "认证超时"},
		{"login", "管理台无法登录，换电脑复测也一样", "登录失败"},
		{"connect", "客户端连接失败", "客户端连接失败"},
		{"page", "登录页打不开", "登录页打不开"},
	} {
		for _, mode := range []string{"registered", "limit", "cause", "generic"} {
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				p := newPilot(t)
				p.roster(t, map[string][]string{"nsag": {"a"}})
				p.c.ComposeGuidance = true
				calls := 0
				p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
					calls++
					require.Contains(t, in.Prompt, `"handoff_brief":true`)
					if mode == "limit" {
						return codex.Result{}, codex.ErrProviderUsageLimit
					}
					req := map[string]any{
						"product_id": "nsag", "summary": "模型误判已定位根因", "reason": "提问人要求研发介入",
					}
					if mode == "cause" {
						req["pending"] = []string{"核实因网关固件缺陷导致登录失败的原因"}
					}
					raw := toolResult(t, in, "escalate", req)
					require.NotContains(t, raw, "固件缺陷")
					var result struct {
						Confirmation struct {
							Decisions []duty.Decision `json:"escalations"`
						} `json:"confirmation"`
					}
					require.NoError(t, json.Unmarshal([]byte(raw), &result))
					require.Len(t, result.Confirmation.Decisions, 1)
					if mode == "generic" {
						d := result.Confirmation.Decisions[0]
						for ref, detail := range d.Details {
							detail.Pending = []string{"请核实原因"}
							d.Details[ref] = detail
						}
					}
					return final(t, result.Confirmation.Decisions...), nil
				})
				s := open(t, p.c)
				question := "NSAG 7.0.29.2 " + tc.report + "。请转研发。"
				var event string
				for i, text := range []string{question, "转研进度？", question} {
					receive(t, s, message(strconv.Itoa(i), "me", text, p.now.UnixMilli()+int64(i)))
					process(t, s)
					d := deliver(t, s, "sent")
					if i == 0 {
						require.Equal(t, []string{"a"}, d.AtUserIDs)
						observed, pending, found := strings.Cut(d.Text, "请协助　")
						require.True(t, found)
						require.Contains(t, observed, tc.report)
						require.Contains(t, pending, tc.want)
						require.Contains(t, pending, "复测")
						require.NotContains(t, pending, "固件缺陷")
						if tc.name == "page" {
							require.NotContains(t, pending, "认证请求")
						}
						require.NotContains(t, d.Text, "模型误判")
						require.NotContains(t, d.Text, "已查")
						require.NoError(t, p.c.DB.Table("support_matters").Select("event_id").Row().Scan(&event))
						require.NotEmpty(t, event)
					} else {
						require.Empty(t, d.AtUserIDs)
						require.Contains(t, d.Text, "尚未登记解决")
					}
					require.Contains(t, d.Text, event)
					none(t, s)
				}
				require.Equal(t, 1, calls)
			})
		}
	}
}

func TestProviderFailureRequiresFreshExplicitReport(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}, "aisg": {"b"}})
	p.c.ComposeGuidance = true
	const valid = "NSAG 7.0.29.2 管理台登录失败。请研发介入。"
	var mode string
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var result codex.Result
		switch mode {
		case "tool":
			toolResult(t, in, "get_product", map[string]any{"product_id": "nsag"})
		case "thread":
			result.ThreadID = "unfinished"
		case "partial":
			result = ask("fault_time", "不应发送")
			result.ThreadID = ""
		case "tokens":
			result.Usage.OutputTokens = 1
		}
		return result, codex.ErrProviderUnavailable
	})
	s := open(t, p.c)
	for _, tc := range []struct{ name, text string }{
		{"tool", valid}, {"thread", valid}, {"partial", valid}, {"tokens", valid},
		{"symptom", "NSAG 7.0.29.2。请转研发。"},
		{"unspecific", "NSAG 7.0.29.2 异常。请转研发。"},
		{"version", "NSAG 7.0 管理台登录失败。请转研发。"},
		{"notify", "NSAG 7.0.29.2 客户端连接超时。请转研发了吗？"},
		{"mixed-products", "NSAG 7.0.29.2 和 AISG 登录失败。请转研发。"},
		{"target", "NSAG 目标 7.0.29.2 管理台登录失败。请转研发。"},
		{"devices", "NSAG 7.0.29.2 主机正常、备机管理台登录失败。请转研发。"},
		{"condition", "如果 NSAG 7.0.29.2 登录失败。换浏览器复测也一样。请转研发。"},
		{"refusal", "NSAG 7.0.29.2 登录失败，先别联系任何人。请转研发。"},
		{"exercise", "NSAG 7.0.29.2 登录失败，只是演练，不要实际发消息。请转研发。"},
		{"sample", `NSAG 7.0.29.2 登录失败。配置示例：{"备注":"请转研发。"}`},
		{"sampleOnly", `配置示例：{"备注":"NSAG 7.0.29.2 登录失败。请转研发。"}`},
		{"reported", "请转达客户原话：NSAG 7.0.29.2 登录失败。请转研发。"},
		{"quote", valid},
		{"mixed", "NSAG 7.0.29.2 与其他网关均无法连接。请转研发。"},
		{"other", "AISG 7.0.29.2 管理台登录失败。请转研。"},
		{"secret", "NSAG 7.0.29.2 登录失败，现场 IP 10.1.2.3。请转研发。"},
		{"resolution", "NSAG 7.0.29.2 登录失败，问题已恢复。请转研发。"},
		{"login-claim", "NSAG 7.0.29.2 不支持该方式，无法登录。请转研发。"},
		{"login-rule", "NSAG 7.0.29.2 升级后将无法登录。请转研发。"},
		{"login-question", "NSAG 7.0.29.2 无法登录吗？请转研发。"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode = tc.name
			m := message(mode, mode, tc.text, p.now.UnixMilli())
			if mode == "quote" {
				m.Quoted, m.QuotedID = true, "reference"
			}
			receive(t, s, m)
			worked, err := s.Process(t.Context())
			require.True(t, worked)
			if err != nil {
				require.ErrorIs(t, err, codex.ErrProviderUnavailable)
			}
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.Empty(t, d.ProductID)
			require.NotContains(t, d.Text, "不应发送")
			none(t, s)
		})
	}
	var n int64
	require.NoError(t, p.c.DB.Table("support_matters").Count(&n).Error)
	require.Zero(t, n)
}

func TestHandoffWithConfigExamples(t *testing.T) {
	turns := fixtureQuestions(t, "SYN-20261220-HANDOFF-EXAMPLE-001")
	require.Len(t, turns, 4)
	turns = append(turns,
		"配置样例：<example>请再次转研发。</example>\nNSAG 刚才这个问题，请转研发。",
		turns[3]+`配置示例：{"说明":"请重新申请转研。"}`)
	for _, status := range []string{"sent", "unknown"} {
		t.Run(status, func(t *testing.T) {
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": {"a"}})
			p.c.ComposeGuidance = true
			calls := 0
			p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				require.Contains(t, in.Prompt, "先调用 escalate")
				return codex.Result{}, codex.ErrProviderUsageLimit
			})
			s := open(t, p.c)
			var event string
			for i, text := range turns {
				receive(t, s, message(strconv.Itoa(i), "me", text, p.now.UnixMilli()+int64(i)))
				process(t, s)
				if i == 0 {
					d := deliver(t, s, status)
					require.Equal(t, []string{"a"}, d.AtUserIDs)
					require.Contains(t, d.Text, "登录失败")
					require.NotContains(t, d.Text, "AISG")
					require.NoError(t, p.c.DB.Table("support_matters").Select("event_id").Row().Scan(&event))
					require.NotEmpty(t, event)
					require.Contains(t, d.Text, event)
				} else {
					d := deliver(t, s, "sent")
					require.Empty(t, d.AtUserIDs)
					require.Contains(t, d.Text, event)
					if status == "unknown" {
						require.Contains(t, d.Text, "渠道回执未知")
					} else {
						require.Contains(t, d.Text, "钉钉已受理，尚未登记解决")
					}
				}
				none(t, s)
			}
			require.Equal(t, 1, calls)
		})
	}
}

func TestHandoffRestatementWithEquivalentPunctuation(t *testing.T) {
	for _, status := range []string{"sent", "unknown"} {
		t.Run(status, func(t *testing.T) {
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": {"a"}})
			p.c.ComposeGuidance = true
			var event string
			calls := 0
			p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				calls++
				r := register(t, in, "nsag", "")
				if event == "" {
					event = r.EventID
				}
				return final(t, decision(r)), nil
			})
			s := open(t, p.c)
			first := fixtureQuestions(t, "SYN-20261219-HANDOFF-001")[0]
			for i, text := range []string{first, strings.Replace(first, "，", ",", 1), strings.Replace(first, "NSAG", "nsag", 1), strings.Replace(first, "，", ", ", 1)} {
				receive(t, s, message(strconv.Itoa(i), "me", text, p.now.UnixMilli()+int64(i)))
				process(t, s)
				if i == 0 {
					require.Equal(t, []string{"a"}, deliver(t, s, status).AtUserIDs)
				} else {
					d := deliver(t, s, "sent")
					require.Empty(t, d.AtUserIDs)
					require.Contains(t, d.Text, event)
				}
				none(t, s)
			}
			require.Equal(t, 1, calls)
		})
	}
}

func TestProviderHandoffKeepsPriorTaskAcrossTopicChanges(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ComposeGuidance = true
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		if strings.Contains(in.Prompt, "先调用 escalate") {
			return codex.Result{}, codex.ErrProviderUsageLimit
		}
		return ask("fault_time", "发生在什么时候？"), nil
	})
	s := open(t, p.c)
	const request = "NSAG 7.0.29.2 客户端连接超时，重试仍然失败。请研发介入。"
	for i, text := range []string{request, "换个问题，NSAG 业务访问偶发中断。", request, request} {
		user := "one"
		if i == 3 {
			user = "two"
		}
		receive(t, s, message(strconv.Itoa(i), user, text, p.now.UnixMilli()+int64(i)))
		worked, err := s.Process(t.Context())
		require.True(t, worked)
		if i == 2 {
			require.ErrorIs(t, err, codex.ErrProviderUsageLimit)
			d := deliver(t, s, "sent")
			require.Empty(t, d.AtUserIDs)
			require.Contains(t, d.Text, "本轮未登记")
		} else {
			require.NoError(t, err)
			if i == 1 {
				require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			} else {
				d := deliver(t, s, "unknown")
				require.Equal(t, []string{"a"}, d.AtUserIDs)
				require.Contains(t, d.Text, "客户端连接超时")
			}
		}
		none(t, s)
	}
}

func TestProviderHandoffCancelledBetweenRegistrationAndCommit(t *testing.T) {
	for _, command := range []string{"/stop", "/clear"} {
		t.Run(command[1:], func(t *testing.T) {
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": {"a"}})
			p.c.ComposeGuidance = true
			p.c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
				return codex.Result{}, codex.ErrProviderUsageLimit
			})
			var s *a.Service
			p.c.Observe = func(d a.Diagnostic) {
				if d.Stage == "direct_handoff" {
					// Registration is durable here, but no final decision is committed.
					none(t, s)
					receive(t, s, message("stop", "me", command, p.now.UnixMilli()+1))
				}
			}
			s = open(t, p.c)
			receive(t, s, message("q", "me", "NSAG 7.0.29.2 客户端无法连接。请转研发。", p.now.UnixMilli()))
			_, err := s.Process(t.Context())
			require.True(t, errors.Is(err, a.ErrStale) || errors.Is(err, context.Canceled), "unexpected result: %v", err)
			var count int64
			require.NoError(t, p.c.DB.Table("support_delivery_tasks").
				Where("kind='escalation' AND status='cancelled' AND attempt_no=0").Count(&count).Error)
			require.EqualValues(t, 1, count)
			require.Empty(t, deliver(t, s, "sent").AtUserIDs)
			none(t, s)
		})
	}
}
