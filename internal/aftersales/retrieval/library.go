package retrieval

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"regexp"
	"regexp/syntax"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Library is an immutable, in-memory view of one caller-approved set of
// sanitized texts. Paths name map entries only. No content is executed.
type Library struct {
	paths []string
	files map[string]libraryFile
}

type libraryFile struct {
	text   string
	lines  []string
	folded []string
}

const libraryCap = 12000 // Unicode characters, including paths and line numbers

var (
	errLibraryInput           = errors.New("invalid library path, query or range")
	ErrLibraryFileUnavailable = errors.New("unavailable library file")
	ErrLibraryLineTooLong     = errors.New("line exceeds library read limit")
)

func libraryArg(s string) bool {
	return len(s) <= 512*utf8.UTFMax && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 512 &&
		strings.IndexFunc(s, unicode.IsControl) < 0 && !strings.ContainsAny(s, "\u2028\u2029")
}

func libraryPath(s string) (string, error) {
	if !libraryArg(s) || path.IsAbs(s) || strings.ContainsAny(s, "\\:") || strings.Contains("/"+s+"/", "/../") {
		return "", errLibraryInput
	}
	s = path.Clean(s)
	if s == "." {
		return "", nil
	}
	return s, nil
}

func libraryNumber(n int) bool { return n > 0 && n <= 100000 }

var libraryBreaks = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\v", "\n", "\f", "\n",
	"\x1c", "\n", "\x1d", "\n", "\x1e", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

func NewLibrary(files map[string]string) (*Library, error) {
	l := &Library{paths: slices.Sorted(maps.Keys(files)), files: make(map[string]libraryFile, len(files))}
	for name, text := range files {
		clean, err := libraryPath(name)
		if err != nil || clean == "" || clean != name || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
			return nil, errLibraryInput
		}
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if _, isFile := files[dir]; isFile {
				return nil, errLibraryInput
			}
		}
		f := libraryFile{text: libraryBreaks.Replace(text)}
		if f.text != "" {
			body := strings.TrimSuffix(f.text, "\n")
			f.lines = strings.Split(body, "\n")
			f.folded = strings.Split(strings.ToLower(body), "\n")
		}
		l.files[name] = f
	}
	return l, nil
}

// Collect only the visible part, even if a file contains a very long line.
type libraryOutput struct {
	text    []rune
	left    int
	clipped bool // whether the last line was cut short
}

func (out *libraryOutput) add(prefix, line string, preview int) bool {
	out.clipped = false
	if len(out.text) > 0 {
		out.text = append(out.text, '\n')
	}
	out.text = append(out.text, []rune(prefix)...)
	if len(out.text) >= libraryCap {
		out.clipped = len(out.text) > libraryCap || line != ""
		out.text = out.text[:libraryCap]
		return false
	}
	for _, r := range line {
		if preview == 0 || len(out.text) == libraryCap {
			out.clipped = true
			break
		}
		out.text = append(out.text, r)
		preview--
	}
	out.left--
	return out.left > 0 && len(out.text) < libraryCap
}

// ListFiles lists immediate children. An empty path or "." means the root.
func (l *Library) ListFiles(dir string, limit int) (string, error) {
	dir, err := libraryPath(dir)
	if l == nil || err != nil || !libraryNumber(limit) {
		return "", errLibraryInput
	}
	if dir != "" {
		dir += "/"
	}
	children := map[string]bool{}
	for _, name := range l.paths {
		if rest, ok := strings.CutPrefix(name, dir); ok {
			child, _, _ := strings.Cut(rest, "/")
			children[child] = true
		}
	}
	out := libraryOutput{left: limit}
	for _, child := range slices.Sorted(maps.Keys(children)) {
		if !out.add("", child, libraryCap) {
			break
		}
	}
	return string(out.text), nil
}

// ReadFile uses one-based line numbers. Reading past EOF returns empty text.
func (l *Library) ReadFile(name string, start, limit int) (string, error) {
	return l.readFile(name, start, limit, false)
}

// ReadCompleteLines omits a partial last line so a size limit cannot
// silently remove a qualification from a cited statement.
func (l *Library) ReadCompleteLines(name string, start, limit int) (string, error) {
	return l.readFile(name, start, limit, true)
}

func (l *Library) readFile(name string, start, limit int, completeOnly bool) (string, error) {
	name, err := libraryPath(name)
	if l == nil || err != nil || !libraryNumber(start) || !libraryNumber(limit) {
		return "", errLibraryInput
	}
	f, ok := l.files[name]
	if !ok {
		return "", ErrLibraryFileUnavailable
	}
	out := libraryOutput{left: min(limit, 200)}
	for i := start - 1; i < len(f.lines); i++ {
		before := len(out.text)
		if !out.add(fmt.Sprintf("%d ", i+1), f.lines[i], libraryCap) {
			if completeOnly && out.clipped {
				if before == 0 {
					return "", ErrLibraryLineTooLong
				}
				out.text = out.text[:before]
			}
			break
		}
	}
	return string(out.text), nil
}

// SearchFiles matches filenames and lines, ignoring case. By default "|" joins
// up to ten literal alternatives. Only an explicit "re:" opts into Go regexp.
func (l *Library) SearchFiles(scope, query string, limit int) (string, error) {
	text, _, err := l.searchReferences(scope, query, limit, false)
	return text, err
}

type ReferenceLocation struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
}

// ReadReference must be able to return at least one complete numbered line.
func (f libraryFile) readableLine(start int) bool {
	if !libraryNumber(start) || start > len(f.lines) {
		return false
	}
	line := f.lines[start-1]
	return len(line) <= libraryCap*utf8.UTFMax &&
		utf8.RuneCountInString(line)+len(strconv.Itoa(start))+1 <= libraryCap
}

// SearchReferences prioritizes a readable preview for each literal alternative
// and adds at most one read position per visible file.
// Use the snapshot path and line number, never parse the preview text.
func (l *Library) SearchReferences(scope, query string, limit int) (string, []ReferenceLocation, error) {
	return l.searchReferences(scope, query, limit, true)
}

func (l *Library) searchReferences(scope, query string, limit int, references bool) (string, []ReferenceLocation, error) {
	scope, err := libraryPath(scope)
	if l == nil || err != nil || !libraryArg(query) || !libraryNumber(limit) {
		return "", nil, errLibraryInput
	}
	match, words, err := libraryMatcher(strings.TrimSpace(query), references)
	if err != nil {
		return "", nil, err
	}
	limit = min(limit, 70)
	var pending []string
	if references && len(words) > 1 {
		pending = slices.Clone(words)
	}
	hits := l.referenceMatches(scope, limit, match, pending)
	out := libraryOutput{left: limit}
	var locations []ReferenceLocation
	for _, hit := range hits {
		f := l.files[hit.Path]
		var more bool
		if hit.Start == 0 {
			more = out.add("", hit.Path, libraryCap)
		} else {
			line := f.lines[hit.Start-1]
			if references {
				line, _ = f.referencePreview(hit.Start, words)
			}
			more = out.add(fmt.Sprintf("%s:%d: ", hit.Path, hit.Start), line, referencePreviewRunes)
		}
		// A clipped preview is fine, but a truncated path is not.
		if (!out.clipped || len(out.text) < libraryCap) && f.readableLine(max(hit.Start, 1)) {
			idx := slices.IndexFunc(locations, func(pos ReferenceLocation) bool { return pos.Path == hit.Path })
			if idx < 0 && len(locations) < 8 {
				locations = append(locations, hit)
			} else if idx >= 0 && locations[idx].Start == 0 {
				locations[idx] = hit
			}
		}
		if !more {
			break
		}
	}
	for i := range locations {
		locations[i].Start = max(locations[i].Start, 1)
	}
	return string(out.text), locations, nil
}

const referencePreviewRunes = 350

// Scan the scope once. After filling the page in grep order, only look for
// uncovered alternatives. A filename match uses zero until rendering.
func (l *Library) referenceMatches(scope string, limit int, match func(string, string) bool, pending []string) []ReferenceLocation {
	var preferred, ordinary []ReferenceLocation
	// Prefer matches visible without clipping. Keep one late match per
	// alternative in case the entire scope has no such prefix match.
	late := make(map[string]ReferenceLocation)
	collect := func(name string, line int, raw, folded string) bool {
		space := len(preferred)+len(ordinary) < limit
		if space && !match(raw, folded) {
			return true
		}
		hit := ReferenceLocation{Path: name, Start: line}
		before := len(pending)
		if before > 0 {
			preview := referencePreviewRunes
			if line == 0 {
				preview = libraryCap
			}
			pending = slices.DeleteFunc(pending, func(term string) bool {
				index := referenceTermIndex(folded, term)
				if index < 0 || !l.files[name].readableLine(max(line, 1)) {
					return false
				}
				if end := index + len(term); end <= preview || utf8.RuneCountInString(folded[:end]) <= preview {
					return true
				}
				if _, ok := late[term]; !ok {
					late[term] = hit
				}
				return false
			})
		}
		if len(pending) < before {
			preferred = append(preferred, hit)
		} else if space {
			ordinary = append(ordinary, hit)
		}
		return len(preferred) < limit && (len(pending) > 0 || len(preferred)+len(ordinary) < limit)
	}
scan:
	for _, name := range l.paths {
		if scope != "" && name != scope && !strings.HasPrefix(name, scope+"/") {
			continue
		}
		if !collect(name, 0, name, strings.ToLower(name)) {
			break
		}
		f := l.files[name]
		for i, line := range f.lines {
			if !collect(name, i+1, line, f.folded[i]) {
				break scan
			}
		}
	}
	initial := len(preferred)
	for _, term := range pending {
		if hit, ok := late[term]; ok && !slices.Contains(preferred, hit) {
			preferred = append(preferred, hit)
			ordinary = slices.DeleteFunc(ordinary, func(o ReferenceLocation) bool { return o == hit })
		}
	}
	if len(preferred) > initial {
		// Allocate spare slots in source order, independent of query order.
		bySource := func(a, b ReferenceLocation) int {
			if a.Path == b.Path {
				return a.Start - b.Start
			}
			return strings.Compare(a.Path, b.Path)
		}
		slices.SortFunc(preferred[initial:], bySource)
		preferred = preferred[:min(limit, len(preferred))]
		slices.SortFunc(preferred, bySource)
	}
	return append(preferred, ordinary...)
}

func libraryMatcher(query string, references bool) (func(string, string) bool, []string, error) {
	if pattern, ok := strings.CutPrefix(query, "re:"); ok {
		// Counted repetitions can expand even a short pattern into thousands
		// of instructions per input character across the entire collection.
		expr, err := syntax.Parse("(?i)"+pattern, syntax.Perl)
		if err != nil || strings.TrimSpace(pattern) == "" {
			return nil, nil, errLibraryInput
		}
		program, err := syntax.Compile(expr.Simplify())
		if err != nil || len(program.Inst) > 128 {
			return nil, nil, errLibraryInput
		}
		re, err := regexp.Compile("(?i)" + pattern)
		if err != nil {
			return nil, nil, errLibraryInput
		}
		return func(raw, _ string) bool { return re.MatchString(raw) }, nil, nil
	}
	var words []string
	for part := range strings.SplitSeq(strings.ToLower(query), "|") {
		if term := strings.TrimSpace(part); term != "" {
			words = append(words, term)
		}
	}
	if len(words) == 0 || len(words) > 10 {
		return nil, nil, errLibraryInput
	}
	literal := strings.Contains
	if references {
		literal = func(text, term string) bool { return referenceTermIndex(text, term) >= 0 }
	}
	return func(_, folded string) bool {
		for _, term := range words {
			if literal(folded, term) {
				return true
			}
		}
		return false
	}, words, nil
}

// Contains tests a contiguous, case-sensitive quotation in one document.
// It does not prove the document is relevant or was read in the current turn.
func (l *Library) Contains(text string) bool {
	text = strings.TrimSpace(libraryBreaks.Replace(text))
	if l == nil || text == "" {
		return false
	}
	for _, f := range l.files {
		if strings.Contains(f.text, text) {
			return true
		}
	}
	return false
}
