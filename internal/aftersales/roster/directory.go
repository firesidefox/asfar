package roster

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

type DirectoryPerson struct {
	StaffID     string   `json:"staff_id"`
	Name        string   `json:"name"`
	Departments []string `json:"departments"`
	Title       string   `json:"title,omitempty"`
}

type OrganizationDirectory struct {
	People    []DirectoryPerson `json:"people"`
	FullScope bool              `json:"full_scope"`
}

type DirectoryReader interface {
	ReadOrganization(context.Context) (OrganizationDirectory, error)
	ReadGroup(context.Context, string) ([]string, error)
}

// DirectoryError exposes a stable, non-sensitive provider failure code.
type DirectoryError string

func (e DirectoryError) Error() string { return string(e) }

type DirectoryStatus struct {
	Status      string `json:"status"`
	AttemptedMS int64  `json:"attempted_ms"`
	SyncedMS    int64  `json:"synced_ms"`
}

type DirectoryOrganization struct {
	DirectoryStatus
	OrganizationDirectory
}

type DirectoryGroup struct {
	DirectoryStatus
	MemberIDs []string `json:"member_ids"`
}

type DirectorySnapshot struct {
	Organization DirectoryOrganization     `json:"organization"`
	Groups       map[string]DirectoryGroup `json:"groups"`
}

type DirectoryState struct {
	DirectorySnapshot
	State       string `json:"state"`
	FinishedMS  int64  `json:"finished_ms"`
	NextCheckMS int64  `json:"next_check_ms"`
}

type directoryRow struct {
	TenantID        uint64
	ChannelID       string
	BotIdentity     string
	RequestedMS     int64
	StartedMS       int64
	FinishedMS      int64
	LeaseUntil      int64
	ConnectionEpoch int64
	SnapshotJSON    string
}

const directoryInterval = 24 * time.Hour
const directoryLease = 15 * time.Minute

func directoryDB(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{Logger: logger.Discard})
}

func directoryScope(db *gorm.DB, tenant uint64, channel, bot string) *gorm.DB {
	return directoryDB(db).Table("support_directory_sync").
		Where("tenant_id=? AND channel_id=? AND bot_identity=?", tenant, channel, bot)
}

func directoryRowFor(db *gorm.DB, tenant uint64, channel, bot string) (directoryRow, error) {
	var row directoryRow
	err := directoryScope(db, tenant, channel, bot).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return directoryRow{TenantID: tenant, ChannelID: channel, BotIdentity: bot, SnapshotJSON: "{}"}, nil
	}
	return row, err
}

func decodeDirectory(row directoryRow) (DirectorySnapshot, error) {
	snapshot := DirectorySnapshot{Organization: DirectoryOrganization{
		DirectoryStatus:       DirectoryStatus{Status: "never"},
		OrganizationDirectory: OrganizationDirectory{People: []DirectoryPerson{}},
	}, Groups: map[string]DirectoryGroup{}}
	err := json.Unmarshal([]byte(row.SnapshotJSON), &snapshot)
	return snapshot, err
}

func (row directoryRow) due(now int64) bool {
	return row.FinishedMS == 0 || row.StartedMS > row.FinishedMS || row.RequestedMS > row.StartedMS ||
		now >= row.FinishedMS+directoryInterval.Milliseconds()
}

func (row directoryRow) state(now int64) string {
	if row.LeaseUntil > now {
		return "running"
	}
	if row.due(now) {
		return "queued"
	}
	return "idle"
}

func directoryState(db *gorm.DB, tenant uint64, channel string, request bool) (DirectoryState, error) {
	var result DirectoryState
	err := directoryDB(db).Transaction(func(tx *gorm.DB) error {
		var ch Channel
		if err := channels(tx, tenant).Where("id=?", channel).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&ch).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errMissing
			}
			return err
		}
		now := time.Now().UnixMilli()
		row, err := directoryRowFor(tx, tenant, channel, ch.BotIdentity)
		if err != nil {
			return err
		}
		if request {
			if !ch.Enabled {
				return invalid("售后频道已停用")
			}
			row.RequestedMS = max(now, row.StartedMS+1, row.RequestedMS)
			if err := tx.Table("support_directory_sync").Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "channel_id"}, {Name: "bot_identity"}},
				DoUpdates: clause.Assignments(map[string]any{"requested_ms": row.RequestedMS}),
			}).Create(&row).Error; err != nil {
				return err
			}
			row, err = directoryRowFor(tx, tenant, channel, ch.BotIdentity)
			if err != nil {
				return err
			}
		}
		snapshot, err := decodeDirectory(row)
		if err != nil {
			return err
		}
		// An old group snapshot must not be exposed after its group is removed.
		var calendar Calendar
		if err := calendar.loadGroups(tx, tenant, ch); err != nil {
			return err
		}
		visible := map[string]DirectoryGroup{}
		for _, group := range calendar.Groups {
			if value, ok := snapshot.Groups[group.ChatID]; ok {
				visible[group.ChatID] = value
			}
		}
		snapshot.Groups = visible
		result = DirectoryState{DirectorySnapshot: snapshot, State: row.state(now), FinishedMS: row.FinishedMS}
		if row.FinishedMS != 0 {
			result.NextCheckMS = row.FinishedMS + directoryInterval.Milliseconds()
		}
		if !ch.Enabled {
			result.State = "disabled"
		}
		return nil
	})
	return result, err
}

func statusFor(err error, previous DirectoryStatus, now int64) DirectoryStatus {
	previous.AttemptedMS = now
	if err == nil {
		previous.Status = "ready"
		previous.SyncedMS = now
		return previous
	}
	var reason DirectoryError
	previous.Status = "unavailable"
	if errors.As(err, &reason) {
		switch reason {
		case "permission_denied", "group_unsupported", "scope_unavailable":
			previous.Status = string(reason)
		}
	}
	return previous
}

// SyncDirectoryOnce claims a daily or requested sync for the currently bound
// worker. Remote I/O runs outside the roster transaction. A new connection
// fences old workers; failures preserve the previous complete snapshot.
func SyncDirectoryOnce(ctx context.Context, db *gorm.DB, tenant uint64, channel, bot string, revision, epoch int64, reader DirectoryReader, now time.Time) (bool, error) {
	db = directoryDB(db.WithContext(ctx))
	started := now.UnixMilli()
	var claimed directoryRow
	var groups []Group
	active := func(tx *gorm.DB) *gorm.DB {
		return channels(tx, tenant).Where("id=? AND bot_identity=? AND enabled=? AND binding_revision=? AND connection_epoch=?", channel, bot, true, revision, epoch)
	}
	err := db.Transaction(func(tx *gorm.DB) error {
		var ch Channel
		if err := active(tx).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&ch).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		row, err := directoryRowFor(tx, tenant, channel, bot)
		if err != nil {
			return err
		}
		if !row.due(started) || (row.LeaseUntil > started && row.ConnectionEpoch == epoch) {
			return nil
		}
		var calendar Calendar
		if err = calendar.loadGroups(tx, tenant, ch); err != nil {
			return err
		}
		groups = calendar.Groups
		row.StartedMS, row.LeaseUntil, row.ConnectionEpoch = started, started+directoryLease.Milliseconds(), epoch
		if err := tx.Table("support_directory_sync").Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "tenant_id"}, {Name: "channel_id"}, {Name: "bot_identity"}},
			DoUpdates: clause.AssignmentColumns([]string{"started_ms", "lease_until", "connection_epoch"}),
		}).Create(&row).Error; err != nil {
			return err
		}
		claimed = row
		return nil
	})
	if err != nil || claimed.ChannelID == "" {
		return false, err
	}
	snapshot, err := decodeDirectory(claimed)
	if err != nil {
		return true, err
	}
	org, err := reader.ReadOrganization(ctx)
	snapshot.Organization.DirectoryStatus = statusFor(err, snapshot.Organization.DirectoryStatus, started)
	if err == nil {
		sort.Slice(org.People, func(i, j int) bool { return org.People[i].StaffID < org.People[j].StaffID })
		snapshot.Organization.OrganizationDirectory = org
	}
	results := map[string]DirectoryGroup{}
	for _, group := range groups {
		if !group.Enabled {
			continue
		}
		previous := snapshot.Groups[group.ChatID]
		members, err := reader.ReadGroup(ctx, group.ChatID)
		previous.DirectoryStatus = statusFor(err, previous.DirectoryStatus, started)
		if err == nil {
			previous.MemberIDs = unique(members)
			sort.Strings(previous.MemberIDs)
		}
		results[group.ChatID] = previous
	}
	snapshot.Groups = results
	payload, err := json.Marshal(snapshot)
	if err != nil {
		return true, err
	}
	// Record a completed or failed attempt even when the provider request
	// timed out. The binding/epoch check still fences a replaced worker.
	commitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err = db.WithContext(commitCtx).Transaction(func(tx *gorm.DB) error {
		var ch Channel
		if err := active(tx).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&ch).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		return directoryScope(tx, tenant, channel, bot).Where("started_ms=? AND connection_epoch=?", started, epoch).
			Updates(map[string]any{"finished_ms": max(started, time.Now().UnixMilli()), "lease_until": 0, "snapshot_json": string(payload)}).Error
	})
	return true, err
}

// A successful member snapshot can disprove an earlier manual verification.
// Unknown/failed reads never manufacture a membership result.
func directoryGroupMembers(db *gorm.DB, tenant uint64, channel, chat string) ([]string, bool, error) {
	var ch Channel
	if err := channels(db, tenant).Where("id=?", channel).Take(&ch).Error; err != nil {
		return nil, false, err
	}
	row, err := directoryRowFor(db, tenant, channel, ch.BotIdentity)
	if err != nil {
		return nil, false, err
	}
	snapshot, err := decodeDirectory(row)
	if err != nil {
		return nil, false, err
	}
	group := snapshot.Groups[chat]
	return group.MemberIDs, group.SyncedMS != 0, nil
}
