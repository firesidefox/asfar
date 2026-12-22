package semantic

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/application/repository/retriever/sqlite"
	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Receipt struct {
	ChunkID            string `gorm:"primaryKey;column:chunk_id"`
	ModelKey, Revision string
	IndexID            uint
}

func (Receipt) TableName() string { return "support_vector_receipts" }

type nativeRow struct {
	ID                                                              uint
	SourceID, ChunkID, KnowledgeID, KnowledgeBaseID, TagID, Content string
	Dimension                                                       int
	IsEnabled                                                       bool
	ModelKey, Revision                                              string
	IndexID                                                         uint
}
type Progress struct{ Ready, Total int }

// Index the existing native FTS rows, in bounded batches outside write
// transactions. Each batch rechecks the original row before replacement.
func Index(ctx context.Context, db *gorm.DB, tenant uint64, b retrieval.SemanticBinding, model Model, limit int, step func(Progress)) (Progress, error) {
	var stats Progress
	stats.Total = len(b.Items)
	if err := db.AutoMigrate(&Receipt{}); err != nil {
		return stats, err
	}
	approved := make(map[string]string, len(b.Items))
	for _, item := range b.Items {
		approved[item.ID] = item.Revision
	}
	var rows []nativeRow
	if err := db.WithContext(ctx).Raw(`SELECT e.id,e.source_id,e.chunk_id,e.knowledge_id,e.knowledge_base_id,e.tag_id,e.content,e.dimension,e.is_enabled,COALESCE(r.model_key,'') AS model_key,COALESCE(r.revision,'') AS revision,COALESCE(r.index_id,0) AS index_id FROM lite_embeddings e JOIN chunks c ON c.id=e.chunk_id AND c.tenant_id=? AND c.deleted_at IS NULL LEFT JOIN support_vector_receipts r ON r.chunk_id=e.chunk_id WHERE e.knowledge_base_id=? AND e.source_type=? AND e.is_enabled=1 ORDER BY e.knowledge_id,e.id`, tenant, b.KBID, types.ChunkSourceType).Scan(&rows).Error; err != nil {
		return stats, err
	}
	var missing []nativeRow
	for _, r := range rows {
		revision, ok := approved[r.ChunkID]
		if !ok {
			continue
		}
		if r.Dimension == model.Dim && r.ModelKey == model.Key && r.Revision == revision && r.IndexID == r.ID {
			stats.Ready++
			continue
		}
		missing = append(missing, r)
	}
	if step != nil {
		step(stats)
	}
	if limit > 0 && len(missing) > limit {
		missing = missing[:limit]
	}
	for group := range slices.Chunk(missing, 32) {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		texts := make([]string, len(group))
		for i, r := range group {
			texts[i] = r.Content
		}
		vectors, err := model.Embedder.BatchEmbed(ctx, texts)
		if err != nil {
			return stats, err
		}
		if len(vectors) != len(texts) {
			return stats, errors.New("embedding response count differs")
		}
		for _, v := range vectors {
			if len(v) != model.Dim {
				return stats, fmt.Errorf("embedding dimensions differ: %d", len(v))
			}
			for _, x := range v {
				if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
					return stats, errors.New("invalid embedding")
				}
			}
		}
		var wrote int
		err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var infos []*types.IndexInfo
			values := map[string][]float32{}
			revisions := map[string]string{}
			for i, r := range group {
				var n int64
				if err := tx.Raw(`SELECT count(*) FROM lite_embeddings e JOIN chunks c ON c.id=e.chunk_id AND c.tenant_id=? AND c.deleted_at IS NULL WHERE e.id=? AND e.source_id=? AND e.content=? AND e.is_enabled=1`, tenant, r.ID, r.SourceID, r.Content).Scan(&n).Error; err != nil {
					return err
				}
				if n != 1 {
					continue
				}
				infos = append(infos, &types.IndexInfo{SourceID: r.SourceID, SourceType: types.ChunkSourceType, ChunkID: r.ChunkID, KnowledgeID: r.KnowledgeID, KnowledgeBaseID: r.KnowledgeBaseID, TagID: r.TagID, Content: r.Content, IsEnabled: true})
				values[r.SourceID] = vectors[i]
				revisions[r.ChunkID] = approved[r.ChunkID]
			}
			if len(infos) == 0 {
				return nil
			}
			index := sqlite.NewSQLiteRetrieveEngineRepository(tx)
			if err := index.BatchSave(ctx, infos, map[string]any{"embedding": values}); err != nil {
				return err
			}
			for _, info := range infos {
				var id uint
				if err := tx.Table("lite_embeddings").Select("id").Where("source_id=? AND source_type=?", info.SourceID, types.ChunkSourceType).Scan(&id).Error; err != nil {
					return err
				}
				if id == 0 {
					return errors.New("native vector row missing")
				}
				r := Receipt{info.ChunkID, model.Key, revisions[info.ChunkID], id}
				if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&r).Error; err != nil {
					return err
				}
				wrote++
			}
			return nil
		})
		if err != nil {
			return stats, err
		}
		stats.Ready += wrote
		if step != nil {
			step(stats)
		}
	}
	return stats, nil
}
