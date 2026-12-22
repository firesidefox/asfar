package semantic

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"sync"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"gorm.io/gorm"
)

type Cache struct {
	mu     sync.Mutex
	key    string
	index  *retrieval.Engine
	models map[string]Model
}

// Load never waits for document indexing. A missing vector is a route gap;
// native keyword and approved document retrieval remain available.
func (c *Cache) Load(ctx context.Context, db *gorm.DB, tenant uint64, id string, e *retrieval.Engine) *retrieval.Engine {
	bindings := e.SemanticBindings()
	if len(bindings) == 0 {
		return e.WithNativeVectors(nil, nil)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.models == nil {
		c.models = map[string]Model{}
	}
	var version struct {
		N      int
		Latest uint
	}
	if err := db.WithContext(ctx).Raw("SELECT count(*) AS n,COALESCE(max(index_id),0) AS latest FROM support_vector_receipts").Scan(&version).Error; err != nil {
		return e.WithNativeVectors(nil, nil)
	}
	key := fmt.Sprintf("%s/%d/%d", id, version.N, version.Latest)
	models := map[string]retrieval.Embedder{}
	resolved := map[string]Model{}
	for _, b := range bindings {
		m, err := Resolve(ctx, db, tenant, b.ModelID)
		if err != nil {
			key += "/unavailable:" + b.ModelID
			continue
		}
		if cached, ok := c.models[b.ModelID]; ok && cached.Key == m.Key {
			m = cached
		} else {
			c.models[b.ModelID] = m
		}
		resolved[b.ModelID] = m
		models[b.ModelID] = m.Embedder
		key += "/" + m.Key
	}
	if c.key == key && c.index != nil {
		return c.index
	}
	var vectors []retrieval.NativeVector
	for _, b := range bindings {
		m, ok := resolved[b.ModelID]
		if !ok {
			continue
		}
		var rows []struct {
			ChunkID, Revision string
			Embedding         []byte
		}
		sql := fmt.Sprintf(`SELECT r.chunk_id,r.revision,v.embedding FROM support_vector_receipts r JOIN lite_embeddings e ON e.id=r.index_id AND e.chunk_id=r.chunk_id JOIN chunks c ON c.id=r.chunk_id AND c.tenant_id=? AND c.deleted_at IS NULL JOIN vec_embeddings_%d v ON v.rowid=e.id WHERE e.knowledge_base_id=? AND e.dimension=? AND r.model_key=? AND e.is_enabled=1`, m.Dim)
		if err := db.WithContext(ctx).Raw(sql, tenant, b.KBID, m.Dim, m.Key).Scan(&rows).Error; err != nil {
			continue
		}
		for _, r := range rows {
			if len(r.Embedding) != m.Dim*4 {
				continue
			}
			v := make([]float32, m.Dim)
			for i := range v {
				v[i] = math.Float32frombits(binary.LittleEndian.Uint32(r.Embedding[i*4:]))
			}
			vectors = append(vectors, retrieval.NativeVector{KBID: b.KBID, ID: r.ChunkID, Revision: r.Revision, Values: v})
		}
	}
	c.index = e.WithNativeVectors(models, vectors)
	c.key = key
	return c.index
}
