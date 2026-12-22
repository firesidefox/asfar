package retrieval

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
)

// ReadDraft exports one explicitly selected, non-temporary WeKnora KB for
// offline review. It never promotes a native published page or indexed chunk
// to approved after-sales evidence. Reviewers must supply scopes, check
// redaction and approve each item before publishing a new Engine snapshot.
func ReadDraft(ctx context.Context, db *gorm.DB, tenantID uint64, kbID string) (Binding, error) {
	return ReadDraftForDocuments(ctx, db, tenantID, kbID, nil)
}

// ReadDraftForDocuments limits plain document reads to candidates from the
// review ledger. Wiki and FAQ references still require their full graphs.
// A nil list loads the entire review queue. An empty list loads no documents.
func ReadDraftForDocuments(ctx context.Context, db *gorm.DB, tenantID uint64, kbID string, ids []string) (Binding, error) {
	if db == nil || tenantID == 0 || strings.TrimSpace(kbID) == "" {
		return Binding{}, errors.New("database, tenant and knowledge base required")
	}
	if tenant, ok := types.TenantIDFromContext(ctx); ok && tenant != tenantID {
		return Binding{}, errors.New("tenant mismatch")
	}

	draft := Binding{KBID: kbID, Purpose: "answer", Items: []Item{}}
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// SQLite can return a JSON column either as text or as a blob.
		// Preserve the actual persisted config for fingerprinting instead of
		// letting a default-valued model scanner conflate different modes.
		var kb struct {
			Type             string
			IndexingStrategy []byte
			EmbeddingModelID string
			FAQConfig        []byte `gorm:"column:faq_config"`
		}
		if err := tx.Model(&types.KnowledgeBase{}).Select("type", "indexing_strategy", "faq_config", "embedding_model_id").Where("tenant_id = ? AND id = ? AND is_temporary = ?", tenantID, kbID, false).Take(&kb).Error; err != nil {
			return err
		}
		kind := types.ChunkTypeText
		switch kb.Type {
		case "", types.KnowledgeBaseTypeDocument:
		case types.KnowledgeBaseTypeFAQ:
			kind = types.ChunkTypeFAQ
		default:
			return errors.New("only document and FAQ knowledge bases can be exported")
		}

		scoped := func() *gorm.DB { return tx.Where("tenant_id = ? AND knowledge_base_id = ?", tenantID, kbID) }
		var strategy types.IndexingStrategy
		strategyErr := strategy.Scan(kb.IndexingStrategy)
		wiki := kind == types.ChunkTypeText && strategyErr == nil && strategy.WikiEnabled
		if strategy.VectorEnabled && kb.EmbeddingModelID != "" {
			draft.EmbeddingModelID = kb.EmbeddingModelID
			draft.VectorSpaces = []string{kb.EmbeddingModelID}
		}
		docsQuery, chunksQuery := scoped(), scoped()
		if kind == types.ChunkTypeText && !wiki && ids != nil {
			if len(ids) == 0 {
				return nil
			}
			docsQuery = docsQuery.Where("id IN ?", ids)
			chunksQuery = chunksQuery.Where("knowledge_id IN ?", ids)
		}
		var docs []types.Knowledge
		if err := docsQuery.Select("id", "title", "file_name", "file_hash", "type").
			Where("parse_status = ? AND enable_status = ?", types.ParseStatusCompleted, "enabled").Find(&docs).Error; err != nil {
			return err
		}
		parents := make(map[string]types.Knowledge, len(docs))
		for _, d := range docs {
			if (d.Type == types.KnowledgeTypeFAQ) == (kind == types.ChunkTypeFAQ) {
				parents[d.ID] = d
			}
		}

		// The document ingest pipeline leaves status at its default, while
		// FAQ ingestion explicitly transitions stored → indexed.
		statuses := []types.ChunkStatus{types.ChunkStatusIndexed}
		if kind == types.ChunkTypeText {
			statuses = append(statuses, types.ChunkStatusDefault)
		}
		var chunks []types.Chunk
		if err := chunksQuery.Select("id", "knowledge_id", "content", "content_revision", "metadata").
			Where("chunk_type = ? AND is_enabled = ? AND status IN ? AND index_status = ?", kind, true, statuses, "ready").
			Order("knowledge_id, chunk_index, id").Find(&chunks).Error; err != nil {
			return err
		}
		for _, c := range chunks {
			d, ok := parents[c.KnowledgeID]
			if !ok {
				continue
			}
			item := Item{ID: c.ID, Kind: "document", DocumentID: d.ID, Title: cmp.Or(d.Title, d.FileName), Content: c.Content,
				Revision: digest(tenantID, kbID, d.ID, d.Title, d.FileName, d.FileHash, c.ID, c.ContentRevision, c.Content, string(c.Metadata))}
			if kind == types.ChunkTypeFAQ {
				meta, err := c.FAQMetadata()
				if err != nil || meta == nil || meta.StandardQuestion == "" || len(meta.Answers) == 0 {
					return fmt.Errorf("FAQ %s is missing valid metadata", c.ID)
				}
				if len(meta.Answers) > 1 && meta.AnswerStrategy == types.AnswerStrategyRandom {
					return fmt.Errorf("FAQ %s requires a single reviewed answer or the all-answers strategy", c.ID)
				}
				item.Kind = "faq"
				item.Revision = digest(item.Revision, kb.FAQConfig)
				item.Title = meta.StandardQuestion
				item.Content = strings.Join(meta.Answers, "\n")
				item.Aliases = meta.SimilarQuestions
				item.Negatives = append([]string{}, meta.NegativeQuestions...)
			}
			draft.Items = append(draft.Items, item)
		}
		if wiki {
			var pages []types.WikiPage
			if err := scoped().Select("id", "title", "content", "summary", "slug", "aliases", "source_refs", "chunk_refs", "out_links", "version").
				Where("status = ?", types.WikiPageStatusPublished).Order("id").Find(&pages).Error; err != nil {
				return err
			}
			draft.Items = append(draft.Items, wikiDrafts(pages, draft.Items)...)
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return Binding{}, err
	}
	return draft, nil
}

// SourceRefs describe whole documents. Even a native ChunkRefs list is a
// page-level citation set, not a mapping from a specific Wiki passage. A
// reviewer can supply that mapping separately after checking the originals.
func wikiDrafts(pages []types.WikiPage, chunks []Item) []Item {
	byDoc := map[string][]Source{}
	byID := map[string]string{}
	for _, c := range chunks {
		byDoc[c.DocumentID] = append(byDoc[c.DocumentID], Source{ID: c.ID, Revision: c.Revision})
		byID[c.ID] = c.DocumentID
	}
	var items []Item
pageLoop:
	for _, p := range pages {
		docs := p.SourceKnowledgeIDs()
		if len(docs) == 0 || len(docs) != len(p.SourceRefs) {
			continue
		}
		seen := map[string]bool{}
		var sources []Source
		for _, id := range docs {
			if len(byDoc[id]) == 0 {
				continue pageLoop
			}
			if !seen[id] {
				seen[id] = true
				sources = append(sources, byDoc[id]...)
			}
		}
		for _, id := range p.ChunkRefs {
			if !seen[byID[id]] {
				continue pageLoop
			}
		}
		items = append(items, Item{ID: p.ID, Kind: "wiki", Title: p.Title, Content: p.Content, Aliases: p.Aliases, Sources: sources,
			Revision: digest(p.ID, p.Title, p.Content, p.Version, p.Summary, p.Slug, p.Aliases, p.SourceRefs, p.ChunkRefs, p.OutLinks, sources)})
	}
	return items
}
