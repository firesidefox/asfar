package aftersales_test

import (
	"encoding/json"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/roster"
	"github.com/stretchr/testify/require"
)

func changeMentionableRoster(t *testing.T, p *pilot, ids []string, shifts []roster.Shift) {
	t.Helper()
	var calendar roster.Calendar
	require.NoError(t, json.Unmarshal(p.call(t, "GET", "/roster?channel_id=channel", nil, 200), &calendar))
	calendar.Groups[0].StaffIDs = ids
	if shifts != nil {
		calendar.Shifts = shifts
	}
	p.call(t, "PUT", "/roster", calendar, 200)
	p.rev++
}

func TestEscalationNotifiesMentionableSubset(t *testing.T) {
	for _, tc := range []struct {
		name          string
		members, want []string
		limit         int
	}{
		{"filter group membership", []string{"a", "c", "d"}, []string{"a", "c"}, 0},
		{"respect configured mention limit", []string{"a", "b", "c"}, []string{"a", "b"}, 2},
		{"nobody mentionable", []string{"d"}, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": {"a", "b", "c"}})
			changeMentionableRoster(t, p, tc.members, nil)
			p.c.MaxMentions = tc.limit
			s := p.one(t, false)
			got := deliver(t, s, "sent")
			if len(tc.want) == 0 {
				require.Empty(t, got.AtUserIDs)
				require.Empty(t, got.Text)
				var reason string
				require.NoError(t, p.c.DB.Table("support_delivery_tasks").Where("kind='escalation'").Pluck("reason", &reason).Error)
				require.Equal(t, "roster_unavailable", reason)
				require.Contains(t, deliver(t, s, "sent").Text, "暂未完成研发通知")
			} else {
				require.Equal(t, tc.want, got.AtUserIDs)
				var saved string
				require.NoError(t, p.c.DB.Table("support_delivery_attempts").Where("handed_ms>0").Pluck("staff_json", &saved).Error)
				expected, _ := json.Marshal(tc.want)
				require.JSONEq(t, string(expected), saved)
			}
			none(t, s)
		})
	}
}

func TestEscalationRetrySkipsRemovedRecipientWithoutAddingNewShift(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a", "b"}})
	s := p.one(t, false)
	require.Equal(t, []string{"a", "b"}, deliver(t, s, "failed").AtUserIDs)
	require.Empty(t, deliver(t, s, "sent").AtUserIDs)
	changeMentionableRoster(t, p, []string{"a", "c"}, []roster.Shift{{ProductID: "nsag", Date: "2026-12-17", StaffID: "c"}})
	var id string
	require.NoError(t, p.c.DB.Table("support_delivery_tasks").Where("kind='escalation'").Pluck("id", &id).Error)
	req := action("retry")
	req["attempt_no"] = 1
	p.call(t, "POST", "/deliveries/"+id+"/action", req, 200)
	require.Equal(t, []string{"a"}, deliver(t, s, "sent").AtUserIDs)
	var attempts []string
	require.NoError(t, p.c.DB.Table("support_delivery_attempts").Where("task_id=?", id).Order("attempt_no").Pluck("staff_json", &attempts).Error)
	require.Len(t, attempts, 2)
	require.JSONEq(t, `["a","b"]`, attempts[0])
	require.JSONEq(t, `["a"]`, attempts[1])
	none(t, s)
}
