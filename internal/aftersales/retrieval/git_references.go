package retrieval

import (
	"errors"
	"slices"
	"strings"
)

// GitReferences resolves a single accessible full Git publication. Results
// are navigation and verification material only, never answer evidence.
func (e *Engine) GitReferences(q Query) (*Library, error) {
	unavailable := errors.New("Git references unavailable")
	if q.ProductID != "nsag" || q.Purpose != "answer" {
		return nil, unavailable
	}
	var found *Library
	for b, lib := range e.gitRefs {
		for _, item := range b.allowedItems(q) {
			if item.Kind != "document" || item.GitPath == "" {
				continue
			}
			if found != nil {
				return nil, unavailable
			}
			found = lib
			break
		}
	}
	if found == nil {
		return nil, unavailable
	}
	return found, nil
}

// GitGuide returns plain text from the same snapshot, without line numbers.
func (e *Engine) GitGuide(q Query) (root string, skills []string) {
	lib, err := e.GitReferences(q)
	if err != nil {
		return "", nil
	}
	for _, path := range lib.paths {
		rel, ok := strings.CutPrefix(path, ".agents/skills/nsag-")
		if !ok {
			continue
		}
		name, file, _ := strings.Cut(rel, "/")
		if name != "" && file == "SKILL.md" {
			skills = append(skills, "nsag-"+name)
		}
	}
	slices.Sort(skills)
	return lib.files["AGENTS.md"].text, skills
}
