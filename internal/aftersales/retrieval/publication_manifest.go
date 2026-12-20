package retrieval

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"slices"
)

// GitManifest is a private comparison record. Its keys and values are
// digests only. No historical text or identifiers grant retrieval access.
type GitManifest struct {
	Documents  map[string]DocumentStamp `json:"documents"`
	References string                   `json:"references"`
	Skills     string                   `json:"skills"`
}

type DocumentStamp struct {
	Original string `json:"original"`
	Scope    string `json:"scope"`
	Review   string `json:"review"`
}

type GitChanges struct {
	Added             int  `json:"added"`
	Removed           int  `json:"removed"`
	Originals         int  `json:"originals"`
	Scopes            int  `json:"scopes"`
	Reviews           int  `json:"reviews"`
	ReferencesChanged bool `json:"references_changed"`
	SkillsChanged     bool `json:"skills_changed"`
}

func manifestScope(s Scope) string {
	for _, set := range []*[]string{&s.Series, &s.Include, &s.Exclude} {
		values := slices.Clone(*set)
		slices.Sort(values)
		*set = slices.Compact(values)
	}
	return digest(s)
}

// Check the same contiguous originals as ReadGitDocument. A document
// split across different grants cannot be compared as a single original.
func documentStamp(scope Scope, parts []*Item) (DocumentStamp, bool) {
	first := parts[0]
	itemScope := manifestScope(first.Scope)
	original := sha256.New()
	revisions := make([]string, len(parts))
	for i, part := range parts {
		if !published(part) || part.GitPart != i+1 || part.GitPath == "" || part.GitPath != first.GitPath ||
			part.Original == "" || i > 0 && manifestScope(part.Scope) != itemScope {
			return DocumentStamp{}, false
		}
		io.WriteString(original, part.Original)
		revisions[i] = part.Revision
	}
	return DocumentStamp{
		Original: hex.EncodeToString(original.Sum(nil)),
		Scope:    digest(manifestScope(scope), itemScope),
		Review:   digest(revisions),
	}, true
}

func (e *Engine) GitManifest() GitManifest {
	out := GitManifest{Documents: map[string]DocumentStamp{}}
	q := Query{ProductID: "nsag", Purpose: "answer"}
	p, err := e.product(q.ProductID)
	if err != nil || e.group == "B" {
		return out
	}
	owner, _ := e.referenceBinding(q)
	visible := false
	for i := range p.Bindings {
		b := &p.Bindings[i]
		if b.Purpose != q.Purpose || !b.Scope.defined() {
			continue
		}
		docs := map[string][]*Item{}
		for j := range b.Items {
			item := &b.Items[j]
			if item.Kind == "document" && item.DocumentID != "" {
				docs[item.DocumentID] = append(docs[item.DocumentID], item)
			}
		}
		for id, parts := range docs {
			stamp, ok := documentStamp(b.Scope, parts)
			if !ok {
				continue
			}
			out.Documents[digest(b.KBID, id)] = stamp
			if b == owner && b.Scope.Covers(q.Version) && parts[0].Scope.Covers(q.Version) {
				visible = true
			}
		}
	}
	if visible {
		lib := e.gitRefs[owner]
		// Hash each normalized file before marshaling the sorted mapping.
		// This avoids retaining a serialized copy of the whole library.
		refs := make(map[string][sha256.Size]byte, len(lib.paths))
		for _, file := range lib.paths {
			refs[file] = sha256.Sum256([]byte(lib.files[file].text))
		}
		out.References = digest(refs)
		// The skill checksum tracks the published catalog subset, including
		// instruction edits that leave names and descriptions untouched.
		if _, skills := e.GitWorkflow(q); len(skills) != 0 {
			enabled := make(map[string][sha256.Size]byte, len(skills))
			for _, skill := range skills {
				enabled[skill.Path] = refs[skill.Path]
			}
			out.Skills = digest(enabled)
		}
	}
	return out
}

// Count each dimension independently on the intersection. Rechunking
// may change every review fingerprint while leaving the original intact.
func (m GitManifest) ChangesFrom(previous GitManifest) GitChanges {
	out := GitChanges{ReferencesChanged: m.References != previous.References, SkillsChanged: m.Skills != previous.Skills}
	for id, next := range m.Documents {
		old, ok := previous.Documents[id]
		if !ok {
			out.Added++
			continue
		}
		if old.Original != next.Original && old.Original != "" && next.Original != "" {
			out.Originals++
		}
		if old.Scope != next.Scope {
			out.Scopes++
		}
		if old.Review != next.Review {
			out.Reviews++
		}
	}
	for id := range previous.Documents {
		if _, ok := m.Documents[id]; !ok {
			out.Removed++
		}
	}
	return out
}
