// Package center stores one tenant's after-sales products and their history.
package center

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/types"
)

var (
	errConflict = errors.New("产品编码已存在或版本已被更新，请刷新后重试")
	errMissing  = errors.New("找不到指定产品")
)

type invalid string

func (e invalid) Error() string { return string(e) }

type saveOrigin uint8

const (
	manualEdit saveOrigin = iota
	internalWrite
)

// List reads the current versions of every product in one SQL statement so
// compatibility lookups never join records from different points in time.
func List(ctx context.Context, db *gorm.DB, tenantID uint64) ([]catalog.Product, error) {
	return read(db.WithContext(ctx), tenantID, "")
}

func read(db *gorm.DB, tenant uint64, id string) ([]catalog.Product, error) {
	if tenant == 0 {
		return nil, invalid("缺少租户")
	}
	q := db.Table("support_products AS p").
		Joins("JOIN support_product_revisions AS r ON p.tenant_id=r.tenant_id AND p.id=r.product_id AND p.revision=r.revision").
		Where("p.tenant_id=?", tenant)
	if id != "" {
		q = q.Where("p.id=?", id)
	}
	var bodies []string
	if err := q.Order("p.code").Pluck("r.body", &bodies).Error; err != nil {
		return nil, err
	}
	if id != "" && len(bodies) == 0 {
		return nil, errMissing
	}
	result := make([]catalog.Product, len(bodies))
	for i, body := range bodies {
		if err := json.Unmarshal([]byte(body), &result[i]); err != nil {
			return nil, err
		}
	}
	return result, nil
}

// Create registers a new product without allowing replacement of an existing revision.
func Create(ctx context.Context, db *gorm.DB, p *catalog.Product) error {
	tenant, ok := types.TenantIDFromContext(ctx)
	if !ok || tenant == 0 || p == nil {
		return invalid("缺少租户或产品")
	}
	return save(ctx, db, tenant, "", p, internalWrite)
}

// Update applies the same revision and immutable release checks as the editor.
func Update(ctx context.Context, db *gorm.DB, p *catalog.Product) error {
	tenant, ok := types.TenantIDFromContext(ctx)
	if !ok || tenant == 0 || p == nil || p.ID == "" {
		return invalid("缺少租户或产品")
	}
	return save(ctx, db, tenant, p.ID, p, internalWrite)
}

func save(ctx context.Context, db *gorm.DB, tenant uint64, id string, p *catalog.Product, origin saveOrigin) error {
	if id == "" && p.Revision != 0 {
		return invalid("首次创建时不能指定修订号")
	}
	// Validate against the immutable revision the editor actually read.
	// A concurrent edit after this check still loses the SQL comparison below.
	var old catalog.Product
	if id != "" {
		current, err := read(db.WithContext(ctx), tenant, id)
		if err != nil {
			return err
		}
		old = current[0]
		if old.Revision != p.Revision {
			return errConflict
		}
	}
	if err := checkChildren(&old, p, origin); err != nil {
		return err
	}
	if err := catalog.Normalize(p); err != nil {
		return invalid(err.Error())
	}
	if id != "" && (id != p.ID || old.Code != p.Code) {
		return invalid("产品编码不可更改")
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var write *gorm.DB
		if id == "" {
			p.Revision = 1
			write = tx.Exec("INSERT INTO support_products (tenant_id,id,code,revision) VALUES (?,?,?,1) ON CONFLICT DO NOTHING", tenant, p.ID, p.Code)
		} else {
			write = tx.Exec("UPDATE support_products SET revision=revision+1 WHERE tenant_id=? AND id=? AND revision=?", tenant, id, p.Revision)
			p.Revision++
		}
		if write.Error != nil {
			return write.Error
		}
		if write.RowsAffected != 1 {
			return errConflict
		}
		if err := checkPeers(tx, tenant, p); err != nil {
			return err
		}
		if err := applyBindings(tx, tenant, p); err != nil {
			return err
		}
		// Never overwrite a published revision. A failed projection or insert
		// rolls back the head change in the same transaction.
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		actor, _ := types.UserIDFromContext(ctx)
		return tx.Exec(`INSERT INTO support_product_revisions
 (tenant_id,product_id,revision,body,created_by,created_ms) VALUES (?,?,?,?,?,?)`, tenant, p.ID, p.Revision, string(raw), actor, time.Now().UnixMilli()).Error
	})
}

// Mirror only KB links for the native deletion guard. Hold shared locks
// through commit so a writer cannot bind an already deleted KB. The native
// delete path takes an exclusive lock on the same row before checking links.
func applyBindings(tx *gorm.DB, tenant uint64, p *catalog.Product) error {
	var refs []string
	type link struct {
		TenantID                                      uint64
		ProductID, ResourceType, ResourceRef, Purpose string
	}
	var links []link
	for _, r := range p.Resources {
		if r.Kind != types.KnowledgeBaseTypeFAQ && r.Kind != types.KnowledgeBaseTypeDocument {
			continue
		}
		refs = append(refs, r.Ref)
		links = append(links, link{tenant, p.ID, r.Kind, r.Ref, r.Purpose})
	}
	if len(refs) > 0 {
		var rows []struct{ ID, Type string }
		err := tx.Table("knowledge_bases").Select("id,type").
			Where("tenant_id=? AND id IN ? AND deleted_at IS NULL AND is_temporary=?", tenant, refs, false).
			Order("id").Clauses(clause.Locking{Strength: "SHARE"}).Find(&rows).Error
		if err != nil {
			return err
		}
		kinds := map[string]string{}
		for _, row := range rows {
			if row.Type == "" {
				row.Type = types.KnowledgeBaseTypeDocument
			}
			kinds[row.ID] = row.Type
		}
		for _, l := range links {
			if kinds[l.ResourceRef] != l.ResourceType {
				return invalid("知识库不可用或类型与绑定不符")
			}
		}
	}
	if err := tx.Exec("DELETE FROM support_product_resources WHERE tenant_id=? AND product_id=?", tenant, p.ID).Error; err != nil {
		return err
	}
	if len(links) > 0 {
		if err := tx.Table("support_product_resources").CreateInBatches(&links, 100).Error; err != nil {
			return err
		}
	}
	// Detaching one purpose revokes just its approvals. A later rebind of
	// the same KB must start with an empty review queue.
	return tx.Exec(`DELETE FROM support_publication_sets
		WHERE tenant_id=? AND product_id=? AND NOT EXISTS (
			SELECT 1 FROM support_product_resources AS link
			WHERE link.tenant_id=support_publication_sets.tenant_id
				AND link.product_id=support_publication_sets.product_id
				AND link.resource_ref=support_publication_sets.kb_id
				AND link.purpose=support_publication_sets.purpose
		)`, tenant, p.ID).Error
}
