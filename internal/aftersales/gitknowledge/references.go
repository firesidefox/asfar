package gitknowledge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Auxiliary references are untrusted navigation hints. They never become
// knowledge documents, chunks, approvals or independently citable evidence.
type gitReference struct {
	TenantID                   uint64 `gorm:"primaryKey;autoIncrement:false"`
	KBID                       string `gorm:"primaryKey;column:kb_id"`
	Path                       string `gorm:"primaryKey"`
	Blob, Content, Fingerprint string
}

func (gitReference) TableName() string { return "support_git_references" }

func (r gitReference) fingerprint() string {
	data, _ := json.Marshal([]any{r.TenantID, r.KBID, r.Path, r.Blob, r.Content})
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

const runbook = "10_现场支持/售后支持/Runbook/"

var cveSnapshot = regexp.MustCompile("^" + runbook + `安全与漏洞/CVE影响评估/_证据/CVE-[0-9A-Za-z_-]+\.json$`)

func auxiliaryPath(name string) bool {
	const modules = "00_产品事实/产品模块/"
	switch {
	case name == "AGENTS.md" || name == "README.md":
		return true
	case strings.HasPrefix(name, ".agents/skills/nsag-"):
		return !strings.HasPrefix(name, ".agents/skills/nsag-/") && strings.HasSuffix(name, ".md") && referencePath(name)
	case name == modules+"_MODULE_REGISTRY.toml" || name == runbook+"License与授权/_素材/license-release-manufacturer-catalog.json":
		return true
	case cveSnapshot.MatchString(name):
		return safePath(name)
	case strings.HasPrefix(name, modules) && strings.HasSuffix(name, "/_FACTS.toml"):
		return strings.Count(name, "/") == 3 && safePath(name)
	case !strings.HasSuffix(name, ".md") || !(strings.HasPrefix(name, "00_产品事实/") || strings.HasPrefix(name, "10_现场支持/")):
		return false
	}
	// Allow exactly the two material directories otherwise excluded by
	// safePath, retaining its hidden, script and sensitive-path checks.
	for _, marker := range []string{"/source-material/", "/_素材/"} {
		if strings.Contains(name, marker) {
			return safePath(strings.Replace(name, marker, "/references/", 1))
		}
	}
	return false
}

func referenceRows(ctx context.Context, tx *gorm.DB, tenant uint64, kbID string) (map[string]gitReference, error) {
	if t, ok := types.TenantIDFromContext(ctx); (ok && t != tenant) || tenant == 0 || kbID == "" || tx == nil || tx.Dialector.Name() != "sqlite" {
		return nil, errors.New("tenant and SQLite knowledge base required")
	}
	db := tx.WithContext(ctx)
	var exists bool
	if err := db.Raw("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='support_git_references')").Scan(&exists).Error; err != nil || !exists {
		return nil, err
	}
	var rows []gitReference
	if err := db.Where("tenant_id=? AND kb_id=?", tenant, kbID).Limit(maxReplayFiles + 1).Find(&rows).Error; err != nil {
		return nil, err
	}
	remaining := maxReplayBytes
	out := make(map[string]gitReference, len(rows))
	for _, r := range rows {
		remaining -= len(r.Content)
		if remaining < 0 || len(rows) > maxReplayFiles || !auxiliaryPath(r.Path) || !objectID.MatchString(r.Blob) ||
			!utf8.ValidString(r.Content) || r.Content == "" || strings.ContainsRune(r.Content, 0) || r.Fingerprint != r.fingerprint() {
			return nil, ErrConflict
		}
		out[r.Path] = r
	}
	return out, nil
}

// ReadReferences supports older and offline databases without this table.
func ReadReferences(ctx context.Context, tx *gorm.DB, tenant uint64, kbID string) (map[string]string, error) {
	rows, err := referenceRows(ctx, tx, tenant, kbID)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for name, row := range rows {
		out[name] = row.Content
	}
	return out, nil
}

// SyncReferences runs in the full publication transaction. Only changed
// blobs go through readChanges, which sanitizes each complete file before
// any text is persisted. An ineligible replacement withdraws its old text.
func SyncReferences(ctx context.Context, tx *gorm.DB, tenant uint64, kbID, repo, commit string, refresh ...string) (int, error) {
	old, err := referenceRows(ctx, tx, tenant, kbID)
	if err != nil {
		return 0, err
	}
	if err := checkCommit(ctx, repo, commit); err != nil {
		return 0, err
	}
	files, err := listTree(ctx, repo, commit, auxiliaryPath, "AGENTS.md", "README.md", ".agents/skills/", "00_产品事实/", "10_现场支持/")
	if err != nil {
		return 0, err
	}
	tx = tx.WithContext(ctx)
	if old == nil {
		if err := tx.Migrator().CreateTable(&gitReference{}); err != nil {
			return 0, err
		}
	}
	remaining, count := maxReplayBytes, 0
	var changed []file
	for _, f := range files {
		remaining -= f.size
		if remaining < 0 || len(files) > maxReplayFiles {
			return 0, errors.New("Git reference limit exceeded")
		}
		if old[f.path].Blob == f.blob && !slices.Contains(refresh, f.blob) {
			delete(old, f.path)
			count++
		} else {
			changed = append(changed, f)
		}
	}
	err = readChanges(ctx, repo, changed, func(f file, _ []byte, body string) error {
		r := gitReference{TenantID: tenant, KBID: kbID, Path: f.path, Blob: f.blob, Content: body}
		r.Fingerprint = r.fingerprint()
		prior := old[f.path]
		delete(old, f.path)
		count++
		if prior.Fingerprint == r.Fingerprint {
			return nil
		}
		return tx.Clauses(clause.OnConflict{DoUpdates: clause.AssignmentColumns([]string{"blob", "content", "fingerprint"})}).Create(&r).Error
	})
	if err != nil {
		return 0, err
	}
	for _, r := range old {
		if slices.Contains(refresh, r.Blob) {
			return 0, ErrConflict
		}
		if err := tx.Delete(&r).Error; err != nil {
			return 0, err
		}
	}
	return count, nil
}
