package roster

import (
	"errors"
	"slices"

	"github.com/Tencent/WeKnora/internal/aftersales/duty"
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

// Resolve uses the first registration's business day, never the server's
// current date. A single unavailable developer invalidates the entire list.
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

// CheckMembers verifies a previous attempt's exact recipients, without
// substituting a later shift or silently omitting a disabled person.
func CheckMembers(db *gorm.DB, tenant uint64, channelID, chatID string, staffIDs []string) error {
	g, rev, err := groupFor(db, tenant, channelID, chatID)
	if errors.Is(err, ErrUnconfigured) {
		return duty.ErrRoster
	}
	if err != nil {
		return err
	}
	_, err = members(db, tenant, channelID, g, rev, staffIDs)
	return err
}

func members(db *gorm.DB, tenant uint64, channelID string, g Group, rev int64, ids []string) ([]Staff, error) {
	if len(ids) == 0 {
		return nil, duty.ErrRoster
	}
	synced, known, err := directoryGroupMembers(db, tenant, channelID, g.ChatID)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if !validID(id) || !slices.Contains(g.StaffIDs, id) || (known && !slices.Contains(synced, id)) {
			return nil, duty.ErrRoster
		}
	}
	var people []Staff
	err = db.Table("support_developers").Where("tenant_id=? AND channel_id=? AND revision=? AND staff_id IN ? AND enabled=?", tenant, channelID, rev, ids, true).Order("staff_id").Find(&people).Error
	if err != nil {
		return nil, err
	}
	if len(people) != len(ids) {
		return nil, duty.ErrRoster
	}
	return people, nil
}
