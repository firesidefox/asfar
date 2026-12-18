package retrieval

import (
	"cmp"
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"unicode"

	"github.com/Tencent/WeKnora/internal/types"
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
