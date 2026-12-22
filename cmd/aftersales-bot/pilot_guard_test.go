package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPilotGuardsVerifyStreamIdentityAndSingleExactNotification(t *testing.T) {
	const challenge = "0123456789abcdef0123456789abcdef"
	config := pilotConfig{bot: "example-app", corp: "example-corp", chat: "example-room", sender: "example-operator", challenge: challenge, staff: "demo-a,demo-b,demo-a"}
	gate := config.gate()
	require.NotNil(t, gate)
	require.Equal(t, []string{"demo-a", "demo-b"}, gate.staff)
	for _, bad := range []string{"", "demo-a,", "demo-a,all", "@demo", "a,b,c,d"} {
		invalid := config
		invalid.staff = bad
		require.Nil(t, invalid.gate())
	}
	invalid := config
	invalid.challenge = "short"
	require.Nil(t, invalid.gate())
	now := time.Now()
	raw, _ := json.Marshal(map[string]any{
		"conversationType": "2", "conversationId": config.chat, "msgId": "test-id", "createAt": now.UnixMilli(),
		"senderCorpId": config.corp, "senderStaffId": config.sender, "robotCode": config.bot, "isInAtList": true,
		"msgtype": "text", "text": map[string]string{"content": "NSAG 联调测试，无需处理 " + challenge},
		"sessionWebhook": "offline-fixture", "sessionWebhookExpiredTime": now.Add(time.Minute).UnixMilli(),
	})
	msg, err := dingtalk.ParseSupportMessage(raw, config.corp)
	require.NoError(t, err)
	for _, reject := range []func(*ingress.Message){
		func(m *ingress.Message) { m.UserID = "other" },
		func(m *ingress.Message) { m.ChatID = "other" },
		func(m *ingress.Message) { m.RobotCode = "other" },
		func(m *ingress.Message) { m.Text += "!" },
		func(m *ingress.Message) { m.Mentioned = false },
		func(m *ingress.Message) { m.CreatedAt -= 600000 },
		func(m *ingress.Message) { m.WebhookExpiry = 0 },
		func(m *ingress.Message) { m.Quoted = true },
		func(m *ingress.Message) { m.Images = []ingress.Image{{Number: 1}} },
	} {
		candidate := msg
		reject(&candidate)
		require.False(t, gate.accept(&candidate))
	}
	actual := msg
	require.True(t, gate.accept(&actual))
	require.False(t, strings.Contains(actual.Text, challenge))
	require.False(t, gate.accept(&msg))
	d := dingtalk.SupportDelivery{
		Text:    "**NSAG · 需要研发协助**\n\n**现象** 联调测试，无需处理\n\n**请协助** 仅验证提醒，无需操作\n\n**关联记录**\n\n" + uuid.NewString(),
		Webhook: msg.Webhook, WebhookExpiry: msg.WebhookExpiry,
		AtUserIDs: []string{"demo-b", "demo-a"}, MaxBytes: 4096, MaxMentions: 2,
	}
	for _, reject := range []func(*dingtalk.SupportDelivery){
		func(d *dingtalk.SupportDelivery) { d.Webhook = "changed" },
		func(d *dingtalk.SupportDelivery) { d.WebhookExpiry++ },
		func(d *dingtalk.SupportDelivery) { d.Text += "!" },
		func(d *dingtalk.SupportDelivery) { d.Text = "ordinary" },
		func(d *dingtalk.SupportDelivery) { d.AtUserIDs = nil },
		func(d *dingtalk.SupportDelivery) { d.AtUserIDs = []string{"demo-a", "demo-a"} },
		func(d *dingtalk.SupportDelivery) { d.AtUserIDs = []string{"demo-a", "other"} },
	} {
		candidate := d
		reject(&candidate)
		require.False(t, gate.allow(candidate))
	}
	require.True(t, gate.allow(d))
	require.False(t, gate.allow(d))
}
