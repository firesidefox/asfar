package retrieval

import (
	"maps"
	"path"
	"slices"
	"strings"
)

type WikiDocument struct {
	ID, Title, Preview string
	Sources            []Source
}
type WikiTopic struct {
	ProductID, KBID, Directory, Key, Fingerprint string
	Scope                                        Scope
	Documents                                    []WikiDocument
}

// Wiki topics group complete reviewed Git originals by directory and exact
// applicability. Generation never combines different product/version grants.
func (e *Engine) WikiTopics() []WikiTopic {
	groups := map[string]WikiTopic{}
	for _, p := range e.products {
		if !p.Enabled {
			continue
		}
		for _, b := range p.Bindings {
			if b.Purpose != "answer" || b.GitCommit == "" {
				continue
			}
			for i := 0; i < len(b.Items); {
				first := &b.Items[i]
				i++
				if first.Kind != "document" || first.DocumentID == "" {
					continue
				}
				parts := []*Item{first}
				for i < len(b.Items) && b.Items[i].Kind == "document" && b.Items[i].DocumentID == first.DocumentID {
					parts = append(parts, &b.Items[i])
					i++
				}
				if _, ok := documentStamp(b.Scope, parts); !ok {
					continue
				}
				key := digest(p.ID, b.KBID, path.Dir(first.GitPath), manifestScope(first.Scope))
				group := groups[key]
				group.ProductID, group.KBID, group.Directory, group.Scope = p.ID, b.KBID, path.Dir(first.GitPath), first.Scope
				doc := WikiDocument{ID: first.DocumentID, Title: first.documentTitle()}
				var preview strings.Builder
				for _, part := range parts {
					doc.Sources = append(doc.Sources, Source{ID: part.ID, Revision: part.Revision})
					if preview.Len() < 3000 {
						preview.WriteString(part.Original)
					}
				}
				runes := []rune(preview.String())
				doc.Preview = string(runes[:min(1200, len(runes))])
				group.Documents = append(group.Documents, doc)
				groups[key] = group
			}
		}
	}
	var out []WikiTopic
	for _, key := range slices.Sorted(maps.Keys(groups)) {
		g := groups[key]
		slices.SortFunc(g.Documents, func(a, b WikiDocument) int { return strings.Compare(a.Title, b.Title) })
		// Stable small batches keep prompts and source sets bounded.
		for i, docs := range slices.Collect(slices.Chunk(g.Documents, 6)) {
			topic := g
			topic.Documents = docs
			topic.Key = digest(key, i)
			topic.Fingerprint = digest(topic.Documents)
			out = append(out, topic)
		}
	}
	slices.SortFunc(out, func(a, b WikiTopic) int { return strings.Compare(a.Directory, b.Directory) })
	return out
}
