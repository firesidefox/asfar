package aftersales_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestProgressTurnsTracksPersistedQuestionLifecycle(t *testing.T) {
	c := setup(t)
	c.CorpID = "corp"
	var diagnosticID string
	c.Observe = func(d a.Diagnostic) { diagnosticID = d.Turn }
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		return ask("product", "请确认产品"), nil
	})
	s := open(t, c)
	firstMessage := message("first", ingress.UserIdentity("corp", "alice"), "问题", 100)
	firstMessage.ReplyStaffID = "alice"
	firstMessage.SenderName = "提问者陈"
	first := receive(t, s, firstMessage)
	receive(t, s, message("control", "bob", "/new", 101))

	rows, err := s.ProgressTurns(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	queued := rows[0]
	require.Equal(t, first.TurnID, queued.TurnID)
	require.Equal(t, "room", queued.ChatID)
	require.Equal(t, "first", queued.SourceMessageID)
	require.Equal(t, "问题", queued.QuestionPreview)
	require.Equal(t, "alice", queued.ReplyToUserID)
	require.Equal(t, "提问者陈", queued.AskerName)
	require.Equal(t, "queued", queued.Status)
	require.Positive(t, queued.CreatedMS)
	require.Len(t, queued.DiagnosticID, 16)
	require.Equal(t, []string{"alice"}, queued.AtUserIDs)
	require.Equal(t, map[string]string{"alice": "alice"}, queued.MentionNames)

	process(t, s)
	rows, err = s.ProgressTurns(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "committed", rows[0].Status)
	require.Equal(t, queued.DiagnosticID, diagnosticID)
	deliver(t, s, "sent")
	deliver(t, s, "sent")

	rows, err = s.ProgressTurns(t.Context(), nil)
	require.NoError(t, err)
	require.Empty(t, rows)
	rows, err = s.ProgressTurns(t.Context(), []string{first.TurnID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "sent", rows[0].Status)
	require.Equal(t, queued.DiagnosticID, rows[0].DiagnosticID)
	require.Empty(t, rows[0].AtUserIDs)
	require.Empty(t, rows[0].QuestionPreview)
	require.Empty(t, rows[0].ReplyToUserID)
	require.Empty(t, rows[0].AskerName)

	second := receive(t, s, message("second", "alice", "另一问题", 102))
	receive(t, s, message("clear", "alice", "/clear", 103))
	rows, err = s.ProgressTurns(t.Context(), []string{second.TurnID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, second.TurnID, rows[0].TurnID)
	require.Equal(t, "cancelled", rows[0].Status)
}

func TestProgressTurnsProjectsOnlySafeCurrentQuestionPreview(t *testing.T) {
	c := setup(t)
	s := open(t, c)
	const cardToken = "WNQ-0123456789abcdef0123456789abcdef"
	first := receive(t, s, message("first", "alice", "首个问题", 100))
	followup := message("followup", "alice", "第二\u200d个问\x07题\n\t请核实 @all", 101)
	followup.Quoted = true
	followup.QuotedText = "上轮机器人回复不应再次出现"
	followup.QuotedID = "previous-answer"
	second := receive(t, s, followup)
	private := receive(t, s, message("private", "alice", "password=secret123\n请检查 192.168.12.34", 102))
	visibleMarker := receive(t, s, message("visible-marker", "alice", "回复关联\u200d码："+cardToken, 103))
	hiddenMarker := receive(t, s, message("hidden-marker", "alice", "问题"+ingress.EncodeCardQuoteToken(cardToken), 104))
	long := receive(t, s, message("long", "alice", strings.Repeat("问题", 120), 105))
	picture := message("picture", "alice", "", 106)
	picture.Images = []ingress.Image{{Number: 1, Code: "private-download-code"}, {Number: 2}}
	imageOnly := receive(t, s, picture)

	rows, err := s.ProgressTurns(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, rows, 7)
	previews := make(map[string]string, len(rows))
	for _, row := range rows {
		previews[row.TurnID] = row.QuestionPreview
	}
	require.Equal(t, "首个问题", previews[first.TurnID])
	require.Equal(t, "第二个问题 请核实 ＠all", previews[second.TurnID])
	require.Contains(t, previews[private.TurnID], "已隐藏")
	require.NotContains(t, previews[private.TurnID], "secret123")
	require.NotContains(t, previews[private.TurnID], "192.168.12.34")
	require.Empty(t, previews[visibleMarker.TurnID])
	require.Empty(t, previews[hiddenMarker.TurnID])
	require.Equal(t, strings.Repeat("问题", 99)+"问…", previews[long.TurnID])
	require.Equal(t, "（2 张图片）", previews[imageOnly.TurnID])
}

func TestDeliveryProjectsOnlySafeCurrentQuestionPreview(t *testing.T) {
	c := setup(t)
	c.CorpID = "corp"
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		return ask("product", "请确认产品"), nil
	})
	s := open(t, c)
	firstMessage := message("first", ingress.UserIdentity("corp", "alice"), "首个问题", 100)
	firstMessage.ReplyStaffID, firstMessage.SenderName = "alice", "提问者陈"
	receive(t, s, firstMessage)
	process(t, s)
	first := deliver(t, s, "sent")
	require.Equal(t, "首个问题", first.QuestionPreview)
	require.Equal(t, "alice", first.ReplyToUserID)
	require.Equal(t, "提问者陈", first.AskerName)

	followup := message("followup", ingress.UserIdentity("corp", "alice"), "第二\u200d个问题\npassword=secret123\n请核实 192.168.12.34 @all", 101)
	followup.ReplyStaffID, followup.SenderName = "alice", "提问者陈"
	followup.Quoted = true
	followup.QuotedID = "out-first"
	followup.QuotedText = "上轮机器人回复不应再次出现"
	second := receive(t, s, followup)
	rows, err := s.ProgressTurns(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	preview := rows[0].QuestionPreview
	require.Contains(t, preview, "第二个问题")
	require.Contains(t, preview, "已隐藏")
	require.NotContains(t, preview, "secret123")
	require.NotContains(t, preview, "192.168.12.34")
	require.NotContains(t, preview, followup.QuotedText)

	process(t, s)
	got := deliver(t, s, "sent")
	require.Equal(t, second.TurnID, got.TurnID)
	require.Equal(t, "followup", got.MessageID)
	require.Equal(t, "room", got.ChatID)
	require.Equal(t, preview, got.QuestionPreview)
	require.Equal(t, "alice", got.ReplyToUserID)
	require.Equal(t, "提问者陈", got.AskerName)
	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "第二个问题")
	require.NotContains(t, string(encoded), "提问者陈")

	receive(t, s, message("control", "bob", "/new", 102))
	require.Empty(t, deliver(t, s, "sent").QuestionPreview)
}

func TestProgressTurnsUsesVerifiedCollaborationRecipients(t *testing.T) {
	p := newPilot(t)
	p.roster(t, map[string][]string{"nsag": {"a"}})
	var calendar roster.Calendar
	require.NoError(t, json.Unmarshal(p.call(t, "GET", "/roster?channel_id=channel", nil, 200), &calendar))
	calendar.Groups[0].CollaboratorIDs = []string{"a", "c"}
	p.call(t, "PUT", "/roster", calendar, 200)
	s := open(t, p.c)
	m := message("collaboration", ingress.UserIdentity("corp", "a"), "@机器人 @b NSAG 登录故障", p.now.UnixMilli())
	m.ReplyStaffID = "a"
	m.SenderName = "提问人A"
	m.AddressedText = "NSAG 登录故障"
	m.HumanMentions = []ingress.Mention{{StaffID: "b"}, {StaffID: "c"}}
	accepted := receive(t, s, m)
	rows, err := s.ProgressTurns(t.Context(), nil)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, accepted.TurnID, rows[0].TurnID)
	require.Equal(t, "NSAG 登录故障", rows[0].QuestionPreview)
	require.Equal(t, "a", rows[0].ReplyToUserID, "the requester is not the collaboration owner")
	require.Equal(t, "提问人A", rows[0].AskerName)
	require.Equal(t, []string{"b", "a", "c"}, rows[0].AtUserIDs)
	require.Equal(t, map[string]string{"b": "工程师b", "a": "工程师a", "c": "工程师c"}, rows[0].MentionNames)
}

func TestProgressTurnsRespectsBindingAndGroup(t *testing.T) {
	c := setup(t)
	s := open(t, c)
	in := receive(t, s, message("in", "alice", "问题", 100))
	outMessage := message("out", "bob", "另一群问题", 101)
	outMessage.ChatID = "other-room"
	out := receive(t, s, outMessage)
	old := receive(t, s, message("old", "carol", "旧绑定问题", 102))
	require.NoError(t, c.DB.Exec("UPDATE support_turns SET binding_revision=2 WHERE id=?", old.TurnID).Error)

	c.OnlyChatID = "room"
	s = open(t, c)
	rows, err := s.ProgressTurns(t.Context(), []string{out.TurnID, old.TurnID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, in.TurnID, rows[0].TurnID)

	require.NoError(t, c.DB.Exec("UPDATE im_channels SET connection_epoch=2 WHERE id=?", c.Binding.ChannelID).Error)
	rows, err = s.ProgressTurns(t.Context(), []string{in.TurnID})
	require.ErrorIs(t, err, a.ErrBinding)
	require.Empty(t, rows)
}
