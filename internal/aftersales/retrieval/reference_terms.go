package retrieval

import (
	"cmp"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ReferencePageLines is shared by search positions and read_product_reference.
const ReferencePageLines = 120

type ReferenceSearch struct {
	Text      string              `json:"text"`
	Locations []ReferenceLocation `json:"locations,omitempty"`
	MatchMode string              `json:"match_mode,omitempty"`
}

// LookupReferences keeps literal, alternative and explicit regex searches
// intact. A phrase miss may be retried only when all the terms can be
// located on a single readable page of the selected reference tree.
func (l *Library) LookupReferences(scope, query string, limit int) (ReferenceSearch, error) {
	scope, err := libraryPath(scope)
	if l == nil || err != nil {
		return ReferenceSearch{}, ErrLibraryFileUnavailable
	}
	if scope != "" {
		if _, ok := l.files[scope]; !ok {
			i, _ := slices.BinarySearch(l.paths, scope+"/")
			if i == len(l.paths) || !strings.HasPrefix(l.paths[i], scope+"/") {
				return ReferenceSearch{}, ErrLibraryFileUnavailable
			}
		}
	}
	text, locations, err := l.SearchReferences(scope, query, limit)
	out := ReferenceSearch{Text: text, Locations: locations}
	query = strings.TrimSpace(query)
	if err != nil || text != "" || strings.HasPrefix(query, "re:") || strings.ContainsAny(query, "|\"'“”") {
		return out, err
	}
	terms := strings.Fields(strings.ToLower(query))
	if len(terms) < 2 || len(terms) > 10 {
		return out, nil
	}
	type match struct {
		path  string
		lines []int
	}
	var pages []match
	for _, name := range l.paths {
		if scope != "" && name != scope && !strings.HasPrefix(name, scope+"/") {
			continue
		}
		if lines := l.files[name].termWindow(name, terms); len(lines) > 0 {
			pages = append(pages, match{name, lines})
		}
	}
	span := func(m match) int { return m.lines[len(m.lines)-1] - m.lines[0] }
	slices.SortStableFunc(pages, func(a, b match) int { return cmp.Compare(span(a), span(b)) })
	preview := libraryOutput{left: min(limit, 70)}
	for _, m := range pages {
		if len(out.Locations) >= 8 || preview.left == 0 {
			break
		}
		if len(m.lines) > preview.left {
			continue
		}
		// Do not advertise a page when the output budget hid a term.
		before := preview
		for _, line := range m.lines {
			if !preview.add(m.path+":"+strconv.Itoa(line)+": ", l.files[m.path].lines[line-1], referencePreviewRunes) {
				break
			}
		}
		if len(preview.text) >= libraryCap {
			preview = before
			break
		}
		out.Locations = append(out.Locations, ReferenceLocation{Path: m.path, Start: m.lines[0]})
	}
	if len(out.Locations) > 0 {
		out.Text, out.MatchMode = string(preview.text), "terms"
	}
	return out, nil
}

// A series such as 7.0 or 7.0.21 can include a more specific build.
// A full version like 7.0.21.2 must never match 7.0.21.27.
var referenceSeries = regexp.MustCompile(`(?:^|[^0-9.])[0-9]+(?:\.[0-9]+){1,2}$`)

// Check boundaries in the full line, including the first hidden character.
func visibleReferenceTerm(text, term string, limit int) bool {
	digit := func(c byte) bool { return c >= '0' && c <= '9' }
	for pos := 0; pos < len(text); {
		i := strings.Index(text[pos:], term)
		if i < 0 {
			break
		}
		start := pos + i
		end := start + len(term)
		if end > limit && utf8.RuneCountInString(text[:end]) > limit {
			break
		}
		left := digit(term[0]) && start > 0 && (digit(text[start-1]) ||
			text[start-1] == '.' && start > 1 && digit(text[start-2]))
		right := digit(term[len(term)-1]) && end < len(text) && (digit(text[end]) ||
			text[end] == '.' && end+1 < len(text) && digit(text[end+1]) && !referenceSeries.MatchString(term))
		if !left && !right {
			return true
		}
		pos = start + 1
	}
	return false
}

// Keep the closest occurrences without joining unrelated files or pages.
// The path is visible on every preview. At least one term must be in text.
func (f libraryFile) termWindow(name string, terms []string) []int {
	name = strings.ToLower(name)
	var needed []string
	for _, term := range terms {
		if !visibleReferenceTerm(name, term, libraryCap) {
			needed = append(needed, term)
		}
	}
	if len(needed) == 0 {
		return nil
	}
	lines, offsets := make([]int, len(needed)), make([]int, len(needed))
	var best []int
	bestSpan, size := ReferencePageLines, 0
	for i, line := range f.folded {
		changed := false
		for j, term := range needed {
			if visibleReferenceTerm(line, term, referencePreviewRunes) {
				lines[j], offsets[j], changed = i+1, size, true
			}
		}
		// Complete reads include line numbers, the space and line separators.
		size += len(strconv.Itoa(i+1)) + 2 + utf8.RuneCountInString(f.lines[i])
		if !changed {
			continue
		}
		start := slices.Min(lines)
		if start == 0 || !libraryNumber(start) || i+1-start >= bestSpan || size-1-slices.Min(offsets) > libraryCap {
			continue
		}
		bestSpan = i + 1 - start
		best = append(best[:0], lines...)
		if bestSpan == 0 {
			break
		}
	}
	slices.Sort(best)
	return slices.Compact(best)
}
