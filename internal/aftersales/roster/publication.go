package roster

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/publication"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// RegisterPublication exposes a read-only view of the configured publication.
// This reads no agent credentials and does not probe or reload the bot.
func RegisterPublication(group *gin.RouterGroup, db *gorm.DB) {
	// Validate the live inputs on every request, but avoid rebuilding
	// the complete search index when the publication is unchanged.
	var publications publication.Cache
	group.GET("/publication", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		ctx := c.Request.Context()
		tenant, ok := types.TenantIDFromContext(ctx)
		if !ok || tenant == 0 {
			c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "缺少有效租户"})
			return
		}
		if !types.TenantRoleFromContext(ctx).HasPermission(types.TenantRoleAdmin) {
			c.JSON(http.StatusForbidden, gin.H{"success": false, "message": "需要租户管理员权限"})
			return
		}
		params := c.Request.URL.Query()
		id := params.Get("channel_id")
		if id == "" || len(params) != 1 || len(params["channel_id"]) != 1 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请指定一个售后频道"})
			return
		}
		var channel Channel
		err := channels(db.WithContext(ctx), tenant).Where("id=?", id).Take(&channel).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "售后频道不存在"})
			return
		}
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "售后频道暂不可用"})
			return
		}
		// Match the D publication used by the DingTalk service. Never include
		// the runtime binding digest, which also depends on model credentials.
		sync := readGitSync(tenant, channel.ID)
		data := gin.H{
			"enabled":  channel.Enabled,
			"snapshot": readSnapshot(tenant, channel.ID),
			"git_sync": sync,
		}
		if sync.State != "unbound" {
			if release := gitReleaseStatus(db.WithContext(ctx), tenant, os.Getenv("WEKNORA_SUPPORT_GIT_SYNC_KB")); release != nil {
				data["git_release"] = release
			}
		}
		var current string
		if pub, err := publications.Load(ctx, db, tenant, "D"); err == nil {
			current = pub.ID
			data["publication"] = gin.H{"version": pub.ID[:12], "group": pub.Engine.Group(), "git": pub.Engine.GitPublication()}
		}
		data["history"] = publicationHistory(db.WithContext(ctx), tenant, channel.ID, current)
		c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
	})
}

func gitReleaseStatus(db *gorm.DB, tenant uint64, kb string) gin.H {
	r, err := publication.ReadGitRelease(db, tenant, kb, "")
	if err == nil && r.ID == 0 {
		return nil
	}
	if err != nil || !syncCommit.MatchString(r.CommitSHA) || r.Revision < 1 || r.RecordedMS < 1 || r.RecordedMS > 253402300799999 {
		return gin.H{"state": "unavailable"}
	}
	state := "following"
	if r.Pinned {
		state = "pinned"
	}
	return gin.H{"state": state, "commit": r.CommitSHA[:12], "recorded_at": time.UnixMilli(r.RecordedMS).UTC(), "revision": r.Revision}
}

type snapshotStatus struct {
	State          string     `json:"state"`
	Version        string     `json:"version,omitempty"`
	LoadedVersion  string     `json:"loaded_version,omitempty"`
	LastSuccessAt  *time.Time `json:"last_success_at,omitempty"`
	LoadedAt       *time.Time `json:"loaded_at,omitempty"`
	AttemptedAt    *time.Time `json:"attempted_at,omitempty"`
	ErrorSource    string     `json:"error_source,omitempty"`
	NeedsReload    bool       `json:"needs_reload"`
	MissingMirrors *int       `json:"missing_mirrors,omitempty"`
}

var snapshotDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Both status files are private and must be read only after checking the
// deployment bindings. The request never selects a path.
func readPrivateStatus(root string) ([]byte, error) {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root {
		return nil, os.ErrInvalid
	}
	dir, err := os.Lstat(root)
	if err != nil {
		return nil, err
	}
	if !dir.IsDir() || dir.Mode().Perm()&0077 != 0 {
		return nil, os.ErrInvalid
	}
	name := filepath.Join(root, "status.json")
	const limit = 64 << 10
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > limit {
		return nil, os.ErrInvalid
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if opened, err := f.Stat(); err != nil || !os.SameFile(info, opened) {
		return nil, os.ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(raw) > limit {
		return nil, os.ErrInvalid
	}
	return raw, err
}

func installedProjectionPair(root string, versions map[string]string) bool {
	// refresh_snapshots.py publishes a relative link named by the two
	// projections alone. Optional source changes do not move current.
	pair, _ := json.Marshal(map[string]string{"client": versions["client"], "scope": versions["scope"]})
	generation := fmt.Sprintf("%x", sha256.Sum256(pair))
	active, err := os.Readlink(filepath.Join(root, "current"))
	if err != nil || active != generation {
		return false
	}
	path := filepath.Join(root, generation)
	dir, err := os.Lstat(path)
	if err != nil || !dir.IsDir() || dir.Mode().Perm()&0077 != 0 {
		return false
	}
	// Keep this status check metadata-only. Refresh and reload verify contents.
	present := func(name string, limit int64) bool {
		info, err := os.Lstat(filepath.Join(path, name))
		return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0 &&
			info.Mode().Perm()&0400 != 0 && info.Size() > 0 && info.Size() <= limit
	}
	return present("knowledge.sqlite", 128<<20) && present("nsag-redmine.json", 2<<20)
}

func readSnapshot(tenant uint64, channel string) snapshotStatus {
	root := os.Getenv("WEKNORA_SUPPORT_SNAPSHOT_ROOT")
	if root == "" || os.Getenv("WEKNORA_SUPPORT_SNAPSHOT_TENANT") != strconv.FormatUint(tenant, 10) ||
		os.Getenv("WEKNORA_SUPPORT_SNAPSHOT_CHANNEL") != channel {
		return snapshotStatus{State: "unbound"}
	}
	bad := snapshotStatus{State: "unavailable"}
	raw, err := readPrivateStatus(root)
	var file struct {
		snapshotStatus
		Versions   map[string]string `json:"versions"`
		SourceGaps []string          `json:"source_gaps"`
	}
	if err != nil || json.Unmarshal(raw, &file) != nil || file.AttemptedAt == nil {
		return bad
	}
	s := file.snapshotStatus
	s.State, s.MissingMirrors, s.NeedsReload = "ready", nil, false
	switch s.ErrorSource {
	case "":
	case "scope", "client", "gateway_sources", "client_sources", "storage":
		s.State = "failed"
	default:
		return bad
	}
	if s.Version == "" {
		if s.State != "failed" || file.Versions != nil || s.LoadedVersion != "" || s.LoadedAt != nil || s.LastSuccessAt != nil {
			return bad
		}
		return s
	}
	// refresh_snapshots.py hashes compact, key-sorted JSON. Compare full
	// digests for reload decisions and expose short display prefixes only.
	// The bot always pairs the two projections. Each source inventory
	// contributes a digest only when that inventory is mounted.
	if file.Versions["client"] == "" || file.Versions["scope"] == "" {
		return bad
	}
	for key, revision := range file.Versions {
		switch key {
		case "scope", "client", "gateway_sources", "client_sources":
			if !snapshotDigest.MatchString(revision) {
				return bad
			}
		default:
			return bad
		}
	}
	versions, _ := json.Marshal(file.Versions)
	if fmt.Sprintf("%x", sha256.Sum256(versions)) != s.Version || s.LastSuccessAt == nil {
		return bad
	}
	if (s.LoadedVersion != "" || s.LoadedAt != nil) && (!snapshotDigest.MatchString(s.LoadedVersion) || s.LoadedAt == nil) {
		return bad
	}
	if !installedProjectionPair(root, file.Versions) {
		return bad
	}
	s.NeedsReload = s.Version != s.LoadedVersion
	s.Version = s.Version[:12]
	if s.LoadedVersion != "" {
		s.LoadedVersion = s.LoadedVersion[:12]
	}
	if file.SourceGaps != nil && s.State == "ready" {
		count := len(file.SourceGaps)
		s.MissingMirrors = &count
	}
	return s
}
