package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	a "github.com/Tencent/WeKnora/internal/aftersales"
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
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPilot(t)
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
				require.Empty(t, deliver(t, other, "sent").Text)
				if tc.stage != "queued" {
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
			if tc.stage != "failed" {
				// Neither the failure nor an already included ordinary body
				// should reach the sender after the conflict becomes known.
				require.Empty(t, deliver(t, s, "sent").Text)
				require.Equal(t, "conflicting_receipt", task("reply")["reason"])
			}
			reply := task("reply")
			require.Equal(t, false, reply["can_retry"])
			act(reply, "retry", 409)
			none(t, s)
		})
	}
}
