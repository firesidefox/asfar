package roster

import (
	"errors"
	"slices"

	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Passing the dispatch transaction keeps a shared channel lock until the
// task is claimed. All subsequent reads use this immutable roster revision.
func groupFor(db *gorm.DB, tenant uint64, channelID, chatID string) (Group, int64, error) {
	if !validID(chatID) {
		return Group{}, 0, ErrGroup
	}
	var ch Channel
	err := channels(db, tenant).Where("id=? AND enabled=?", channelID, true).Clauses(clause.Locking{Strength: "SHARE"}).Take(&ch).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return Group{}, 0, ErrGroup
	}
	if err != nil {
		return Group{}, 0, err
	}
	var c Calendar
	if err := c.loadGroups(db, tenant, ch); err != nil {
		return Group{}, 0, err
	}
	for _, g := range c.Groups {
		if g.ChatID != chatID {
			continue
		}
		if !g.Enabled {
			return Group{}, 0, ErrGroup
		}
		return g, c.Revision, nil
	}
	return Group{}, 0, ErrUnconfigured
}

func GroupFor(db *gorm.DB, tenant uint64, channelID, chatID string) (Group, error) {
	g, _, err := groupFor(db, tenant, channelID, chatID)
	return g, err
}

// Resolve uses the first registration's business day and returns the on-call
// developers who can be mentioned in the configured source group.
func Resolve(db *gorm.DB, tenant uint64, channelID, chatID, corpID, productID, date string) (duty.Roster, error) {
	if !validID(corpID) {
		return nil, duty.ErrRoster
	}
	g, rev, err := groupFor(db, tenant, channelID, chatID)
	if errors.Is(err, ErrUnconfigured) {
		return nil, duty.ErrRoster
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	if err := db.Table("support_duties").Where("tenant_id=? AND channel_id=? AND revision=? AND product_id=? AND duty_date=?", tenant, channelID, rev, productID, date).Order("staff_id").Pluck("staff_id", &ids).Error; err != nil {
		return nil, err
	}
	staff, err := members(db, tenant, channelID, g, rev, ids)
	if err != nil {
		return nil, err
	}
	result := make(duty.Roster, 0, len(staff))
	for _, v := range staff {
		result = append(result, duty.Shift{ProductID: productID, Date: date, StaffID: v.StaffID, Name: v.Name, CorpID: corpID, Enabled: true})
	}
	return result, nil
}

// MentionableMembers filters a frozen recipient list against the current
// source group and enabled staff, without substituting a later shift.
func MentionableMembers(db *gorm.DB, tenant uint64, channelID, chatID string, staffIDs []string) ([]Staff, error) {
	g, rev, err := groupFor(db, tenant, channelID, chatID)
	if errors.Is(err, ErrUnconfigured) {
		return nil, duty.ErrRoster
	}
	if err != nil {
		return nil, err
	}
	return members(db, tenant, channelID, g, rev, staffIDs)
}

// CheckMembers verifies an exact recipient list for callers that require it.
func CheckMembers(db *gorm.DB, tenant uint64, channelID, chatID string, staffIDs []string) error {
	people, err := MentionableMembers(db, tenant, channelID, chatID, staffIDs)
	if err != nil {
		return err
	}
	if len(people) != len(staffIDs) {
		return duty.ErrRoster
	}
	return nil
}

func members(db *gorm.DB, tenant uint64, channelID string, g Group, rev int64, ids []string) ([]Staff, error) {
	var eligible []string
	for _, id := range ids {
		if validID(id) && slices.Contains(g.StaffIDs, id) {
			eligible = append(eligible, id)
		}
	}
	if len(eligible) == 0 {
		return nil, duty.ErrRoster
	}
	var people []Staff
	err := db.Table("support_developers").Where("tenant_id=? AND channel_id=? AND revision=? AND staff_id IN ? AND enabled=?", tenant, channelID, rev, eligible, true).Order("staff_id").Find(&people).Error
	if err != nil {
		return nil, err
	}
	if len(people) == 0 {
		return nil, duty.ErrRoster
	}
	return people, nil
}
