package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestHandoffLateAcceptanceStopsFailureReply(t *testing.T) {
	for _, tc := range []struct {
		name, stage string
		mixed       bool
	}{
		{"queued_status", "queued", false},
		{"queued_body", "queued", true},
		{"failed_status", "failed", false},
		{"failed_body", "failed", true},
		{"approved_status", "approved", false},
		{"approved_body", "approved", true},
		{"notice_retry", "notice_retry", false},
		{"review_pending", "review_pending", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPilot(t)
			// Keep the notification and any erroneous renewal on the same shift.
			p.now = p.now.Add(-time.Hour)
			p.roster(t, map[string][]string{"nsag": {"a"}})
			s := p.one(t, tc.mixed)
			task := func(kind string) map[string]any {
				t.Helper()
				var rows []map[string]any
				require.NoError(t, json.Unmarshal(p.call(t, "GET", "/deliveries?channel_id=channel", nil, 200), &rows))
				for _, row := range rows {
					if row["kind"] == kind {
						return row
					}
				}
				t.Fatal("missing task", kind)
				return nil
			}
			act := func(row map[string]any, name string, status int) {
				t.Helper()
				req := action(name)
				req["attempt_no"] = row["attempt_no"]
				p.call(t, "POST", "/deliveries/"+row["id"].(string)+"/action", req, status)
			}
			// Another worker times out the notice before the sender returns.
			// An operator then marks it failed, releasing the failure reply.
			ok, err := s.Deliver(t.Context(), func(_ context.Context, d a.Delivery) a.Confirmation {
				require.Equal(t, []string{"a"}, d.AtUserIDs)
				if tc.mixed {
					require.Contains(t, d.Text, "AISG")
				}
				p.now = p.now.Add(3 * time.Minute)
				other := open(t, p.c)
				require.Empty(t, deliver(t, other, "sent").Text)
				act(task("escalation"), "failed", 200)
				if tc.stage == "review_pending" {
					return a.Confirmation{Status: "sent", MessageID: "late"}
				}
				require.Empty(t, deliver(t, other, "sent").Text)
				if tc.stage == "notice_retry" {
					require.Contains(t, deliver(t, other, "sent").Text, "暂未完成研发通知")
					act(task("escalation"), "retry", 200)
				} else if tc.stage != "queued" {
					require.Contains(t, deliver(t, other, "failed").Text, "暂未完成研发通知")
					require.Equal(t, true, task("reply")["can_retry"])
					if tc.stage == "approved" {
						act(task("reply"), "retry", 200)
					}
				}
				return a.Confirmation{Status: "sent", MessageID: "late"}
			})
			require.NoError(t, err)
			require.True(t, ok)
			notice := task("escalation")
			require.Equal(t, "conflicting_receipt", notice["reason"])
			require.Equal(t, "sent", notice["late_status"])
			require.Equal(t, false, notice["can_retry"])
			if tc.stage == "queued" || tc.stage == "approved" {
				// Neither the failure nor an already included ordinary body
				// should reach the sender after the conflict becomes known.
				require.Empty(t, deliver(t, s, "sent").Text)
				require.Equal(t, "conflicting_receipt", task("reply")["reason"])
			}
			if tc.stage != "review_pending" {
				reply := task("reply")
				require.Equal(t, false, reply["can_retry"])
				act(reply, "retry", 409)
			}
			none(t, s)
			checkConflictingHandoff(t, p, notice["id"].(string))
		})
	}
}

func checkConflictingHandoff(t *testing.T, p *pilot, eventID string) {
	t.Helper()
	p.c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		t.Fatal("回执冲突时不得调用模型重新登记")
		return codex.Result{}, nil
	})
	s := open(t, p.c)
	for _, text := range []string{"NSAG 通知研发了吗？", "NSAG 请再次转给研发。"} {
		receive(t, s, message(text, "one", text, p.now.UnixMilli()+1))
		process(t, s)
		d := deliver(t, s, "sent")
		require.Contains(t, d.Text, eventID)
		require.Contains(t, d.Text, "回执有冲突")
		require.Contains(t, d.Text, "暂不重复通知")
		require.Empty(t, d.AtUserIDs)
		none(t, s)
	}
	var count int64
	require.NoError(t, p.c.DB.Table("support_matters").Where("status <> 'superseded'").Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestHandoffLateAcceptanceDuringRenewal(t *testing.T) {
	for _, stage := range []string{"before_decision", "after_decision", "before_handoff"} {
		t.Run(stage, func(t *testing.T) {
			checkRenewalConflict(t, stage)
		})
	}
}

func checkRenewalConflict(t *testing.T, stage string) {
	p := newPilot(t)
	p.now = p.now.Add(-time.Hour)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	first := p.one(t, false)
	var eventID, replacementID string
	accept := func() {
		require.NoError(t, p.c.DB.Exec("UPDATE support_delivery_attempts SET late_status='sent' WHERE task_id=?", eventID).Error)
		require.NoError(t, p.c.DB.Exec("UPDATE support_delivery_tasks SET status='blocked', reason='conflicting_receipt' WHERE id=?", eventID).Error)
	}
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		var payload struct {
			Matters []duty.Registration `json:"existing_matters"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &payload))
		require.Len(t, payload.Matters, 1)
		raw := toolResult(t, in, "escalate", map[string]any{
			"product_id": "nsag", "matter_ref": payload.Matters[0].MatterRef, "reason": "请重新转研", "summary": "登录失败",
		})
		var next duty.Registration
		require.NoError(t, json.Unmarshal([]byte(raw), &next), raw)
		require.Equal(t, eventID, payload.Matters[0].EventID)
		require.NotEqual(t, eventID, next.EventID)
		replacementID = next.EventID
		if stage == "before_decision" {
			accept()
		}
		return final(t, decision(next)), nil
	})
	if stage == "before_handoff" {
		p.c.ValidateDelivery = func(d a.Delivery) error {
			if d.ProductID == "nsag" {
				accept()
			}
			return nil
		}
	}
	s := open(t, p.c)
	renew := func() {
		receive(t, s, message("renew", "one", "NSAG 请再次转给研发。", p.now.UnixMilli()+1))
		process(t, s)
	}
	if stage == "after_decision" {
		// Delay the first sender until the operator has marked it failed
		// and an explicitly requested replacement is already queued.
		ok, err := first.Deliver(t.Context(), func(_ context.Context, d a.Delivery) a.Confirmation {
			p.now = p.now.Add(3 * time.Minute)
			require.Empty(t, deliver(t, s, "sent").Text)
			row := deliveries(t, p)
			eventID = row["id"].(string)
			req := action("failed")
			req["attempt_no"] = row["attempt_no"]
			p.call(t, "POST", "/deliveries/"+eventID+"/action", req, 200)
			require.Empty(t, deliver(t, s, "sent").Text)
			require.Contains(t, deliver(t, s, "sent").Text, "暂未完成研发通知")
			renew()
			return a.Confirmation{Status: "sent", MessageID: "late"}
		})
		require.NoError(t, err)
		require.True(t, ok)
	} else {
		deliver(t, first, "failed")
		deliver(t, first, "sent")
		require.NoError(t, p.c.DB.Table("support_delivery_tasks").Select("id").Where("kind='escalation'").Scan(&eventID).Error)
		renew()
	}
	d := deliver(t, s, "sent")
	require.NotEmpty(t, replacementID)
	require.Empty(t, d.AtUserIDs)
	if d.Text == "" {
		d = deliver(t, s, "sent")
		require.Empty(t, d.AtUserIDs)
	}
	require.Contains(t, d.Text, eventID)
	require.Contains(t, d.Text, "回执有冲突")
	none(t, s)
	var handed int64
	require.NoError(t, p.c.DB.Table("support_delivery_attempts").Where("task_id=? AND handed_ms>0", replacementID).Count(&handed).Error)
	require.Zero(t, handed)
	checkConflictingHandoff(t, p, eventID)
}
