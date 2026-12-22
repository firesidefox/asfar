// Package clientkb reads the local, redacted client-only knowledge snapshot.
// The application decides how to cite scoped support and product guidance.
package clientkb

import (
	"cmp"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"regexp/syntax"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	_ "github.com/mattn/go-sqlite3"
)

const (
	pageSize      = 1600
	previewSize   = 320
	previewBefore = 70
)

type Hit struct {
	ID         string `json:"id"`
	Product    string `json:"product"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Excerpt    string `json:"excerpt,omitempty"`
	MatchStart int    `json:"match_start,omitempty"`
	Answerable bool   `json:"answerable"`
}

type Page struct {
	Hit
	Text   string `json:"text"`
	Next   int    `json:"next,omitempty"`
	origin *pageOrigin
}

type pageOrigin struct {
	text             string
	start, end, part int
}

// OriginalSpan locates this page in its redacted original for boundary
// checks only. Pages without a store-backed origin return a zero part.
func (p Page) OriginalSpan() (text string, start, end, part int) {
	if p.origin == nil {
		return "", 0, 0, 0
	}
	return p.origin.text, p.origin.start, p.origin.end, p.origin.part
}

type Store struct {
	db       *sql.DB
	revision string
}

var (
	unavailable  = errors.New("客户端知识不可用或超出范围")
	idPattern    = regexp.MustCompile("^[a-f0-9]{24}$")
	tokenPattern = regexp.MustCompile(`\p{Han}+|[a-z0-9][a-z0-9_.-]*`)
	spacedName   = regexp.MustCompile(`(?i)\b(?:one[ \t]+connect|ssl[ \t]+(?:client|proxy))\b`)
	exclusion    = regexp.MustCompile(`不是|并非|不要|排除|除外|除了`)
)

// CompactNames accepts the display spelling of a client without splitting
// identifiers such as SSLClient_Status or matching across separate lines.
func CompactNames(text string) string {
	return spacedName.ReplaceAllStringFunc(text, func(s string) string {
		return strings.Join(strings.Fields(s), "")
	})
}

// The selected client already restricts the rows. Scoring its name again can
// bury the topic and place the suggested page at the product introduction.
func scopedQuery(product, q string) string {
	q = CompactNames(q)
	if product == "" || !strings.Contains(q, product) || exclusion.MatchString(q) {
		return q
	}
	comparison := false
	topic := tokenPattern.ReplaceAllStringFunc(q, func(token string) string {
		if token == product {
			return " "
		}
		comparison = comparison || validProduct(token)
		return token
	})
	topic = strings.Trim(topic, " \t\r\n:：,，")
	if comparison || len(queryTerms(topic)) == 0 {
		return q
	}
	return strings.Join(strings.Fields(topic), " ")
}

func validProduct(p string) bool {
	switch p {
	case "oneconnect", "sslclient", "sslproxy", "scp", "tbsg":
		return true
	}
	return false
}

// Open pins one SQLite connection so atomic snapshot replacements never mix
// results from different revisions. Reload explicitly to pick up a new file.
func Open(path string) (*Store, error) {
	info, err := os.Lstat(path)
	if err != nil || !filepath.IsAbs(path) || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 128<<20 {
		return nil, unavailable
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, unavailable
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return nil, unavailable
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_query_only=1"}
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		return nil, unavailable
	}
	db.SetMaxOpenConns(1)
	var id string
	err = db.QueryRow("SELECT id FROM entries WHERE kind IN ('catalog','support') LIMIT 1").Scan(&id)
	now, statErr := os.Lstat(path)
	if err != nil || !idPattern.MatchString(id) || statErr != nil || !os.SameFile(info, now) {
		_ = db.Close()
		return nil, unavailable
	}
	return &Store{db: db, revision: fmt.Sprintf("%x", h.Sum(nil))}, nil
}

func (s *Store) Close() error     { return s.db.Close() }
func (s *Store) Revision() string { return s.revision }

func (h *Hit) valid() bool {
	// No database-provided flag can promote code observations or history.
	switch h.Kind {
	case "catalog", "support":
		h.Answerable = true
	case "implementation", "history", "card":
		h.Answerable = false
	default:
		return false
	}
	return validProduct(h.Product) && idPattern.MatchString(h.ID) && len(h.Title) > 0 && len(h.Title) <= 512
}

func queryTerms(q string) []string {
	var terms []string
	for _, part := range tokenPattern.FindAllString(q, -1) {
		r := []rune(part)
		if len(r) < 2 {
			continue
		}
		if !unicode.Is(unicode.Han, r[0]) || len(r) == 2 {
			terms = append(terms, part)
		} else {
			for i := 1; i < len(r); i++ {
				terms = append(terms, string(r[i-1:i+1]))
			}
		}
	}
	return terms[:min(24, len(terms))]
}

// Locate the first whole phrase or identifier in priority order. A partial
// match is still useful if the user only knows part of a diagnostic code.
func matchOffset(text string, terms []string, catalog bool) int {
	body := strings.ToLower(text)
	insideWord := func(i int) bool {
		return i > 0 && i < len(body) && syntax.IsWordChar(rune(body[i-1])) && syntax.IsWordChar(rune(body[i]))
	}
	partial := -1
	for priority, term := range terms {
		first, line := -1, 0
		for from := 0; from < len(body); {
			i := strings.Index(body[from:], term)
			if i < 0 {
				break
			}
			i += from
			if catalog && priority == 0 {
				if nl := strings.LastIndexByte(body[from:i], '\n'); nl >= 0 {
					line = from + nl + 1
				}
			}
			from = i + len(term)
			if !insideWord(i) && !insideWord(from) {
				// A catalog may mention a topic in an overview table before
				// its dedicated section. Prefer only a whole-query heading.
				if !catalog || priority != 0 || strings.HasPrefix(body[line:i], "## ") {
					return utf8.RuneCountInString(body[:i])
				}
				if first < 0 {
					first = i
				}
				continue
			}
			if partial < 0 {
				partial = i
			}
		}
		if first >= 0 {
			return utf8.RuneCountInString(body[:first])
		}
	}
	if partial >= 0 {
		return utf8.RuneCountInString(body[:partial])
	}
	return -1
}

func (h *Hit) preview(body string, offset int) {
	if offset >= 0 {
		h.MatchStart = offset/pageSize + 1
	}
	runes := []rune(body)
	start := max(0, offset-previewBefore)
	h.Excerpt = string(runes[start:min(start+previewSize, len(runes))])
}

var compactTopics = [...]*regexp.Regexp{
	regexp.MustCompile(`^(安装|卸载|升级|启动|登录|认证|连接|握手)(失败|异常|超时)$`),
	regexp.MustCompile(`^(日志|安装|配置)(路径|目录)$`),
}

// Keep each term whole (including error codes) and in order in one
// visible table cell.
func supportTopic(q string) *regexp.Regexp {
	parts := strings.Fields(q)
	if len(parts) < 2 || len(parts) > 24 || exclusion.MatchString(q) {
		return nil
	}
	for i, word := range parts {
		if utf8.RuneCountInString(word) < 2 || validProduct(word) || tokenPattern.FindString(word) != word {
			return nil
		}
		parts[i] = regexp.QuoteMeta(word)
		if syntax.IsWordChar(rune(word[0])) {
			parts[i] = `\b` + parts[i] + `\b`
		}
	}
	return regexp.MustCompile(`(?i)` + strings.Join(parts, `[^\n|]*?`))
}

// CompactHanTopic joins Chinese search words for an exact phrase check.
// Do not join identifiers, single characters or exclusions.
func CompactHanTopic(q string) string {
	parts := strings.Fields(q)
	if len(parts) < 2 || len(parts) > 24 || exclusion.MatchString(q) {
		return ""
	}
	for _, word := range parts {
		if utf8.RuneCountInString(word) < 2 || strings.IndexFunc(word, func(r rune) bool { return !unicode.Is(unicode.Han, r) }) >= 0 {
			return ""
		}
	}
	return strings.Join(parts, "")
}

// Multiple clients share the same platform matrix. Only a catalog whose
// title or main heading names just this client can displace a search hit.
func clientCatalog(title, body, product string) bool {
	for line := range strings.SplitSeq(body, "\n") {
		if strings.HasPrefix(line, "# ") {
			title += " " + line
			break
		}
	}
	found := false
	for _, word := range tokenPattern.FindAllString(strings.ToLower(CompactNames(title)), -1) {
		if validProduct(word) {
			if word != product {
				return false
			}
			found = true
		}
	}
	return found
}

// Keep the most relevant page first among readable body matches. A
// subsequent multi-client merge may have room for just one such page.
func keepTopicPage(hits []Hit, match Hit) {
	if match.ID == "" {
		return
	}
	slot := slices.IndexFunc(hits, func(h Hit) bool { return h.ID == match.ID })
	if slot < 0 {
		slot = len(hits) - 1
		for i, h := range slices.Backward(hits) {
			if !h.Answerable {
				slot = i
				break
			}
		}
	}
	hits[slot] = match
	first := slices.IndexFunc(hits[:slot], func(h Hit) bool { return h.Answerable && h.MatchStart > 0 })
	if first >= 0 {
		hits[first], hits[slot] = hits[slot], hits[first]
	}
}

// Search allows a blank product for disambiguation. Only Read grants the
// caller a full page, always with the exact product returned by Search.
func (s *Store) Search(ctx context.Context, product, query string, limit int) ([]Hit, error) {
	if product != "" && !validProduct(product) || limit < 1 || limit > 20 || len(query) > 1024 || !utf8.ValidString(query) {
		return nil, unavailable
	}
	q := scopedQuery(product, strings.ToLower(strings.TrimSpace(query)))
	terms := queryTerms(q)
	if len(terms) == 0 {
		return nil, unavailable
	}
	const projection = "SELECT id,product,kind,title,body FROM entries"
	var rows *sql.Rows
	var err error
	if product == "" {
		rows, err = s.db.QueryContext(ctx, projection)
	} else {
		rows, err = s.db.QueryContext(ctx, projection+" WHERE product=?", product)
	}
	if err != nil {
		return nil, unavailable
	}
	defer rows.Close()
	type candidate struct {
		Hit
		score int
		body  string
	}
	var best []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.ID, &c.Product, &c.Kind, &c.Title, &c.body); err != nil || !c.valid() || c.body == "" || len(c.body) > 256<<10 {
			return nil, unavailable
		}
		title, body := strings.ToLower(c.Title), strings.ToLower(c.body)
		for _, term := range terms {
			if strings.Contains(title, term) {
				c.score += 3
			}
			if strings.Contains(body, term) {
				c.score++
			}
		}
		if c.score == 0 {
			continue
		}
		if strings.Contains(body, q) || strings.Contains(title, q) {
			c.score += len(terms) * 4
		}
		if c.Answerable {
			c.score *= 2
		}
		if c.Kind == "history" {
			c.score = 1
		}
		best = append(best, c)
	}
	if rows.Err() != nil {
		return nil, unavailable
	}
	slices.SortFunc(best, func(a, b candidate) int { return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.ID, b.ID)) })
	// Read paginates the visible text, whose length may differ from the
	// snapshot. Prefer the full query, then longer terms over generic words.
	slices.SortStableFunc(terms, func(a, b string) int { return utf8.RuneCountInString(b) - utf8.RuneCountInString(a) })
	terms = append([]string{q}, terms...)
	hits := make([]Hit, 0, min(len(best), limit))
	for _, c := range best {
		if ctx.Err() != nil {
			return nil, unavailable
		}
		body := privacy.RepositoryText(c.body)
		c.Title = privacy.RepositoryText(c.Title)
		offset := matchOffset(body, terms, c.Kind == "catalog")
		if offset < 0 && matchOffset(c.Title, terms, false) < 0 {
			continue
		}
		c.preview(body, offset)
		hits = append(hits, c.Hit)
		if len(hits) == limit {
			break
		}
	}
	// A title or a generic term in a readable document does not establish
	// that the page covers the topic. Check the visible text before merging.
	if product == "" || limit < 2 || len(hits) == 0 {
		return hits, nil
	}
	// Preserve normal scoring and exact body hits. Only expand a standalone
	// symptom or location for the same-cell support check below.
	for _, pattern := range compactTopics {
		if words := pattern.FindStringSubmatch(q); words != nil {
			if slices.ContainsFunc(hits, func(h Hit) bool {
				return h.Answerable && h.MatchStart > 0 && strings.Contains(h.Excerpt, q)
			}) {
				return hits, nil
			}
			q = words[1] + " " + words[2]
			break
		}
	}
	topic := supportTopic(q)
	if topic == nil {
		return hits, nil
	}
	phrase := CompactHanTopic(q)
	var match Hit
	named, shortest := false, 0
	for _, c := range best {
		if ctx.Err() != nil {
			return nil, unavailable
		}
		if !c.Answerable || !topic.MatchString(c.body) {
			continue
		}
		body := privacy.RepositoryText(c.body)
		c.Title = privacy.RepositoryText(c.Title)
		if c.Kind == "catalog" && (phrase == "" || !clientCatalog(c.Title, body, product)) {
			continue
		}
		base := 0
		for line := range strings.SplitSeq(body, "\n") {
			start := base
			base += utf8.RuneCountInString(line) + 1
			var at []int
			if i := strings.Index(line, phrase); phrase != "" && i >= 0 {
				at = []int{i, i + len(phrase)}
			} else if c.Kind == "support" {
				at = topic.FindStringIndex(line)
			}
			if at == nil {
				continue
			}
			offset := start + utf8.RuneCountInString(line[:at[0]])
			width := utf8.RuneCountInString(line[at[0]:at[1]])
			if width > previewSize-previewBefore || offset%pageSize+width > pageSize {
				continue
			}
			// Prefer client-specific guidance to a shared triage checklist.
			specific := c.Kind == "catalog" || strings.Contains(strings.ToLower(c.Title+" "+line), product)
			if named && !specific || named == specific && shortest != 0 && width >= shortest {
				continue
			}
			named, shortest = specific, width
			c.preview(body, offset)
			match = c.Hit
		}
	}
	keepTopicPage(hits, match)
	return hits, nil
}

func (s *Store) Read(ctx context.Context, product, id string, start int) (Page, error) {
	if !validProduct(product) || !idPattern.MatchString(id) || start < 1 || start > 1+(256<<10)/pageSize {
		return Page{}, unavailable
	}
	var p Page
	err := s.db.QueryRowContext(ctx, "SELECT id,product,kind,title,body FROM entries WHERE product=? AND id=?", product, id).
		Scan(&p.ID, &p.Product, &p.Kind, &p.Title, &p.Text)
	if err != nil || !p.valid() || len(p.Text) > 256<<10 {
		return Page{}, unavailable
	}
	p.Title = privacy.RepositoryText(p.Title)
	body := privacy.RepositoryText(p.Text)
	offset := (start - 1) * pageSize
	// Page numbers count runes, while citations use UTF-8 byte offsets.
	from, to := -1, len(body)
	n := 0
	for i := range body {
		if n == offset {
			from = i
		}
		if n == offset+pageSize {
			to = i
			p.Next = start + 1
			break
		}
		n++
	}
	if from < 0 {
		return Page{}, unavailable
	}
	p.Text = body[from:to]
	if p.Answerable {
		p.origin = &pageOrigin{text: body, start: from, end: to, part: start}
	}
	return p, nil
}
