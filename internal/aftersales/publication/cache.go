package publication

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"sync"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/center"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
)

// Cache belongs to a single live service. Never cache a draft or the mutable
// product slice. Readers share only the immutable engine from a successful Load.
type Cache struct {
	mu       sync.Mutex
	last     *cachedEngine
	building map[string]chan struct{}
	newest   chan struct{}
}

type cachedEngine struct {
	key, id string
	engine  *retrieval.Engine
}

func (c *Cache) Load(ctx context.Context, db *gorm.DB, tenant uint64, group string) (Snapshot, error) {
	if c == nil || db.Dialector.Name() != "sqlite" {
		return Load(ctx, db, tenant, group)
	}
	if id, ok := types.TenantIDFromContext(ctx); ok && id != tenant {
		return Snapshot{}, errInvalid
	}
	for {
		snap, wait, err := c.tryLoad(ctx, db, tenant, group)
		if err != nil || wait == nil {
			return snap, err
		}
		// Never wait inside our read transaction. The builder may have
		// been cancelled, or the publication may have changed in the meantime.
		select {
		case <-ctx.Done():
			return Snapshot{}, ctx.Err()
		case <-wait:
		}
	}
}

// A miss with no waiter gives the caller ownership of this key until finish.
func (c *Cache) claim(key string) (*cachedEngine, <-chan struct{}) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last != nil && c.last.key == key {
		return c.last, nil
	}
	if wait := c.building[key]; wait != nil {
		return nil, wait
	}
	if c.building == nil {
		c.building = make(map[string]chan struct{})
	}
	c.newest = make(chan struct{})
	c.building[key] = c.newest
	return nil, nil
}

func (c *Cache) finish(key string, next *cachedEngine) {
	c.mu.Lock()
	defer c.mu.Unlock()
	done := c.building[key]
	// A late build still answers its own reader, but must not replace
	// the newer publication now serving the next request.
	if next != nil && done == c.newest {
		c.last = next
	}
	delete(c.building, key)
	close(done)
}

func (c *Cache) tryLoad(ctx context.Context, db *gorm.DB, tenant uint64, group string) (Snapshot, <-chan struct{}, error) {
	var result Snapshot
	var wait <-chan struct{}
	var building string
	var next *cachedEngine
	defer func() {
		if building != "" {
			c.finish(building, next)
		}
	}()
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		products, err := center.List(ctx, tx, tenant)
		if err != nil {
			return err
		}
		key, err := inputKey(tx, tenant, group, products)
		if err != nil {
			return err
		}
		var old *cachedEngine
		old, wait = c.claim(key)
		if old != nil {
			result = Snapshot{Products: products, Engine: old.engine, ID: old.id}
			return nil
		}
		if wait != nil {
			return nil
		}
		building = key
		// The signature and the actual publication must see the same database.
		result, err = Load(ctx, tx, tenant, group)
		return err
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return Snapshot{}, nil, err
	}
	if building != "" {
		next = &cachedEngine{building, result.ID, result.Engine}
	}
	return result, wait, nil
}

// Sign every input of ReadDraftForDocuments and the review ledger, including
// eligibility, ordering and raw content. Native edits need not bump a revision.
// Reading extra rows in a bound KB can only cause a conservative cache miss.
func inputKey(tx *gorm.DB, tenant uint64, group string, products []catalog.Product) (string, error) {
	var ids []string
	for _, p := range products {
		for _, r := range p.Resources {
			if p.Enabled && (r.Kind == "document" || r.Kind == "faq") {
				ids = append(ids, r.Ref)
			}
		}
	}
	key := digest([]any{tenant, group, products})
	if len(ids) == 0 {
		return key, nil
	}
	// SQLite's JSON columns may be blobs. Cast those to text as the native
	// loader reads their bytes. Each array encodes one unambiguous row.
	queries := []string{
		`SELECT json_array(product_id,kb_id,purpose,revision,body) FROM support_publication_sets
		 WHERE tenant_id=? AND kb_id IN ? ORDER BY product_id,kb_id,purpose`,
		`SELECT json_array(id,type,is_temporary,CAST(indexing_strategy AS TEXT),CAST(faq_config AS TEXT))
		 FROM knowledge_bases WHERE tenant_id=? AND id IN ? AND deleted_at IS NULL ORDER BY id`,
		`SELECT json_array(id,knowledge_base_id,type,title,file_name,file_hash,parse_status,enable_status)
		 FROM knowledges WHERE tenant_id=? AND knowledge_base_id IN ? AND deleted_at IS NULL ORDER BY id`,
		`SELECT json_array(id,knowledge_base_id,knowledge_id,chunk_type,is_enabled,status,index_status,
		 chunk_index,start_at,end_at,content_revision,CAST(metadata AS TEXT),content)
		 FROM chunks WHERE tenant_id=? AND knowledge_base_id IN ? AND deleted_at IS NULL ORDER BY id`,
		`SELECT json_array(id,knowledge_base_id,status,title,content,summary,slug,version,
		 CAST(aliases AS TEXT),CAST(source_refs AS TEXT),CAST(chunk_refs AS TEXT),CAST(out_links AS TEXT))
		 FROM wiki_pages WHERE tenant_id=? AND knowledge_base_id IN ? AND deleted_at IS NULL ORDER BY id`,
	}
	var tables []string
	if err := tx.Raw("SELECT name FROM sqlite_master WHERE type='table' AND name IN ('support_git_documents','support_git_references','support_git_publications') ORDER BY name").Scan(&tables).Error; err != nil {
		return "", err
	}
	for _, table := range tables {
		switch table {
		case "support_git_publications":
			queries = append(queries, `SELECT json_array(kb_id,commit_sha,revision,pinned) FROM support_git_publications WHERE tenant_id=? AND kb_id IN ? ORDER BY kb_id,id`)
		case "support_git_documents":
			queries = append(queries, `SELECT json_array(g.kb_id,g.path,g.knowledge_id,CAST(k.metadata AS TEXT),CAST(k.custom_metadata AS TEXT))
		 FROM support_git_documents g LEFT JOIN knowledges k
		 ON k.tenant_id=g.tenant_id AND k.knowledge_base_id=g.kb_id AND k.id=g.knowledge_id
		 WHERE g.tenant_id=? AND g.kb_id IN ? ORDER BY g.kb_id,g.path`)
		case "support_git_references":
			queries = append(queries, `SELECT json_array(kb_id,path,blob,content,fingerprint) FROM support_git_references
		 WHERE tenant_id=? AND kb_id IN ? ORDER BY kb_id,path`)
		}
	}
	h := sha256.New()
	h.Write([]byte(key))
	for _, query := range queries {
		rows, err := tx.Raw(query, tenant, ids).Rows()
		if err != nil {
			return "", err
		}
		h.Write([]byte{0})
		var row sql.RawBytes
		for rows.Next() {
			if err := rows.Scan(&row); err != nil {
				rows.Close()
				return "", err
			}
			h.Write(row)
		}
		if err := rows.Err(); err != nil {
			return "", err
		}
	}
	return string(h.Sum(nil)), nil
}
