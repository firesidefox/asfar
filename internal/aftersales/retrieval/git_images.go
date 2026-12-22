package retrieval

import (
	"github.com/firesidefox/asfar/internal/aftersales/gitlinks"
	"strings"
)

type GitImageLink struct{ ProductID, SourceRef, Revision, Path, Commit string }

// GitImageLinks only grants images linked within complete reviewed originals.
// The caller still needs a reviewed blob hash and exact Git publication.
func (e *Engine) GitImageLinks() []GitImageLink {
	var links []GitImageLink
	for _, p := range e.products {
		if !p.Enabled {
			continue
		}
		for _, b := range p.Bindings {
			if b.Purpose != "answer" || b.GitCommit == "" || !b.Scope.defined() {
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
				var body strings.Builder
				for _, part := range parts {
					body.WriteString(part.Original)
				}
				refs := gitlinks.ImageRefs(first.GitPath, []byte(body.String()))
				start := 0
				for _, part := range parts {
					end := start + len(part.Original)
					seen := map[string]bool{}
					for _, ref := range refs {
						if ref.Start >= start && ref.End <= end && !seen[ref.Path] {
							links = append(links, GitImageLink{p.ID, b.ref(part.ID), part.Revision, ref.Path, b.GitCommit})
							seen[ref.Path] = true
						}
					}
					start = end
				}
			}
		}
	}
	return links
}
