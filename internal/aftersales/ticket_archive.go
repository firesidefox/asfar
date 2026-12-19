package aftersales

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/roster"
	"github.com/Tencent/WeKnora/internal/utils"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Both the bot and administrative server use the installation's AES key.
// A standalone installation can share its existing support key instead.
func TicketArchiveKey() []byte {
	if key := utils.GetAESKey(); len(key) == 32 {
		return key
	}
	key, _ := hex.DecodeString(os.Getenv("WEKNORA_SUPPORT_KEY"))
	if len(key) == 32 {
		return key
	}
	return nil
}

type archivedInput struct {
	SenderName        string               `json:"sender_name"`
	SenderDepartments []string             `json:"sender_departments,omitempty"`
	GroupName         string               `json:"group_name"`
	Text              string               `json:"text"`
	ImageCount        int                  `json:"image_count"`
	RelatedMessages   []archivedGroupReply `json:"related_messages,omitempty"`
	ProductIDs        []string             `json:"product_ids,omitempty"`
}

// Historical replies by group members are associated through the original
// quoted message. They are never replayed through the bot or delivery queue.
type archivedGroupReply struct {
	SourceMessageID string `json:"source_message_id"`
	SenderName      string `json:"sender_name"`
	Text            string `json:"text"`
	CreatedMS       int64  `json:"created_ms"`
}

type ticketImage struct {
	TurnID     string `gorm:"primaryKey"`
	Number     int    `gorm:"primaryKey"`
	DataCipher string
}

func (ticketImage) TableName() string { return "support_ticket_images" }

type ticketReplyImage struct {
	TaskID     string `gorm:"primaryKey"`
	AttemptNo  int64  `gorm:"primaryKey"`
	Number     int    `gorm:"primaryKey"`
	DataCipher string
}

func (ticketReplyImage) TableName() string { return "support_ticket_reply_images" }

func archiveLabel(value string) string {
	value = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, value))
	runes := []rune(value)
	return string(runes[:min(200, len(runes))])
}

func archiveDepartments(departments []string) []string {
	var result []string
	for _, department := range departments {
		if name := archiveLabel(department); name != "" && !slices.Contains(result, name) {
			result = append(result, name)
		}
	}
	return result
}

func (s *Service) archiveInput(tx *gorm.DB, m ingress.Message) (string, error) {
	if len(s.cfg.ArchiveKey) == 0 {
		return "", nil
	}
	var departments []string
	if s.cfg.CorpID != "" {
		b := s.cfg.Binding
		if people, err := roster.DirectoryPeopleByIdentity(tx, b.TenantID, b.ChannelID, "dingtalk:"+b.BotID, s.cfg.CorpID); err == nil {
			person := people[m.UserID]
			if person.Name != "" {
				m.SenderName = person.Name
			}
			departments = person.Departments
		}
	}
	value, err := json.Marshal(archivedInput{
		SenderName: archiveLabel(m.SenderName), SenderDepartments: archiveDepartments(departments), GroupName: archiveLabel(m.GroupName),
		Text: m.Text, ImageCount: len(m.Images),
	})
	if err != nil {
		return "", err
	}
	return utils.EncryptAESGCMAlways(string(value), s.cfg.ArchiveKey)
}

func decryptArchive(cipher string, key []byte) (string, error) {
	if cipher == "" {
		return "", nil
	}
	if len(key) != 32 || !strings.HasPrefix(cipher, utils.EncPrefix) {
		return "", ErrUnverified
	}
	return utils.DecryptAESGCM(cipher, key)
}

// Keep observed product identifiers with the archived question so later
// catalog edits or runtime context cleanup cannot lose that attribution.
func (s *Service) archiveTicketProducts(tx *gorm.DB, t turn, site catalog.Observations) error {
	if len(site) == 0 || t.ArchiveInputCipher == "" || len(s.cfg.ArchiveKey) == 0 {
		return nil
	}
	value, err := readArchivedInput(t.ArchiveInputCipher, s.cfg.ArchiveKey)
	if err != nil {
		return err
	}
	ids := slices.Clone(value.ProductIDs)
	for _, observation := range site {
		ids = addTicketProducts(ids, observation.ProductID)
	}
	if slices.Equal(ids, value.ProductIDs) {
		return nil
	}
	value.ProductIDs = ids
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	cipher, err := utils.EncryptAESGCMAlways(string(raw), s.cfg.ArchiveKey)
	if err != nil {
		return err
	}
	return tx.Model(&t).Update("archive_input_cipher", cipher).Error
}

// Preserve approved screenshots before OCR or runtime execution can discard
// pixels. A retried turn reuses its already captured images.
func (s *Service) archiveScreenshots(ctx context.Context, t turn, in *input) error {
	if len(s.cfg.ArchiveKey) == 0 || len(in.Message.Images) == 0 || s.cfg.Image == nil {
		return nil
	}
	in.archiveImages = make(map[int][]byte)
	var saved []ticketImage
	if err := s.cfg.DB.WithContext(ctx).Where("turn_id=?", t.ID).Find(&saved).Error; err != nil {
		return err
	}
	for _, image := range saved {
		data, err := decryptArchive(image.DataCipher, s.cfg.ArchiveKey)
		if err != nil {
			return err
		}
		in.archiveImages[image.Number] = []byte(data)
	}
	for i, image := range in.Message.Images {
		if i >= 4 || i >= len(in.Codes) || image.Number != i+1 || in.Codes[i] == "" || len(in.archiveImages[image.Number]) > 0 {
			continue
		}
		if err := s.current(ctx, t); err != nil {
			return err
		}
		raw, err := s.cfg.Image(ctx, in.Codes[i])
		if err != nil {
			continue
		}
		data := cleanImage(raw)
		if len(data) == 0 {
			continue
		}
		cipher, err := utils.EncryptAESGCMAlways(string(data), s.cfg.ArchiveKey)
		if err != nil {
			return err
		}
		err = s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var current turn
			if err := lock(tx).Select("id").Where("id=? AND status='running' AND execution_epoch=? AND lease_until>?", t.ID, t.ExecutionEpoch, s.now()).Take(&current).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrStale
				}
				return err
			}
			return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ticketImage{TurnID: t.ID, Number: image.Number, DataCipher: cipher}).Error
		})
		if err != nil {
			return err
		}
		in.archiveImages[image.Number] = data
	}
	return nil
}

func (s *Service) archiveDelivery(tx *gorm.DB, d *dispatch, msg Delivery) error {
	if len(s.cfg.ArchiveKey) == 0 || d.turn.Kind != "question" {
		return nil
	}
	body := msg.Text
	if s.cfg.ArchiveReply != nil {
		body = s.cfg.ArchiveReply(msg)
	} else if msg.Footer != "" {
		body += "\n\n" + msg.Footer
	}
	cipher, err := utils.EncryptAESGCMAlways(body, s.cfg.ArchiveKey)
	if err != nil {
		return err
	}
	if err := changed(d.attempt(tx).Update("archive_reply_cipher", cipher)); err != nil {
		return err
	}
	if len(msg.Images) == 0 {
		return nil
	}
	// The images have already been validated and prepared for this handoff.
	// Persist the bytes, independently of the provider's transient media IDs.
	images := make([]ticketReplyImage, 0, len(msg.Images))
	for i, data := range msg.Images {
		cipher, err := utils.EncryptAESGCMAlways(string(data), s.cfg.ArchiveKey)
		if err != nil {
			return err
		}
		images = append(images, ticketReplyImage{TaskID: d.ID, AttemptNo: d.AttemptNo, Number: i + 1, DataCipher: cipher})
	}
	return tx.Create(&images).Error
}
