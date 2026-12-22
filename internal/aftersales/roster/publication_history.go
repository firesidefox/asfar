package roster

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"gorm.io/gorm"
)

const loadLimit = 20

// LoadRecorder belongs to one active Stream connection. Use only the
// model name, never the credential-dependent runtime revision.
type LoadRecorder struct {
	DB                         *gorm.DB
	Tenant                     uint64
	Channel                    string
	Revision, Connection       int64
	Guidance, Bridge, Snapshot string

	mu   sync.Mutex
	last loadProfile
}

type loadProfile struct {
	Publication  string `json:"publication"`
	Model        string `json:"model"`
	DirectImages bool   `json:"direct_images"`
	Guidance     string `json:"guidance"`
	Bridge       string `json:"bridge"`
	Snapshot     string `json:"snapshot,omitempty"`
}

type storedProfile struct {
	loadProfile
	ManifestHash string `json:"manifest_hash"`
}

var modelLabel = regexp.MustCompile(`^[A-Za-z0-9][a-zA-Z0-9_:.+-]{0,127}$`)
var guidanceLabel = regexp.MustCompile(`^guidance-v[0-9]{1,10}$`)

// ValidModelLabel limits both load and ticket history to displayable model names.
func ValidModelLabel(name string) bool {
	return modelLabel.MatchString(name) && !strings.HasPrefix(strings.ToLower(name), "sk-")
}

func (p loadProfile) valid() bool {
	return ValidModelLabel(p.Model) && guidanceLabel.MatchString(p.Guidance) && snapshotDigest.MatchString(p.Publication) &&
		snapshotDigest.MatchString(p.Bridge) && (p.Snapshot == "" || snapshotDigest.MatchString(p.Snapshot))
}

func (r *LoadRecorder) Record(ctx context.Context, id string, engine *retrieval.Engine, model string, direct bool) error {
	profile := loadProfile{Publication: id, Model: model, DirectImages: direct, Guidance: r.Guidance, Bridge: r.Bridge, Snapshot: r.Snapshot}
	if !profile.valid() || engine == nil || engine.Group() != "D" {
		return errors.New("invalid publication load")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == profile {
		return nil
	}
	raw, err := json.Marshal(engine.GitManifest())
	if err != nil {
		return err
	}
	stored, err := json.Marshal(storedProfile{profile, fmt.Sprintf("%x", sha256.Sum256(raw))})
	if err != nil {
		return err
	}
	// One guarded insert avoids a stale receiver recording loads for the new
	// binding. Always order by insertion, even for loads in the same millisecond.
	err = r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Exec(`INSERT INTO support_publication_loads(tenant_id,channel_id,binding_revision,connection_epoch,loaded_ms,profile,manifest)
 SELECT tenant_id,id,binding_revision,connection_epoch,?,?,? FROM im_channels
 WHERE tenant_id=? AND id=? AND binding_revision=? AND connection_epoch=? AND enabled=?
 AND platform='dingtalk' AND scenario='after_sales' AND mode='websocket' AND session_mode='user'
 AND agent_id<>'' AND bot_identity LIKE 'dingtalk:_%' AND deleted_at IS NULL`, time.Now().UnixMilli(), string(stored), string(raw),
			r.Tenant, r.Channel, r.Revision, r.Connection, true)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errConflict
		}
		return tx.Exec(`DELETE FROM support_publication_loads WHERE tenant_id=? AND channel_id=? AND id NOT IN
 (SELECT id FROM support_publication_loads WHERE tenant_id=? AND channel_id=? AND binding_revision=? ORDER BY id DESC LIMIT ?)`,
			r.Tenant, r.Channel, r.Tenant, r.Channel, r.Revision, loadLimit).Error
	})
	if err == nil {
		r.last = profile
	}
	return err
}

type loadSummary struct {
	loadProfile
	LoadedAt        time.Time             `json:"loaded_at"`
	ConnectionEpoch int64                 `json:"connection_epoch"`
	Documents       int                   `json:"documents"`
	Changes         *retrieval.GitChanges `json:"changes,omitempty"`
}

type loadHistory struct {
	State   string        `json:"state"`
	Current *bool         `json:"current,omitempty"`
	Loads   []loadSummary `json:"loads"`
}

func publicationHistory(db *gorm.DB, tenant uint64, channel, current string) loadHistory {
	bad := loadHistory{State: "unavailable", Loads: []loadSummary{}}
	var rows []struct {
		LoadedMS          int64 `gorm:"column:loaded_ms"`
		ConnectionEpoch   int64
		Profile, Manifest string
	}
	// This endpoint cannot read a prior binding or write a new observation.
	if err := db.Raw(`SELECT l.loaded_ms,l.connection_epoch,l.profile,l.manifest FROM support_publication_loads l
 JOIN im_channels c ON c.tenant_id=l.tenant_id AND c.id=l.channel_id AND c.binding_revision=l.binding_revision
 WHERE l.tenant_id=? AND l.channel_id=? AND c.deleted_at IS NULL AND c.scenario='after_sales'
 ORDER BY l.id DESC LIMIT ?`, tenant, channel, loadLimit).Scan(&rows).Error; err != nil {
		return bad
	}
	result := loadHistory{State: "empty", Loads: []loadSummary{}}
	var latest retrieval.GitManifest
	for i, row := range rows {
		var saved storedProfile
		var manifest retrieval.GitManifest
		if json.Unmarshal([]byte(row.Profile), &saved) != nil || !saved.valid() || row.LoadedMS <= 0 || row.ConnectionEpoch <= 0 ||
			saved.ManifestHash != fmt.Sprintf("%x", sha256.Sum256([]byte(row.Manifest))) ||
			json.Unmarshal([]byte(row.Manifest), &manifest) != nil || manifest.Documents == nil {
			return bad
		}
		summary := loadSummary{loadProfile: saved.loadProfile, LoadedAt: time.UnixMilli(row.LoadedMS).UTC(),
			ConnectionEpoch: row.ConnectionEpoch, Documents: len(manifest.Documents)}
		if i == 0 {
			latest = manifest
			result.State = "ready"
			if current != "" {
				matches := current == summary.Publication
				result.Current = &matches
			}
		} else {
			changes := latest.ChangesFrom(manifest)
			summary.Changes = &changes
		}
		summary.Publication, summary.Bridge = summary.Publication[:12], summary.Bridge[:12]
		if summary.Snapshot != "" {
			summary.Snapshot = summary.Snapshot[:12]
		}
		result.Loads = append(result.Loads, summary)
	}
	return result
}
