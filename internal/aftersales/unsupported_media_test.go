package aftersales_test

import (
	"context"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/stretchr/testify/require"
)

func TestUnsupportedMediaDoesNotReplacePendingQuestion(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products, c.ComposeGuidance = pair(t), true
	c.Image = func(context.Context, string) ([]byte, error) {
		t.Fatal("unexpected download")
		return nil, nil
	}
	c.ReadIssues = func(context.Context, a.IssueQuery) ([]a.Issue, error) {
		t.Fatal("unexpected issue lookup")
		return nil, nil
	}
	var calls int
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		require.Contains(t, in.Prompt, `"original":"#321"`)
		require.NotContains(t, in.Prompt, "gateway.log")
		return ask("time", "故障时间？"), nil
	})
	s := open(t, c)
	user := ingress.UserIdentity("org", "u")
	receive(t, s, message("question", user, "#321", 900))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "产品")

	for _, fields := range []string{
		`"msgId":"file","isInAtList":true,"msgtype":"file","content":{"fileName":"gateway.log","downloadCode":"secret"}`,
		`"msgId":"audio","msgtype":"audio","content":{"downloadCode":"audio","isReplyMsg":true,"repliedMsg":{"senderId":"bot","msgId":"out-question","content":{"text":"/clear"}}}`,
		`"msgId":"video","isInAtList":true,"msgtype":"richText","richText":{"content":[{"type":"at","content":"售后"},{"msgType":"video","downloadCode":"video"}]}`,
	} {
		raw := `{"conversationType":"2","conversationId":"room","createAt":1050,"senderCorpId":"org","senderStaffId":"u","chatbotUserId":"bot",` + fields + `}`
		m, err := dingtalk.ParseSupportMessage([]byte(raw), "org")
		require.NoError(t, err)
		require.Equal(t, "committed", receive(t, s, m).Status)
		require.True(t, receive(t, s, m).Duplicate)
		worked, err := s.Process(t.Context())
		require.NoError(t, err)
		require.False(t, worked)
		d := deliver(t, s, "sent")
		require.Equal(t, "暂不支持视频、语音或文件，请发送文字或图片消息。", d.Text)
		require.Empty(t, d.Images)
		require.Empty(t, d.AtUserIDs)
		none(t, s)
	}
	require.Zero(t, calls)
	var tickets int64
	require.NoError(t, c.DB.Table("support_turns").Where("ticket_id<>''").Count(&tickets).Error)
	require.EqualValues(t, 1, tickets)
	receive(t, s, message("followup", user, "NSAG，客户端登录失败。", 1100))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "故障时间")
	require.Equal(t, 1, calls)
}

func TestUnsupportedMediaCannotBridgeAnUnconfirmedQuestion(t *testing.T) {
	c := setup(t)
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	c.Products, c.ComposeGuidance = pair(t), true
	c.ReadIssues = func(context.Context, a.IssueQuery) ([]a.Issue, error) {
		t.Fatal("unexpected issue lookup")
		return nil, nil
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		require.NotContains(t, in.Prompt, "#321")
		return ask("time", "故障时间？"), nil
	})
	s := open(t, c)
	receive(t, s, message("question", "user", "#321", 900))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "产品")
	m := message("file", "user", "", 1010)
	m.UnsupportedMedia, m.Mentioned = true, false
	_, err := s.Receive(t.Context(), m)
	require.ErrorIs(t, err, a.ErrInput)
	m.Mentioned = true
	receive(t, s, m)
	deliver(t, s, "sent")
	list := message("list", "user", "产品列表", 1020)
	list.UnsupportedMedia = true
	require.Equal(t, "queued", receive(t, s, list).Status)
	process(t, s)
	require.Contains(t, deliver(t, s, "unknown").Text, "NSAG")
	m.ID, m.CreatedAt = "video", 1030
	receive(t, s, m)
	deliver(t, s, "sent")
	receive(t, s, message("followup", "user", "NSAG，客户端登录失败。", 1100))
	process(t, s)
	require.Contains(t, deliver(t, s, "sent").Text, "故障时间")
}
