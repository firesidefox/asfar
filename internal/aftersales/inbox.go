package aftersales

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/aftersales/roster"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Receipt acknowledges persistence only. It is not a delivery receipt.
type Receipt struct {
	TurnID    string
	Status    string
	Duplicate bool
}

func (s *Service) sanitizeMessage(text string) string {
	if s.cfg.Handbook != nil {
		return privacy.ManualText(text)
	}
	return privacy.Text(text)
}

// The credential filter treats 登录 immediately after 密码 or 口令 as a
// possible value. Normalize only a complete method ending a sentence
// or message. Every part still goes through the usual credential filter.
var passwordLoginMethod = regexp.MustCompile(`(^|[，,；;。])[ \t]*(管理员)?(?:使用|用)?(?:口令|密码)登录(?:[。.]?[ \t]*$|。)`)

const unsupportedMedia = "unsupported_media"

// Unsupported media notices occupy durable inbox slots, but they are not
// questions. A failed question, a command or a missing row still breaks
// adjacency. Keep the actual accepted sequence for quote and receipt checks.
func (s *Service) previousSequence(ctx context.Context, t turn, accepted int64) (int64, error) {
	previous := t.Seq - 1
	if accepted <= 0 || accepted >= previous {
		return previous, nil
	}
	var notices int64
	err := s.cfg.DB.WithContext(ctx).Model(&turn{}).
		Where("state_id=? AND session_epoch=? AND binding_revision=?", t.StateID, t.SessionEpoch, t.BindingRevision).
		Where("seq>? AND seq<? AND kind='control' AND failure_code=?", accepted, t.Seq, unsupportedMedia).
		Count(&notices).Error
	if err != nil {
		return 0, err
	}
	if notices == previous-accepted {
		return accepted, nil
	}
	return previous, nil
}

func (s *Service) Receive(ctx context.Context, m ingress.Message) (Receipt, error) {
	b := s.cfg.Binding
	if s.cfg.OnlyChatID != "" && m.ChatID != s.cfg.OnlyChatID {
		return Receipt{}, ErrInput
	}
	if m.ID == "" || m.ChatID == "" || m.UserID == "" || (!m.Mentioned && !m.ReplyToBot) || (m.RobotCode != "" && m.RobotCode != b.BotID) || len(m.Text) > 256<<10 {
		return Receipt{}, ErrInput
	}
	if m.Command != "" && (!m.Mentioned || m.Quoted || m.UnsupportedMedia || len(m.Images) > 0 || m.Text != m.Command) {
		return Receipt{}, ErrInput
	}
	if m.Command != "" && m.Command != "/new" && m.Command != "/clear" && m.Command != "/stop" {
		return Receipt{}, ErrInput
	}
	var receipt Receipt
	var cancelID string
	err := s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.check(tx, true); err != nil {
			return err
		}
		sessionUser := m.UserID
		var collaboration collaborationDecision
		if s.cfg.CorpID != "" {
			group, err := s.group(tx, m.ChatID)
			if err != nil {
				if errors.Is(err, roster.ErrGroup) {
					return ErrInput
				}
				return err
			}
			collaboration = s.collaboration(tx, group, m)
			if collaboration.addressed {
				m.Text = m.AddressedText
			}
			if collaboration.target != "" {
				sessionUser = ingress.UserIdentity(s.cfg.CorpID, collaboration.target)
			}
		}
		mediaOnly := m.UnsupportedMedia && m.Text == "" && len(m.Images) == 0
		in := s.prepareInput(m)
		in.CollaborationTarget, in.CollaborationUsers = collaboration.target, collaboration.users
		m = in.Message
		cipher, err := s.seal(in)
		if err != nil {
			return err
		}
		key := session{TenantID: b.TenantID, Platform: "dingtalk", ChannelID: b.ChannelID, ChatID: m.ChatID, UserID: sessionUser, AgentID: b.AgentID}
		initial := key
		initial.ID = uuid.NewString()
		initial.SessionEpoch = 1
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&initial).Error; err != nil {
			return err
		}
		var st session
		if err := lock(tx).Where(&key).Take(&st).Error; err != nil {
			return err
		}
		var existing turn
		err = tx.Where("tenant_id=? AND platform='dingtalk' AND channel_id=? AND chat_id=? AND source_message_id=?", b.TenantID, b.ChannelID, m.ChatID, m.ID).Take(&existing).Error
		if err == nil {
			if existing.StateID != st.ID {
				return ErrInput
			}
			receipt = Receipt{existing.ID, existing.Status, true}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		st.NextSeq++
		t := turn{ID: uuid.NewString(), TenantID: b.TenantID, Platform: "dingtalk", ChannelID: b.ChannelID,
			ChatID: m.ChatID, SourceMessageID: m.ID, SourceCreatedAt: m.CreatedAt, BotIdentity: "dingtalk:" + b.BotID,
			BindingRevision: b.Revision, StateID: st.ID, Seq: st.NextSeq, SessionEpoch: st.SessionEpoch,
			Kind: "question", Status: "queued", InputCipher: cipher, CreatedMS: s.now()}
		var notice string
		switch {
		case collaboration.notice != "":
			notice = collaboration.notice
		case st.ClearCutoff > 0 && m.CreatedAt < st.ClearCutoff && m.CreatedAt > 0:
			t.Status = "ignored"
			t.InputCipher = ""
		case m.CreatedAt <= 0 || m.CreatedAt == st.ClearCutoff || (m.Command != "" && m.CreatedAt <= st.LatestAt && m.Command != "/stop"):
			notice = "无法确认消息与会话指令的先后顺序，请重新发送。"
		case mediaOnly:
			t.FailureCode = unsupportedMedia
			notice = "暂不支持视频、语音或文件，请发送文字或图片消息。"
		case m.Command == "/new" || m.Command == "/clear":
			cancelID, err = s.cancel(tx, &st, m.CreatedAt, true)
			if err != nil {
				return err
			}
			if st.ActiveSessionID != "" {
				err = tx.Exec("UPDATE im_channel_sessions SET deleted_at=? WHERE session_id=? AND tenant_id=? AND im_channel_id=? AND deleted_at IS NULL", time.Now().UTC(), st.ActiveSessionID, b.TenantID, b.ChannelID).Error
				if err != nil {
					return err
				}
			}
			st.ActiveSessionID = ""
			st.ContextCipher = ""
			st.ClearCutoff = m.CreatedAt
			st.SessionEpoch++
			t.SessionEpoch = st.SessionEpoch
			notice = "已清空你在本群与我的对话上下文。下次提问会从头开始。群里的历史消息仍保留。"
		case m.Command == "/stop":
			cancelID, err = s.cancel(tx, &st, m.CreatedAt, false)
			if err != nil {
				return err
			}
			notice = "当前没有可停止的任务。"
			if cancelID != "" {
				notice = "已停止当前轮次。已交给渠道的消息仍可能送达。"
			}
			t.TargetTurnID = cancelID
		default:
			if st.ActiveSessionID == "" {
				if err := createSession(tx, &st); err != nil {
					return err
				}
			}
		}
		st.LatestAt = max(st.LatestAt, m.CreatedAt)
		if err := tx.Save(&st).Error; err != nil {
			return err
		}
		if notice != "" {
			t.Kind = "control"
			t.Status = "committed"
			t.ResultCipher, err = s.seal(output{Body: notice})
			if err != nil {
				return err
			}
		}
		if t.Kind == "question" && t.Status != "ignored" {
			t.TicketID = t.ID
			t.ArchiveInputCipher, err = s.archiveInput(tx, m)
			if err != nil {
				return err
			}
		}
		if err := tx.Create(&t).Error; err != nil {
			return err
		}
		if notice != "" {
			if err := enqueue(tx, t); err != nil {
				return err
			}
		}
		receipt = Receipt{t.ID, t.Status, false}
		return nil
	})
	if err != nil {
		return Receipt{}, err
	}
	if fn, ok := s.active.Load(cancelID); ok {
		fn.(*execution).cancel()
	}
	return receipt, nil
}

func (s *Service) prepareInput(m ingress.Message) input {
	if s.cfg.ComposeGuidance {
		m.Text = passwordLoginMethod.ReplaceAllString(m.Text, "${1}${2}用口令。")
	}
	var indexID string
	if s.canClarifyIssue(m) {
		if match := issueLink.FindStringSubmatch(m.Text); match != nil {
			m.Text = "工单 #" + match[1]
		} else if match := symptomIssueLink.FindStringSubmatch(m.Text); match != nil && singleTicket(catalog.WithoutConfigExamples(m.Text)) == match[1] {
			indexID = match[1]
		}
	}
	if s.cfg.ComposeGuidance && s.cfg.Handbook == nil {
		m.Text = catalog.RedactMessage(m.Text, privacy.ProblemText)
	} else {
		m.Text = s.sanitizeMessage(m.Text)
	}
	m.QuotedText, m.QuotedImages = "", nil
	in := input{Message: m, IssueIndexID: indexID, Webhook: m.Webhook, Expiry: m.WebhookExpiry}
	if s.cfg.CorpID != "" && m.ReplyStaffID != "" && ingress.UserIdentity(s.cfg.CorpID, m.ReplyStaffID) == m.UserID {
		in.ReplyStaffID = m.ReplyStaffID
	}
	for _, im := range m.Images {
		in.Codes = append(in.Codes, im.Code)
	}
	return in
}

func (s *Service) group(tx *gorm.DB, chatID string) (roster.Group, error) {
	b := s.cfg.Binding
	group, err := roster.GroupFor(tx, b.TenantID, b.ChannelID, chatID)
	if !s.cfg.ConfiguredGroupsOnly && errors.Is(err, roster.ErrUnconfigured) {
		return roster.Group{ChatID: chatID, Enabled: true}, nil
	}
	return group, err
}

// The native session gives IM administration a stable mapping. Runtime
// threads and customer attachments never become native QA history.
func createSession(tx *gorm.DB, st *session) error {
	// A migrated channel may still have a native mapping. Archive just that
	// mapping, preserving the old session without inheriting its QA history.
	if err := tx.Exec(`UPDATE im_channel_sessions SET deleted_at=?
        WHERE tenant_id=? AND platform=? AND im_channel_id=? AND chat_id=? AND user_id=? AND agent_id=?
        AND thread_id='' AND deleted_at IS NULL`, time.Now().UTC(), st.TenantID, st.Platform, st.ChannelID, st.ChatID, st.UserID, st.AgentID).Error; err != nil {
		return err
	}
	st.ActiveSessionID = uuid.NewString()
	if err := tx.Exec("INSERT INTO sessions (id,tenant_id,title) VALUES (?,?,?)", st.ActiveSessionID, st.TenantID, "售后会话").Error; err != nil {
		return err
	}
	return tx.Exec(`INSERT INTO im_channel_sessions
        (id,platform,user_id,chat_id,tenant_id,agent_id,im_channel_id,session_id)
        VALUES (?, 'dingtalk', ?, ?, ?, ?, ?, ?)`, uuid.NewString(), st.UserID, st.ChatID, st.TenantID, st.AgentID, st.ChannelID, st.ActiveSessionID).Error
}

func (s *Service) cancel(tx *gorm.DB, st *session, at int64, clear bool) (string, error) {
	scope := func() *gorm.DB {
		return tx.Model(&turn{}).Where("state_id=? AND session_epoch=?", st.ID, st.SessionEpoch)
	}
	var running turn
	err := scope().Where("kind='question' AND status IN ('running','committed') AND source_created_at < ? AND binding_revision=? AND bot_identity=?", at, s.cfg.Binding.Revision, "dingtalk:"+s.cfg.Binding.BotID).Order("seq").Take(&running).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	if !clear && running.ID == "" {
		return "", nil
	}
	affected := func() *gorm.DB {
		q := scope()
		if !clear {
			return q.Where("id=?", running.ID)
		}
		return q
	}
	events := tx.Model(&task{}).Select("id").Where("turn_id IN (?)", affected().Select("id"))
	if err := tx.Model(&matter{}).Where("event_id IN (?)", events).Updates(map[string]any{"request_cipher": "", "decision_cipher": ""}).Error; err != nil {
		return "", err
	}
	if err := tx.Model(&matter{}).Where("event_id IN (?) AND status IN ('registered','pending','failed','blocked')", events).Update("status", "cancelled").Error; err != nil {
		return "", err
	}
	if err := tx.Model(&task{}).Where("turn_id IN (?) AND status IN ('pending','registered','reopened','failed','blocked')", affected().Select("id")).Updates(map[string]any{"status": "cancelled", "reason": "cancelled"}).Error; err != nil {
		return "", err
	}
	if err := affected().Where("status IN ('queued','running','committed')").Update("status", "cancelled").Error; err != nil {
		return "", err
	}
	// Preserve IDs for replay protection and keep only the delivery audit.
	err = affected().Updates(map[string]any{"input_cipher": "", "result_cipher": ""}).Error
	return running.ID, err
}
func enqueue(tx *gorm.DB, t turn) error {
	kind := "reply"
	if t.Kind == "control" {
		kind = "control"
	}
	return tx.Create(&task{ID: uuid.NewString(), TurnID: t.ID, Kind: kind, Target: "ordinary", Status: "pending", WithReply: true, DecisionRevision: t.ExecutionEpoch}).Error
}
