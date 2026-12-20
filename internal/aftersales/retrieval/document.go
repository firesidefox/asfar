package retrieval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/Tencent/WeKnora/internal/aftersales/gitlinks"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/types"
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
type DocumentPage struct {
	Title    string
	Passages []Evidence
	Related  []RelatedDocument
	Next     int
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

// Parse each referenced document once. Goldmark visits headings in source
// order, so the cursor through non-overlapping originals moves only forward.
func documentHeadings(parts []*Item) map[string]RelatedDocument {
	var body bytes.Buffer
	for _, part := range parts {
		body.WriteString(part.Original)
	}
	src := body.Bytes()
	root := goldmark.DefaultParser().Parse(text.NewReader(src))
	headings := map[string]RelatedDocument{}
	start, end := 1, len(parts[0].Original)
	_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		h, ok := n.(*ast.Heading)
		if !ok || !entering || h.Lines().Len() == 0 {
			return ast.WalkContinue, nil
		}
		slug := headingSlug(h.Lines().Value(src))
		key := gitlinks.Key(slug)
		if slug == "" || headings[key].Start != 0 {
			return ast.WalkContinue, nil
		}
		// Lines starts after the heading marker. Include it even if a chunk
		// boundary falls between the marker and the first word.
		offset := bytes.LastIndexByte(src[:h.Lines().At(0).Start], '\n') + 1
		for start < len(parts) && offset >= end {
			end += len(parts[start].Original)
			start++
		}
		headings[key] = RelatedDocument{Anchor: slug, Start: start}
		return ast.WalkContinue, nil
	})
	return headings
}

func headingSlug(title []byte) string {
	clean := strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r), unicode.IsNumber(r), r == '_':
			return unicode.ToLower(r)
		case unicode.IsSpace(r), r == '-':
			return ' '
		}
		return -1
	}, string(title))
	return strings.Join(strings.Fields(clean), "-")
}
