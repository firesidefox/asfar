package retrieval

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"unicode"
)

// Passage is an original chunk from the caller's product-specific, approved corpus.
type Passage struct {
	ID, Title, Text string
}

// PassageIndex is immutable after construction. It does not apply release or
// publication filters, so build separate indexes for different eligible sets.
type PassageIndex struct {
	items     []Passage
	postings  map[string][]passageScore
	documents map[string]string
	windows   map[string]map[string]*Passage
}

// NewManualIndex takes the ordered document chunks of one frozen manual.
// The caller must already have selected and sanitized the whole readable set.
// Keep scoring the original hit, then include its neighbours for conditions
// and steps that would otherwise be split at a chunk boundary.
func NewManualIndex(chunks []Item) *PassageIndex {
	var passages []Passage
	positions := map[string]int{}
	documents := map[string]string{}
	titles := map[string]string{}
	for pos, c := range chunks {
		if c.Kind != "document" || c.DocumentID == "" || c.ID == "" || strings.TrimSpace(c.Content) == "" {
			continue
		}
		if _, exists := positions[c.ID]; exists {
			continue
		}
		positions[c.ID], documents[c.ID] = pos, c.DocumentID
		if _, ok := titles[c.DocumentID]; !ok {
			titles[c.DocumentID] = manualTitle(c)
		}
		passages = append(passages, Passage{ID: c.ID, Title: titles[c.DocumentID], Text: c.Content})
	}
	idx := NewPassageIndex(passages)
	idx.documents = documents
	idx.windows = map[string]map[string]*Passage{"previous": {}, "next": {}}
	for j, hit := range idx.items {
		pos := positions[hit.ID]
		adjacent := func(k int) bool {
			if k < 0 || k >= len(chunks) || chunks[k].DocumentID != documents[hit.ID] {
				return false
			}
			n, ok := positions[chunks[k].ID]
			return ok && n == k && len(chunks[k].Content) <= 4096
		}
		if adjacent(pos - 1) {
			idx.items[j].Text = chunks[pos-1].Content + "\n" + hit.Text
		}
		if adjacent(pos + 1) {
			idx.items[j].Text += "\n" + chunks[pos+1].Content
		}
		// The first neighbour is already displayed. Step up to three
		// chunks to reach a fresh window, stopping at the first gap.
		for direction, step := range map[string]int{"previous": -1, "next": 1} {
			for distance := 1; distance <= 3 && adjacent(pos+distance*step); distance++ {
				if distance > 1 {
					idx.windows[direction][hit.ID] = &idx.items[j+distance*step]
				}
			}
		}
	}
	return idx
}

// ReadAround follows a window in the original document order, never a
// model-supplied path or a position in the cross-document ranking.
func (i *PassageIndex) ReadAround(id, direction string) (Passage, bool) {
	if i == nil {
		return Passage{}, false
	}
	p := i.windows[direction][id]
	if p == nil {
		return Passage{}, false
	}
	return *p, true
}

func indexFilename(name string) bool {
	switch strings.ToLower(name) {
	case "readme.md", "_index.md", "_module_index.md", "source-material-index.md":
		return true
	}
	return false
}

func manualTitle(c Item) string {
	if !indexFilename(c.Title) {
		return c.Title
	}
	parts := strings.SplitN(strings.TrimSpace(c.Content), "\n", 8)
	for _, line := range parts {
		name, ok := strings.CutPrefix(line, "# ")
		if !ok && parts[0] == "---" {
			name, ok = strings.CutPrefix(line, "title:")
		}
		name = strings.Trim(strings.TrimSpace(name), "'\"")
		if ok && name != "" && len(name) <= 200 && !strings.ContainsAny(name, "〔〕@<>\r\t") && !strings.Contains(name, " · 提交 ") {
			return name
		}
	}
	return c.Title
}

type passageScore struct {
	pos   int
	score float64
}

// Keep technical identifiers intact. Index their components too, so a bare
// filename stem is searchable without turning a field query into an OR search.
func passageTerms(text string, components bool, emit func(string)) {
	text = strings.ToLower(text)
	start := -1
	flush := func(end int) {
		if start < 0 {
			return
		}
		word := strings.Trim(text[start:end], "._-")
		start = -1
		if word == "" {
			return
		}
		emit(word)
		if components && strings.ContainsAny(word, "._-") {
			for _, part := range strings.FieldsFunc(word, func(r rune) bool { return r == '.' || r == '_' || r == '-' }) {
				if len(part) > 1 {
					emit(part)
				}
			}
		}
	}
	var prev rune
	for at, r := range text {
		if unicode.Is(unicode.Han, r) {
			flush(at)
			if prev != 0 {
				emit(string([]rune{prev, r}))
			}
			prev = r
			continue
		}
		prev = 0
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-' {
			if start < 0 {
				start = at
			}
		} else {
			flush(at)
		}
	}
	flush(len(text))
}

// NewPassageIndex precomputes the BM25 contribution of each posting. Weight
// titles and Markdown headings before saturation, without changing the text.
func NewPassageIndex(items []Passage) *PassageIndex {
	idx := &PassageIndex{
		items:    make([]Passage, 0, len(items)),
		postings: make(map[string][]passageScore),
	}
	seen := make(map[string]bool, len(items))
	lengths := make([]int, 0, len(items))
	total := 0
	for _, item := range items {
		if item.ID == "" || seen[item.ID] || strings.TrimSpace(item.Text) == "" {
			continue
		}
		seen[item.ID] = true
		pos := len(idx.items)
		idx.items = append(idx.items, item)
		tf := map[string]float64{}
		length := 0
		add := func(s string, weight float64) {
			passageTerms(s, true, func(t string) {
				tf[t] += weight
				length++
			})
		}
		add(item.Title, 1.5)
		for line := range strings.SplitSeq(item.Text, "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "#") && strings.HasPrefix(strings.TrimLeft(line, "#"), " ") {
				add(line, 2)
			} else {
				add(line, 1)
			}
		}
		for t, freq := range tf {
			idx.postings[t] = append(idx.postings[t], passageScore{pos, freq})
		}
		lengths = append(lengths, length)
		total += length
	}
	if total == 0 {
		return idx
	}
	const k1, b = 1.2, .75
	n := float64(len(idx.items))
	avg := float64(total) / n
	for _, ps := range idx.postings {
		idf := math.Log((n + 1) / (float64(len(ps)) + .5))
		for j, p := range ps {
			norm := 1 - b + b*float64(lengths[p.pos])/avg
			ps[j].score = idf * p.score * (k1 + 1) / (p.score + k1*norm)
		}
	}
	return idx
}

// Break phrases instead of deleting them so no artificial Han pairs bridge
// the gap. Product names carry little information inside a single product.
var passageFillers = strings.NewReplacer(
	"请问", " ", "请教", " ", "麻烦", " ", "这个", " ", "那个", " ", "问题", " ",
	"怎么", " ", "如何", " ", "哪里", " ", "什么", " ", "是否", " ", "能否", " ",
	"可以", " ", "能不能", " ", "有没有", " ", "需要", " ", "支持", " ", "处理", " ",
	"解决", " ", "查看", " ", "使用", " ", "产品", " ", "网关", " ", "的", " ",
)

func passageQuery(text string) []string {
	var terms []string
	passageTerms(passageFillers.Replace(text), false, func(t string) {
		switch t {
		case "nsag", "aisg", "weknora", "md", "what", "how", "the", "to", "is", "a", "an", "do", "does", "can":
			return
		}
		terms = append(terms, t)
	})
	slices.Sort(terms)
	return slices.Compact(terms)
}

// Apply the document cap before the fusion window as well as after fusion, so a
// long manual cannot crowd every other document out of a query.
func (i *PassageIndex) rank(scores map[int]float64, limit int) []passageScore {
	hits := make([]passageScore, 0, len(scores))
	for pos, score := range scores {
		hits = append(hits, passageScore{pos, score})
	}
	slices.SortFunc(hits, func(a, b passageScore) int {
		return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(i.items[a.pos].ID, i.items[b.pos].ID))
	})
	counts := map[string]int{}
	out := hits[:0]
	for _, h := range hits {
		item := i.items[h.pos]
		key := cmp.Or(i.documents[item.ID], item.Title)
		if counts[key] >= 2 {
			continue
		}
		counts[key]++
		out = append(out, h)
		if len(out) == limit {
			break
		}
	}
	return out
}

// Search fuses up to three distinct queries by reciprocal rank. A repeated
// term or equivalent query does not get extra votes.
func (i *PassageIndex) Search(queries []string, limit int) []Passage {
	if i == nil || limit <= 0 || len(i.items) == 0 {
		return nil
	}
	limit = min(limit, len(i.items))
	seen := map[string]bool{}
	fused := map[int]float64{}
	for _, q := range queries {
		terms := passageQuery(q)
		key := strings.Join(terms, " ")
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		scores := map[int]float64{}
		for _, term := range terms {
			for _, p := range i.postings[term] {
				scores[p.pos] += p.score
			}
		}
		for j, h := range i.rank(scores, max(20, limit)) {
			fused[h.pos] += 1 / float64(60+j+1)
		}
		if len(seen) == 3 {
			break
		}
	}
	var out []Passage
	for _, h := range i.rank(fused, limit) {
		out = append(out, i.items[h.pos])
	}
	return out
}
