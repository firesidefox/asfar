package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestRepeatKeepsDeliveredGuidanceForFeedback(t *testing.T) {
	p := newPilot(t)
	p.now = p.now.Add(-2 * time.Hour)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	p.c.ProductDB = nil
	p.c.Products, p.c.ComposeGuidance = pair(t), true
	p.c.Products[0].Resources = []catalog.Resource{{Kind: "document", Ref: "manual", Scope: catalog.Scope{All: true}}}
	p.c.Knowledge = fixture(t)
	p.c.ArchiveKey = make([]byte, 32)
	a.RegisterTickets(p.r.Group("/support"), p.c.DB, p.c.ArchiveKey)
	const question = "NSAG 7.0.29.2 登录失败，怎么导出诊断日志？"
	const steps = "**请在系统诊断页导出诊断日志。**"
	const feedback = "按刚才的步骤操作后还是报错。"
	const handoff = "刚才这个问题还没解决，请转研发。"
	const another = "另一个问题，备机不通怎么办？"
	for _, tc := range []struct {
		name, status, follow, intervening string
		minutesBeforeRepeat               int
		quote, keep                       bool
	}{
		{"feedback", "sent", feedback, "", 9, false, true},
		{"quote", "sent", feedback, "", 9, true, true},
		{"handoff", "sent", handoff, "", 9, false, true},
		{"expired", "sent", feedback, "", 11, false, false},
		{"failed", "failed", feedback, "", 1, false, false},
		{"unknown", "unknown", handoff, "", 1, false, false},
		{"new-topic", "sent", another, "", 1, false, false},
		{"other-failed", "sent", feedback, "failed", 1, false, false},
		{"other-unknown", "sent", handoff, "unknown", 1, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var follow codex.Input
			p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
				var input struct{ Message string }
				require.NoError(t, json.Unmarshal([]byte(in.Prompt), &input))
				require.NotEqual(t, "再发一次", input.Message)
				if input.Message == question {
					answer := guide(lookup(t, in).ID)
					answer.AnswerItems[0].Text = steps
					return answer, nil
				}
				follow = in
				if input.Message == handoff && tc.keep {
					return final(t, decision(register(t, in, "nsag", ""))), nil
				}
				return ask("fault_time", "何时发生？"), nil
			})
			s := open(t, p.c)
			send := func(id, text, status string) a.Delivery {
				t.Helper()
				m := message(tc.name+id, tc.name, text, p.now.UnixMilli())
				if id == "feedback" && tc.quote {
					m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "out-"+tc.name+"repeat"
				}
				receive(t, s, m)
				process(t, s)
				return deliver(t, s, status)
			}
			first := send("first", question, "sent")
			require.True(t, first.Composed)
			if tc.intervening != "" {
				p.now = p.now.Add(time.Millisecond)
				send("another", another, tc.intervening)
			}
			// At 9+2 minutes only the receipt of the repeat is recent.
			p.now = p.now.Add(time.Duration(tc.minutesBeforeRepeat) * time.Minute)
			repeat := send("repeat", "再发一次", tc.status)
			require.Contains(t, repeat.Text, first.Text)
			follow = codex.Input{}
			p.now = p.now.Add(2 * time.Minute)
			answer := send("feedback", tc.follow, "sent")
			var input struct {
				Previous *struct{ Original string } `json:"previous_case"`
				Last     string                     `json:"last_delivered_reply"`
				Site     catalog.Observations       `json:"observations"`
			}
			require.NoError(t, json.Unmarshal([]byte(follow.Prompt), &input))
			require.Empty(t, follow.ThreadID)
			if tc.keep {
				require.NotNil(t, input.Previous)
				require.Equal(t, question, input.Previous.Original)
				require.Contains(t, input.Last, "请在系统诊断页导出诊断日志")
				require.Len(t, input.Site, 1)
				require.Equal(t, "7.0.29.2", input.Site[0].Version)
				if tc.follow == handoff {
					require.Equal(t, []string{"a"}, answer.AtUserIDs)
					require.Contains(t, answer.Text, "NSAG 7.0.29.2 登录失败")
				}
			} else {
				require.Nil(t, input.Previous)
				require.Empty(t, input.Last)
				require.Empty(t, answer.AtUserIDs)
			}
			detail := p.call(t, "GET", "/tickets/"+first.TurnID+"?channel_id=channel", nil, 200)
			var ticket struct{ Turns []struct{ ID string } }
			require.NoError(t, json.Unmarshal(detail, &ticket))
			require.GreaterOrEqual(t, len(ticket.Turns), 2)
			require.Equal(t, repeat.TurnID, ticket.Turns[1].ID)
			if tc.keep {
				require.Len(t, ticket.Turns, 3)
				require.Equal(t, answer.TurnID, ticket.Turns[2].ID)
			} else {
				require.Len(t, ticket.Turns, 2)
			}
		})
	}
}
