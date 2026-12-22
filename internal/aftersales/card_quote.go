package aftersales

import (
	"context"
	"crypto/hmac"
	"errors"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"gorm.io/gorm"
)

// DingTalk quote callbacks may supply the carrier ID as the original process
// query key, or render the authenticated marker in their quoted card tree.
// Bind the actual quoted message ID to the prior context for this execution
// only after proving that a reference belongs to its last delivered reply.
func (s *Service) bindCardQuote(ctx context.Context, t turn, m ingress.Message, prior *conversation) {
	if !m.Quoted || !m.ReplyToBot || prior.ReplyID != "" || prior.AcceptedSeq <= 0 {
		return
	}
	observe := func(outcome string) {
		s.observe(t, time.Time{}, Diagnostic{Stage: "quote_card_reference", Outcome: outcome})
	}
	if m.QuotedProcessKey == "" && m.QuotedCardToken == "" {
		observe("missing_key")
		return
	}
	if m.QuotedID == "" || prior.AcceptedSeq >= t.Seq || prior.Revision != t.BindingRevision {
		observe("other_card")
		return
	}
	var card struct {
		TurnID, CarrierID string
	}
	err := s.cfg.DB.WithContext(ctx).Table("support_progress_cards c").
		Joins("JOIN support_turns p ON p.id=c.turn_id").
		Select("c.turn_id, c.carrier_id").
		Where("c.status='answered' AND c.carrier_id<>''").
		Where("p.tenant_id=? AND p.platform=? AND p.channel_id=? AND p.chat_id=? AND p.bot_identity=? AND p.binding_revision=?",
			t.TenantID, t.Platform, t.ChannelID, t.ChatID, t.BotIdentity, t.BindingRevision).
		Where("p.state_id=? AND p.session_epoch=? AND p.seq=? AND p.kind='question' AND p.status='sent'", t.StateID, t.SessionEpoch, prior.AcceptedSeq).
		Where(`EXISTS (SELECT 1 FROM support_delivery_tasks d
            JOIN support_delivery_attempts a ON a.task_id=d.id AND a.attempt_no=d.attempt_no AND a.decision_revision=d.decision_revision
            WHERE d.turn_id=p.id AND d.kind='reply' AND d.target='ordinary' AND d.with_reply=?
              AND d.status='sent' AND a.status='sent' AND a.handed_ms>0)`, true).
		Take(&card).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		observe("other_card")
		return
	}
	if err != nil {
		observe("unavailable")
		return
	}
	if m.QuotedProcessKey != "" && m.QuotedProcessKey != card.CarrierID {
		observe("other_card")
		return
	}
	if m.QuotedCardToken != "" && !hmac.Equal([]byte(m.QuotedCardToken), []byte(ingress.CardQuoteToken(s.cfg.Key, card.TurnID))) {
		observe("other_card")
		return
	}
	prior.ReplyID = m.QuotedID
	if m.QuotedProcessKey != "" {
		observe("verified")
	} else {
		observe("verified_token")
	}
}
