package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"testing"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/payload"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/utils"
	"github.com/stretchr/testify/require"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
)

func supportRaw(fields string) []byte {
	return []byte(`{"conversationType":"2","conversationId":"group","msgId":"m1","createAt":1700000000001,
		"senderCorpId":"org","senderStaffId":"u","senderId":"fallback","chatbotUserId":"bot",` + fields + `}`)
}

func TestSupportStreamAckRequiresDurableReceipt(t *testing.T) {
	var trace bytes.Buffer
	out := log.Writer()
	log.SetOutput(&trace)
	defer log.SetOutput(out)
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

	// Without an explicit mention a conflicting reply is not addressed to
	// this bot. Acknowledge the callback without enqueueing the message.
	frame.Data = string(supportRaw(`"msgtype":"text","originalMsgId":"p1","text":{"content":"第二台",
		"repliedMsg":{"senderId":"bot","msgId":"p2"}}`))
	ack, err = handle(t.Context(), frame)
	require.NoError(t, err)
	require.Equal(t, payload.DataFrameResponseStatusCodeKOK, ack.Code)
	require.Len(t, calls, 2)

	frame.Data = string(supportRaw(`"msgtype":"text","isInAtList":true,"robotCode":"wrong","text":{"content":"/clear"}`))
	ack, err = handle(t.Context(), frame)
	require.Error(t, err)
	require.Nil(t, ack)
	frame.Data = string(supportRaw(`"msgtype":"text","text":{"content":"/new"}`))
	_, err = handle(t.Context(), frame)
	require.NoError(t, err)
	require.Len(t, calls, 2)

	frame.Data = strings.Replace(frame.Data, `"senderCorpId":"org"`, `"senderCorpId":"other-corp"`, 1)
	_, err = handle(t.Context(), frame)
	require.ErrorIs(t, err, ErrSupportIdentity)
	frame.Data = "{"
	_, err = handle(t.Context(), frame)
	require.ErrorIs(t, err, ErrSupportMessage)
	for _, result := range []string{"invalid_identity", "invalid_message", "wrong_bot", "no_trigger"} {
		require.Contains(t, trace.String(), "support_ingress outcome="+result)
	}
	require.Equal(t, 7, strings.Count(trace.String(), "support_ingress outcome=received"))
	require.Equal(t, 2, strings.Count(trace.String(), "support_ingress outcome=no_trigger"))
	for _, private := range []string{"other-corp", "第二台", "哪一台", "sensitive", "/clear", "/new"} {
		require.NotContains(t, trace.String(), private)
	}
}

func TestParseSupportMessageEnterpriseIdentity(t *testing.T) {
	raw := supportRaw(`"senderNick":"张三","conversationTitle":"售后群","isInAtList":true,"msgtype":"text","text":{"content":" /new "}`)
	got, err := ParseSupportMessage(raw, "org")
	require.NoError(t, err)
	require.Equal(t, "group", got.ChatID)
	require.Equal(t, "张三", got.SenderName)
	require.Equal(t, "售后群", got.GroupName)
	require.Equal(t, "m1", got.ID)
	require.EqualValues(t, 1700000000001, got.CreatedAt)
	require.Len(t, got.UserID, 64)
	require.Equal(t, "u", got.ReplyStaffID)
	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), "ReplyStaffID")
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

func TestParseSupportCollaborationMentions(t *testing.T) {
	raw := supportRaw(`"isInAtList":true,"msgtype":"text","atUsers":[{"staffId":"bot"},{"staffId":"owner"},{"userId":"helper"}],"text":{"content":"@机器人 @会话方 @协作员 继续检查"}`)
	m, err := ParseSupportMessage(raw, "org")
	require.NoError(t, err)
	require.True(t, m.Mentioned)
	require.Equal(t, "继续检查", m.AddressedText)
	require.False(t, m.UnresolvedMentions)
	require.Equal(t, []ingress.Mention{{StaffID: "owner"}, {UserID: "helper"}}, m.HumanMentions)
	raw = supportRaw(`"isInAtList":true,"msgtype":"text","atUsers":[{"staffId":"bot"}],"text":{"content":"@机器人 @无标识人 继续检查"}`)
	m, err = ParseSupportMessage(raw, "org")
	require.NoError(t, err)
	require.True(t, m.UnresolvedMentions)
}

func TestUnsupportedMediaOnlyMarksCurrentMessage(t *testing.T) {
	for _, tc := range []struct {
		fields, text string
		unsupported  bool
		images       []ingress.Image
	}{
		{`"msgtype":"video","content":{"downloadCode":"not-an-image"}`, "", true, nil},
		{`"msgtype":"audio","content":{"downloadCode":"not-an-image"}`, "", true, nil},
		{`"msgtype":"richText","richText":[{"text":"@售后机器人"},{"type":"file","downloadCode":"not-an-image"}]`, "", true, nil},
		{`"msgtype":"richText","richText":[{"text":"@售后机器人"},{"type":"picture","downloadCode":"pic"}]`, "", false, []ingress.Image{{Number: 1, Code: "pic"}}},
		{`"msgtype":"text","text":{"content":"看看这个","repliedMsg":{"msgType":"file","content":{"downloadCode":"not-an-image"}}}`, "看看这个", false, nil},
		{`"msgtype":"richText","content":{"richText":[{"text":"图二有问题"},{"type":"picture"},{"type":"file","downloadCode":"not-an-image"},{"msgType":"picture","downloadCode":"pic2"}]}`, "图二有问题", true, []ingress.Image{{Number: 1}, {Number: 2, Code: "pic2"}}},
		{`"msgtype":"picture","content":{}`, "", false, []ingress.Image{{Number: 1}}},
	} {
		m, err := ParseSupportMessage(supportRaw(`"isInAtList":true,`+tc.fields), "org")
		require.NoError(t, err)
		require.Equal(t, tc.unsupported, m.UnsupportedMedia)
		require.Equal(t, tc.text, m.Text)
		require.Equal(t, tc.images, m.Images)
		require.Empty(t, m.Command)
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

func TestRichTextAddressDoesNotHideTheSelectedPicture(t *testing.T) {
	for _, tc := range []struct {
		name, fields, want string
	}{
		{"selection", `"msgtype":"richText","atUsers":[{"userId":"bot"}],"content":{"richText":[{"text":"@售后机器人"},{"text":"第二张"}]}`, "第二张"},
		{"markdown", `"msgtype":"markdown","isInAtList":true,"text":{"content":"@售后机器人\n图二"}`, "图二"},
		{"fields", `"msgtype":"richText","isInAtList":true,"richText":{"content":[{"text":"@售后机器人"},{"text":"5.2.4sp7网关"},{"type":"picture","downloadCode":"image"}]}`, "5.2.4sp7网关"},
		{"not-a-command", `"msgtype":"richText","isInAtList":true,"richText":{"content":"@售后机器人\n/clear"}`, "/clear"},
		{"unverified", `"msgtype":"richText","content":{"text":"@售后机器人\n第二张"}`, "@售后机器人\n第二张"},
		{"several-mentions", `"msgtype":"richText","isInAtList":true,"atUsers":[{"userId":"bot"},{"userId":"other"}],"content":{"text":"@其他人\n第二张"}`, "@其他人\n第二张"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ParseSupportMessage(supportRaw(tc.fields), "org")
			require.NoError(t, err)
			require.Equal(t, tc.want, m.Text)
			require.Empty(t, m.Command)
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

func TestSupportReplyRejectsConflictingSources(t *testing.T) {
	for _, tc := range []struct{ name, fields string }{
		{"same layer", `"originalMsgId":"accepted","repliedMsg":{"msgId":"other","senderId":"bot"}`},
		{"outer id", `"originalMsgId":"accepted","content":{"repliedMsg":{"msgId":"other","senderId":"bot"}}`},
		{"split identity", `"originalMsgId":"accepted","content":{"repliedMsg":{"senderId":"bot"}}`},
		{"late id", `"repliedMsg":{"msgId":"accepted","senderId":"bot"},"content":{"originalMsgId":"other"}`},
		{"different senders", `"repliedMsg":{"msgId":"accepted","senderId":"user"},"content":{"repliedMsg":{"msgId":"accepted","senderId":"bot"}}`},
		{"different staff", `"repliedMsg":{"msgId":"accepted","senderStaffId":"user"},"content":{"repliedMsg":{"msgId":"accepted","senderStaffId":"bot"}}`},
		{"different sender fields", `"repliedMsg":{"msgId":"accepted","senderId":"user"},"content":{"repliedMsg":{"msgId":"accepted","senderStaffId":"bot"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := supportRaw(`"msgtype":"text","isInAtList":true,"text":{"content":"/clear"},` + tc.fields)
			got, err := ParseSupportMessage(raw, "org")
			require.NoError(t, err)
			require.True(t, got.Quoted)
			require.False(t, got.ReplyToBot)
			require.Empty(t, got.QuotedID)
			require.Empty(t, got.Command)
			require.Equal(t, "/clear", got.Text)
		})
	}
}

func TestSupportReplyKeepsVerifiedMetadataTogether(t *testing.T) {
	for _, tc := range []struct{ name, fields, id string }{
		{"message", `"repliedMsg":{"msgId":"r1","senderId":"bot"}`, "r1"},
		{"text", `"text":{"originalMsgId":"r1","repliedMsg":{"senderStaffId":"bot"}}`, "r1"},
		{"separate namespaces", `"content":{"repliedMsg":{"msgId":"r1","senderId":"opaque-id","senderStaffId":"bot"}}`, "r1"},
		{"matching copies", `"originalMsgId":"r1","text":{"repliedMsg":{"msgId":"r1","senderId":"bot"}},"content":{"repliedMsg":{"msgId":"r1","senderId":"bot"}}`, "r1"},
		{"sender only", `"text":{"isReplyMsg":true,"repliedMsg":{"senderId":"bot"}}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSupportMessage(supportRaw(`"msgtype":"text",`+tc.fields), "org")
			require.NoError(t, err)
			require.True(t, got.Quoted)
			require.True(t, got.ReplyToBot)
			require.Equal(t, tc.id, got.QuotedID)
		})
	}
}

func TestSupportReplyProcessKey(t *testing.T) {
	for _, tc := range []struct {
		name, fields, id, key string
		replyToBot            bool
	}{
		{"top-level key without sender", `"originalProcessQueryKey":"key"`, "", "key", false},
		{"text envelope", `"text":{"originalProcessQueryKey":"key","repliedMsg":{"senderId":"bot"}}`, "", "key", true},
		{"content envelope", `"content":{"originalProcessQueryKey":"key","repliedMsg":{"msgId":"r1","senderId":"bot"}}`, "r1", "key", true},
		{"replied message", `"text":{"repliedMsg":{"processQueryKey":"key","senderStaffId":"bot"}}`, "", "key", true},
		{"matching copies", `"originalProcessQueryKey":"key","text":{"repliedMsg":{"processQueryKey":"key","msgId":"r1","senderId":"bot"}},"content":{"originalProcessQueryKey":"key"}`, "r1", "key", true},
		{"foreign sender", `"repliedMsg":{"msgId":"r1","processQueryKey":"key","senderId":"other"}`, "r1", "key", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSupportMessage(supportRaw(`"msgtype":"text",`+tc.fields), "org")
			require.NoError(t, err)
			require.True(t, got.Quoted)
			require.Equal(t, tc.replyToBot, got.ReplyToBot)
			require.Equal(t, tc.id, got.QuotedID)
			require.Equal(t, tc.key, got.QuotedProcessKey)
		})
	}
}

func TestSupportReplyRejectsConflictingProcessKeys(t *testing.T) {
	for _, tc := range []struct{ name, fields string }{
		{"same layer", `"originalProcessQueryKey":"key","repliedMsg":{"msgId":"r1","processQueryKey":"other","senderId":"bot"}`},
		{"different layers", `"originalProcessQueryKey":"key","content":{"repliedMsg":{"msgId":"r1","processQueryKey":"other","senderId":"bot"}}`},
		{"split identity", `"originalProcessQueryKey":"key","content":{"repliedMsg":{"senderId":"bot"}}`},
		{"id conflict", `"originalMsgId":"r1","text":{"repliedMsg":{"msgId":"r2","processQueryKey":"key","senderId":"bot"}}`},
		{"sender conflict", `"repliedMsg":{"msgId":"r1","processQueryKey":"key","senderId":"other"},"content":{"repliedMsg":{"msgId":"r1","processQueryKey":"key","senderId":"bot"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSupportMessage(supportRaw(`"msgtype":"text","isInAtList":true,`+tc.fields), "org")
			require.NoError(t, err)
			require.True(t, got.Quoted)
			require.False(t, got.ReplyToBot)
			require.Empty(t, got.QuotedID)
			require.Empty(t, got.QuotedProcessKey)
		})
	}
}

func TestSupportReplyIgnoresProcessKeyInMessageContent(t *testing.T) {
	got, err := ParseSupportMessage(supportRaw(`"msgtype":"richText","content":{"richText":[{"type":"text","text":"originalProcessQueryKey:key","originalProcessQueryKey":"key"}]}`), "org")
	require.NoError(t, err)
	require.False(t, got.Quoted)
	require.False(t, got.ReplyToBot)
	require.Empty(t, got.QuotedID)
	require.Empty(t, got.QuotedProcessKey)
}

func TestSupportReplyExtractsVerifiedQuotedCardToken(t *testing.T) {
	const token = "WNQ-0123456789abcdef0123456789abcdef"
	const card = `[{"elementType":"LIST","children":[{"elementType":"RICHTEXT","children":[
		{"elementType":"TEXT","value":"一段不能进入模型的引用正文"}]},
		{"elementType":"RICHTEXT","children":[{"elementType":"TEXT","value":"回复关联"},
		{"elementType":"TEXT","value":"码：WNQ-0123456789abcdef"},{"elementType":"TEXT","value":"0123456789abcdef"}]}]}]`
	got, err := ParseSupportMessage(supportRaw(`"msgtype":"text","text":{"content":"继续"},"content":{"repliedMsg":{"msgId":"old","msgType":"interactiveCard","senderId":"bot","content":{"cardContent":`+card+`}}}`), "org")
	require.NoError(t, err)
	require.True(t, got.Quoted)
	require.True(t, got.ReplyToBot)
	require.Equal(t, "old", got.QuotedID)
	require.Equal(t, token, got.QuotedCardToken)
	require.Equal(t, "继续", got.Text)
	require.Empty(t, got.QuotedText)
}

func TestSupportReplyExtractsHiddenQuotedCardToken(t *testing.T) {
	const token = "WNQ-0123456789abcdef0123456789abcdef"
	encoded := []rune(ingress.EncodeCardQuoteToken(token))
	require.NotEmpty(t, encoded)
	first, err := json.Marshal("已核实的回答。 " + string(encoded[:19]))
	require.NoError(t, err)
	second, err := json.Marshal(string(encoded[19:]))
	require.NoError(t, err)
	card := `[{"elementType":"LIST","children":[{"elementType":"RICHTEXT","children":[{"elementType":"TEXT","value":` + string(first) + `},{"elementType":"TEXT","value":` + string(second) + `}]}]}]`
	got, err := ParseSupportMessage(supportRaw(`"msgtype":"text","text":{"content":"继续"},"content":{"repliedMsg":{"msgId":"old","msgType":"interactiveCard","senderId":"bot","content":{"cardContent":`+card+`}}}`), "org")
	require.NoError(t, err)
	require.True(t, got.Quoted)
	require.True(t, got.ReplyToBot)
	require.Equal(t, "old", got.QuotedID)
	require.Equal(t, token, got.QuotedCardToken)
	require.Equal(t, "继续", got.Text)
	require.Empty(t, got.QuotedText)
}

func TestSupportReplyRejectsInvalidOrUntrustedCardTokens(t *testing.T) {
	const marker = "回复关联码：WNQ-0123456789abcdef0123456789abcdef"
	const other = "回复关联码：WNQ-abcdef0123456789abcdef0123456789"
	card := func(value string) string {
		raw, err := json.Marshal(value)
		require.NoError(t, err)
		return `[{"elementType":"RICHTEXT","children":[{"elementType":"TEXT","value":` + string(raw) + `}]}]`
	}
	quote := func(sender, kind, body string) string {
		return `{"msgId":"old","msgType":"` + kind + `","senderId":"` + sender + `","content":{"cardContent":` + body + `}}`
	}
	for _, tc := range []struct {
		name, fields string
	}{
		{"current text", `"text":{"content":"` + marker + `"}`},
		{"current card", `"content":{"cardContent":` + card(marker) + `}`},
		{"foreign sender", `"content":{"repliedMsg":` + quote("other", "interactiveCard", card(marker)) + `}`},
		{"unverified sender", `"content":{"repliedMsg":` + quote("", "interactiveCard", card(marker)) + `}`},
		{"wrong quote type", `"content":{"repliedMsg":` + quote("bot", "text", card(marker)) + `}`},
		{"non-text element", `"repliedMsg":` + quote("bot", "interactiveCard", `[{"elementType":"IMAGE","value":"`+marker+`"}]`)},
		{"separate blocks", `"repliedMsg":` + quote("bot", "interactiveCard", `[{"elementType":"RICHTEXT","children":[{"elementType":"TEXT","value":"回复关联码："}]},{"elementType":"RICHTEXT","children":[{"elementType":"TEXT","value":"WNQ-0123456789abcdef0123456789abcdef"}]}]`)},
		{"overlong token", `"repliedMsg":` + quote("bot", "interactiveCard", card(marker+"a"))},
		{"malformed marker", `"repliedMsg":` + quote("bot", "interactiveCard", card(marker+"\n回复关联码：WNQ-no"))},
		{"multiple distinct markers", `"repliedMsg":` + quote("bot", "interactiveCard", card(marker+"\n"+other))},
		{"hidden and visible conflict", `"repliedMsg":` + quote("bot", "interactiveCard", card(marker+ingress.EncodeCardQuoteToken("WNQ-abcdef0123456789abcdef0123456789")))},
		{"hidden marker truncated", `"repliedMsg":` + quote("bot", "interactiveCard", card(strings.TrimSuffix(ingress.EncodeCardQuoteToken("WNQ-0123456789abcdef0123456789abcdef"), "\u2063")))},
		{"hidden foreign sender", `"repliedMsg":` + quote("other", "interactiveCard", card(ingress.EncodeCardQuoteToken("WNQ-0123456789abcdef0123456789abcdef")))},
		{"conflicting copies", `"repliedMsg":` + quote("bot", "interactiveCard", card(marker)) + `,"content":{"repliedMsg":` + quote("bot", "interactiveCard", card(other)) + `}`},
		{"conflicting quote identities", `"originalMsgId":"other","repliedMsg":` + quote("bot", "interactiveCard", card(marker))},
		{"conflicting sender copies", `"repliedMsg":` + quote("bot", "interactiveCard", card(marker)) + `,"content":{"repliedMsg":` + quote("other", "interactiveCard", card(marker)) + `}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSupportMessage(supportRaw(`"msgtype":"text",`+tc.fields), "org")
			require.NoError(t, err)
			require.Empty(t, got.QuotedCardToken)
		})
	}
}

func TestQuotedCardTokenParserBounds(t *testing.T) {
	const marker = `{"elementType":"TEXT","value":"回复关联码：WNQ-0123456789abcdef0123456789abcdef"}`
	for _, raw := range []string{
		"[" + strings.Repeat(`{"elementType":"LIST","children":[`, 30) + marker + strings.Repeat("]}", 30) + "]",
		"[" + strings.Repeat(`{"elementType":"TEXT","value":""},`, 1024) + marker + "]",
		`[{"elementType":"TEXT","value":"` + strings.Repeat("a", 65*1024) + `"},` + marker + "]",
	} {
		token, valid := quotedCardToken(json.RawMessage(raw))
		require.False(t, valid)
		require.Empty(t, token)
	}
}

func TestSupportStreamWrappedRichTextKeepsCurrentPicturesAndVerifiedMentions(t *testing.T) {
	var received []ingress.Message
	client := NewSupportLongConnClient("app", "secret", "org", func(_ context.Context, m ingress.Message) error {
		received = append(received, m)
		return nil
	})
	handle, err := client.streamClient.GetHandler(utils.SubscriptionTypeKCallback, payload.BotMessageCallbackTopic)
	require.NoError(t, err)
	const fields = `"msgtype":"richText","robotCode":"app","atUsers":[{"userId":"bot"}],
		"richText":{"content":[
			{"msgType":"at","content":"其他人"},{"msgType":"text","content":"第一台"},
			{"msgType":"picture"},{"msgType":"text","content":"第二台"},
			{"msgType":"picture","pictureDownloadCode":"preview","downloadCode":"full"}]},
		"content":{"richText":[{"text":"重复的旧正文"}],"isReplyMsg":true,
			"repliedMsg":{"msgId":"old","senderId":"other","msgType":"richText","content":{"richText":{"content":[
				{"msgType":"text","content":"/clear"},{"type":"picture","downloadCode":"quoted"}]}}}}`
	frame := &payload.DataFrame{Data: string(supportRaw(fields))}
	ack, err := handle(t.Context(), frame)
	require.NoError(t, err)
	require.Equal(t, payload.DataFrameResponseStatusCodeKOK, ack.Code)
	require.Len(t, received, 1)
	m := received[0]
	require.Equal(t, "第一台\n第二台", m.Text)
	require.Equal(t, []ingress.Image{{Number: 1}, {Number: 2, Code: "full"}}, m.Images)
	require.True(t, m.Mentioned)
	require.True(t, m.Quoted)
	require.False(t, m.ReplyToBot)
	require.Equal(t, "/clear", m.QuotedText)
	require.Equal(t, []ingress.Image{{Number: 1, Code: "quoted"}}, m.QuotedImages)
	require.Empty(t, m.Command)

	// A visible @ token cannot authorize another user's callback.
	frame.Data = string(supportRaw(strings.Replace(fields, `"userId":"bot"`, `"userId":"other"`, 1)))
	_, err = handle(t.Context(), frame)
	require.NoError(t, err)
	frame.Data = string(supportRaw(strings.Replace(fields, `"robotCode":"app"`, `"robotCode":"other"`, 1)))
	_, err = handle(t.Context(), frame)
	require.ErrorIs(t, err, ErrSupportMessage)
	frame.Data = strings.Replace(string(supportRaw(fields)), `"senderCorpId":"org"`, `"senderCorpId":"other"`, 1)
	_, err = handle(t.Context(), frame)
	require.ErrorIs(t, err, ErrSupportIdentity)
	require.Len(t, received, 1)
}

func TestSupportRichTextVariantsNeverExecuteCommands(t *testing.T) {
	for _, fields := range []string{
		`"richText":{"content":[{"msgType":"at","content":"其他人"},{"msgType":"text","content":"/clear"}]}`,
		`"content":{"richText":{"content":[{"type":"text","text":"/clear"}]}}`,
		`"richText":"/clear"`,
		`"richText":{"content":"/clear"}`,
		`"richText":{"content":{"text":"/clear"}}`,
		`"text":{"content":"/clear","isReplyMsg":true,"repliedMsg":{"content":{"richText":"其他人的原文"}}}`,
	} {
		got, err := ParseSupportMessage(supportRaw(`"msgtype":"text","isInAtList":true,`+fields), "org")
		require.NoError(t, err, fields)
		require.Equal(t, "/clear", got.Text)
		require.Empty(t, got.Command)
	}
	_, err := ParseSupportMessage(supportRaw(`"msgtype":"text","isInAtList":true,"text":{"content":"/clear"},"richText":{"content":false}`), "org")
	require.ErrorIs(t, err, ErrSupportMessage)
}
