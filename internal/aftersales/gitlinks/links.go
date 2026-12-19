// Package gitlinks extracts document relationships without storing raw Markdown,
// unredacted destinations or heading text in a chunk's navigation metadata.
package gitlinks

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"path"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

type Metadata struct {
	Links []Link `json:"git_links"`
}

type Link struct {
	Target  string `json:"target"`
	Heading string `json:"heading,omitempty"`
}

// Key identifies a canonical, case-sensitive path or a normalized heading.
// A key is never a document ID, a filesystem path or a read grant.
func Key(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// Walk visits relative Markdown links, ignoring images and code samples.
// Resolve after URL decoding so encoded separators cannot escape the tree.
func Walk(source string, body []byte, visit func(dest, fragment string)) {
	root := goldmark.DefaultParser().Parse(text.NewReader(body))
	type destination struct{ path, heading string }
	seen := map[destination]bool{}
	_ = ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		link, ok := n.(*ast.Link)
		if !ok || !entering {
			return ast.WalkContinue, nil
		}
		u, err := url.Parse(string(link.Destination))
		if err != nil || u.IsAbs() || u.Host != "" || u.User != nil || u.Path == "" || path.IsAbs(u.Path) ||
			strings.Contains(u.Path, "\\") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 || u.RawQuery != "" || u.ForceQuery {
			return ast.WalkContinue, nil
		}
		dest := path.Join(path.Dir(source), u.Path)
		key := destination{dest, strings.ToLower(u.Fragment)}
		if dest != source && !seen[key] && dest != ".." && !strings.HasPrefix(dest, "../") {
			seen[key] = true
			visit(dest, u.Fragment)
		}
		return ast.WalkContinue, nil
	})
}

// Encode is used before text redaction. Only a subsequent approved publication
// can match a target, using documents visible in the caller's own binding.
func Encode(source string, raw []byte, allowed func(string) bool) []byte {
	var meta Metadata
	Walk(source, raw, func(dest, fragment string) {
		if !allowed(dest) {
			return
		}
		edge := Link{Target: Key(dest)}
		if fragment != "" {
			edge.Heading = Key(strings.ToLower(fragment))
		}
		meta.Links = append(meta.Links, edge)
	})
	if len(meta.Links) == 0 {
		return nil
	}
	data, _ := json.Marshal(meta) // strings and slices only
	return data
}

// The old importer kept only the first heading for each target. Rebuild
// precisely that representation from the unchanged blob's new links.
// Extra fields, edits or reordered entries must still cause a conflict.
func MatchesLegacy(stored, expanded []byte) bool {
	var m Metadata
	if json.Unmarshal(expanded, &m) != nil || len(m.Links) == 0 {
		return false
	}
	seen := make(map[string]bool)
	var first Metadata
	for _, link := range m.Links {
		if !seen[link.Target] {
			seen[link.Target] = true
			first.Links = append(first.Links, link)
		}
	}
	old, err := json.Marshal(first)
	return err == nil && len(first.Links) < len(m.Links) && bytes.Equal(stored, old)
}
