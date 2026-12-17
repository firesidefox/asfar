package main

import (
	"context"
	"errors"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales"
	"github.com/Tencent/WeKnora/internal/im/dingtalk"
	"github.com/stretchr/testify/require"
)

func TestOriginalGroupDispatch(t *testing.T) {
	o := options{maxBytes: 512, maxMentions: 2}
	d := aftersales.Delivery{ProductID: "nsag", ChatID: "room", Webhook: "secret-url", Text: "请核对策略", AtUserIDs: []string{"a", "b"}}
	var calls int
	var receipt dingtalk.SupportReceipt
	send := o.sender(func(_ context.Context, req dingtalk.SupportDelivery) (dingtalk.SupportReceipt, error) {
		calls++
		require.Equal(t, d.Webhook, req.Webhook)
		require.Equal(t, d.Text, req.Text)
		require.ElementsMatch(t, d.AtUserIDs, req.AtUserIDs)
		if receipt.Status == "sent" {
			return receipt, nil
		}
		return receipt, errors.New("secret-upstream-error")
	})
	for _, status := range []string{"sent", "failed", "unknown"} {
		receipt = dingtalk.SupportReceipt{Status: status, MessageID: "m"}
		got := send(t.Context(), d)
		require.Equal(t, status, got.Status)
		require.NotContains(t, got.Reason, "secret")
	}
	require.Equal(t, 3, calls)
	for _, bad := range []aftersales.Delivery{
		{Text: "消息", ProductID: "nsag"},
		{Text: "消息", AtUserIDs: []string{"someone"}},
		{Text: "消息", ProductID: "nsag", AtUserIDs: []string{"a", "b", "c"}},
		{Text: "消息", Images: [][]byte{{42}}},
	} {
		require.Error(t, o.validateDelivery(bad))
		require.Equal(t, "blocked", send(t.Context(), bad).Status)
	}
	require.Equal(t, 3, calls)
	actual := o.sender(dingtalk.SendSupportReply)
	got := actual(t.Context(), d)
	require.Equal(t, "blocked", got.Status)
	require.Equal(t, "invalid_webhook", got.Reason)
}
