package dingtalk

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/utils"
	"github.com/stretchr/testify/require"

	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
)

func supportRaw(fields string) []byte {
	return []byte(`{"conversationType":"2","conversationId":"group","msgId":"m1","createAt":1700000000001,
		"senderCorpId":"org","senderStaffId":"u","senderId":"fallback","chatbotUserId":"bot",` + fields + `}`)
}

func TestSupportStreamAckRequiresDurableReceipt(t *testing.T) {
	var calls []ingress.Message
	fail := true
	client := NewSupportLongConnClient("app", "secret", "org", func(_ context.Context, msg ingress.Message) error {
		calls = append(calls, msg)
		if fail {
			return errors.New("write failed: sensitive text")
		}
		return nil
	})
	handle, err := client.streamClient.GetHandler(utils.SubscriptionTypeKCallback, payload.BotMessageCallbackTopic)
	require.NoError(t, err)
	frame := &payload.DataFrame{Data: string(supportRaw(`"msgtype":"text","text":{"content":"第二台",
		"isReplyMsg":true,"repliedMsg":{"senderId":"bot","msgId":"p1","content":{"text":"哪一台？"}}}`))}
	ack, err := handle(t.Context(), frame)
	require.Nil(t, ack)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "sensitive")
	fail = false
	ack, err = handle(t.Context(), frame)
	require.NoError(t, err)
	require.Equal(t, payload.DataFrameResponseStatusCodeKOK, ack.Code)
	require.Len(t, calls, 2)
	require.Equal(t, calls[0], calls[1])
	require.Equal(t, "p1", calls[1].QuotedID)
	require.Equal(t, "app", calls[1].RobotCode)
	require.True(t, calls[1].ReplyToBot)

	frame.Data = string(supportRaw(`"msgtype":"text","isInAtList":true,"robotCode":"wrong","text":{"content":"/clear"}`))
	ack, err = handle(t.Context(), frame)
	require.Error(t, err)
	require.Nil(t, ack)
	frame.Data = string(supportRaw(`"msgtype":"text","text":{"content":"/new"}`))
	_, err = handle(t.Context(), frame)
	require.NoError(t, err)
	require.Len(t, calls, 2)
}

func TestParseSupportMessageEnterpriseIdentity(t *testing.T) {
	raw := supportRaw(`"isInAtList":true,"msgtype":"text","text":{"content":" /new "}`)
	got, err := ParseSupportMessage(raw, "org")
	require.NoError(t, err)
	require.Equal(t, "group", got.ChatID)
	require.Equal(t, "m1", got.ID)
	require.EqualValues(t, 1700000000001, got.CreatedAt)
	require.Len(t, got.UserID, 64)
	require.Equal(t, "/new", got.Command)
	other, err := ParseSupportMessage([]byte(strings.Replace(string(raw), `"org"`, `"org2"`, 1)), "org2")
	require.NoError(t, err)
	require.NotEqual(t, got.UserID, other.UserID)
	for _, remove := range []string{`"senderStaffId":"u",`, `"senderCorpId":"org",`} {
		msg, err := ParseSupportMessage([]byte(strings.Replace(string(raw), remove, "", 1)), "org")
		require.ErrorIs(t, err, ErrSupportIdentity)
		require.Empty(t, msg.UserID)
		require.Empty(t, msg.Command)
	}
	_, err = ParseSupportMessage(raw, "other")
	require.ErrorIs(t, err, ErrSupportIdentity)
	for _, remove := range []string{`"msgId":"m1",`, `"conversationId":"group",`, `"conversationType":"2",`} {
		_, err = ParseSupportMessage([]byte(strings.Replace(string(raw), remove, "", 1)), "org")
		require.ErrorIs(t, err, ErrSupportMessage)
	}
}

func TestParseSupportMessageRequiresStandaloneMentionedCommand(t *testing.T) {
	for _, tc := range []struct{ name, fields, want string }{
		{"stripped", `"isInAtList":true,"text":{"content":"  /new "}`, "/new"},
		{"visible", `"atUsers":[{"dingtalkId":"bot"}],"text":{"content":"@售后机器人   /clear "}`, "/clear"},
		{"stop", `"isInAtList":true,"atUsers":[{"staffId":"bot"}],"text":{"content":"/stop"}`, "/stop"},
		{"without mention", `"text":{"content":"@售后机器人 /new"}`, ""},
		{"other target", `"atUsers":[{"staffId":"other"}],"text":{"content":"/clear"}`, ""},
		{"additional target", `"isInAtList":true,"atUsers":[{"staffId":"bot"},{"staffId":"other"}],"text":{"content":"/clear"}`, ""},
		{"argument", `"isInAtList":true,"text":{"content":"/clear 张三"}`, ""},
		{"suffix", `"isInAtList":true,"text":{"content":"/new 帮我排查"}`, ""},
		{"case", `"isInAtList":true,"text":{"content":"/NEW"}`, ""},
		{"log", `"isInAtList":true,"text":{"content":"log\n/stop"}`, ""},
		{"reply", `"isInAtList":true,"text":{"content":"/clear","isReplyMsg":true}`, ""},
		{"unreadable reply", `"isInAtList":true,"originalMsgId":"old","text":{"content":"/clear"}`, ""},
		{"attachment", `"isInAtList":true,"text":{"content":"/new"},"content":{"richText":[{"type":"picture"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSupportMessage(supportRaw(`"msgtype":"text",`+tc.fields), "org")
			require.NoError(t, err)
			require.Equal(t, tc.want, got.Command)
			require.NotEmpty(t, got.Text)
		})
	}
}

func TestParseSupportMessageOriginalPictureOrderAndQuote(t *testing.T) {
	raw := supportRaw(`"msgtype":"richText","isInAtList":true,"originalMsgId":"old",
		"sessionWebhook":"test-hook","sessionWebhookExpiredTime":1234,
		"content":{"richText":[
			{"text":"第一台"},{"type":"picture","downloadCode":"first","pictureDownloadCode":"preview"},
			{"type":"picture"},{"msgType":"picture","pictureDownloadCode":"third"},{"text":"第二台"}
		],"isReplyMsg":true,"repliedMsg":{"msgType":"richText","content":{"richText":[
			{"type":"picture","downloadCode":"quoted-code"},{"text":"/new"}
		]}}}`)
	got, err := ParseSupportMessage(raw, "org")
	require.NoError(t, err)
	require.True(t, got.Quoted)
	require.Equal(t, "old", got.QuotedID)
	require.Equal(t, "/new", got.QuotedText)
	require.Equal(t, "第一台\n第二台", got.Text)
	require.Empty(t, got.Command)
	require.Equal(t, []ingress.Image{{Number: 1, Code: "first"}, {Number: 2}, {Number: 3, Code: "third"}}, got.Images)
	require.Equal(t, []ingress.Image{{Number: 1, Code: "quoted-code"}}, got.QuotedImages)
	require.Equal(t, "test-hook", got.Webhook)
	require.EqualValues(t, 1234, got.WebhookExpiry)
	body, err := json.Marshal(got)
	require.NoError(t, err)
	for _, secret := range []string{"first", "preview", "quoted-code", "test-hook", "fallback"} {
		require.NotContains(t, string(body), secret)
	}
}
