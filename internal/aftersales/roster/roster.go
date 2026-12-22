// Package roster manages the explicitly verified DingTalk group membership
// and daily on-call calendar of an after-sales channel.
package roster

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Channel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	AgentID     string `json:"agent_id"`
	BotIdentity string `json:"bot_identity"`
	Enabled     bool   `json:"enabled"`
}
type Group struct {
	ChatID          string   `json:"chat_id"`
	Name            string   `json:"name"`
	Enabled         bool     `json:"enabled"`
	DefaultProducts []string `json:"default_products"`
	StaffIDs        []string `json:"staff_ids"`
	CollaboratorIDs []string `json:"collaborator_ids,omitempty"`
	Footer          string   `json:"footer"`
}
type Staff struct {
	StaffID string `json:"staff_id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}
type Shift struct {
	ProductID string `json:"product_id"`
	Date      string `json:"date" gorm:"column:duty_date"`
	StaffID   string `json:"staff_id"`
}

type Calendar struct {
	Revision  int64     `json:"revision"`
	ChannelID string    `json:"channel_id"`
	Channels  []Channel `json:"channels"`
	Groups    []Group   `json:"groups"`
	Staff     []Staff   `json:"staff"` // Derived snapshot for display and dispatch. Never trusted on write.
	Shifts    []Shift   `json:"shifts"`
}

var (
	ErrGroup = errors.New("未启用此售后服务群")
	// ErrUnconfigured permits general questions only, never an @ mention.
	ErrUnconfigured = fmt.Errorf("%w，尚未配置服务群", ErrGroup)
	errConflict     = errors.New("排班或服务群已有变更，请刷新后核对")
	errMissing      = errors.New("找不到指定的售后频道")
)

type invalid string

func (e invalid) Error() string { return string(e) }

func validID(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 128 && !strings.EqualFold(s, "all") &&
		!strings.Contains(s, "://") && !strings.ContainsAny(s, "@＠") &&
		strings.IndexFunc(s, unicode.IsSpace) < 0 && strings.IndexFunc(s, unicode.IsControl) < 0
}
func validName(s string) bool {
	return s != "" && utf8.RuneCountInString(s) <= 128 && strings.IndexFunc(s, unicode.IsControl) < 0
}

func (c *Calendar) validate(tx *gorm.DB, tenant uint64) error {
	if c.Groups == nil || c.Shifts == nil {
		return invalid("请提交当前频道完整的服务群和排班")
	}
	var products []string
	if err := tx.Table("support_products").Where("tenant_id=?", tenant).Pluck("id", &products).Error; err != nil {
		return err
	}
	groups := map[string]bool{}
	for i := range c.Groups {
		g := &c.Groups[i]
		g.Name = strings.TrimSpace(g.Name)
		g.Footer = strings.TrimSpace(g.Footer)
		if !validID(g.ChatID) || !validName(g.Name) || groups[g.ChatID] {
			return invalid("请检查服务群名称和群 ID，不能重复登记")
		}
		if utf8.RuneCountInString(g.Footer) > 180 || strings.ContainsAny(g.Footer, "@＠") || strings.IndexFunc(g.Footer, unicode.IsControl) >= 0 || privacy.Text(g.Footer) != g.Footer {
			return invalid("群尾注最多 180 个字符，请移除提及、链接、控制字符和敏感内容")
		}
		groups[g.ChatID] = true
		g.DefaultProducts = unique(g.DefaultProducts)
		g.StaffIDs = unique(g.StaffIDs)
		g.CollaboratorIDs = unique(g.CollaboratorIDs)
		for _, id := range g.DefaultProducts {
			if !slices.Contains(products, id) {
				return invalid("群默认产品不存在")
			}
		}
	}
	seen := map[Shift]bool{}
	c.Shifts = slices.DeleteFunc(c.Shifts, func(v Shift) bool {
		duplicate := seen[v]
		seen[v] = true
		return duplicate
	})
	for _, shift := range c.Shifts {
		if _, err := time.Parse(time.DateOnly, shift.Date); err != nil || shift.Date < "0001-01-01" || !slices.Contains(products, shift.ProductID) {
			return invalid("请检查排班日期和产品")
		}
	}
	return nil
}

// Snapshot only the people referenced by this revision. A directory scope change
// must not erase an existing assignment or make it selectable in another cell.
func (c *Calendar) snapshotStaff(tx *gorm.DB, tenant uint64, bot string, current Calendar) error {
	row, err := directoryRowFor(tx, tenant, c.ChannelID, bot)
	if err != nil {
		return err
	}
	directory, err := decodeDirectory(row)
	if err != nil {
		return err
	}
	names := make(map[string]string, len(directory.Organization.People))
	for _, p := range directory.Organization.People {
		names[p.StaffID] = strings.TrimSpace(p.Name)
	}
	previous := make(map[string]Staff, len(current.Staff))
	for _, p := range current.Staff {
		previous[p.StaffID] = p
	}
	c.Staff = []Staff{}
	used := map[string]bool{}
	include := func(id string, retained bool) error {
		person, known := previous[id]
		if validID(id) && validName(names[id]) && (!known || person.Enabled) {
			person = Staff{StaffID: id, Name: names[id], Enabled: true}
		} else if !known || !retained {
			return invalid("所选人员不在当前可用的组织通讯录中，请同步后重新选择")
		}
		if !used[id] {
			c.Staff = append(c.Staff, person)
			used[id] = true
		}
		return nil
	}

	type membership struct{ chat, staff string }
	members := map[membership]bool{}
	for _, group := range current.Groups {
		for _, id := range group.StaffIDs {
			members[membership{group.ChatID, id}] = true
		}
	}
	for _, group := range c.Groups {
		for _, id := range group.StaffIDs {
			if err := include(id, members[membership{group.ChatID, id}]); err != nil {
				return err
			}
		}
	}
	// Collaboration is independent of the R&D roster and only configured
	// directory members can be selected.
	previousCollaborators := map[membership]bool{}
	for _, group := range current.Groups {
		for _, id := range group.CollaboratorIDs {
			previousCollaborators[membership{group.ChatID, id}] = true
		}
	}
	for _, group := range c.Groups {
		for _, id := range group.CollaboratorIDs {
			if err := include(id, previousCollaborators[membership{group.ChatID, id}]); err != nil {
				return err
			}
		}
	}
	shifts := make(map[Shift]bool, len(current.Shifts))
	for _, shift := range current.Shifts {
		shifts[shift] = true
	}
	for _, shift := range c.Shifts {
		if err := include(shift.StaffID, shifts[shift]); err != nil {
			return err
		}
	}
	return nil
}

// Keep the priority order of the group's default products.
func unique(ids []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		if !seen[id] {
			out = append(out, id)
			seen[id] = true
		}
	}
	return out
}

// The same lock is used by the dispatcher (SHARE) and the editor (UPDATE).
// The caller owns the transaction, so validation and task claim are atomic.
func channels(db *gorm.DB, tenant uint64) *gorm.DB {
	return db.Table("im_channels").Select("id,name,agent_id,bot_identity,enabled").
		Where("tenant_id=? AND platform='dingtalk' AND scenario='after_sales' AND mode='websocket' AND session_mode='user' AND agent_id<>'' AND bot_identity LIKE 'dingtalk:_%' AND deleted_at IS NULL", tenant)
}

func read(db *gorm.DB, tenant uint64, id string) (Calendar, error) {
	c := Calendar{ChannelID: id, Channels: []Channel{}, Groups: []Group{}, Staff: []Staff{}, Shifts: []Shift{}}
	if err := channels(db, tenant).Order("id").Find(&c.Channels).Error; err != nil {
		return c, err
	}
	if id == "" {
		if len(c.Channels) == 0 {
			return c, nil
		}
		c.ChannelID = c.Channels[0].ID
	}
	i := slices.IndexFunc(c.Channels, func(ch Channel) bool { return ch.ID == c.ChannelID })
	if i < 0 {
		return c, errMissing
	}
	err := c.loadRevision(db, tenant, c.Channels[i])
	return c, err
}

func (c *Calendar) loadRevision(db *gorm.DB, tenant uint64, ch Channel) error {
	if err := c.loadGroups(db, tenant, ch); err != nil || c.Revision == 0 {
		return err
	}
	q := func() *gorm.DB {
		return db.Where("tenant_id=? AND channel_id=? AND revision=?", tenant, c.ChannelID, c.Revision)
	}
	if err := q().Table("support_developers").Order("staff_id").Find(&c.Staff).Error; err != nil {
		return err
	}
	return q().Table("support_duties").Order("product_id,duty_date,staff_id").Find(&c.Shifts).Error
}

func (c *Calendar) loadGroups(db *gorm.DB, tenant uint64, ch Channel) error {
	var rev struct {
		Revision   int64
		GroupsJSON string
	}
	result := db.Table("support_roster_revisions").Select("revision,groups_json").Where("tenant_id=? AND channel_id=? AND bot_identity=?", tenant, ch.ID, ch.BotIdentity).Order("revision DESC").Limit(1).Find(&rev)
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	c.Revision = rev.Revision
	return json.Unmarshal([]byte(rev.GroupsJSON), &c.Groups)
}

func save(db *gorm.DB, tenant uint64, c *Calendar) error {
	return db.Transaction(func(tx *gorm.DB) error {
		var ch Channel
		err := channels(tx, tenant).Where("id=?", c.ChannelID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&ch).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errMissing
		}
		if err != nil {
			return err
		}
		current := Calendar{ChannelID: ch.ID}
		if err := current.loadRevision(tx, tenant, ch); err != nil {
			return err
		}
		if current.Revision != c.Revision {
			return errConflict
		}
		if err := c.validate(tx, tenant); err != nil {
			return err
		}
		if err := c.snapshotStaff(tx, tenant, ch.BotIdentity, current); err != nil {
			return err
		}
		c.Revision++
		data, err := json.Marshal(c.Groups)
		if err != nil {
			return err
		}
		actor, _ := types.UserIDFromContext(tx.Statement.Context)
		r := tx.Exec(`INSERT INTO support_roster_revisions(tenant_id,channel_id,revision,bot_identity,groups_json,edited_by,edited_ms) VALUES(?,?,?,?,?,?,?) ON CONFLICT DO NOTHING`,
			tenant, ch.ID, c.Revision, ch.BotIdentity, string(data), actor, time.Now().UnixMilli())
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return errConflict
		}
		type developer struct {
			TenantID  uint64
			ChannelID string
			Revision  int64
			Staff
		}
		type shift struct {
			TenantID  uint64
			ChannelID string
			Revision  int64
			Shift
		}
		staff := make([]developer, 0, len(c.Staff))
		for _, v := range c.Staff {
			staff = append(staff, developer{tenant, ch.ID, c.Revision, v})
		}
		if len(staff) > 0 {
			if err := tx.Table("support_developers").CreateInBatches(&staff, 100).Error; err != nil {
				return err
			}
		}
		shifts := make([]shift, 0, len(c.Shifts))
		for _, v := range c.Shifts {
			shifts = append(shifts, shift{tenant, ch.ID, c.Revision, v})
		}
		if len(shifts) > 0 {
			if err := tx.Table("support_duties").CreateInBatches(&shifts, 100).Error; err != nil {
				return err
			}
		}
		*c, err = read(tx, tenant, ch.ID)
		return err
	})
}
