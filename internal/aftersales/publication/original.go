package publication

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/firesidefox/asfar/internal/aftersales/gitlinks"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
)

// Reconstruct only from the exact chunks covered by the active approval.
// The importer prepends table headers and repeats overlapping context;
// start_at/end_at refer to rune offsets in the sanitized original Markdown.
func (s sheet) attachOriginals(ctx context.Context, tx *gorm.DB, tenant uint64) error {
	if tx.Dialector.Name() != "sqlite" || !tx.Migrator().HasTable("support_git_documents") {
		return nil
	}
	type segment struct {
		ID, Path, Content, SourceType string
		Metadata, Imported, Origin    []byte
		StartAt, EndAt, ChunkIndex    int
		original                      string
	}
	var rows []segment
	if err := tx.Table("support_git_documents AS g").
		Select(`c.id,g.path,c.content,c.start_at,c.end_at,c.chunk_index,c.metadata,
			k.type AS source_type,k.metadata AS imported,k.custom_metadata AS origin`).
		Joins("JOIN chunks AS c ON c.tenant_id=g.tenant_id AND c.knowledge_base_id=g.kb_id AND c.knowledge_id=g.knowledge_id").
		Joins("LEFT JOIN knowledges AS k ON c.chunk_index=0 AND k.tenant_id=g.tenant_id AND k.knowledge_base_id=g.kb_id AND k.id=g.knowledge_id").
		Where("g.tenant_id=? AND g.kb_id=? AND c.deleted_at IS NULL AND c.chunk_type='text'", tenant, s.binding.KBID).
		Scan(&rows).Error; err != nil {
		return err
	}
	chunks := make(map[string]segment, len(rows))
	for _, row := range rows {
		chunks[row.ID] = row
	}
	// ReadDraft orders a document's chunks together. Load its sanitized
	// import once as a consistency check, never as an answer source.
	var document string
	var original []rune
	end, part := 0, 0
	for i := range s.binding.Items {
		item := &s.binding.Items[i]
		seg, ok := chunks[item.ID]
		if !ok || item.Kind != "document" || !item.Approved || s.entries[key(*item)].Excerpt != "" {
			continue
		}
		raw := []rune(seg.Content)
		if item.DocumentID != document {
			if original != nil && end != len(original) {
				return errChanged
			}
			// The first chunk cannot have a repeated header.
			if seg.ChunkIndex != 0 || seg.EndAt != len(raw) {
				return errChanged
			}
			document, end, part, original = item.DocumentID, 0, 0, nil
			// Git imports are manual documents. Keep legacy non-manual
			// records without a stored Markdown body readable.
			if seg.SourceType == types.KnowledgeTypeManual || len(seg.Imported) > 0 {
				var meta types.ManualKnowledgeMetadata
				var origin struct {
					Path string `json:"git_path"`
				}
				if json.Unmarshal(seg.Imported, &meta) != nil || json.Unmarshal(seg.Origin, &origin) != nil || origin.Path != seg.Path {
					return errChanged
				}
				original = []rune(meta.Content)
			}
		}
		if seg.StartAt < 0 || seg.StartAt > end || seg.EndAt <= end || seg.EndAt-seg.StartAt > len(raw) {
			return errChanged
		}
		// Only the synthetic table header may precede the recorded span.
		// Compare the overlap too, before trimming it from the passage.
		span := raw[len(raw)-(seg.EndAt-seg.StartAt):]
		if original != nil && (seg.EndAt > len(original) || !slices.Equal(span, original[seg.StartAt:seg.EndAt])) {
			return errChanged
		}
		item.GitPath = seg.Path
		part++
		item.GitPart = part
		// ReadDraft includes the chunk metadata in the approved revision.
		// Never attach links from an excerpt or an editable document field.
		if item.GitPart == 1 && len(seg.Metadata) > 0 {
			var meta gitlinks.Metadata
			if err := json.Unmarshal(seg.Metadata, &meta); err != nil {
				return errChanged
			}
			item.GitLinks = meta.Links
		}
		seg.original = string(span[end-seg.StartAt:])
		chunks[item.ID] = seg
		end = seg.EndAt
	}
	if original != nil && end != len(original) {
		return errChanged
	}
	// Validate all spans in order before filtering independent passages.
	// A repeated header or overlap can change how credentials are matched.
	return redactItems(ctx, s.binding.Items, func(item *retrieval.Item) {
		if item.GitPart == 0 {
			return
		}
		seg := chunks[item.ID]
		item.Content = privacy.PublishedText(seg.Content)
		item.Original = item.Content
		if seg.original != seg.Content {
			item.Original = privacy.PublishedText(seg.original)
		}
	})
}
