package publication

import (
	"context"
	"errors"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
)

// PublishGitDocuments runs inside the caller's NSAG sync transaction. priorIDs
// are the Git tracking rows before sync, paths is the verified current snapshot
// returned by gitknowledge.Sync. Manual approvals are outside both sets.
func PublishGitDocuments(ctx context.Context, tx *gorm.DB, productID, kbID string, priorIDs []string, paths map[string]string, controlled bool) (bool, error) {
	tenant, ok := types.TenantIDFromContext(ctx)
	if !ok || tenant == 0 || productID != "nsag" || kbID == "" || len(paths) == 0 {
		return false, errInvalid
	}
	products, err := center.List(ctx, tx, tenant)
	if err != nil {
		return false, err
	}
	p, ok := catalog.Find(products, productID)
	if !ok || !strings.EqualFold(p.Code, "nsag") {
		return false, errInvalid
	}
	var binding catalog.Resource
	for _, r := range p.Resources {
		if r.Ref == kbID && r.Kind == "document" && r.Purpose == "answer" {
			binding = r
			break
		}
	}
	if binding.Ref == "" {
		return false, errInvalid
	}
	var tracked []struct{ Path, KnowledgeID string }
	if err := tx.Table("support_git_documents").Select("path,knowledge_id").
		Where("tenant_id=? AND kb_id=?", tenant, kbID).Find(&tracked).Error; err != nil {
		return false, err
	}
	if len(tracked) != len(paths) {
		return false, errChanged
	}
	ids := make([]string, 0, len(tracked))
	for _, doc := range tracked {
		if doc.KnowledgeID == "" || paths[doc.Path] != doc.KnowledgeID {
			return false, errChanged
		}
		ids = append(ids, doc.KnowledgeID)
	}
	prior, revision, err := readStamps(ctx, tx, tenant, productID, binding)
	if err != nil {
		return false, err
	}
	if prior == nil {
		return false, errInvalid
	}
	// Compute the same ordered chunk fingerprints as Load without building
	// the review screen or concatenating and redacting every document twice.
	draft, err := retrieval.ReadDraftForDocuments(ctx, tx, tenant, kbID, ids)
	if err != nil {
		return false, err
	}
	revisions := make(map[string][]string, len(ids))
	for _, item := range draft.Items {
		if item.Kind == "document" {
			revisions[item.DocumentID] = append(revisions[item.DocumentID], item.Revision)
		}
	}
	changed := false
	for _, id := range priorIDs {
		k := "document:" + id
		if _, ok := prior[k]; ok && len(revisions[id]) == 0 {
			// Recreating a deleted path gives it a new ID and default scope.
			// Don't allow a round trip to lose an individual restriction.
			if controlled && digest(prior[k].Scope) != digest(binding.Scope) {
				return false, errors.New("切换将移除单独限定范围的文档，请核对适用范围")
			}
			delete(prior, k)
			changed = true
		}
	}
	for _, id := range ids {
		if len(revisions[id]) == 0 {
			return false, errChanged
		}
		k := "document:" + id
		hash := approvalHash(binding, revisions[id])
		scope := binding.Scope
		if old, exists := prior[k]; exists {
			if old.Hash == hash && old.Excerpt == "" {
				continue
			}
			scope = old.Scope
		}
		if scope.Validate() != nil {
			return false, errInvalid
		}
		prior[k] = stamp{selection: selection{ID: k, Scope: scope}, Hash: hash}
		changed = true
	}
	// A deliberate restore/resume is a fresh review, even if only the
	// reference library changed. Scheduled no-ops remain read-only.
	if !changed && !controlled {
		return false, nil
	}
	if err := saveStamps(ctx, tx, tenant, productID, binding, revision, prior); err != nil {
		return false, err
	}
	return true, nil
}
