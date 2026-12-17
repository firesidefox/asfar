package aftersales

import (
	"context"
	"errors"

	"gorm.io/gorm"
)

type Delivery struct {
	TurnID    string   `json:"turn_id"`
	ChatID    string   `json:"chat_id"`
	MessageID string   `json:"source_message_id"`
	Text      string   `json:"text"`
	Images    [][]byte `json:"-"`
	Webhook   string   `json:"-"`
	Expiry    int64    `json:"-"`
}
type Confirmation struct {
	Status    string
	MessageID string
}
type Sender func(context.Context, Delivery) Confirmation

// Deliver claims one actual request. A missing response (even a crash after
// sending) is never permission to send the request again.
func (s *Service) Deliver(ctx context.Context, send Sender) (bool, error) {
	if send == nil {
		return false, ErrInput
	}
	var job task
	var t turn
	var out output
	var in input
	var invalid bool
	b := s.cfg.Binding
	err := s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.check(tx, false); err != nil {
			return err
		}
		err := tx.Model(&task{}).Select("support_delivery_tasks.*").
			Joins("JOIN support_turns t ON t.id=support_delivery_tasks.turn_id").
			Where(`t.tenant_id=? AND t.channel_id=? AND t.bot_identity=? AND t.binding_revision=? AND t.status='committed'
            AND (support_delivery_tasks.status='pending' OR (support_delivery_tasks.status='sending' AND started_ms<?))`,
				b.TenantID, b.ChannelID, "dingtalk:"+b.BotID, b.Revision, s.cfg.Clock().Add(-s.cfg.Timeout).UnixMilli()).
			Order("t.created_ms,t.seq").Take(&job).Error
		if err != nil {
			return err
		}
		if err := tx.Where("id=? AND status='committed'", job.TurnID).Take(&t).Error; err != nil {
			return err
		}
		var st session
		if err := lock(tx).Where("id=? AND session_epoch=? AND agent_id=?", t.StateID, t.SessionEpoch, b.AgentID).Take(&st).Error; err != nil {
			return err
		}
		if job.Status == "sending" {
			return nil
		} // abandoned attempt, reconcile as unknown
		if s.read(t.InputCipher, &in) != nil || s.read(t.ResultCipher, &out) != nil {
			invalid = true
			r := tx.Model(&task{}).Where("id=? AND status='pending'", job.ID).Update("status", "blocked")
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected != 1 {
				return gorm.ErrRecordNotFound
			}
			return tx.Model(&turn{}).Where("id=? AND status='committed'", t.ID).Update("status", "blocked").Error
		}
		job.AttemptNo++
		r := tx.Model(&task{}).Where("id=? AND status='pending'", job.ID).
			Updates(map[string]any{"status": "sending", "attempt_no": job.AttemptNo, "started_ms": s.now()})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if invalid {
		return true, ErrInput
	}
	receipt := Confirmation{Status: "unknown"}
	if job.Status == "pending" {
		if err := s.check(s.cfg.DB.WithContext(ctx), false); err != nil {
			return true, err
		}
		var n int64
		if err := s.cfg.DB.WithContext(ctx).Model(&turn{}).Where("id=? AND status='committed'", t.ID).Count(&n).Error; err != nil {
			return true, err
		}
		var images [][]byte
		for _, im := range out.Images {
			if im.Expires.After(s.cfg.Clock()) {
				images = append(images, im.Data)
			}
		}
		switch {
		case n == 0:
			receipt.Status = "cancelled"
		case out.Snapshot != "" && s.checkAgent(ctx) != nil:
			receipt.Status = "blocked"
		case len(images) != len(out.Images) || (out.Snapshot != "" && out.Snapshot != s.cfg.Snapshot):
			receipt.Status = "blocked"
		case in.Expiry > 0 && in.Expiry <= s.now():
			receipt.Status = "failed"
		default:
			receipt = send(ctx, Delivery{TurnID: t.ID, ChatID: t.ChatID, MessageID: t.SourceMessageID, Text: out.Body, Images: images, Webhook: in.Webhook, Expiry: in.Expiry})
			if receipt.Status != "sent" && receipt.Status != "failed" {
				receipt.Status = "unknown"
			}
		}
	}
	err = s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var st session
		if err := lock(tx).Where("id=?", t.StateID).Take(&st).Error; err != nil {
			return err
		}
		r := tx.Model(&task{}).Where("id=? AND status='sending' AND attempt_no=?", job.ID, job.AttemptNo).
			Updates(map[string]any{"status": receipt.Status, "message_id": receipt.MessageID})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return ErrStale
		}
		// Clearing/stopping in flight never erases the actual receipt or
		// restores an obsolete question, even if the channel accepted it.
		if st.SessionEpoch != t.SessionEpoch {
			return nil
		}
		r = tx.Model(&turn{}).Where("id=? AND status='committed'", t.ID).
			Updates(map[string]any{"status": receipt.Status, "input_cipher": "", "result_cipher": ""})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 || out.Next == nil || receipt.Status != "sent" {
			return nil
		}
		if err := s.check(tx, false); err != nil {
			if errors.Is(err, ErrBinding) {
				return nil
			}
			return err
		}
		out.Next.ReplyID = receipt.MessageID
		out.Next.AskedAt = s.now()
		cipher, err := s.seal(out.Next)
		if err != nil {
			return err
		}
		return tx.Model(&st).Update("context_cipher", cipher).Error
	})
	return true, err
}
