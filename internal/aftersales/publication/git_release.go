package publication

import (
	"errors"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"gorm.io/gorm"
)

// GitRelease is a successful full import, not a bot load or a Git fetch.
// The private digests cannot authorize content. A restore rebuilds all changed
// documents from Git and computes new approvals inside its own transaction.
type GitRelease struct {
	ID               int64  `gorm:"primaryKey"`
	TenantID         uint64 `gorm:"index:idx_git_release,priority:1"`
	KBID             string `gorm:"column:kb_id;index:idx_git_release,priority:2"`
	CommitSHA        string
	Revision         int64
	Source, Approval string
	Pinned           bool
	RecordedMS       int64
}

func (GitRelease) TableName() string { return "support_git_publications" }

// ReadGitRelease returns the latest receipt for a binding, optionally
// restricted to a particular Git commit. Older databases have none.
func ReadGitRelease(db *gorm.DB, tenant uint64, kb, commit string) (GitRelease, error) {
	var result GitRelease
	var exists bool
	if db.Dialector.Name() != "sqlite" {
		return result, nil
	}
	if err := db.Raw("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='support_git_publications')").Scan(&exists).Error; err != nil || !exists {
		return result, err
	}
	q := db.Where("tenant_id=? AND kb_id=?", tenant, kb)
	if commit != "" {
		q = q.Where("commit_sha=?", commit)
	}
	err := q.Order("id desc").Limit(1).Find(&result).Error
	return result, err
}

// GitReview binds the approved scopes and Git paths independently of random
// native document and chunk IDs. Only a matching *current* approval can be
// the starting point of a restore. Check the saved order-independent scope
// digest again on the reconstructed target before accepting a new review.
func GitReview(db *gorm.DB, tenant uint64, p catalog.Product, kb, commit string, pinned bool) (GitRelease, error) {
	var binding catalog.Resource
	for _, r := range p.Resources {
		if r.Ref == kb && r.Purpose == "answer" && r.Kind == "document" {
			binding = r
			break
		}
	}
	if p.ID != "nsag" || !p.Enabled || binding.Ref == "" {
		return GitRelease{}, errInvalid
	}
	stamps, rev, err := readStamps(db.Statement.Context, db, tenant, p.ID, binding)
	if err != nil {
		return GitRelease{}, err
	}
	var docs []struct{ Path, Blob, KnowledgeID, Content string }
	if err := db.Raw(`SELECT g.path, g.blob, g.knowledge_id, json_extract(k.metadata,'$.content') AS content
		FROM support_git_documents g LEFT JOIN knowledges k ON k.tenant_id=g.tenant_id
		AND k.knowledge_base_id=g.kb_id AND k.id=g.knowledge_id AND k.deleted_at IS NULL
		WHERE g.tenant_id=? AND g.kb_id=? ORDER BY g.path`, tenant, kb).Scan(&docs).Error; err != nil {
		return GitRelease{}, err
	}
	if len(docs) == 0 || rev < 1 {
		return GitRelease{}, errChanged
	}
	type source struct {
		Path, Blob, Body string
		Scope            catalog.Scope
	}
	sources := make([]source, 0, len(docs))
	approvals := make([]string, 0, len(docs))
	for _, doc := range docs {
		s, ok := stamps["document:"+doc.KnowledgeID]
		if !ok || s.Hash == "" || s.Excerpt != "" || s.Scope.Validate() != nil || doc.Content == "" {
			return GitRelease{}, errors.New("当前 Git 全文审核不完整，请核对撤回、摘录和适用范围")
		}
		sources = append(sources, source{doc.Path, doc.Blob, digest(doc.Content), s.Scope})
		approvals = append(approvals, s.Hash)
	}
	var refs []struct{ Path, Blob, Fingerprint string }
	if err := db.Table("support_git_references").Select("path,blob,fingerprint").Where("tenant_id=? AND kb_id=?", tenant, kb).Order("path").Find(&refs).Error; err != nil {
		return GitRelease{}, err
	}
	return GitRelease{TenantID: tenant, KBID: kb, CommitSHA: commit, Revision: rev, Pinned: pinned,
		Source: digest([]any{binding, sources, refs}), Approval: digest(approvals)}, nil
}

// The Git importer owns its SQLite tables and creates them lazily, in the
// same writer transaction as the native KB, FTS and approval changes.
func SaveGitRelease(tx *gorm.DB, release GitRelease) error {
	if !tx.Migrator().HasTable(&release) {
		if err := tx.Migrator().CreateTable(&release); err != nil {
			return err
		}
	}
	release.RecordedMS = time.Now().UnixMilli()
	return tx.Create(&release).Error
}
