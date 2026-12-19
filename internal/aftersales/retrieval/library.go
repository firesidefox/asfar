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
	text, _, err := l.SearchReferences(scope, query, limit)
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

// SearchReferences adds at most one read position per visible file.
// Use the snapshot path and line number, never parse the preview text.
func (l *Library) SearchReferences(scope, query string, limit int) (string, []ReferenceLocation, error) {
	scope, err := libraryPath(scope)
	if l == nil || err != nil || !libraryArg(query) || !libraryNumber(limit) {
		return "", nil, errLibraryInput
	}
	match, err := libraryMatcher(strings.TrimSpace(query))
	if err != nil {
		return "", nil, err
	}
	out := libraryOutput{left: min(limit, 70)}
	var locations []ReferenceLocation
	for _, name := range l.paths {
		if scope != "" && name != scope && !strings.HasPrefix(name, scope+"/") {
			continue
		}
		more, matchedName := true, false
		if match(name, strings.ToLower(name)) {
			more = out.add("", name, libraryCap)
			matchedName = !out.clipped
		}
		f := l.files[name]
		start := 0
		for i, line := range f.lines {
			if !more {
				break
			}
			if match(line, f.folded[i]) {
				more = out.add(fmt.Sprintf("%s:%d: ", name, i+1), line, 350)
				// A clipped preview is fine, but a truncated path is not.
				if start == 0 && (!out.clipped || len(out.text) < libraryCap) && f.readableLine(i+1) {
					start = i + 1
				}
			}
		}
		if start == 0 && matchedName && f.readableLine(1) {
			start = 1
		}
		if start > 0 && len(locations) < 8 {
			locations = append(locations, ReferenceLocation{Path: name, Start: start})
		}
		if !more {
			break
		}
	}
	return string(out.text), locations, nil
}

func libraryMatcher(query string) (func(string, string) bool, error) {
	if pattern, ok := strings.CutPrefix(query, "re:"); ok {
		// Counted repetitions can expand even a short pattern into thousands
		// of instructions per input character across the entire collection.
		expr, err := syntax.Parse("(?i)"+pattern, syntax.Perl)
		if err != nil || strings.TrimSpace(pattern) == "" {
			return nil, errLibraryInput
		}
		program, err := syntax.Compile(expr.Simplify())
		if err != nil || len(program.Inst) > 128 {
			return nil, errLibraryInput
		}
		re, err := regexp.Compile("(?i)" + pattern)
		if err != nil {
			return nil, errLibraryInput
		}
		return func(raw, _ string) bool { return re.MatchString(raw) }, nil
	}
	var words []string
	for part := range strings.SplitSeq(strings.ToLower(query), "|") {
		if term := strings.TrimSpace(part); term != "" {
			words = append(words, term)
		}
	}
	if len(words) == 0 || len(words) > 10 {
		return nil, errLibraryInput
	}
	return func(_, folded string) bool {
		for _, term := range words {
			if strings.Contains(folded, term) {
				return true
			}
		}
		return false
	}, nil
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
