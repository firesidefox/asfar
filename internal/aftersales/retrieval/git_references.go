package retrieval

import (
	"cmp"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/gitlinks"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/types"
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
		if name := gitSkill(file); name != "" && lib.files[file].readableLine(1) {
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

const moduleRegistry = "00_产品事实/产品模块/_MODULE_REGISTRY.toml"

var (
	factPath        = regexp.MustCompile(`^00_产品事实/产品模块/[^/"]+/_FACTS\.toml$`)
	factField       = regexp.MustCompile(`^\s*([A-Za-z0-9_-]+)\s*=\s*(.+?)\s*$`)
	factString      = regexp.MustCompile(`^"([^"]+)"$`)
	maskedListEntry = regexp.MustCompile(`([\[,])\s*"[^",\[\]]*` + regexp.QuoteMeta(types.RedactedMemoryPlaceholder) + `\s*([,\]])`)
)

func (l *Library) addReference(page *ReferencePage, target string) {
	if l.files[target].readableLine(1) && !slices.Contains(page.Related, target) {
		page.Related = append(page.Related, target)
	}
}

// Redaction can invalidate unrelated TOML fields. Match only complete literal
// strings and string lists in the published registry and per-module facts.
// Earlier lines establish array and multiline example context only.
func (l *Library) factLinks(page *ReferencePage, source string, lines []string, begin int) {
	var quote string
	inArray := false
	for i, line := range lines {
		value := strings.TrimSpace(line)
		if quote != "" {
			if strings.Contains(value, quote) {
				quote = ""
			}
			continue
		}
		field := factField.FindStringSubmatch(line)
		if field != nil {
			value = field[2]
			inArray = value == "["
			if strings.HasPrefix(value, `"""`) || strings.HasPrefix(value, "'''") {
				if !strings.Contains(value[3:], value[:3]) {
					quote = value[:3]
				}
				continue
			}
		} else if inArray {
			if value == "]" {
				inArray = false
			}
			value = strings.TrimSuffix(value, ",")
		} else {
			continue
		}
		if i < begin || strings.Contains(value, "\\") {
			continue
		}
		if source == moduleRegistry {
			target := factString.FindStringSubmatch(value)
			if field != nil && field[1] == "fact_file" && target != nil && factPath.MatchString(target[1]) {
				l.addReference(page, target[1])
			}
			continue
		}
		if !strings.Contains(value, ".md") {
			continue
		}
		if target := factString.FindStringSubmatch(value); target != nil {
			l.linkFactDocument(page, target[1])
		} else if strings.HasPrefix(value, "[") {
			// The published inline lists use JSON-compatible quoting.
			// Redaction can consume a member's closing quote. Drop the
			// entire value and still require a complete array of strings.
			if strings.Contains(value, types.RedactedMemoryPlaceholder) {
				value = maskedListEntry.ReplaceAllString(value, `$1""$2`)
			}
			var paths []string
			if json.Unmarshal([]byte(value), &paths) == nil {
				for _, target := range paths {
					l.linkFactDocument(page, target)
				}
			}
		}
	}
}

// Paths in fact tables are rooted at the repository. Only a separate match
// against this query's approved originals can produce a document ID.
func (l *Library) linkFactDocument(page *ReferencePage, dest string) {
	if strings.Contains(dest, types.RedactedMemoryPlaceholder) {
		return
	}
	file, anchor, _ := strings.Cut(dest, "#")
	if !strings.HasSuffix(file, ".md") || path.Clean(file) != file ||
		!(strings.HasPrefix(file, "00_产品事实/") || strings.HasPrefix(file, "10_现场支持/")) {
		return
	}
	if strings.Contains(file, "/_素材/") || strings.Contains(file, "/source-material/") {
		l.addReference(page, file)
		return
	}
	link := gitlinks.Link{Target: gitlinks.Key(file)}
	if anchor != "" {
		link.Heading = gitlinks.Key(strings.ToLower(anchor))
	}
	page.targets = append(page.targets, link)
}

// Only a skill entry can link to sibling skills. Guides can reference
// Markdown files in their own directory. Tool inputs still reject parents.
var (
	skillLink = regexp.MustCompile(`^(?:\.\./nsag-[a-zA-Z0-9_-]{1,96}/)?references/[a-zA-Z0-9_-]+\.md$`)
	guideLink = regexp.MustCompile(`^(?:\./)?[a-zA-Z0-9_-]+\.md$`)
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
	case file == moduleRegistry || factPath.MatchString(file):
		l.factLinks(&page, file, f.lines[:next-1], start-1)
		return page, nil
	case gitSkill(file) != "":
		page.SkillPath = file
	case path.Base(dir) == "references" && path.Ext(file) == ".md" &&
		gitSkill(path.Join(path.Dir(dir), "SKILL.md")) != "" && l.files[path.Join(path.Dir(dir), "SKILL.md")].readableLine(1):
		links = guideLink
	case file == "AGENTS.md" || strings.HasSuffix(file, ".md") &&
		(strings.HasPrefix(file, "00_产品事实/") || strings.HasPrefix(file, "10_现场支持/")) &&
		(strings.Contains(file, "/_素材/") || strings.Contains(file, "/source-material/")):
		// The product guide and published materials may point to originals
		// and the module registry, never to arbitrary reference files.
		links = nil
	default:
		return page, nil
	}
	// The returned text contains line numbers, which change Markdown syntax.
	begin := 0
	for _, line := range f.lines[:start-1] {
		begin += len(line) + 1
	}
	end := begin + len(strings.Join(f.lines[start-1:next-1], "\n"))
	page.targets = gitlinks.PageLinks(file, []byte(f.text), begin, end, func(relative, target string) {
		if links != nil && links.MatchString(relative) {
			owner := path.Join(path.Dir(path.Dir(target)), "SKILL.md")
			if l.files[owner].readableLine(1) {
				l.addReference(&page, target)
			}
		}
	})
	// The module registry is a navigation reference, never an original.
	registry := gitlinks.Key(moduleRegistry)
	page.targets = slices.DeleteFunc(page.targets, func(link gitlinks.Link) bool {
		if link.Target != registry {
			return false
		}
		l.addReference(&page, moduleRegistry)
		return true
	})
	return page, nil
}

// ReadGitReference adds navigation only to full originals in the reference's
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

// LinkedSupportingMaterial exposes a verified supporting note only after its
// parent has been opened as a complete, approved publication. The note stays
// separate from formal product facts and inherits the parent's query scope.
func (e *Engine) LinkedSupportingMaterial(q Query, name, parentID string, start int, page ReferencePage) (Evidence, bool) {
	if !strings.HasSuffix(name, ".md") || !(strings.Contains(name, "/_素材/") || strings.Contains(name, "/source-material/")) || page.Text == "" {
		return Evidence{}, false
	}
	b, err := e.referenceBinding(q)
	if err != nil || b.GitCommit == "" {
		return Evidence{}, false
	}
	f, ok := e.gitRefs[b].files[name]
	if !ok || !strings.HasPrefix(f.text, "---\n") {
		return Evidence{}, false
	}
	header, _, ok := strings.Cut(strings.TrimPrefix(f.text, "---\n"), "\n---\n")
	if !ok || len(header) > 4096 {
		return Evidence{}, false
	}
	var meta struct {
		Title        string `yaml:"title"`
		Quality      string `yaml:"quality"`
		LastVerified string `yaml:"last_verified"`
		Status       string `yaml:"status"`
	}
	if yaml.Unmarshal([]byte(header), &meta) != nil || meta.Title == "" || meta.Quality != "high" ||
		meta.Status != "素材" || !regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`).MatchString(meta.LastVerified) || privacy.PublishedText(meta.Title) != meta.Title {
		return Evidence{}, false
	}
	allowed := b.allowedItems(q)
	var parts []*Item
	for i := range b.Items {
		item := &b.Items[i]
		if item.DocumentID == parentID && item.Kind == "document" {
			if allowed[item.ID] == nil {
				return Evidence{}, false
			}
			parts = append(parts, item)
		}
	}
	if len(parts) == 0 {
		return Evidence{}, false
	}
	if _, ok := documentStamp(b.Scope, parts); !ok {
		return Evidence{}, false
	}
	target := gitlinks.Key(name)
	if !slices.ContainsFunc(parts[0].GitLinks, func(link gitlinks.Link) bool { return link.Target == target }) {
		return Evidence{}, false
	}
	revision := digest(b.GitCommit, name, f.text)
	return Evidence{
		ID: digest(q.ProductID, q.Version, q.VersionRole, q.ObjectRef, target, revision, start), SourceType: "reference", Title: meta.Title,
		Excerpt: page.Text, SourceRef: b.ref("material-" + target), SourceRevision: revision, DocumentID: parentID,
		ApplicableTo: cmp.Or(q.Version, "all"), Readable: true, ReviewStatus: "reference_verified",
	}, true
}
