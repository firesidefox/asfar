package aftersales

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ProgressCard tracks the external card independently of the formal delivery
// attempt. A durable reservation prevents a second creation after a restart.
type ProgressCard struct {
	TurnID    string
	Template  string
	AtUserIDs []string
	Status    string
	CarrierID string
	UpdatedMS int64
}

type progressCardRow struct {
	TurnID, Template, AtUserIDsCipher, Status, CarrierID string
	UpdatedMS                                            int64
}

func (progressCardRow) TableName() string { return "support_progress_cards" }

func (s *Service) progressCard(r progressCardRow) (ProgressCard, error) {
	c := ProgressCard{TurnID: r.TurnID, Template: r.Template, Status: r.Status, CarrierID: r.CarrierID, UpdatedMS: r.UpdatedMS}
	if err := s.read(r.AtUserIDsCipher, &c.AtUserIDs); err != nil {
		return ProgressCard{}, err
	}
	return c, nil
}

func (s *Service) progressCardScope(db *gorm.DB) *gorm.DB {
	return db.Model(&progressCardRow{}).Where("turn_id IN (?)", s.progressQuestionScope(db).Select("id"))
}

// ProgressCards includes incomplete card lifecycles for reconciliation, and
// existing cards for active or explicitly tracked questions to prevent repeats.
func (s *Service) ProgressCards(ctx context.Context, trackedIDs []string) ([]ProgressCard, error) {
	db := s.cfg.DB.WithContext(ctx)
	if err := s.check(db, true); err != nil {
		return nil, err
	}
	active := s.progressQuestionScope(db).Select("id").Where("status IN ('queued','running','committed')")
	q := s.progressCardScope(db)
	if len(trackedIDs) == 0 {
		q = q.Where("(status IN ('creating','open','closing','answering') OR turn_id IN (?))", active)
	} else {
		q = q.Where("(status IN ('creating','open','closing','answering') OR turn_id IN (?) OR turn_id IN ?)", active, trackedIDs)
	}
	var rows []progressCardRow
	if err := q.Order("updated_ms, turn_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	cards := make([]ProgressCard, 0, len(rows))
	for _, row := range rows {
		card, err := s.progressCard(row)
		if err != nil {
			return nil, err
		}
		cards = append(cards, card)
	}
	return cards, nil
}

// ProgressCard looks up the card for one persisted question in this binding.
func (s *Service) ProgressCard(ctx context.Context, turnID string) (ProgressCard, bool, error) {
	db := s.cfg.DB.WithContext(ctx)
	if err := s.check(db, true); err != nil {
		return ProgressCard{}, false, err
	}
	var row progressCardRow
	err := s.progressCardScope(db).Where("turn_id=?", turnID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ProgressCard{}, false, nil
	}
	if err != nil {
		return ProgressCard{}, false, err
	}
	card, err := s.progressCard(row)
	return card, err == nil, err
}

// ReserveProgressCard permits exactly one creation attempt for an active
// question and binds the actual initial mention recipients to the card.
func (s *Service) ReserveProgressCard(ctx context.Context, turnID, template string, ids []string) (bool, error) {
	if turnID == "" || strings.TrimSpace(template) == "" || len(template) > 255 {
		return false, ErrInput
	}
	var reserved bool
	err := s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.check(tx, true); err != nil {
			return err
		}
		var question turn
		err := lock(s.progressQuestionScope(tx)).Where("id=? AND status IN ('queued','running','committed')", turnID).
			Select("id, chat_id, status, input_cipher").Take(&question).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if s.cfg.CorpID != "" {
			if _, err := s.group(tx, question.ChatID); err != nil {
				if errors.Is(err, roster.ErrGroup) {
					return nil
				}
				return err
			}
		}
		if question.Status == "committed" {
			// A fast answer may reach its first sender before the progress
			// poller sees it. Never create a fresh card after an earlier handoff
			// or during a delivery retry.
			var attempts []struct {
				AttemptNo, HandedMS int64
				Status, TaskStatus  string
			}
			if err := tx.Table("support_delivery_attempts a").
				Select("a.attempt_no, a.handed_ms, a.status, d.status AS task_status").
				Joins("JOIN support_delivery_tasks d ON a.task_id=d.id").Where("d.turn_id=?", turnID).Find(&attempts).Error; err != nil {
				return err
			}
			handed := 0
			for _, a := range attempts {
				if a.AttemptNo > 1 || a.HandedMS > 0 && (a.Status != "sending" || a.TaskStatus != "sending") {
					return nil
				}
				if a.HandedMS > 0 {
					handed++
				}
			}
			if handed > 1 {
				return nil
			}
		}
		verified := s.progressRecipients(question.InputCipher)
		seen := make(map[string]bool, len(ids))
		for _, id := range ids {
			if !validCollaborationID(id) || seen[id] || !slices.Contains(verified, id) {
				return ErrInput
			}
			seen[id] = true
		}
		cipher, err := s.seal(ids)
		if err != nil {
			return err
		}
		row := progressCardRow{TurnID: turnID, Template: template, AtUserIDsCipher: cipher, Status: "creating", UpdatedMS: s.now()}
		r := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		reserved = r.RowsAffected == 1
		return r.Error
	})
	return reserved && err == nil, err
}

// AdvanceProgressCard durably records the handoff boundaries. In particular,
// answering means a formal answer may already have reached the card and an
// ordinary reply must not be sent solely because that outcome is uncertain.
func (s *Service) AdvanceProgressCard(ctx context.Context, turnID, from, to, carrierID string) (bool, error) {
	if !validProgressCardTransition(from, to) || len(carrierID) > 256 {
		return false, ErrInput
	}
	var advanced bool
	err := s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.check(tx, true); err != nil {
			return err
		}
		q := s.progressCardScope(tx).Where("turn_id=? AND status=?", turnID, from)
		updates := map[string]any{"status": to, "updated_ms": s.now()}
		if carrierID != "" {
			q = q.Where("(carrier_id='' OR carrier_id=?)", carrierID)
			updates["carrier_id"] = carrierID
		}
		r := q.Updates(updates)
		advanced = r.RowsAffected == 1
		return r.Error
	})
	return advanced && err == nil, err
}

func validProgressCardTransition(from, to string) bool {
	switch from {
	case "creating":
		return to == "open" || to == "failed" || to == "closing"
	case "open":
		return to == "closing" || to == "answering"
	case "closing":
		return to == "closed" || to == "failed"
	case "answering":
		return to == "answered" || to == "closing" || to == "unconfirmed"
	}
	return false
}
