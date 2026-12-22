package aftersales_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestCollaborationUsesConversationOwnerAndPreservesActor(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	var calendar roster.Calendar
	require.NoError(t, json.Unmarshal(p.call(t, "GET", "/roster?channel_id=channel", nil, 200), &calendar))
	calendar.Groups[0].CollaboratorIDs = []string{"a", "c"}
	p.call(t, "PUT", "/roster", calendar, 200)
	var count int
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		count++
		var prompt struct {
			Message  string `json:"message"`
			Previous *struct {
				Original string `json:"original"`
			} `json:"previous_case"`
		}
		require.NoError(t, json.Unmarshal([]byte(in.Prompt), &prompt))
		require.NotContains(t, in.Prompt, "CollaborationTarget")
		switch count {
		case 1:
			require.Equal(t, "NSAG 登录失败", prompt.Message)
			require.Nil(t, prompt.Previous)
			return ask("version", "请提供当前安装版本。"), nil
		case 2:
			require.Equal(t, "7.0.29.2", prompt.Message)
			require.NotNil(t, prompt.Previous)
			require.Equal(t, "NSAG 登录失败", prompt.Previous.Original)
			return ask("fault_time", "请提供故障时间。"), nil
		case 3:
			require.Nil(t, prompt.Previous, "ordinary question uses the collaborator's own session")
			return ask("product", "请确认产品。"), nil
		case 4:
			require.Equal(t, "今天上午十点", prompt.Message)
			require.NotNil(t, prompt.Previous)
			require.Equal(t, "NSAG 登录失败", prompt.Previous.Original)
			return ask("affected_object", "哪台设备出现问题？"), nil
		default:
			t.Fatalf("unexpected runtime call %d", count)
			return codex.Result{}, nil
		}
	})
	s := open(t, p.c)
	msg := func(id, staff, text string, at int64) ingress.Message {
		m := message(id, ingress.UserIdentity("corp", staff), text, p.now.UnixMilli()+at)
		m.ReplyStaffID = staff
		return m
	}
	owner := receive(t, s, msg("owner", "b", "NSAG 登录失败", 100))
	process(t, s)
	require.Equal(t, "b", deliver(t, s, "sent").ReplyToUserID)
	second := msg("collaborator", "a", "@机器人 @会话方 @协作员 7.0.29.2", 200)
	second.AddressedText = "7.0.29.2"
	second.HumanMentions = []ingress.Mention{{StaffID: "b"}, {StaffID: "c"}}
	collab := receive(t, s, second)
	require.True(t, receive(t, s, second).Duplicate)
	var states []string
	require.NoError(t, p.c.DB.Table("support_turns").Where("id IN ?", []string{owner.TurnID, collab.TurnID}).Distinct("state_id").Pluck("state_id", &states).Error)
	require.Len(t, states, 1)
	process(t, s)
	d := deliver(t, s, "sent")
	require.Equal(t, "a", d.ReplyToUserID)
	require.Equal(t, "b", d.CollaborationTarget)
	require.Equal(t, []string{"b", "a", "c"}, d.CollaborationUsers)
	blocked := second
	blocked.ID, blocked.CreatedAt, blocked.Text, blocked.AddressedText = "blocked-clear", p.now.UnixMilli()+300, "@机器人 @会话方 /clear", "/clear"
	receive(t, s, blocked)
	d = deliver(t, s, "sent")
	require.Contains(t, d.Text, "不能清除或停止他人的会话")
	require.Empty(t, d.CollaborationUsers)
	require.Equal(t, "a", d.ReplyToUserID)
	var epoch int64
	require.NoError(t, p.c.DB.Table("support_session_state").Where("id=?", states[0]).Pluck("session_epoch", &epoch).Error)
	require.EqualValues(t, 1, epoch)
	receive(t, s, msg("ordinary", "a", "另一个问题", 400))
	process(t, s)
	d = deliver(t, s, "sent")
	require.Empty(t, d.CollaborationUsers)
	require.Equal(t, "a", d.ReplyToUserID)
	receive(t, s, msg("owner-followup", "b", "今天上午十点", 500))
	process(t, s)
	d = deliver(t, s, "sent")
	require.Empty(t, d.CollaborationUsers)
	require.Equal(t, "b", d.ReplyToUserID)
	require.Equal(t, 4, count)
}

func TestCollaborationOverMentionLimitExplainsAndKeepsAsker(t *testing.T) {
	for _, limit := range []int{2, 3} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			p := newPilot(t)
			p.roster(t, map[string][]string{"nsag": {"a"}})
			p.c.MaxMentions = limit
			var calendar roster.Calendar
			require.NoError(t, json.Unmarshal(p.call(t, "GET", "/roster?channel_id=channel", nil, 200), &calendar))
			calendar.Groups[0].CollaboratorIDs = []string{"a", "c"}
			p.call(t, "PUT", "/roster", calendar, 200)
			p.c.Runtime = runtimeFunc(func(_ context.Context, _ codex.Input) (codex.Result, error) {
				return ask("version", "请提供当前安装版本。"), nil
			})
			s := open(t, p.c)
			m := message("collaborative-limit", ingress.UserIdentity("corp", "a"), "@机器人 @会话方 @协作员 NSAG 登录失败", p.now.UnixMilli())
			m.ReplyStaffID = "a"
			m.AddressedText = "NSAG 登录失败"
			m.HumanMentions = []ingress.Mention{{StaffID: "b"}, {StaffID: "c"}}
			r := receive(t, s, m)
			if limit == 2 {
				require.Equal(t, "committed", r.Status)
				d := deliver(t, s, "sent")
				require.Equal(t, "a", d.ReplyToUserID)
				require.Empty(t, d.CollaborationUsers)
				require.Contains(t, d.Text, "单次提醒人数已达上限")
			} else {
				require.Equal(t, "queued", r.Status)
				process(t, s)
				d := deliver(t, s, "sent")
				require.Equal(t, "a", d.ReplyToUserID)
				require.Equal(t, []string{"b", "a", "c"}, d.CollaborationUsers)
			}
			none(t, s)
		})
	}
}

func TestCollaborationFallsBackToSenderOrExplainsUnresolvedTarget(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	var calendar roster.Calendar
	require.NoError(t, json.Unmarshal(p.call(t, "GET", "/roster?channel_id=channel", nil, 200), &calendar))
	calendar.Groups[0].CollaboratorIDs = []string{"a", "c"}
	p.call(t, "PUT", "/roster", calendar, 200)
	p.c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		return ask("product", "请确认产品。"), nil
	})
	s := open(t, p.c)
	for _, tc := range []struct {
		name, sender           string
		mentions               []ingress.Mention
		botMention, unresolved bool
	}{
		{"ordinary-user", "b", []ingress.Mention{{StaffID: "d"}}, true, false},
		{"two-targets", "a", []ingress.Mention{{StaffID: "b"}, {StaffID: "d"}}, true, false},
		{"unresolved", "a", []ingress.Mention{{DingTalkID: "unknown"}}, true, true},
		{"quoted-only", "a", []ingress.Mention{{StaffID: "b"}}, false, false},
	} {
		m := message(tc.name, ingress.UserIdentity("corp", tc.sender), "另一个问题", p.now.UnixMilli()+100)
		m.ReplyStaffID, m.HumanMentions, m.AddressedText = tc.sender, tc.mentions, m.Text
		m.Mentioned, m.ReplyToBot, m.UnresolvedMentions = tc.botMention, !tc.botMention, tc.unresolved
		r := receive(t, s, m)
		var user string
		require.NoError(t, p.c.DB.Table("support_turns t").Joins("JOIN support_session_state s ON s.id=t.state_id").Where("t.id=?", r.TurnID).Pluck("s.user_id", &user).Error)
		require.Equal(t, m.UserID, user, tc.name)
		if tc.unresolved {
			require.Equal(t, "committed", r.Status)
			require.Contains(t, deliver(t, s, "sent").Text, "无法确认所提及人员")
		} else {
			process(t, s)
			d := deliver(t, s, "sent")
			require.Empty(t, d.CollaborationUsers)
			require.Equal(t, tc.sender, d.ReplyToUserID)
		}
	}
}
