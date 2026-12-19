package aftersales

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only a definitively unsent notification can release its ordinary segment.
// The unique ordinary task and ownership change commit with the receipt.
func splitReply(tx *gorm.DB, d *dispatch, receipt Confirmation) error {
	if d.Kind != "escalation" || d.out.Joint || receipt.Status != "failed" && receipt.Status != "blocked" {
		return nil
	}
	switch receipt.Reason {
	case "roster_unavailable", "message_limit", "rejected", "":
	default:
		return nil
	}
	if !d.WithReply && d.out.Body != "" {
		return nil
	}
	reply := task{ID: uuid.NewString(), TurnID: d.TurnID, Kind: "reply", Target: "ordinary", Status: "pending", WithReply: d.WithReply, FallbackFor: d.Target, DecisionRevision: d.DecisionRevision}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&reply).Error; err != nil {
		return err
	}
	return tx.Model(&task{}).Where("id=?", d.ID).Update("with_reply", false).Error
}

func (s *Service) finishDelivery(ctx context.Context, d *dispatch, c Confirmation) (err error) {
	defer func() {
		status := c.Status
		if err != nil {
			status = "commit_failed"
		}
		s.observe(d.turn, time.Time{}, Diagnostic{Stage: "delivery", Outcome: status})
	}()
	return s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Keep the same order as intake, roster edits and channel disable.
		bindingErr := s.check(tx, false)
		if bindingErr != nil && !errors.Is(bindingErr, ErrBinding) {
			return bindingErr
		}
		var st session
		if err := lock(tx).Where("id=?", d.turn.StateID).Take(&st).Error; err != nil {
			return err
		}
		var t turn
		if err := lock(tx).Where("id=?", d.TurnID).Take(&t).Error; err != nil {
			return err
		}
		current := bindingErr == nil && t.SessionEpoch == st.SessionEpoch && t.Status != "cancelled"
		r := d.match(tx).Updates(map[string]any{"status": c.Status, "message_id": c.MessageID, "reason": c.Reason})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected == 0 {
			// A timeout, manual review or a newer attempt already won. Never
			// rewrite that receipt or activate an old question from a late response.
			if c.Status == "unknown" || c.Status == "cancelled" {
				return nil
			}
			if err := d.attempt(tx).Update("late_status", c.Status).Error; err != nil {
				return err
			}
			if c.Status == "sent" {
				return tx.Model(&task{}).Where("id=? AND status IN ('pending','failed','review_failed')", d.ID).Updates(map[string]any{"status": "blocked", "reason": "conflicting_receipt"}).Error
			}
			return nil
		}
		if err := d.attempt(tx).Updates(map[string]any{"status": c.Status, "reason": c.Reason, "finished_ms": s.now(), "message_id": c.MessageID}).Error; err != nil {
			return err
		}
		from := "sending"
		if d.Status == "review_sent" || d.Status == "review_failed" {
			from = "unknown"
		}
		if err := setMatters(tx, d.ID, from, c.Status); err != nil {
			return err
		}
		if !current {
			return nil
		}
		if err := splitReply(tx, d, c); err != nil {
			return err
		}
		if c.Status == "sent" && d.WithReply && d.out.Next != nil {
			var later int64
			if err := tx.Model(&turn{}).Where("state_id=? AND session_epoch=? AND seq>? AND kind='question' AND status NOT IN ('queued','ignored')", t.StateID, t.SessionEpoch, t.Seq).Count(&later).Error; err != nil {
				return err
			}
			if later == 0 {
				d.out.Next.ReplyID = c.MessageID
				d.out.Next.AskedAt = s.now()
				value, err := s.seal(d.out.Next)
				if err != nil {
					return err
				}
				if err := tx.Model(&st).Update("context_cipher", value).Error; err != nil {
					return err
				}
			}
		}
		// One product's receipt cannot close another product's queue entry.
		var jobs []task
		if err := tx.Where("turn_id=?", t.ID).Find(&jobs).Error; err != nil {
			return err
		}
		state := "sent"
		for _, j := range jobs {
			// The receipt for a blocked registration is separate from the
			// event. Its own result must not mask or freeze the event.
			if j.Kind == "control" && j.Target == "registration" {
				continue
			}
			switch j.Status {
			case "pending", "sending", "review_sent", "review_failed":
				return nil
			case "unknown":
				state = "unknown"
			case "blocked", "failed":
				if state != "unknown" {
					state = j.Status
				}
			}
		}
		updates := map[string]any{"status": state}
		if state == "sent" || s.cfg.CorpID == "" {
			updates["input_cipher"], updates["result_cipher"] = "", ""
		}
		return tx.Model(&turn{}).Where("id=? AND status<>'cancelled'", t.ID).Updates(updates).Error
	})
}
