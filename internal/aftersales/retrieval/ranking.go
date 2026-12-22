package retrieval

import (
	"cmp"
	"context"
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/types"
)

// Local replay uses Han bigrams and whole alphanumeric tokens to preserve
// error codes. Count vectors and a keyword ranker remain separate routes.
type counts map[string]int

func terms(text string) counts {
	m := counts{}
	var word strings.Builder
	var previous rune
	flush := func() {
		if word.Len() > 0 {
			m[word.String()]++
			word.Reset()
		}
	}
	for _, r := range strings.ToLower(text) {
		if unicode.Is(unicode.Han, r) {
			flush()
			if previous != 0 {
				m[string([]rune{previous, r})]++
			}
			previous = r
			continue
		}
		previous = 0
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			word.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return m
}

func coverage(q, d counts) float64 {
	if len(q) == 0 {
		return 0
	}
	var shared int
	for token := range q {
		if d[token] > 0 {
			shared++
		}
	}
	return float64(shared) / float64(len(q))
}

type termVector struct {
	terms       counts
	normSquared int
}

func newTermVector(text string) termVector {
	v := termVector{terms: terms(text)}
	for _, n := range v.terms {
		v.normSquared += n * n
	}
	return v
}

func sparseCosine(q counts, d termVector) float64 {
	var qq, qd int
	for t, n := range q {
		qq += n * n
		qd += n * d.terms[t]
	}
	if qd == 0 {
		return 0
	}
	return float64(qd) / math.Sqrt(float64(qq)*float64(d.normSquared))
}

// Keep the sparse vector unchanged. Its tokens never contain punctuation.
// Exact identifiers are additional keys for the local Git keyword route.
func gitTerms(text string) termVector {
	v := newTermVector(text)
	for _, id := range compoundIdentifier.FindAllString(strings.ToLower(text), -1) {
		v.terms[id]++
	}
	// The first line is the approved title in both recall and reranking.
	// A query for BUSINESS_FLOWS must also find BUSINESS_FLOWS.md.
	title, _, _ := strings.Cut(text, "\n")
	if stem, ok := strings.CutSuffix(title, ".md"); ok {
		stem = strings.Trim(strings.ToLower(stem), "._-")
		if compoundIdentifier.MatchString(stem) {
			v.terms[stem]++
		}
	}
	// Preserve the number's association with a management listener.
	// A ticket number elsewhere in the same paragraph is not a match.
	if v.terms["端口"] > 0 && v.terms["管理"] > 0 {
		for line := range strings.SplitSeq(text, "\n") {
			if !strings.Contains(line, "管理") {
				continue
			}
			for _, pair := range labelledPort.FindAllStringSubmatch(line, -1) {
				v.terms["端口 "+pair[1]]++
			}
		}
	}
	return v
}

var compoundIdentifier = regexp.MustCompile(`[a-z0-9]+(?:[._-]+[a-z0-9]+)+`)
var quotedLabel = regexp.MustCompile(`[“「"]([\p{Han}]{2,16})[”」"]`)
var commandObject = regexp.MustCompile(`(?i)\b(?:docker|podman|kubectl)\s+exec\s+([a-z0-9][a-z0-9_.-]*)`)
var portNumber = regexp.MustCompile(`^[1-9][0-9]{2,4}$`)
var labelledPort = regexp.MustCompile(`端口\s*[:：]?\s*([1-9][0-9]{3,4})(?:[\s|，,。；;）)]|$)`)

var localManagement = regexp.MustCompile(`(?i)本机\s*(?:管理\s*)?(?:接口|API\b|端口)`)
var managementPage = regexp.MustCompile(`(?i)管理\s*(?:页|台|(?:HTTPS?\s*)?入口)`)
var unrelatedNumber = regexp.MustCompile(`(?i)工单|单号|状态码|错误码|故障码|[＃#]|://|:[0-9]|\bHTTP\s*[0-9]`)
var managementRelease = regexp.MustCompile(`^v?[0-9]+(?:\.[0-9]+){3}$`)

// ManagementPorts recognizes a comparison, not a mapping. The question
// may have the roles reversed. Keep the two numbers in the user's order.
func ManagementPorts(text string) [2]string {
	if !localManagement.MatchString(text) || !managementPage.MatchString(text) || unrelatedNumber.MatchString(text) {
		return [2]string{}
	}
	var pair [2]string
	n, releases := 0, 0
	passageTerms(text, false, func(word string) {
		if !strings.ContainsAny(word, "0123456789") {
			return
		}
		if managementRelease.MatchString(word) {
			releases++
			return
		}
		// Without an explicit port label, avoid status codes, ranges,
		// embedded error identifiers and extra numbers.
		if n < len(pair) && len(word) >= 4 && portNumber.MatchString(word) {
			if _, err := strconv.ParseUint(word, 10, 16); err == nil {
				pair[n] = word
			}
		}
		n++
	})
	if n != 2 || releases > 1 || pair[0] == "" || pair[1] == "" || pair[0] == pair[1] {
		return [2]string{}
	}
	return pair
}

type gitQuery struct {
	all, identifiers counts
}

// A release is a single term. Separate mentions of its digits say nothing
// about that release. Keep literal codes, repeated names and command targets
// distinct from the surrounding description of the failure.
func technicalQuery(text string) gitQuery {
	q := gitQuery{counts{}, counts{}}
	compound := false
	commands := commandObject.FindAllStringSubmatch(text, -1)
	withPort := len(commands) > 0 || strings.Contains(text, "端口")
	passageTerms(text, false, func(word string) {
		q.all[word]++
		if word[0] >= utf8.RuneSelf {
			return
		}
		compound = compound || strings.ContainsAny(word, "._-")
		// An HTTP response status or an arbitrary number is not a port.
		if len(word) >= 3 && !strings.Contains(word, ".") &&
			(q.all[word] > 1 || strings.Contains(word, "_") || withPort && portNumber.MatchString(word)) {
			q.identifiers[word] = 1
		}
	})
	for _, m := range commands {
		q.identifiers[strings.ToLower(m[1])] = 1
	}
	for _, m := range quotedLabel.FindAllStringSubmatch(text, -1) {
		passageTerms(m[1], false, func(word string) { q.identifiers[word] = 1 })
	}
	// A comparison can be answered by separate table rows. Focus on the
	// two labelled numbers without trusting which role the user assigned.
	if pair := ManagementPorts(text); pair[0] != "" &&
		(len(q.identifiers) == 0 || len(q.identifiers) == 2 && q.identifiers[pair[0]] > 0 && q.identifiers[pair[1]] > 0) {
		keys := counts{"管理": 1, "端口": 1, pair[0]: 1, pair[1]: 1}
		for word := range q.all {
			if managementRelease.MatchString(word) {
				keys[word] = 1
			}
		}
		return gitQuery{keys, counts{"端口 " + pair[0]: 1, "端口 " + pair[1]: 1}}
	}
	// Preserve ordinary descriptive queries. Splitting out a version alone
	// cannot tell us which part of an installation guide is relevant.
	if len(q.identifiers) == 0 && !(compound && len(q.all) == 1) {
		return gitQuery{}
	}
	return q
}

func (q gitQuery) score(doc counts) float64 {
	base := coverage(q.all, doc)
	if len(q.identifiers) == 0 {
		return base
	}
	focus := coverage(q.identifiers, doc)
	if focus == 0 {
		// A generic description without any of the technical objects
		// is less specific, even when the surrounding wording matches.
		return .25 * base
	}
	if base <= 1/float64(len(q.all)) {
		// Do not promote a single coincidental match to answer evidence.
		return base
	}
	// Give the identifier match a quarter of the score. A component
	// and its port can identify a terse table row. A lone repeated
	// name needs more context, so limit its lift to half the base.
	score := .75*base + .25*focus
	if len(q.identifiers) == 1 {
		return math.Min(1.5*base, score)
	}
	return score
}

func cosine(q, d []float32) (float64, error) {
	if len(q) != len(d) {
		return 0, errors.New("invalid query embedding dimensions")
	}
	var qq, dd, qd float64
	for i, v := range q {
		x, y := float64(v), float64(d[i])
		qq += x * x
		dd += y * y
		qd += x * y
	}
	s := qd / math.Sqrt(qq*dd)
	if math.IsNaN(s) || math.IsInf(s, 0) {
		return 0, errors.New("invalid embedding")
	}
	return s, nil
}

func (e *Engine) recall(ctx context.Context, route string, rows []row, text string, space *querySpace) ([]hit, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	vector := route == "vector" || route == "faq"
	var dense []float32
	if vector && space != nil {
		var err error
		dense, err = space.query()
		if err != nil {
			return nil, err
		}
	}
	query := terms(text)
	var git gitQuery
	if route == "keyword" && e.ranker == nil {
		git = technicalQuery(text)
	}
	var results []hit
	var partial error
	for _, r := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var score float64
		switch {
		case vector && space != nil:
			var err error
			score, err = cosine(dense, space.vectors[r.item])
			if err != nil {
				partial = err
				continue
			}
		default:
			v, ok := e.lexical[r.item]
			if !ok {
				v = newTermVector(indexText(r.item))
			}
			if vector {
				score = sparseCosine(query, v)
			} else if ok && git.all != nil && r.binding.Purpose == "answer" {
				score = git.score(v.terms)
			} else {
				score = coverage(query, v.terms)
			}
		}
		if score > 0 {
			results = append(results, hit{row: r, score: score})
		}
	}
	slices.SortFunc(results, rankOrder)
	return results[:min(len(results), quota(route))], partial
}

func rankOrder(a, b hit) int {
	return cmp.Or(cmp.Compare(b.score, a.score), cmp.Compare(a.item.ID, b.item.ID), cmp.Compare(a.binding.KBID, b.binding.KBID))
}

// fuse follows WeKnora's normalized RRF (knowledgebase_search_fusion.go).
// A vector hit carries its best one-based rank across spaces, not a position
// in the interleaved list. FAQ and Wiki never contribute RRF scores.
func fuse(byRoute map[string][]hit) []hit {
	var cfg *types.RetrievalConfig
	k := cfg.GetEffectiveRRFK()
	vw, kw := cfg.GetEffectiveRRFWeights()
	hybrid := len(byRoute["vector"]) > 0 && len(byRoute["keyword"]) > 0
	index := make(map[*Item]int)
	var hits []hit
	for routeIndex, route := range routes {
		for pos, candidate := range byRoute[route] {
			i, ok := index[candidate.source]
			// Earliest position in a round-robin traversal of original
			// lists, independent of the fused scores and goroutine order.
			order := pos*len(routes) + routeIndex
			if !ok {
				i = len(hits)
				index[candidate.source] = i
				hits = append(hits, hit{row: candidate.row, fallbackOrder: order})
			}
			h := &hits[i]
			h.fallbackOrder = min(order, h.fallbackOrder)
			if !slices.Contains(h.paths, route) {
				h.paths = append(h.paths, route)
			}
			switch route {
			case "wiki":
				if h.wiki == nil {
					h.wiki = candidate.item
					h.passage = candidate.passage
				}
			case "vector", "keyword":
				if route == "vector" && candidate.row.binding.EmbeddingModelID != "" {
					h.semanticScore = max(h.semanticScore, candidate.score)
				}
				if !hybrid {
					h.score = candidate.score
					if route == "keyword" && byRoute[route][0].score > 1 {
						h.score /= byRoute[route][0].score
					}
					continue
				}
				weight := vw
				if route == "keyword" {
					weight = kw
				}
				h.score += weight / float64(k+cmp.Or(candidate.rank, pos+1)) / ((vw + kw) / float64(k+1))
			}
		}
		if route == "keyword" && len(byRoute[route]) > 0 {
			slices.SortFunc(hits, rankOrder)
			for i, h := range hits {
				index[h.source] = i
			}
		}
	}
	return hits
}
