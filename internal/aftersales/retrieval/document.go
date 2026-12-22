package retrieval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/firesidefox/asfar/internal/aftersales/gitlinks"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

type RelatedDocument struct {
	DocumentID string `json:"document_id"`
	Title      string `json:"title"`
	Anchor     string `json:"anchor,omitempty"`
	Start      int    `json:"start,omitempty"`
}

// DocumentSection is a navigation hint within the already opened document.
// Only reading the indicated part can grant evidence.
type DocumentSection struct {
	Anchor string `json:"anchor"`
	Start  int    `json:"start"`
}

type DocumentPage struct {
	Title             string
	Passages          []Evidence
	Related           []RelatedDocument
	RelatedReferences []string
	Sections          []DocumentSection
	Next              int
}

// The generic credential filter can consume an entire technical filename.
// Use only an independently readable heading in the approved first passage.
// Never reconstruct a title from a path or change the indexed item and ID.
var mapHeading = regexp.MustCompile(`^---\ntitle: "(判断地图：([\p{Han}]{2,40}))"\nlayer: support\nsupport_stage: judgment-map\n`)
var diagnosticHeading = regexp.MustCompile(`^---\ntitle: "(` + privacy.ClientAuthError + `[\p{Han}]{1,12})"\n`)

func (doc *Item) documentTitle() string {
	// The same index filename occurs under many modules. Use only its
	// opening heading, never a path, example or a heading on a later page.
	if doc.GitPart == 1 && indexFilename(doc.Title) {
		first, rest, _ := strings.Cut(strings.TrimSpace(doc.Original), "\n")
		if first == "---" {
			line, _, _ := strings.Cut(rest, "\n")
			if strings.HasPrefix(line, "title:") {
				first += "\n" + line
			}
		}
		title := manualTitle(Item{Title: doc.Title, Content: first})
		if !strings.ContainsAny(title, "/\\[]`|*") && !strings.Contains(title, types.RedactedMemoryPlaceholder) &&
			!privacy.HasPrivateAddress(title) && privacy.Text(title) == title {
			return title
		}
	}
	if doc.GitPart == 1 && strings.Contains(doc.Title, types.RedactedMemoryPlaceholder) {
		if m := diagnosticHeading.FindStringSubmatch(doc.Original); m != nil &&
			path.Base(doc.GitPath) == m[1]+".md" && privacy.PublishedText(m[1]) == m[1] {
			return m[1]
		}
		m := mapHeading.FindStringSubmatch(doc.Original)
		if m != nil && strings.HasSuffix(doc.GitPath, "-"+m[2]+".md") && privacy.Text(m[1]) == m[1] {
			return m[1]
		}
	}
	return doc.Title
}

func (b *Binding) citationTitle(doc *Item, version string) string {
	if doc.GitPart > 1 && (indexFilename(doc.Title) || strings.Contains(doc.Title, types.RedactedMemoryPlaceholder)) {
		for i := range b.Items {
			first := &b.Items[i]
			if first.GitPart == 1 && first.Kind == "document" && first.DocumentID == doc.DocumentID &&
				first.GitPath == doc.GitPath && first.Title == doc.Title && published(first) && first.Scope.Covers(version) {
				return first.documentTitle()
			}
		}
	}
	return doc.documentTitle()
}

// ReadGitDocumentByPath opens an exact path in the current publication. It
// does not read a repository or grant access outside the supplied query.
func (e *Engine) ReadGitDocumentByPath(ctx context.Context, q Query, path string, start int) (DocumentPage, error) {
	unavailable := errors.New("document not available")
	p, err := e.product(q.ProductID)
	if err != nil {
		return DocumentPage{}, err
	}
	var id, kb string
	for i := range p.Bindings {
		b := &p.Bindings[i]
		for _, item := range b.allowedItems(q) {
			if item.Kind != "document" || item.GitPath != path || item.DocumentID == "" {
				continue
			}
			if id != "" && (id != item.DocumentID || kb != b.KBID) {
				return DocumentPage{}, unavailable
			}
			id, kb = item.DocumentID, b.KBID
		}
	}
	if id == "" {
		return DocumentPage{}, unavailable
	}
	q.AllowedKBs = []string{kb}
	return e.ReadGitDocument(ctx, q, id, start)
}

// ReadGitDocument resolves only full publications in the original binding.
// A link never grants a version, another knowledge base, or filesystem access.
func (e *Engine) ReadGitDocument(ctx context.Context, q Query, id string, start int) (DocumentPage, error) {
	unavailable := errors.New("document not available")
	if id == "" || start < 1 || e.group == "B" || q.Purpose != "answer" {
		return DocumentPage{}, unavailable
	}
	p, err := e.product(q.ProductID)
	if err != nil {
		return DocumentPage{}, err
	}
	for i := range p.Bindings {
		if err := ctx.Err(); err != nil {
			return DocumentPage{}, err
		}
		b := &p.Bindings[i]
		allowed := b.allowedItems(q)
		if len(allowed) == 0 {
			continue
		}
		var parts []*Item
		complete := true
		byPath := map[string][]*Item{}
		for j := range b.Items {
			doc := allowed[b.Items[j].ID]
			if doc == nil || doc.GitPath == "" || doc.Kind != "document" {
				if b.Items[j].Kind == "document" && b.Items[j].DocumentID == id {
					complete = false
				}
				continue
			}
			byPath[doc.GitPath] = append(byPath[doc.GitPath], doc)
			if doc.DocumentID == id {
				parts = append(parts, doc)
			}
		}
		if len(parts) < start {
			continue
		}
		page := DocumentPage{Title: parts[0].documentTitle()}
		var body strings.Builder
		size := 0
		for j, doc := range parts {
			if doc.GitPart != j+1 || doc.GitPath != parts[0].GitPath || doc.Original == "" {
				complete = false
			}
			offset := body.Len()
			body.WriteString(doc.Original)
			if j < start-1 || page.Next != 0 {
				continue
			}
			if size > 0 && size+len(doc.Original) > 15000 {
				page.Next = j + 1
				continue
			}
			ev := e.reference(q, hit{row: row{binding: b, item: doc, source: doc}}, true)
			ev.Excerpt = doc.Original
			ev.OriginalSpan = &OriginalSpan{Source: b.ref(id), Start: offset, End: body.Len(), Part: j + 1}
			page.Passages = append(page.Passages, ev)
			size += len(doc.Original)
		}
		// Only the returned parts receive grants. All share one immutable
		// string so verification can detect a condition outside a page.
		for j := range page.Passages {
			if complete {
				page.Passages[j].OriginalSpan.Text = body.String()
			} else {
				page.Passages[j].OriginalSpan = nil
			}
		}
		var markdown []byte
		if len(parts[0].GitLinks) == 0 {
			markdown = []byte(body.String())
		}
		page.Related = linkedDocuments(parts[0], markdown, byPath)
		// Material paths also need navigation. They are resolved against the
		// same published reference library, but reading them still performs
		// the independent parent-link and material review checks.
		if lib := e.gitRefs[b]; complete && lib != nil {
			for _, name := range lib.paths {
				if !strings.Contains(name, "/_素材/") && !strings.Contains(name, "/source-material/") {
					continue
				}
				key := gitlinks.Key(name)
				if slices.ContainsFunc(parts[0].GitLinks, func(link gitlinks.Link) bool { return link.Target == key }) {
					page.RelatedReferences = append(page.RelatedReferences, name)
					if len(page.RelatedReferences) == 8 {
						break
					}
				}
			}
		}
		if complete && len(page.Passages) < len(parts) {
			page.Sections = localSections(parts, page.Passages)
		}
		return page, nil
	}
	return DocumentPage{}, unavailable
}

func linkedDocuments(source *Item, body []byte, byPath map[string][]*Item) []RelatedDocument {
	type navigation struct {
		headings map[string]RelatedDocument
		seen     map[string]bool
	}
	var related []RelatedDocument
	targets := map[string]*navigation{}
	// Preserve one entry per visible document even in a long table of
	// contents. Only additional sections share this page's extra budget.
	remaining := 8 << 10
	add := func(target []*Item, headingKey string) {
		if len(target) == 0 || target[0].DocumentID == source.DocumentID {
			return
		}
		doc := target[0]
		nav := targets[doc.DocumentID]
		if nav == nil {
			nav = &navigation{seen: map[string]bool{}}
			targets[doc.DocumentID] = nav
		}
		// A missing heading gives only a document entry. Never echo an
		// unverified fragment, including those from legacy Markdown.
		if headingKey != "" && nav.headings == nil {
			nav.headings = documentHeadings(target)
		}
		link := nav.headings[headingKey]
		if nav.seen[link.Anchor] {
			return
		}
		link.DocumentID, link.Title = doc.DocumentID, doc.documentTitle()
		if len(nav.seen) > 0 {
			raw, _ := json.Marshal(link) // strings and an integer only
			if len(raw)+1 > remaining {
				return
			}
			remaining -= len(raw) + 1 // comma between entries
		}
		related = append(related, link)
		nav.seen[link.Anchor] = true
	}
	if len(source.GitLinks) == 0 {
		// Older imports only have the approved, redacted Markdown.
		gitlinks.Walk(source.GitPath, body, func(dest, fragment string) {
			if fragment != "" {
				fragment = gitlinks.Key(strings.ToLower(fragment))
			}
			add(byPath[dest], fragment)
		})
		return related
	}
	// Match only against this request's already readable full documents.
	// Never fall back to another path if an approved target disappears.
	byKey := make(map[string][]*Item, len(byPath))
	for name, parts := range byPath {
		byKey[gitlinks.Key(name)] = parts
	}
	for _, ref := range source.GitLinks {
		add(byKey[ref.Target], ref.Heading)
	}
	return related
}

const anchorTag = `<a id="([a-zA-Z0-9_\p{Han}-]{1,90})">`

var (
	anchorOpening    = regexp.MustCompile("^" + anchorTag + "$")
	listAnchorPrefix = regexp.MustCompile(`^[ \t]*-[ \t]+(?:` + anchorTag + `</a>)*$`)
)

// Published manuals use empty named anchors on their own line or at the
// beginning of a list item. Only accept actual Markdown HTML nodes, never
// tags in a code sample, comment, link label or arbitrary inline example.
func explicitAnchor(n *ast.RawHTML, src []byte) (string, int, int) {
	if n.Segments.Len() != 1 {
		return "", 0, 0
	}
	pos := n.Segments.At(0)
	m := anchorOpening.FindSubmatch(src[pos.Start:pos.Stop])
	if m == nil || !bytes.HasPrefix(src[pos.Stop:], []byte("</a>")) {
		return "", 0, 0
	}
	begin := bytes.LastIndexByte(src[:pos.Start], '\n') + 1
	end := pos.Stop + len("</a>")
	prefix := src[begin:pos.Start]
	switch n.Parent().Parent().(type) {
	case *ast.Document:
		tail, _, _ := bytes.Cut(src[end:], []byte("\n"))
		if len(bytes.TrimSpace(prefix)) != 0 || len(bytes.TrimSpace(tail)) != 0 {
			return "", 0, 0
		}
	case *ast.ListItem:
		if !listAnchorPrefix.Match(prefix) {
			return "", 0, 0
		}
	default:
		return "", 0, 0
	}
	return strings.ToLower(string(m[1])), begin, end
}

// The visible table of contents may point several pages ahead, or back to
// a preceding section. Never offer the section as evidence on this page.
func localSections(parts []*Item, page []Evidence) []DocumentSection {
	first, last := page[0].OriginalSpan, page[len(page)-1].OriginalSpan
	visible := first.Text[first.Start:last.End]
	if !strings.Contains(visible, "](") || !strings.Contains(visible, "#") {
		return nil
	}
	var keys []string
	src := []byte(first.Text)
	headings := parseHeadings(parts, src, func(link *ast.Link) {
		slug := gitlinks.LocalFragment(parts[0].GitPath, src, first.Start, last.End, link)
		if slug != "" && len(slug) <= 256 {
			keys = append(keys, gitlinks.Key(slug))
		}
	})
	var sections []DocumentSection
	for _, key := range keys {
		h, ok := headings[key]
		if !ok || h.Start >= first.Part && h.Start <= last.Part {
			continue
		}
		sections = append(sections, DocumentSection{Anchor: h.Anchor, Start: h.Start})
		delete(headings, key)
	}
	return sections
}

func documentHeadings(parts []*Item) map[string]RelatedDocument {
	var body bytes.Buffer
	for i, part := range parts {
		// Never join lines across a version-filtered gap to form a new
		// anchor. Older, unnumbered originals retain their existing order.
		if part.DocumentID != parts[0].DocumentID || part.Original == "" || part.GitPart != 0 && part.GitPart != i+1 {
			return nil
		}
		body.WriteString(part.Original)
	}
	return parseHeadings(parts, body.Bytes(), nil)
}

// Goldmark visits anchors in source order, so the cursor through
// non-overlapping originals moves only forward.
func parseHeadings(parts []*Item, src []byte, local func(*ast.Link)) map[string]RelatedDocument {
	root := goldmark.DefaultParser().Parse(text.NewReader(src))
	headings := map[string]RelatedDocument{}
	explicit := map[string]int{}
	start, end := 1, len(parts[0].Original)
	add := func(slug string, offset, markerEnd int) {
		if slug == "" {
			return
		}
		key := gitlinks.Key(slug)
		// An explicit alias immediately before its own heading identifies
		// the same section. Otherwise an ambiguous anchor grants no position.
		prev, named := explicit[key]
		if named || headings[key].Start != 0 {
			if markerEnd == 0 && prev > 0 && prev <= offset && len(bytes.TrimSpace(src[prev:offset])) == 0 {
				return
			}
			if local != nil || named || markerEnd != 0 || strings.Contains(slug, "--") {
				delete(headings, key)
				explicit[key] = 0
			}
			return // preserve the first ordinary heading
		}
		if markerEnd != 0 {
			explicit[key] = markerEnd
		}
		for start < len(parts) && offset >= end {
			end += len(parts[start].Original)
			start++
		}
		headings[key] = RelatedDocument{Anchor: slug, Start: start}
	}
	_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch h := n.(type) {
		case *ast.Link:
			if local != nil {
				local(h)
			}
		case *ast.Heading:
			if h.Lines().Len() > 0 {
				title := h.Lines().Value(src)
				if local != nil && bytes.Contains(title, []byte(types.RedactedMemoryPlaceholder)) {
					return ast.WalkContinue, nil
				}
				// Include the heading marker even across a chunk boundary.
				offset := bytes.LastIndexByte(src[:h.Lines().At(0).Start], '\n') + 1
				slug, alternate := headingSlugs(title)
				add(slug, offset, 0)
				add(alternate, offset, 0)
			}
		case *ast.RawHTML:
			add(explicitAnchor(h, src))
		}
		return ast.WalkContinue, nil
	})
	return headings
}

// Manuals link to both compressed headings and forms retaining one hyphen
// per separator, e.g. "管理 - Host" becomes "管理-host" or "管理---host".
// Neither spelling is inferred from unverified link text.
func headingSlugs(title []byte) (string, string) {
	clean := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r), unicode.IsNumber(r), r == '_':
			return unicode.ToLower(r)
		case unicode.IsSpace(r), r == '-':
			return ' '
		}
		return -1
	}, string(title))
	slug := strings.Join(strings.Fields(clean), "-")
	clean = strings.TrimSpace(clean)
	if strings.Contains(clean, "  ") {
		return slug, strings.ReplaceAll(clean, " ", "-")
	}
	return slug, ""
}
