package aftersales

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"github.com/firesidefox/asfar/internal/utils"
	"gorm.io/gorm"
)

type TicketSenderBackfill struct {
	Tickets        int `json:"tickets"`
	MatchedTickets int `json:"matched_tickets"`
	Turns          int `json:"turns"`
	MatchedTurns   int `json:"matched_turns"`
	UpdatedTurns   int `json:"updated_turns"`
	UnmatchedTurns int `json:"unmatched_turns"`
	SkippedTurns   int `json:"skipped_turns"`
}

// BackfillTicketSenders updates only archived requester metadata, using the
// verified organization identity rather than display names. Active turns are
// left to the normal intake and processing path.
func BackfillTicketSenders(ctx context.Context, db *gorm.DB, b Binding, corp string, key []byte) (TicketSenderBackfill, error) {
	var result TicketSenderBackfill
	if b.TenantID == 0 || b.ChannelID == "" || b.BotID == "" || corp == "" || len(key) != 32 {
		return result, ErrInput
	}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		people, err := roster.DirectoryPeopleByIdentity(tx, b.TenantID, b.ChannelID, "dingtalk:"+b.BotID, corp)
		if err != nil {
			return err
		}
		var rows []struct {
			ID, TicketID, UserID, Status, InputCipher string
		}
		if err := ticketScope(tx, b.TenantID, b.ChannelID).
			Joins("JOIN support_session_state s ON s.id=t.state_id AND s.tenant_id=t.tenant_id AND s.channel_id=t.channel_id").
			Select("t.id,t.ticket_id,s.user_id,t.status,t.archive_input_cipher AS input_cipher").Scan(&rows).Error; err != nil {
			return err
		}
		tickets, matched := map[string]bool{}, map[string]bool{}
		result.Turns = len(rows)
		for _, row := range rows {
			tickets[row.TicketID] = true
			if row.InputCipher == "" || row.Status == "queued" || row.Status == "running" {
				result.SkippedTurns++
				continue
			}
			person, ok := people[row.UserID]
			name := archiveLabel(person.Name)
			if !ok || name == "" {
				result.UnmatchedTurns++
				continue
			}
			departments := archiveDepartments(person.Departments)
			cipher, err := updateArchivedSender(row.InputCipher, key, name, departments)
			if err != nil {
				return err
			}
			matched[row.TicketID] = true
			result.MatchedTurns++
			if cipher == row.InputCipher {
				continue
			}
			updated := tx.Table("support_turns").Where("id=? AND tenant_id=? AND channel_id=? AND archive_input_cipher=? AND status NOT IN ('queued','running')", row.ID, b.TenantID, b.ChannelID, row.InputCipher).
				UpdateColumn("archive_input_cipher", cipher)
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return ErrStale
			}
			result.UpdatedTurns++
		}
		result.Tickets, result.MatchedTickets = len(tickets), len(matched)
		return nil
	})
	if err != nil {
		return TicketSenderBackfill{}, err
	}
	return result, nil
}

func updateArchivedSender(cipher string, key []byte, name string, departments []string) (string, error) {
	plain, err := decryptArchive(cipher, key)
	if err != nil {
		return "", err
	}
	var original archivedInput
	if err := json.Unmarshal([]byte(plain), &original); err != nil {
		return "", err
	}
	if original.SenderName == name && slices.Equal(original.SenderDepartments, departments) {
		return cipher, nil
	}
	// Preserve all existing archive fields, including those written by older
	// imports that are not represented in the current typed archive.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(plain), &fields); err != nil {
		return "", err
	}
	if fields == nil {
		return "", ErrUnverified
	}
	fields["sender_name"], _ = json.Marshal(name)
	if len(departments) > 0 {
		fields["sender_departments"], _ = json.Marshal(departments)
	} else {
		delete(fields, "sender_departments")
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return utils.EncryptAESGCMAlways(string(data), key)
}
