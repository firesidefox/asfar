// Package gitknowledge imports the reviewed-source tree into a dedicated
// WeKnora document KB. It never creates or updates after-sales approvals.
package gitknowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/gitlinks"
	"github.com/Tencent/WeKnora/internal/application/repository/retriever/sqlite"
	"github.com/Tencent/WeKnora/internal/infrastructure/chunker"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Report maps only successfully verified live Git documents, never manual additions.
type Report struct {
	Paths                              map[string]string
	Blobs                              map[string]string
	Added, Updated, Removed, Unchanged int
}

var ErrConflict = errors.New("Git 资料已在知识库中修改或移除，请核对后再同步")
var ErrNeedsWrite = errors.New("Git 同步需要写事务")

// The native custom metadata is visible and editable. Keep the authoritative
// ownership and last imported content fingerprint separately.
type source struct {
	TenantID                     uint64 `gorm:"primaryKey;autoIncrement:false"`
	KBID                         string `gorm:"primaryKey;column:kb_id"`
	Path                         string `gorm:"primaryKey"`
	KnowledgeID                  string `gorm:"uniqueIndex"`
	Blob, GitCommit, Fingerprint string
	Version                      int
}

func (source) TableName() string { return "support_git_documents" }

type syncMode int

const (
	syncSnapshot syncMode = iota
	checkSnapshot
	refreshLinks
)

// Sync applies a full immutable snapshot to the caller's SQLite transaction.
// Return the error to the transaction owner so all changes (including native
// FTS and any publication updates made by the caller) roll back together.
// Optional full blob IDs reapply the importer to verified unchanged files.
func Sync(ctx context.Context, db *gorm.DB, kbID, repo, commit string, refresh ...string) (Report, error) {
	return syncDocuments(ctx, db, kbID, repo, commit, syncSnapshot, refresh...)
}

// Check verifies the same fingerprints and paths as Sync on a read snapshot.
// On ErrNeedsWrite the caller must run Sync again inside its write transaction.
func Check(ctx context.Context, db *gorm.DB, kbID, repo, commit string) (Report, error) {
	return syncDocuments(ctx, db, kbID, repo, commit, checkSnapshot)
}

// RefreshLinks backfills missing or first-heading-only links on an unchanged Git snapshot.
// As with Sync, the caller must roll back the publication transaction on error.
func RefreshLinks(ctx context.Context, db *gorm.DB, kbID, repo, commit string) (Report, error) {
	return syncDocuments(ctx, db, kbID, repo, commit, refreshLinks)
}

func syncDocuments(ctx context.Context, db *gorm.DB, kbID, repo, commit string, mode syncMode, refresh ...string) (Report, error) {
	tenant, ok := types.TenantIDFromContext(ctx)
	if !ok || tenant == 0 || kbID == "" || db == nil || db.Dialector.Name() != "sqlite" {
		return Report{}, errors.New("tenant and SQLite knowledge base required")
	}
	db = db.WithContext(ctx)
	var kb types.KnowledgeBase
	if err := db.Where("tenant_id=? AND id=? AND is_temporary=?", tenant, kbID, false).Take(&kb).Error; err != nil {
		return Report{}, err
	}
	if kb.Type != types.KnowledgeBaseTypeDocument || !kb.IsKeywordEnabled() || kb.IsVectorEnabled() {
		return Report{}, errors.New("Git sync needs a keyword-only document knowledge base")
	}
	files, err := list(ctx, repo, commit)
	if err != nil {
		return Report{}, err
	}
	if !db.Migrator().HasTable(&source{}) {
		if mode != syncSnapshot {
			return Report{}, ErrNeedsWrite
		}
		if err := db.Migrator().CreateTable(&source{}); err != nil {
			return Report{}, err
		}
	}
	var old []source
	if err := db.Where("tenant_id=? AND kb_id=?", tenant, kbID).Find(&old).Error; err != nil {
		return Report{}, err
	}
	// A partial restore can lose just one tracking row. Without it a Git
	// withdrawal would silently leave the old document and approval behind.
	// Never claim or delete an untracked document automatically.
	var orphan string
	if err := db.Model(&types.Knowledge{}).Select("id").
		Where("tenant_id=? AND knowledge_base_id=? AND type=?", tenant, kbID, types.KnowledgeTypeManual).
		Where("NOT EXISTS (SELECT 1 FROM support_git_documents g WHERE g.tenant_id=? AND g.kb_id=? AND g.knowledge_id=knowledges.id)", tenant, kbID).
		Where(`CASE WHEN json_valid(custom_metadata) THEN
			json_extract(custom_metadata, '$.git_path') <> '' AND json_extract(custom_metadata, '$.git_blob') <> ''
			AND json_extract(custom_metadata, '$.git_commit') <> '' END`).
		Limit(1).Scan(&orphan).Error; err != nil {
		return Report{}, err
	}
	if orphan != "" {
		return Report{}, fmt.Errorf("%w (%s)", ErrConflict, orphan)
	}
	prior := make(map[string]source, len(old))
	for _, s := range old {
		hash, err := s.fingerprint(db)
		if err != nil {
			return Report{}, err
		}
		if hash != s.Fingerprint {
			return Report{}, fmt.Errorf("%w (%s)", ErrConflict, s.KnowledgeID)
		}
		prior[s.Path] = s
	}
	result := Report{Paths: make(map[string]string), Blobs: make(map[string]string)}
	if mode == refreshLinks {
		stale := errors.New("Git 文档有变化，请先执行普通同步")
		err := readChanges(ctx, repo, files, func(f file, raw []byte, _ string) error {
			s, ok := prior[f.path]
			if !ok || s.Blob != f.blob {
				return stale
			}
			changed, err := s.addLinks(db, gitlinks.Encode(f.path, raw, documentPath))
			if err != nil {
				return err
			}
			if changed {
				result.Updated++
			} else {
				result.Unchanged++
			}
			result.Paths[f.path], result.Blobs[f.path] = s.KnowledgeID, s.Blob
			delete(prior, f.path)
			return nil
		})
		if err != nil {
			return Report{}, err
		}
		if len(prior) != 0 {
			return Report{}, stale
		}
		return result, nil
	}
	var pending []file
	recheck := make(map[string]string)
	for _, f := range files {
		if s, ok := prior[f.path]; ok && s.Blob == f.blob {
			// An earlier import hid the entire listener. Rebuild just that
			// document once, after verifying its old fingerprint above.
			if f.path == portTablePath {
				var format string
				if err := db.Model(&types.Knowledge{}).Where("tenant_id=? AND knowledge_base_id=? AND id=?", tenant, kbID, s.KnowledgeID).
					Select("coalesce(json_extract(custom_metadata, '$.git_port_format'), '')").Scan(&format).Error; err != nil {
					return Report{}, err
				}
				if format != portFormat {
					pending = append(pending, f)
					continue
				}
			}
			if slices.Contains(refresh, f.blob) {
				var body string
				if err := db.Model(&types.Knowledge{}).Where("tenant_id=? AND knowledge_base_id=? AND id=?", tenant, kbID, s.KnowledgeID).
					Select("json_extract(metadata, '$.content')").Scan(&body).Error; err != nil {
					return Report{}, err
				}
				recheck[f.path] = body
				pending = append(pending, f)
				continue
			}
			result.Paths[f.path], result.Blobs[f.path] = s.KnowledgeID, s.Blob
			result.Unchanged++
			delete(prior, f.path)
		} else {
			pending = append(pending, f)
		}
	}
	if len(prior) == 0 && len(pending) == 0 {
		return result, nil
	}
	if mode == checkSnapshot {
		if len(prior) > 0 {
			return Report{}, ErrNeedsWrite
		}
		// New paths may be skipped (e.g. binary or LFS). Apply the usual
		// filters before asking for a writer or initializing the FTS index.
		return result, readChanges(ctx, repo, pending, func(file, []byte, string) error {
			return ErrNeedsWrite
		})
	}
	index := sqlite.NewSQLiteRetrieveEngineRepository(db)
	err = readChanges(ctx, repo, pending, func(f file, raw []byte, body string) error {
		s, exists := prior[f.path]
		if old, ok := recheck[f.path]; ok {
			delete(recheck, f.path)
			if old == body {
				result.Paths[f.path], result.Blobs[f.path] = s.KnowledgeID, s.Blob
				result.Unchanged++
				delete(prior, f.path)
				return nil
			}
		}
		if exists {
			if err := s.clear(ctx, db, index); err != nil {
				return err
			}
			result.Updated++
		} else {
			s = source{TenantID: tenant, KBID: kbID, Path: f.path, KnowledgeID: uuid.NewString()}
			result.Added++
		}
		s.Blob, s.GitCommit = f.blob, commit
		s.Version++
		if err := s.write(ctx, db, index, raw, body); err != nil {
			return err
		}
		result.Paths[f.path], result.Blobs[f.path] = s.KnowledgeID, s.Blob
		delete(prior, f.path)
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	// A skipped blob during reprocessing cannot authorize a withdrawal.
	if len(recheck) != 0 {
		return Report{}, ErrConflict
	}
	// A rename is a withdrawal plus a new document. Never carry an approval
	// across paths, including when two documents have identical contents.
	for _, s := range prior {
		if err := s.clear(ctx, db, index); err != nil {
			return Report{}, err
		}
		if err := db.Where("tenant_id=? AND knowledge_base_id=? AND id=?", tenant, kbID, s.KnowledgeID).
			Delete(&types.Knowledge{}).Error; err != nil {
			return Report{}, err
		}
		if err := db.Delete(&s).Error; err != nil {
			return Report{}, err
		}
		result.Removed++
	}
	return result, nil
}

func (s source) addLinks(db *gorm.DB, links types.JSON) (bool, error) {
	if len(links) == 0 {
		return false, nil
	}
	var first types.Chunk
	if err := db.Select("id, metadata").Where("tenant_id=? AND knowledge_base_id=? AND knowledge_id=? AND chunk_type=?",
		s.TenantID, s.KBID, s.KnowledgeID, types.ChunkTypeText).Order("chunk_index, id").Take(&first).Error; err != nil {
		return false, err
	}
	if bytes.Equal(first.Metadata, links) {
		return false, nil
	}
	if len(first.Metadata) != 0 && !gitlinks.MatchesLegacy(first.Metadata, links) {
		return false, fmt.Errorf("%w (%s)", ErrConflict, s.KnowledgeID)
	}
	if err := db.Model(&first).UpdateColumn("metadata", links).Error; err != nil {
		return false, err
	}
	hash, err := s.fingerprint(db)
	if err != nil {
		return false, err
	}
	return true, db.Model(&s).UpdateColumn("fingerprint", hash).Error
}

func (s source) fingerprint(db *gorm.DB) (string, error) {
	var doc types.Knowledge
	err := db.Where("tenant_id=? AND knowledge_base_id=? AND id=?", s.TenantID, s.KBID, s.KnowledgeID).Take(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", fmt.Errorf("%w (%s)", ErrConflict, s.KnowledgeID)
	}
	if err != nil {
		return "", err
	}
	var origin map[string]string
	if json.Unmarshal(doc.CustomMetadata, &origin) != nil || origin["git_path"] != s.Path ||
		origin["git_blob"] != s.Blob || origin["git_commit"] != s.GitCommit {
		return "", fmt.Errorf("%w (%s)", ErrConflict, s.KnowledgeID)
	}
	var parts []types.Chunk
	if err := db.Where("tenant_id=? AND knowledge_base_id=? AND knowledge_id=?", s.TenantID, s.KBID, doc.ID).
		Order("chunk_index, id").Find(&parts).Error; err != nil {
		return "", err
	}
	if s.Fingerprint != "" && hasGeneratedSummary(doc, parts) {
		// write imports without a summary and stamps both times from the same
		// clock read. Reconstruct only that state in memory. The complete hash
		// (including ProcessedAt, metadata and every text chunk) must still
		// match the original import, even for pre-existing fingerprints.
		doc.Description, doc.Profile, doc.SummaryStatus = "", nil, types.SummaryStatusNone
		doc.UpdatedAt = *doc.ProcessedAt
		parts = parts[:len(parts)-1]
	}
	// SourceContent is excluded from the JSON hash. Git imports always
	// store exactly the indexed text in this immutable parser field.
	for i := range parts {
		if parts[i].ChunkType != types.ChunkTypeText || parts[i].SourceContent != parts[i].Content {
			return "", fmt.Errorf("%w (%s)", ErrConflict, s.KnowledgeID)
		}
	}
	// A native chunk edit can leave the manual document metadata unchanged.
	h := sha256.New()
	if err := json.NewEncoder(h).Encode([]any{doc, parts}); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// Only the completed, unedited sidecar produced by the native summary
// generator can be separated from the imported document. Fail closed if
// its structure or buildSummaryChunkContent format changes.
func hasGeneratedSummary(doc types.Knowledge, parts []types.Chunk) bool {
	body := strings.TrimSpace(doc.Description)
	if len(parts) < 2 || doc.ProcessedAt == nil || doc.SummaryStatus != types.SummaryStatusCompleted || body == "" {
		return false
	}
	last := parts[len(parts)-1]
	if last.ChunkType != types.ChunkTypeSummary || last.ParentChunkID != parts[0].ID ||
		last.ChunkIndex != parts[len(parts)-2].ChunkIndex+1 || last.CreatedAt.Before(doc.UpdatedAt) ||
		!last.IsEnabled || last.ContentRevision != 0 || last.LastEditorID != "" || last.SourceContent != "" ||
		last.StartAt != 0 || last.EndAt != 0 || last.PreChunkID != "" || last.NextChunkID != "" || len(last.Metadata) != 0 {
		return false
	}
	if doc.Profile != nil {
		if gist := strings.TrimSpace(doc.Profile.Gist); gist != "" && !strings.EqualFold(gist, body) {
			body = gist + "\n\n" + body
		}
	}
	return last.Content == "# Summary\n"+body
}

func (s source) clear(ctx context.Context, db *gorm.DB, index interfaces.RetrieveEngineRepository) error {
	if err := index.DeleteByKnowledgeIDList(ctx, []string{s.KnowledgeID}, 0, types.KnowledgeBaseTypeDocument); err != nil {
		return err
	}
	return db.Where("tenant_id=? AND knowledge_base_id=? AND knowledge_id=?", s.TenantID, s.KBID, s.KnowledgeID).
		Delete(&types.Chunk{}).Error
}

func (s source) write(ctx context.Context, db *gorm.DB, index interfaces.RetrieveEngineRepository, raw []byte, body string) error {
	meta, err := types.NewManualKnowledgeMetadata(body, types.ManualKnowledgeStatusPublish, s.Version).ToJSON()
	if err != nil {
		return err
	}
	fields := map[string]string{"git_path": s.Path, "git_blob": s.Blob, "git_commit": s.GitCommit}
	if s.Path == portTablePath {
		fields["git_port_format"] = portFormat
	}
	origin, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	now := time.Now()
	doc := types.Knowledge{
		ID: s.KnowledgeID, TenantID: s.TenantID, KnowledgeBaseID: s.KBID, Type: types.KnowledgeTypeManual,
		Title: path.Base(s.Path), FileName: path.Base(s.Path), FolderPath: types.NormalizeKnowledgeFolderPath(path.Dir(s.Path)),
		FileType: strings.TrimPrefix(path.Ext(s.Path), "."), FileSize: int64(len(raw)), FileHash: fmt.Sprintf("%x", sha256.Sum256(raw)),
		Source: types.KnowledgeTypeManual, Channel: types.ChannelAPI, Metadata: meta, CustomMetadata: origin,
		ParseStatus: types.ParseStatusCompleted, EnableStatus: "enabled", ProcessedAt: &now, UpdatedAt: now,
		SummaryStatus: types.SummaryStatusNone,
	}
	if s.Version == 1 {
		if err := db.Create(&doc).Error; err != nil {
			return err
		}
	} else if err := db.Model(&types.Knowledge{}).Where("tenant_id=? AND knowledge_base_id=? AND id=?", s.TenantID, s.KBID, s.KnowledgeID).
		// Clear the superseded summary and preserve the same timestamp for
		// both columns instead of letting GORM assign a new updated_at.
		Select("file_size", "file_hash", "metadata", "custom_metadata", "processed_at", "updated_at",
			"description", "profile", "summary_status").UpdateColumns(&doc).Error; err != nil {
		return err
	}
	cfg := chunker.DefaultConfig()
	cfg.Strategy = chunker.StrategyAuto
	var chunks []types.Chunk
	for _, part := range chunker.Split(body, cfg) {
		c := types.Chunk{ID: uuid.NewString(), TenantID: s.TenantID, KnowledgeBaseID: s.KBID, KnowledgeID: doc.ID,
			ChunkType: types.ChunkTypeText, ChunkIndex: part.Seq, Content: part.Content, SourceContent: part.Content,
			ContextHeader: part.ContextHeader, StartAt: part.Start, EndAt: part.End, IndexStatus: "ready", IsEnabled: true}
		if i := len(chunks); i > 0 {
			c.PreChunkID = chunks[i-1].ID
			chunks[i-1].NextChunkID = c.ID
		}
		chunks = append(chunks, c)
	}
	if len(chunks) == 0 {
		return errors.New("could not split Git document")
	}
	chunks[0].Metadata = gitlinks.Encode(s.Path, raw, documentPath)
	if err := db.CreateInBatches(&chunks, 100).Error; err != nil {
		return err
	}
	rows := make([]*types.IndexInfo, 0, len(chunks))
	for _, c := range chunks {
		rows = append(rows, &types.IndexInfo{SourceID: c.ID, SourceType: types.ChunkSourceType, ChunkID: c.ID,
			KnowledgeBaseID: s.KBID, KnowledgeID: doc.ID, KnowledgeType: types.KnowledgeBaseTypeDocument,
			IsEnabled: true, Content: doc.Title + "\n" + c.EmbeddingContent()})
	}
	if err := index.BatchSave(ctx, rows, nil); err != nil {
		return err
	}
	s.Fingerprint, err = s.fingerprint(db)
	if err != nil {
		return err
	}
	return db.Save(&s).Error
}
