package retrieval

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"strings"
)

type Entry struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	Title     string            `json:"title"`
	Content   string            `json:"content,omitempty"`
	SourceRef string            `json:"source_ref"`
	Sources   []Source          `json:"sources,omitempty"`
	Documents []RelatedDocument `json:"related_documents,omitempty"`
}

func (b *Binding) ref(id string) string {
	return url.PathEscape(b.KBID) + "/" + url.PathEscape(id)
}

// Browse lists titles or reads one exact reference. On a Wiki read, each
// returned source ID is itself a document reference in the same binding.
func (e *Engine) Browse(ctx context.Context, q Query, kind, id string) ([]Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := e.product(q.ProductID)
	if err != nil {
		return nil, err
	}
	if q.Purpose == "" {
		q.Purpose = "answer"
	}
	if (kind != "wiki" && kind != "document") || (q.Purpose != "answer" && q.Purpose != "identify") {
		return nil, errors.New("invalid browse request")
	}
	result := []Entry{}
	if kind == "wiki" && e.group == "A" {
		return result, nil
	}
	filter := strings.TrimSpace(q.Query)
	tokens := terms(filter)
	for i := range p.Bindings {
		b := &p.Bindings[i]
		allowed := b.allowedItems(q)
		if len(allowed) == 0 {
			continue
		}
		for j := range b.Items {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			item := allowed[b.Items[j].ID]
			if item == nil || item.Kind != kind {
				continue
			}
			ref := b.ref(item.ID)
			if id != "" && id != ref {
				continue
			}
			if kind == "wiki" && !validWikiSources(item, allowed) {
				continue
			}
			entry := Entry{ID: ref, Kind: kind, Title: item.Title, SourceRef: ref}
			if id != "" {
				entry.Content = item.Content
				if kind == "wiki" {
					entry.Sources = slices.Clone(item.Sources)
					seenDocs := map[string]bool{}
					for _, src := range item.Sources {
						if part := allowed[src.ID]; part != nil && part.GitPath != "" && part.DocumentID != "" && !seenDocs[part.DocumentID] {
							seenDocs[part.DocumentID] = true
							entry.Documents = append(entry.Documents, RelatedDocument{Title: part.documentTitle(), DocumentID: b.ref(part.DocumentID), Start: 1})
						}
					}
					for i := range entry.Sources {
						entry.Sources[i].ID = b.ref(entry.Sources[i].ID)
					}
				}
				return []Entry{entry}, nil
			}
			if filter != "" {
				text := indexText(item)
				if !strings.Contains(text, filter) && coverage(tokens, terms(text)) == 0 {
					continue
				}
			}
			result = append(result, entry)
		}
	}
	return result, nil
}
