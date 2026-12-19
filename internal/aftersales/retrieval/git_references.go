package retrieval

import (
	"cmp"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/gitlinks"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"gopkg.in/yaml.v3"
)

var ErrGitReferences = errors.New("Git references unavailable")

func (e *Engine) referenceBinding(q Query) (*Binding, error) {
	if q.ProductID != "nsag" || q.Purpose != "answer" {
		return nil, ErrGitReferences
	}
	var found *Binding
	for b := range e.gitRefs {
		for _, item := range b.allowedItems(q) {
			if item.Kind != "document" || item.GitPath == "" {
				continue
			}
			if found != nil {
				return nil, ErrGitReferences
			}
			found = b
			break
		}
	}
	if found == nil {
		return nil, ErrGitReferences
	}
	return found, nil
}

// GitReferences resolves a single accessible full Git publication. Results
// are navigation and verification material only, never answer evidence.
func (e *Engine) GitReferences(q Query) (*Library, error) {
	b, err := e.referenceBinding(q)
	return e.gitRefs[b], err
}

// GitGuide returns plain text from the same snapshot, without line numbers.
func (e *Engine) GitGuide(q Query) (root string, skills []string) {
	root, catalog := e.GitWorkflow(q)
	for _, skill := range catalog {
		skills = append(skills, skill.Name)
	}
	return root, skills
}

// SkillInfo is a navigation hint. The published path determines identity,
// even if front matter is missing or advertises another file.
type SkillInfo struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Description string `json:"description,omitempty"`
}

func skillDescription(name, text string) string {
	body, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return ""
	}
	header, _, ok := strings.Cut(body[:min(len(body), 4096)], "\n---\n")
	if !ok {
		return ""
	}
	var meta struct{ Name, Description string }
	if yaml.Unmarshal([]byte(header), &meta) != nil || meta.Name != name {
		return ""
	}
	// YAML escape sequences can introduce values absent from the indexed text.
	description := strings.TrimSpace(meta.Description)
	if !libraryArg(description) || privacy.RepositoryText(description) != description {
		return ""
	}
	return description
}

func (e *Engine) GitWorkflow(q Query) (root string, skills []SkillInfo) {
	lib, err := e.GitReferences(q)
	if err != nil {
		return "", nil
	}
	for _, file := range lib.paths {
		if name := gitSkill(file); name != "" {
			skills = append(skills, SkillInfo{Name: name, Path: file, Description: skillDescription(name, lib.files[file].text)})
		}
	}
	slices.SortFunc(skills, func(a, b SkillInfo) int { return cmp.Compare(a.Name, b.Name) })
	return lib.files["AGENTS.md"].text, skills
}

func gitSkill(file string) string {
	rel, ok := strings.CutPrefix(file, ".agents/skills/")
	name, leaf, _ := strings.Cut(rel, "/")
	if ok && leaf == "SKILL.md" && skillName.MatchString(name) {
		return name
	}
	return ""
}

type ReferencePage struct {
	Text      string
	NextStart int
	Related   []string
	Documents []RelatedDocument
	SkillPath string // canonical catalog entry for diagnostics only
	targets   []gitlinks.Link
}

// Only a skill entry can link to sibling skills. Guides can reference
// Markdown files in their own directory. Tool inputs still reject parents.
var (
	skillLink = regexp.MustCompile(`\]\(((?:\.\./nsag-[a-zA-Z0-9_-]{1,96}/)?references/[a-zA-Z0-9_-]+\.md)(?:#[^()\s]*)?\)`)
	guideLink = regexp.MustCompile(`\]\((?:\./)?([a-zA-Z0-9_-]+\.md)(?:#[^()\s]*)?\)`)
)

func (l *Library) ReadReference(name string, start, limit int) (ReferencePage, error) {
	text, err := l.ReadCompleteLines(name, start, limit)
	if err != nil || text == "" {
		return ReferencePage{}, err
	}
	file := path.Clean(name)
	page := ReferencePage{Text: text}
	// Count only complete lines actually returned, including blank lines.
	f := l.files[file]
	next := start + strings.Count(text, "\n") + 1
	if next <= len(f.lines) {
		page.NextStart = next
	}
	dir := path.Dir(file)
	links := skillLink
	switch {
	case gitSkill(file) != "":
		page.SkillPath = file
	case path.Base(dir) == "references" && path.Ext(file) == ".md" &&
		gitSkill(path.Join(path.Dir(dir), "SKILL.md")) != "" && l.files[path.Join(path.Dir(dir), "SKILL.md")].text != "":
		links = guideLink
	default:
		return page, nil
	}
	// The returned text contains line numbers, which change Markdown syntax.
	begin := 0
	for _, line := range f.lines[:start-1] {
		begin += len(line) + 1
	}
	end := begin + len(strings.Join(f.lines[start-1:next-1], "\n"))
	page.targets = gitlinks.PageLinks(file, []byte(f.text), begin, end)
	for _, link := range links.FindAllStringSubmatch(text, -1) {
		target := path.Join(dir, link[1])
		owner := path.Join(path.Dir(path.Dir(target)), "SKILL.md")
		if target != file && l.files[owner].text != "" && l.files[target].text != "" && !slices.Contains(page.Related, target) {
			page.Related = append(page.Related, target)
		}
	}
	return page, nil
}

// ReadGitReference adds navigation only to full originals in the skill's
// binding. A reference never becomes a citation or an alternate document ID.
func (e *Engine) ReadGitReference(q Query, name string, start, limit int) (ReferencePage, error) {
	b, err := e.referenceBinding(q)
	if err != nil {
		return ReferencePage{}, err
	}
	page, err := e.gitRefs[b].ReadReference(name, start, limit)
	if err != nil || len(page.targets) == 0 {
		return page, err
	}
	byPath := make(map[string][]*Item)
	paths := make(map[string]string)
	invalid := make(map[string]bool)
	allowed := b.allowedItems(q)
	for i := range b.Items {
		item := &b.Items[i]
		id, file := item.DocumentID, item.GitPath
		if id == "" || file == "" || item.Kind != "document" {
			continue
		}
		parts := byPath[file]
		if allowed[item.ID] == nil || item.Original == "" || (len(parts) > 0 && parts[0].DocumentID != id) ||
			(item.GitPart != 0 && item.GitPart != len(parts)+1) {
			invalid[file] = true
		}
		if previous := paths[id]; previous != "" && previous != file {
			invalid[file], invalid[previous] = true, true
		}
		paths[id] = file
		byPath[file] = append(parts, item)
	}
	// read_document takes a document ID, not a binding. Never grant an
	// ambiguous ID that could open a different visible knowledge base.
	p, _ := e.product(q.ProductID)
	for i := range p.Bindings {
		other := &p.Bindings[i]
		if other == b {
			continue
		}
		for _, item := range other.allowedItems(q) {
			if file := paths[item.DocumentID]; file != "" && item.Kind == "document" && item.GitPath != "" {
				invalid[file] = true
			}
		}
	}
	for file := range invalid {
		delete(byPath, file)
	}
	page.Documents = linkedDocuments(&Item{GitLinks: page.targets}, nil, byPath)
	return page, nil
}
