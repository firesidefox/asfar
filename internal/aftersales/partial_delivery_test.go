package aftersales_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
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

func TestEscalationReservesVerifiedAskerMention(t *testing.T) {
	for _, tc := range []struct {
		name          string
		asker         string
		developers    []string
		collaboration bool
		mixed         bool
		limit         int
		want          []string
	}{
		{name: "full roster keeps asker", asker: "d", developers: []string{"a", "b", "c"}, limit: 3, want: []string{"a", "b"}},
		{name: "developer overlap is counted once", asker: "c", developers: []string{"a", "b", "c"}, limit: 2, want: []string{"a", "c"}},
		{name: "combined reply keeps asker", asker: "d", developers: []string{"a", "b", "c"}, mixed: true, limit: 3, want: []string{"a", "b"}},
		{name: "no developer capacity blocks honestly", asker: "d", developers: []string{"a", "b"}, mixed: true, limit: 1},
		{name: "collaboration recipients share mention budget", asker: "a", developers: []string{"c", "d"}, collaboration: true, limit: 3, want: []string{"d"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": tc.developers})
			p.c.MaxMentions = tc.limit
			p.c.Runtime = runtimeFunc(func(ctx context.Context, in codex.Input) (codex.Result, error) {
				res := final(t, decision(register(t, in, "nsag", "")))
				if tc.mixed {
					res.AnswerItems = ask("time", "请补充 AISG 发生故障的时间。").AnswerItems
				}
				return res, nil
			})
			m := message("event", ingress.UserIdentity("corp", tc.asker), "NSAG 7.0.28 登录失败转研发，AISG 5.1.0 告警", p.now.UnixMilli())
			m.ReplyStaffID = tc.asker
			if tc.collaboration {
				var calendar roster.Calendar
				require.NoError(t, json.Unmarshal(p.call(t, "GET", "/roster?channel_id=channel", nil, 200), &calendar))
				calendar.Groups[0].CollaboratorIDs = []string{"a", "b"}
				p.call(t, "PUT", "/roster", calendar, 200)
				m.AddressedText = m.Text
				m.HumanMentions = []ingress.Mention{{StaffID: "d"}, {StaffID: "b"}}
			}
			s := open(t, p.c)
			receive(t, s, m)
			process(t, s)
			got := deliver(t, s, "sent")
			if len(tc.want) == 0 {
				require.Empty(t, got.Text, "blocked notice must never be sent")
				var reason string
				require.NoError(t, p.c.DB.Table("support_delivery_tasks").Where("kind='escalation'").Pluck("reason", &reason).Error)
				require.Equal(t, "roster_unavailable", reason)
				fallback := deliver(t, s, "sent")
				require.Equal(t, tc.asker, fallback.ReplyToUserID)
				require.Contains(t, fallback.Text, "暂未完成研发通知")
			} else {
				require.Equal(t, tc.asker, got.ReplyToUserID)
				require.Equal(t, tc.want, got.AtUserIDs)
				if tc.collaboration {
					require.Equal(t, []string{"d", "a", "b"}, got.CollaborationUsers)
				}
				var saved string
				require.NoError(t, p.c.DB.Table("support_delivery_attempts").Where("handed_ms>0").Pluck("staff_json", &saved).Error)
				expected, _ := json.Marshal(tc.want)
				require.JSONEq(t, string(expected), saved, "freeze only the developer recipients actually notified")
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
