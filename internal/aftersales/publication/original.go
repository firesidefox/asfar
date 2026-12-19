package publication

import (
	"encoding/json"

	"github.com/Tencent/WeKnora/internal/aftersales/gitlinks"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"gorm.io/gorm"
)

// Reconstruct only from the exact chunks covered by the active approval.
// The importer prepends table headers and repeats overlapping context;
// start_at/end_at refer to rune offsets in the sanitized original Markdown.
func (s sheet) attachOriginals(tx *gorm.DB, tenant uint64) error {
	if tx.Dialector.Name() != "sqlite" || !tx.Migrator().HasTable("support_git_documents") {
		return nil
	}
	type segment struct {
		ID, Path, Content string
		Metadata          []byte
		StartAt, EndAt    int
	}
	var rows []segment
	if err := tx.Table("support_git_documents AS g").
		Select("c.id,g.path,c.content,c.start_at,c.end_at,c.metadata").
		Joins("JOIN chunks AS c ON c.tenant_id=g.tenant_id AND c.knowledge_base_id=g.kb_id AND c.knowledge_id=g.knowledge_id").
		Where("g.tenant_id=? AND g.kb_id=? AND c.deleted_at IS NULL AND c.chunk_type='text'", tenant, s.binding.KBID).
		Scan(&rows).Error; err != nil {
		return err
	}
	chunks := make(map[string]segment, len(rows))
	for _, row := range rows {
		chunks[row.ID] = row
	}
	ends := map[string]int{}
	parts := map[string]int{}
	for i := range s.binding.Items {
		item := &s.binding.Items[i]
		seg, ok := chunks[item.ID]
		if !ok || item.Kind != "document" || !item.Approved || s.entries[key(*item)].Excerpt != "" {
			continue
		}
		end := ends[item.DocumentID]
		raw := []rune(seg.Content)
		if seg.StartAt < 0 || seg.StartAt > end || seg.EndAt <= end || seg.EndAt-seg.StartAt > len(raw) {
			return errChanged
		}
		item.GitPath = seg.Path
		parts[item.DocumentID]++
		item.GitPart = parts[item.DocumentID]
		// ReadDraft includes the chunk metadata in the approved revision.
		// Never attach links from an excerpt or an editable document field.
		if item.GitPart == 1 && len(seg.Metadata) > 0 {
			var meta gitlinks.Metadata
			if err := json.Unmarshal(seg.Metadata, &meta); err != nil {
				return errChanged
			}
			item.GitLinks = meta.Links
		}
		// Only a fully approved Git document may use the publication
		// filter. The search chunk keeps its overlapping table headers.
		item.Content = privacy.PublishedText(seg.Content)
		item.Original = privacy.PublishedText(string(raw[len(raw)-(seg.EndAt-end):]))
		ends[item.DocumentID] = seg.EndAt
	}
	return nil
}
