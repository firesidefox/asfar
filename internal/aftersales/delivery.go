package aftersales

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"gorm.io/gorm"
)

// ErrImageUnsupported means the channel cannot send approved reply images.
var ErrImageUnsupported = errors.New("image_unsupported")

// ErrInvalidWebhook stops preparation before media leaves the process.
var ErrInvalidWebhook = errors.New("invalid_webhook")

type Delivery struct {
	ProductID           string         `json:"product_id,omitempty"`
	AtUserIDs           []string       `json:"atUserIds,omitempty"`
	ReplyToUserID       string         `json:"-"` // Ordinary reply recipient; independent of the R&D roster.
	AskerName           string         `json:"-"` // Verified asker's display name for the reply card.
	CollaborationTarget string         `json:"-"`
	CollaborationUsers  []string       `json:"-"`
	TurnID              string         `json:"turn_id"`
	ChatID              string         `json:"chat_id"`
	MessageID           string         `json:"source_message_id"`
	QuestionPreview     string         `json:"-"` // Safe preview of the current question for its reply card.
	Text                string         `json:"text"`
	Composed            bool           `json:"-"` // Set only for checked guidance, never model-supplied.
	ComposedBody        string         `json:"-"` // Checked answer preceding a separate R&D or failure notice.
	Footer              string         `json:"footer,omitempty"`
	Images              [][]byte       `json:"-"`
	MediaIDs            []string       `json:"-"`
	Link                *PublishedLink `json:"-"`
	Webhook             string         `json:"-"`
	Expiry              int64          `json:"-"`
}
type Confirmation struct {
	Status, MessageID, Reason string
}
type Sender func(context.Context, Delivery) Confirmation

type attempt struct {
	TaskID                                                       string
	AttemptNo, DecisionRevision, StartedMS, HandedMS, FinishedMS int64
	Status, Reason, StaffJSON, MessageID, LateStatus             string
}

func (attempt) TableName() string { return "support_delivery_attempts" }

type dispatch struct {
	task
	turn turn
	out  output
	in   input
}

func (d *dispatch) match(tx *gorm.DB) *gorm.DB {
	return tx.Model(&task{}).Where("id=? AND decision_revision=? AND attempt_no=? AND status=?", d.ID, d.DecisionRevision, d.AttemptNo, d.Status)
}

func (d *dispatch) attempt(tx *gorm.DB) *gorm.DB {
	return tx.Model(&attempt{}).Where("task_id=? AND decision_revision=? AND attempt_no=?", d.ID, d.DecisionRevision, d.AttemptNo)
}

// A blocked notice may have a late acceptance. Its original message could
// also include the ordinary body. Check both at approval and at handoff.
const failedNoticeSQL = `notice.status IN ('failed','blocked') AND notice.reason <> 'conflicting_receipt'
 AND NOT EXISTS (SELECT 1 FROM support_delivery_attempts a WHERE a.task_id=notice.id
  AND a.decision_revision=notice.decision_revision AND (a.status='sent' OR a.late_status='sent'))`

func changed(r *gorm.DB) error {
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrStale
	}
	return nil
}

// Claim under the session lock. Reconciliation and abandoned sends never
// obtain a second delivery right. A retry requires an explicit admin action.
func (s *Service) claimDelivery(ctx context.Context) (dispatch, error) {
	var d dispatch
	b := s.cfg.Binding
	err := s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.check(tx, false); err != nil {
			return err
		}
		jobs := tx.Table("support_delivery_tasks d").Select("d.*").Joins("JOIN support_turns t ON t.id=d.turn_id")
		if s.cfg.OnlyChatID != "" {
			jobs = jobs.Where("t.chat_id=?", s.cfg.OnlyChatID)
		}
		err := jobs.
			Where(`t.tenant_id=? AND t.channel_id=? AND t.bot_identity=? AND t.binding_revision=? AND
    ((d.status='pending' AND t.status NOT IN ('cancelled','running','queued','ignored')) OR
     d.status IN ('review_sent','review_failed') OR (d.status='sending' AND d.started_ms<?))`,
				b.TenantID, b.ChannelID, "dingtalk:"+b.BotID, b.Revision, s.cfg.Clock().Add(-s.cfg.Timeout).UnixMilli()).
			Order("t.created_ms,t.seq,d.kind,d.target").Take(&d.task).Error
		if err != nil {
			return err
		}
		if err := tx.Where("id=?", d.TurnID).Take(&d.turn).Error; err != nil {
			return err
		}
		var st session
		if err := lock(tx).Where("id=? AND agent_id=?", d.turn.StateID, b.AgentID).Take(&st).Error; err != nil {
			return err
		}
		if err := lock(tx).Where("id=?", d.TurnID).Take(&d.turn).Error; err != nil {
			return err
		}
		if d.Status != "pending" {
			return nil
		}
		if d.turn.SessionEpoch != st.SessionEpoch || d.turn.Status == "cancelled" {
			return ErrStale
		}
		now := s.now()
		if err := changed(d.match(tx).Updates(map[string]any{"status": "sending", "attempt_no": d.AttemptNo + 1, "started_ms": now, "reason": ""})); err != nil {
			return err
		}
		d.AttemptNo++
		if err := setMatters(tx, d.ID, "pending", "sending"); err != nil {
			return err
		}
		return tx.Create(&attempt{TaskID: d.ID, AttemptNo: d.AttemptNo, StartedMS: now, DecisionRevision: d.DecisionRevision, Status: "sending"}).Error
	})
	return d, err
}

func setMatters(tx *gorm.DB, id, from, to string) error {
	return tx.Model(&matter{}).Where("event_id=? AND status=?", id, from).Update("status", to).Error
}

// Unlike a retry, a renewal has a different task ID. Check its parent
// under the same session lock as handed_ms, before granting delivery.
func (s *Service) stopConflictedRenewal(tx *gorm.DB, d *dispatch) (bool, error) {
	var prior duty.Registration
	err := tx.Table("support_matters replacement").
		Select("original.id AS matter_ref, original.event_id, original.object_ref, notice.target AS product_id, notice.reason AS status").
		Joins("JOIN support_matters original ON original.id=replacement.supersedes AND original.case_id=replacement.case_id").
		Joins("JOIN support_delivery_tasks notice ON notice.id=original.event_id").
		Where("replacement.event_id=? AND replacement.status='sending' AND notice.reason='conflicting_receipt'", d.ID).
		Limit(1).Find(&prior).Error
	if err != nil || prior.MatterRef == "" {
		return false, err
	}
	// Only the original should remain visible for follow-up questions.
	if err := changed(tx.Model(&matter{}).Where("id=? AND status='superseded'", prior.MatterRef).Update("status", "blocked")); err != nil {
		return false, err
	}
	if err := changed(tx.Model(&matter{}).Where("event_id=? AND supersedes=? AND status='sending'", d.ID, prior.MatterRef).Update("status", "superseded")); err != nil {
		return false, err
	}
	if d.AttemptNo > 1 {
		return true, nil // A retry must not replay the ordinary reply.
	}
	cipher, err := s.seal(output{Body: progress([]duty.Registration{prior}), Snapshot: d.out.Snapshot})
	if err != nil {
		return false, err
	}
	if err := changed(tx.Model(&turn{}).Where("id=?", d.TurnID).Update("result_cipher", cipher)); err != nil {
		return false, err
	}
	return true, enqueue(tx, d.turn)
}

func (s *Service) Deliver(ctx context.Context, send Sender) (bool, error) {
	if send == nil {
		return false, ErrInput
	}
	d, err := s.claimDelivery(ctx)
	if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrStale) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if d.Status == "sending" {
		// Timeout is not evidence that the provider rejected the request.
		return true, s.finishDelivery(ctx, &d, Confirmation{Status: "unknown", Reason: "receipt_unknown"})
	}
	if d.Status != "pending" {
		// Already handed out. A manual finding records history only; after
		// /clear private input may already have been removed.
		if s.read(d.turn.ResultCipher, &d.out) != nil {
			d.out = output{}
		}
		return true, s.finishDelivery(ctx, &d, Confirmation{Status: strings.TrimPrefix(d.Status, "review_")})
	}
	d.Status = "sending"
	if s.read(d.turn.InputCipher, &d.in) != nil || s.read(d.turn.ResultCipher, &d.out) != nil {
		return true, errors.Join(ErrInput, s.finishDelivery(ctx, &d, blocked("invalid_input")))
	}
	msg, receipt, err := s.prepareDelivery(ctx, &d)
	if err != nil {
		return true, err
	}
	if receipt.Status == "" {
		receipt = send(ctx, msg)
		switch receipt.Status {
		case "sent":
			receipt.Reason = ""
		case "failed":
			receipt.Reason = "rejected"
		case "blocked":
			if receipt.Reason != "invalid_webhook" && !(len(msg.Images) > 0 && receipt.Reason == "image_unsupported") {
				receipt.Reason = "message_limit"
			}
		default:
			receipt = Confirmation{Status: "unknown", Reason: "receipt_unknown"}
		}
	}
	return true, s.finishDelivery(ctx, &d, receipt)
}

func blocked(reason string) Confirmation { return Confirmation{Status: "blocked", Reason: reason} }

// Read the original business day up to the first handoff. Thereafter retry
// only the still-mentionable subset of the frozen recipients.
func (s *Service) recipients(tx *gorm.DB, d *dispatch) (duty.Roster, error) {
	t := d.turn
	if d.StaffJSON == "" {
		return roster.Resolve(tx, t.TenantID, t.ChannelID, t.ChatID, s.cfg.CorpID, d.Target, d.BusinessDate)
	}
	var ids []string
	if err := json.Unmarshal([]byte(d.StaffJSON), &ids); err != nil {
		return nil, err
	}
	people, err := roster.MentionableMembers(tx, t.TenantID, t.ChannelID, t.ChatID, ids)
	if err != nil {
		return nil, err
	}
	var rows duty.Roster
	for _, person := range people {
		rows = append(rows, duty.Shift{StaffID: person.StaffID, Name: person.Name, ProductID: d.Target, Date: d.BusinessDate, CorpID: s.cfg.CorpID, Enabled: true})
	}
	return rows, nil
}

func (d *dispatch) event(tx *gorm.DB) (duty.Event, error) {
	var ids []string
	if err := tx.Model(&matter{}).Where("event_id=? AND status='sending'", d.ID).Pluck("id", &ids).Error; err != nil {
		return duty.Event{}, err
	}
	for _, e := range d.out.Events {
		if e.EventID != d.ID || e.ProductID != d.Target || e.Date != d.BusinessDate {
			continue
		}
		var keep []string
		details := map[string]duty.Detail{}
		for _, ref := range e.ConfirmRefs {
			if slices.Contains(ids, ref) {
				keep = append(keep, ref)
				details[ref] = e.Details[ref]
			}
		}
		if len(keep) != len(ids) || len(keep) == 0 {
			break
		}
		e.ConfirmRefs, e.Details = keep, details
		return e, nil
	}
	return duty.Event{}, duty.ErrDecision
}

func (s *Service) compose(tx *gorm.DB, d *dispatch, short bool) (Delivery, error) {
	t := d.turn
	msg := Delivery{TurnID: t.ID, ChatID: t.ChatID, MessageID: t.SourceMessageID, Webhook: d.in.Webhook, Expiry: d.in.Expiry}
	msg.ReplyToUserID = d.in.ReplyStaffID
	msg.AskerName = d.in.replyName()
	msg.CollaborationTarget, msg.CollaborationUsers = d.in.CollaborationTarget, d.in.CollaborationUsers
	var lines []string
	if d.WithReply {
		if t.Kind == "question" {
			msg.QuestionPreview = progressQuestionPreview(d.in.Message)
		}
		msg.Composed = d.out.Composed && d.Kind != "escalation" && d.FallbackFor == ""
		if idx := d.out.LinkIndex; !short && msg.Composed && d.out.Snapshot != "" && idx > 0 && idx <= len(s.cfg.ReplyLinks) {
			link := s.cfg.ReplyLinks[idx-1]
			msg.Link = &link
		}
		if d.out.Body != "" {
			body := strings.ReplaceAll(d.out.Body, "@", "＠")
			if d.out.Composed && !msg.Composed {
				msg.ComposedBody = body
			}
			lines = append(lines, body)
		}
		for _, im := range d.out.Images {
			msg.Images = append(msg.Images, im.Data)
		}
	}
	if d.FallbackFor != "" {
		lines = append(lines, strings.ToUpper(d.FallbackFor)+" 暂未完成研发通知。")
	}
	if d.Kind == "escalation" {
		e, err := d.event(tx)
		if err != nil {
			return msg, err
		}
		if short {
			for ref, item := range e.Details {
				item.Checked = nil
				e.Details[ref] = item
			}
		}
		rows, err := s.recipients(tx, d)
		if err != nil {
			return msg, err
		}
		notice, err := e.Notification(rows)
		if err != nil {
			return msg, err
		}
		if s.cfg.MaxMentions > 0 {
			// The asker and collaboration participants already occupy slots in
			// the group message. An on-call engineer who is also a participant
			// only occupies one slot. Freeze the exact subset that can be sent.
			mentioned := make(map[string]bool, len(msg.CollaborationUsers)+1)
			for _, id := range msg.CollaborationUsers {
				mentioned[id] = true
			}
			if msg.ReplyToUserID != "" {
				mentioned[msg.ReplyToUserID] = true
			}
			if len(mentioned) > s.cfg.MaxMentions {
				return msg, duty.ErrRoster
			}
			kept := notice.UserIDs[:0]
			for _, id := range notice.UserIDs {
				if !mentioned[id] && len(mentioned) >= s.cfg.MaxMentions {
					continue
				}
				mentioned[id] = true
				kept = append(kept, id)
			}
			if len(kept) == 0 {
				return msg, duty.ErrRoster
			}
			notice.UserIDs = kept
		}
		msg.ProductID, msg.AtUserIDs = e.ProductID, notice.UserIDs
		lines = append(lines, notice.Text)
	}
	if s.cfg.CorpID != "" {
		group, err := s.group(tx, t.ChatID)
		if err != nil {
			return msg, err
		}
		msg.Footer = strings.ReplaceAll(group.Footer, "@", "＠")
	}
	msg.Text = strings.Join(lines, "\n\n")
	return msg, nil
}

// Resolve the model outside the handoff transaction. For a shared SQLite
// database return the publication ID to check atomically with handed_ms.
func (s *Service) deliveryPublication(ctx context.Context, snapshot string) (string, bool) {
	if snapshot == "" {
		return "", true
	}
	if s.checkAgent(ctx) != nil {
		return "", false
	}
	if s.cfg.ProductDB != s.cfg.DB || s.cfg.DB.Dialector.Name() != "sqlite" {
		return "", s.accepts(ctx, snapshot)
	}
	c, err := s.runtimeConfig(ctx)
	if err != nil {
		return "", false
	}
	id, ok := strings.CutPrefix(snapshot, c.Snapshot+"/")
	return id, ok && id != ""
}

func (s *Service) validOutput(ctx context.Context, tx *gorm.DB, d *dispatch, publicationID string) bool {
	if publicationID != "" && !s.publicationMatches(ctx, tx, publicationID) {
		return false
	}
	if d.WithReply {
		for _, im := range d.out.Images {
			if !im.Expires.After(s.cfg.Clock()) {
				return false
			}
		}
	}
	return true
}

// Validation may take time. Compare the final rendered message and members
// under the channel lock, retry preparation if a shift changed, then mark
// the external handoff. No network call is made inside a database transaction.
func (s *Service) prepareDelivery(ctx context.Context, d *dispatch) (Delivery, Confirmation, error) {
	db := s.cfg.DB.WithContext(ctx)
	var msg Delivery
	var media []string
	for changes := 0; changes < 3; {
		if d.in.Expiry > 0 && d.in.Expiry <= s.now() {
			return msg, blocked("expired"), nil
		}
		var err error
		short := false
		for {
			msg, err = s.compose(db, d, short)
			msg.MediaIDs = media
			if err != nil || s.cfg.ValidateDelivery == nil {
				break
			}
			check := s.cfg.ValidateDelivery(msg)
			if check == nil {
				break
			}
			// Shortening the text cannot make the channel accept images.
			if len(msg.Images) > 0 && errors.Is(check, ErrImageUnsupported) {
				return msg, blocked("image_unsupported"), nil
			}
			if short {
				return msg, blocked("message_limit"), nil
			}
			short = true
		}
		if err != nil {
			switch {
			case errors.Is(err, roster.ErrGroup):
				return msg, blocked("inactive_group"), nil
			case errors.Is(err, duty.ErrRoster):
				return msg, blocked("roster_unavailable"), nil
			case errors.Is(err, duty.ErrDecision):
				return msg, blocked("invalid_decision"), nil
			}
			return msg, Confirmation{}, err
		}
		publicationID, ok := s.deliveryPublication(ctx, d.out.Snapshot)
		if !ok {
			return msg, blocked("publication_changed"), nil
		}
		upload := len(msg.Images) > 0 && len(media) == 0 && s.cfg.PrepareImages != nil
		changedRoster := false
		var blockedReason string
		err = db.Transaction(func(tx *gorm.DB) error {
			if err := s.check(tx, false); err != nil {
				return err
			}
			var st session
			if err := lock(tx).Where("id=?", d.turn.StateID).Take(&st).Error; err != nil {
				return err
			}
			var current turn
			if err := lock(tx).Where("id=?", d.TurnID).Take(&current).Error; err != nil {
				return err
			}
			if st.SessionEpoch != current.SessionEpoch || current.Status == "cancelled" {
				return ErrStale
			}
			var row task
			if err := lock(d.match(tx)).Take(&row).Error; err != nil {
				return err
			}
			if d.Kind == "escalation" {
				if stop, err := s.stopConflictedRenewal(tx, d); err != nil {
					return err
				} else if stop {
					blockedReason = "conflicting_receipt"
					return nil
				}
			}
			if d.FallbackFor != "" {
				var failed int64
				if err := tx.Table("support_delivery_tasks notice").
					Where("notice.turn_id=? AND notice.decision_revision=? AND notice.kind='escalation' AND notice.target=?", d.TurnID, d.DecisionRevision, d.FallbackFor).
					Where(failedNoticeSQL).Count(&failed).Error; err != nil {
					return err
				}
				if failed != 1 {
					blockedReason = "conflicting_receipt"
					return nil
				}
			}
			// Approval and actual handoff are separate transactions. A late
			// acceptance of the first request invalidates a queued retry.
			if d.AttemptNo > 1 {
				var accepted int64
				if err := tx.Model(&attempt{}).Where("task_id=? AND attempt_no<? AND (status='sent' OR late_status='sent')", d.ID, d.AttemptNo).Count(&accepted).Error; err != nil {
					return err
				}
				if accepted > 0 {
					blockedReason = "conflicting_receipt"
					return nil
				}
			}
			latest, err := s.compose(tx, d, short)
			if errors.Is(err, duty.ErrRoster) || errors.Is(err, roster.ErrGroup) {
				changedRoster = true
				return nil
			}
			if err != nil {
				return err
			}
			if latest.Text != msg.Text || latest.Footer != msg.Footer || !slices.Equal(latest.AtUserIDs, msg.AtUserIDs) {
				changedRoster = true
				return nil
			}
			if !s.validOutput(ctx, tx, d, publicationID) {
				blockedReason = "publication_changed"
				return nil
			}
			if d.in.Expiry > 0 && d.in.Expiry <= s.now() {
				blockedReason = "expired"
				return nil
			}
			if upload {
				// No frozen roster, archive or handoff until the complete
				// message is ready. The upload runs outside this transaction.
				return nil
			}
			if len(msg.AtUserIDs) > 0 {
				encoded, _ := json.Marshal(msg.AtUserIDs)
				d.StaffJSON = string(encoded)
				if err := changed(d.match(tx).Update("staff_json", d.StaffJSON)); err != nil {
					return err
				}
			}
			if err := s.archiveDelivery(tx, d, msg); err != nil {
				return err
			}
			return changed(d.attempt(tx).Where("status='sending' AND handed_ms=0").Updates(map[string]any{"handed_ms": s.now(), "staff_json": d.StaffJSON}))
		})
		if errors.Is(err, ErrStale) || errors.Is(err, ErrBinding) || errors.Is(err, gorm.ErrRecordNotFound) {
			return msg, Confirmation{Status: "cancelled", Reason: "cancelled"}, nil
		}
		if err != nil {
			return msg, Confirmation{}, err
		}
		if blockedReason != "" {
			return msg, blocked(blockedReason), nil
		}
		if changedRoster {
			changes++
			continue
		}
		if !upload {
			return msg, Confirmation{}, nil
		}
		media, err = s.cfg.PrepareImages(ctx, msg)
		if errors.Is(err, ErrInvalidWebhook) {
			return msg, blocked("invalid_webhook"), nil
		}
		if err != nil || len(media) != len(msg.Images) || slices.Contains(media, "") {
			return msg, blocked("image_upload_failed"), nil
		}
	}
	return msg, blocked("roster_unavailable"), nil
}
