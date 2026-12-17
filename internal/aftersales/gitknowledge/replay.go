package gitknowledge

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/Tencent/WeKnora/internal/types"
	"gorm.io/gorm"
)

const maxReplayFiles = 4096
const maxReplayBytes = 32 << 20

// ReplayFiles reads a fixed commit against an isolated SQLite snapshot. The
// result is raw, untrusted text, including the reference-only workflow files.
// The caller must sanitize it and enforce publication scope before exposing it.
func ReplayFiles(ctx context.Context, db *gorm.DB, tenant uint64, kbID, repo, commit string) (map[string]string, error) {
	if t, ok := types.TenantIDFromContext(ctx); (ok && t != tenant) || tenant == 0 || kbID == "" || db == nil || db.Dialector.Name() != "sqlite" {
		return nil, errors.New("tenant and SQLite knowledge base required")
	}
	db = db.WithContext(ctx)
	var kb types.KnowledgeBase
	if err := db.Where("tenant_id=? AND id=? AND is_temporary=?", tenant, kbID, false).Take(&kb).Error; err != nil {
		return nil, err
	}
	if kb.Type != types.KnowledgeBaseTypeDocument || !kb.IsKeywordEnabled() || kb.IsVectorEnabled() {
		return nil, errors.New("Git replay needs a keyword-only document knowledge base")
	}
	files, err := list(ctx, repo, commit)
	if err != nil {
		return nil, err
	}
	var sources []source
	if err := db.Where("tenant_id=? AND kb_id=?", tenant, kbID).Limit(maxReplayFiles + 1).Find(&sources).Error; err != nil {
		return nil, err
	}
	if len(sources) > maxReplayFiles {
		return nil, errors.New("Git replay file limit exceeded")
	}
	byPath := make(map[string]source, len(sources))
	for _, s := range sources {
		byPath[s.Path] = s
	}
	// An unchanged document retains its original GitCommit across Syncs.
	// Check its path and exact blob in the requested tree, not the branch tip.
	var selected []file
	for _, f := range files {
		if s, ok := byPath[f.path]; ok && s.Blob == f.blob {
			selected = append(selected, f)
		}
	}
	out := make(map[string]string)
	remaining := maxReplayBytes
	read := func(files []file, reference bool) error {
		if len(files)+len(out) > maxReplayFiles {
			return errors.New("Git replay file limit exceeded")
		}
		for _, f := range files {
			remaining -= f.size
			if remaining < 0 {
				return errors.New("Git replay byte limit exceeded")
			}
		}
		return readChanges(ctx, repo, files, func(f file, raw []byte, _ string) error {
			if !reference {
				valid, err := byPath[f.path].matchesReplay(db, raw)
				if err != nil || !valid {
					return err
				}
			}
			out[f.path] = string(raw)
			return nil
		})
	}
	if err := read(selected, false); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrConflict
	}
	refs, err := listTree(ctx, repo, commit, referencePath, "AGENTS.md", "README.md", ".agents/skills/")
	if err != nil {
		return nil, err
	}
	if err := read(refs, true); err != nil {
		return nil, err
	}
	return out, nil
}

func (s source) matchesReplay(db *gorm.DB, raw []byte) (bool, error) {
	var doc types.Knowledge
	err := db.Select("custom_metadata", "file_hash").
		Where("tenant_id=? AND knowledge_base_id=? AND id=?", s.TenantID, s.KBID, s.KnowledgeID).
		Where("type=? AND enable_status=? AND parse_status=?", types.KnowledgeTypeManual, "enabled", types.ParseStatusCompleted).
		Take(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var origin map[string]string
	if json.Unmarshal(doc.CustomMetadata, &origin) != nil || origin["git_path"] != s.Path ||
		origin["git_blob"] != s.Blob || origin["git_commit"] != s.GitCommit || doc.FileHash != fmt.Sprintf("%x", sha256.Sum256(raw)) {
		return false, nil
	}
	hash, err := s.fingerprint(db)
	if errors.Is(err, ErrConflict) {
		return false, nil
	}
	return err == nil && hash == s.Fingerprint, err
}

func referencePath(name string) bool {
	if name == "AGENTS.md" || name == "README.md" {
		return true
	}
	rel, ok := strings.CutPrefix(name, ".agents/skills/")
	if !ok {
		return false
	}
	parts := strings.Split(rel, "/")
	if len(parts) == 2 && parts[1] == "SKILL.md" {
		return safePath(parts[0])
	}
	if len(parts) != 3 || parts[1] != "references" {
		return false
	}
	ext := path.Ext(parts[2])
	return (ext == ".md" || ext == ".json") && safePath(rel)
}
