package aftersales

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"unicode"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"gorm.io/gorm"
)

// ProgressTurn identifies an accepted question and its persisted lifecycle.
// AtUserIDs are the recipients established at intake. QuestionPreview is a
// bounded display of the current question for its original conversation.
type ProgressTurn struct {
	TurnID          string
	ChatID          string
	SourceMessageID string
	Status          string
	CreatedMS       int64
	DiagnosticID    string            `gorm:"-"`
	AtUserIDs       []string          `gorm:"-"`
	MentionNames    map[string]string `gorm:"-"`
	QuestionPreview string            `gorm:"-"`
	ReplyToUserID   string            `gorm:"-"`
	AskerName       string            `gorm:"-"`
}

// ProgressTurns returns active questions and any explicitly tracked questions
// in this channel and binding. Tracking a question after it leaves the queue
// lets the caller close its progress indicator on delivery or cancellation.
func (s *Service) ProgressTurns(ctx context.Context, trackedIDs []string) ([]ProgressTurn, error) {
	db := s.cfg.DB.WithContext(ctx)
	if err := s.check(db, true); err != nil {
		return nil, err
	}
	b := s.cfg.Binding
	q := s.progressQuestionScope(db).Select("id AS turn_id, chat_id, source_message_id, status, created_ms, input_cipher")
	if len(trackedIDs) == 0 {
		q = q.Where("status IN ('queued','running','committed')")
	} else {
		q = q.Where("(status IN ('queued','running','committed') OR id IN ?)", trackedIDs)
	}
	var rows []struct {
		ProgressTurn
		InputCipher string
	}
	if err := q.Order("created_ms, seq, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make([]ProgressTurn, 0, len(rows))
	var people map[string]roster.DirectoryPerson
	loadedDirectory := false
	for _, row := range rows {
		// Match Diagnostic.Turn so the caller can attach sanitized stage events
		// to the corresponding persisted question without changing diagnostics.
		progress := row.ProgressTurn
		progress.DiagnosticID = fmt.Sprintf("%x", sha256.Sum256([]byte(progress.TurnID)))[:16]
		var in input
		if row.InputCipher != "" && s.read(row.InputCipher, &in) == nil {
			progress.AtUserIDs = in.progressRecipients()
			progress.QuestionPreview = progressQuestionPreview(in.Message)
			progress.ReplyToUserID, progress.AskerName = in.ReplyStaffID, in.replyName()
		}
		if len(progress.AtUserIDs) != 0 {
			if !loadedDirectory {
				people, _ = roster.DirectoryPeopleByIdentity(db, b.TenantID, b.ChannelID, "dingtalk:"+b.BotID, s.cfg.CorpID)
				loadedDirectory = true
			}
			progress.MentionNames = make(map[string]string, len(progress.AtUserIDs))
			for _, id := range progress.AtUserIDs {
				name := archiveLabel(people[ingress.UserIdentity(s.cfg.CorpID, id)].Name)
				if name == "" {
					name = id
				}
				progress.MentionNames[id] = name
			}
		}
		result = append(result, progress)
	}
	return result, nil
}

func (s *Service) progressQuestionScope(db *gorm.DB) *gorm.DB {
	b := s.cfg.Binding
	q := db.Model(&turn{}).Where("tenant_id=? AND platform='dingtalk' AND channel_id=? AND binding_revision=? AND bot_identity=? AND kind='question'",
		b.TenantID, b.ChannelID, b.Revision, "dingtalk:"+b.BotID)
	if s.cfg.OnlyChatID != "" {
		q = q.Where("chat_id=?", s.cfg.OnlyChatID)
	}
	return q
}

func (s *Service) progressRecipients(cipher string) []string {
	var in input
	if cipher == "" || s.read(cipher, &in) != nil {
		return nil
	}
	return in.progressRecipients()
}

func (in input) progressRecipients() []string {
	if len(in.CollaborationUsers) != 0 {
		return in.CollaborationUsers
	}
	if in.ReplyStaffID != "" {
		return []string{in.ReplyStaffID}
	}
	return nil
}

// Only the authenticated callback sender can supply the visible asker name.
func (in input) replyName() string {
	if in.ReplyStaffID == "" {
		return ""
	}
	return archiveLabel(in.Message.SenderName)
}

func progressQuestionPreview(m ingress.Message) string {
	if ingress.HasCardQuoteMarker(m.Text) {
		return ""
	}
	text := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) || unicode.IsControl(r) && !unicode.IsSpace(r) {
			return -1
		}
		return r
	}, m.Text)
	// The preview may also contain a private diagnostic address from an
	// otherwise valid field report. Apply the same redaction as screen text.
	text = strings.Join(strings.Fields(privacy.ScreenText(text)), " ")
	if ingress.HasCardQuoteMarker(text) {
		return ""
	}
	if text == "" && len(m.Images) != 0 {
		return fmt.Sprintf("（%d 张图片）", len(m.Images))
	}
	text = strings.ReplaceAll(text, "@", "＠")
	const limit = 200
	runes := []rune(text)
	if len(runes) > limit {
		text = string(runes[:limit-1]) + "…"
	}
	return text
}
