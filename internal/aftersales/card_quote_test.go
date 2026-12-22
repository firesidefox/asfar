package aftersales_test

import (
	"context"
	"testing"
	"time"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func deliverQuotedCard(t *testing.T, s *a.Service, turnID, carrier, cardStatus, messageID string) {
	t.Helper()
	worked, err := s.Deliver(t.Context(), func(ctx context.Context, d a.Delivery) a.Confirmation {
		require.Equal(t, turnID, d.TurnID)
		reserved, err := s.ReserveProgressCard(ctx, turnID, "template", nil)
		require.NoError(t, err)
		require.True(t, reserved)
		advanced, err := s.AdvanceProgressCard(ctx, turnID, "creating", "open", carrier)
		require.NoError(t, err)
		require.True(t, advanced)
		if cardStatus != "open" {
			advanced, err = s.AdvanceProgressCard(ctx, turnID, "open", "answering", "")
			require.NoError(t, err)
			require.True(t, advanced)
			advanced, err = s.AdvanceProgressCard(ctx, turnID, "answering", cardStatus, "")
			require.NoError(t, err)
			require.True(t, advanced)
		}
		return a.Confirmation{Status: "sent", MessageID: messageID}
	})
	require.NoError(t, err)
	require.True(t, worked)
}

func TestCardQuoteBindsOnlyConfirmedCurrentReply(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var calls []codex.Input
	var references, quotes []string
	c.Observe = func(d a.Diagnostic) {
		switch d.Stage {
		case "quote_card_reference":
			references = append(references, d.Outcome)
		case "quote_context":
			quotes = append(quotes, d.Outcome)
		}
	}
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls = append(calls, in)
		return ask("fault_time", "故障发生在什么时候？"), nil
	})
	s := open(t, c)
	var otherUserToken string
	for _, tc := range []struct {
		name, cardStatus, processKey, receiptID, quotedID string
		referenceOutcome, quoteOutcome                    string
		token                                             string
		unverifiedSender, unconfirmedReceipt, expired     bool
	}{
		{name: "confirmed", cardStatus: "answered", processKey: "carrier-confirmed", quotedID: "actual-message", referenceOutcome: "verified", quoteOutcome: "verified"},
		{name: "other-user", cardStatus: "answered", processKey: "carrier-confirmed", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "wrong-key", cardStatus: "answered", processKey: "wrong", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "missing-key", cardStatus: "answered", quotedID: "actual-message", referenceOutcome: "missing_key", quoteOutcome: "missing_receipt"},
		{name: "missing-id", cardStatus: "answered", processKey: "carrier-missing-id", referenceOutcome: "other_card", quoteOutcome: "missing_reference"},
		{name: "sender", cardStatus: "answered", processKey: "carrier-sender", quotedID: "actual-message", unverifiedSender: true, quoteOutcome: "unverified_sender"},
		{name: "open", cardStatus: "open", processKey: "carrier-open", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "unconfirmed-card", cardStatus: "unconfirmed", processKey: "carrier-unconfirmed-card", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "unconfirmed-receipt", cardStatus: "answered", processKey: "carrier-unconfirmed-receipt", quotedID: "actual-message", unconfirmedReceipt: true, referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "ordinary-receipt", cardStatus: "answered", processKey: "carrier-ordinary-receipt", receiptID: "webhook-message", quotedID: "actual-message", quoteOutcome: "other_message"},
		{name: "expired", cardStatus: "answered", processKey: "carrier-expired", quotedID: "actual-message", expired: true, referenceOutcome: "verified", quoteOutcome: "stale"},
		{name: "token-confirmed", cardStatus: "answered", token: "current", quotedID: "actual-message", referenceOutcome: "verified_token", quoteOutcome: "verified"},
		{name: "token-other-user", cardStatus: "answered", token: "other", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "token-wrong", cardStatus: "answered", token: "wrong", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "token-foreign-key", cardStatus: "answered", token: "foreign", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "both-confirmed", cardStatus: "answered", token: "current", processKey: "carrier-both-confirmed", quotedID: "actual-message", referenceOutcome: "verified", quoteOutcome: "verified"},
		{name: "both-key-conflict", cardStatus: "answered", token: "current", processKey: "wrong", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "both-token-conflict", cardStatus: "answered", token: "wrong", processKey: "carrier-both-token-conflict", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "token-unconfirmed-card", cardStatus: "unconfirmed", token: "current", quotedID: "actual-message", referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "token-unconfirmed-receipt", cardStatus: "answered", token: "current", quotedID: "actual-message", unconfirmedReceipt: true, referenceOutcome: "other_card", quoteOutcome: "missing_receipt"},
		{name: "token-sender", cardStatus: "answered", token: "current", quotedID: "actual-message", unverifiedSender: true, quoteOutcome: "unverified_sender"},
		{name: "token-missing-id", cardStatus: "answered", token: "current", referenceOutcome: "other_card", quoteOutcome: "missing_reference"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls, references, quotes = nil, nil, nil
			accepted := receive(t, s, message("question-"+tc.name, tc.name, "NSAG 代理出现异常", 900))
			if tc.name == "confirmed" {
				otherUserToken = ingress.CardQuoteToken(c.Key, accepted.TurnID)
			}
			process(t, s)
			deliverQuotedCard(t, s, accepted.TurnID, "carrier-"+tc.name, tc.cardStatus, tc.receiptID)
			if tc.unconfirmedReceipt {
				require.NoError(t, c.DB.Exec(`UPDATE support_delivery_attempts SET status='unknown'
                    WHERE task_id IN (SELECT id FROM support_delivery_tasks WHERE turn_id=?)`, accepted.TurnID).Error)
			}
			m := message("quote-"+tc.name, tc.name, "今天上午十点", 1100)
			if tc.expired {
				m.CreatedAt += (11 * time.Minute).Milliseconds()
			}
			m.Quoted, m.ReplyToBot, m.QuotedID, m.QuotedProcessKey = true, !tc.unverifiedSender, tc.quotedID, tc.processKey
			switch tc.token {
			case "current":
				m.QuotedCardToken = ingress.CardQuoteToken(c.Key, accepted.TurnID)
			case "other":
				m.QuotedCardToken = otherUserToken
			case "wrong":
				m.QuotedCardToken = ingress.CardQuoteToken(c.Key, "nonexistent-turn")
			case "foreign":
				m.QuotedCardToken = ingress.CardQuoteToken([]byte("another channel's secret"), accepted.TurnID)
			}
			m.QuotedText = "不可信卡片内容"
			receive(t, s, m)
			process(t, s)
			d := deliver(t, s, "sent")
			if tc.referenceOutcome == "" {
				require.Empty(t, references)
			} else {
				require.Equal(t, []string{tc.referenceOutcome}, references)
			}
			require.Equal(t, []string{tc.quoteOutcome}, quotes)
			if tc.quoteOutcome == "verified" {
				require.Len(t, calls, 2)
				require.Contains(t, calls[1].Prompt, "previous_case")
				require.NotContains(t, calls[1].Prompt, m.QuotedText)
				if tc.processKey != "" {
					require.NotContains(t, calls[1].Prompt, tc.processKey)
				}
				if m.QuotedCardToken != "" {
					require.NotContains(t, calls[1].Prompt, m.QuotedCardToken)
				}
			} else {
				require.Len(t, calls, 1)
				require.Contains(t, d.Text, "原问题和补充信息")
			}
		})
	}
}

func TestCardQuoteRejectsOlderCardInSameSession(t *testing.T) {
	c := setup(t)
	c.ComposeGuidance = true
	c.Clock = func() time.Time { return time.UnixMilli(1000) }
	var calls int
	c.Runtime = runtimeFunc(func(context.Context, codex.Input) (codex.Result, error) {
		calls++
		return ask("fault_time", "故障发生在什么时候？"), nil
	})
	s := open(t, c)
	first := receive(t, s, message("older", "alice", "NSAG 代理出现异常", 900))
	process(t, s)
	deliverQuotedCard(t, s, first.TurnID, "older-card", "answered", "")
	second := receive(t, s, message("latest", "alice", "另一个问题，NSAG 登录异常", 1050))
	process(t, s)
	deliverQuotedCard(t, s, second.TurnID, "latest-card", "answered", "")
	m := message("quote-old", "alice", "今天上午十点", 1100)
	m.Quoted, m.ReplyToBot, m.QuotedID = true, true, "older-message"
	m.QuotedCardToken = ingress.CardQuoteToken(c.Key, first.TurnID)
	receive(t, s, m)
	process(t, s)
	require.Equal(t, 2, calls)
	require.Contains(t, deliver(t, s, "sent").Text, "原问题和补充信息")
}
