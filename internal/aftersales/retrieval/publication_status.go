package retrieval

import (
	"crypto/sha256"
	"fmt"
	"regexp"
)

type GitStatus struct {
	PublishedDocuments int      `json:"published_documents"`
	Documents          int      `json:"documents"`
	References         int      `json:"references"`
	Guide              string   `json:"guide"`
	Skills             []string `json:"skills"`
}

var skillName = regexp.MustCompile(`^nsag-[a-zA-Z0-9_-]{1,96}$`)

// GitPublication separates the approved inventory from documents usable
// without a version. Never expose restricted titles or passages here.
func (e *Engine) GitPublication() GitStatus {
	out := GitStatus{Skills: []string{}}
	q := Query{ProductID: "nsag", Purpose: "answer"}
	p, err := e.product(q.ProductID)
	if err != nil {
		return out
	}
	documents, inventory := map[string]bool{}, map[string]bool{}
	for i := range p.Bindings {
		b := &p.Bindings[i]
		if b.Purpose != q.Purpose || !b.Scope.defined() {
			continue
		}
		for j := range b.Items {
			item := &b.Items[j]
			if item.Kind != "document" || item.GitPath == "" || item.DocumentID == "" || !published(item) {
				continue
			}
			inventory[item.DocumentID] = true
			if b.Scope.Covers(q.Version) && item.Scope.Covers(q.Version) {
				documents[item.DocumentID] = true
			}
		}
	}
	out.Documents = len(documents)
	out.PublishedDocuments = len(inventory)
	if lib, err := e.GitReferences(q); err == nil {
		out.References = len(lib.paths)
		guide, skills := e.GitGuide(q)
		if guide != "" {
			out.Guide = fmt.Sprintf("%x", sha256.Sum256([]byte(guide)))[:12]
		}
		for _, name := range skills {
			if skillName.MatchString(name) {
				out.Skills = append(out.Skills, name)
			}
		}
	}
	return out
}
