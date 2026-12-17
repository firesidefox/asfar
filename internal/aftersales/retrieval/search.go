package retrieval

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
)

// For mapped Wiki passages, source is the approved original. An unmapped
// page is only a navigation lead and may never become answer evidence.
type row struct {
	binding *Binding
	item    *Item
	source  *Item
}

var routes = []string{"vector", "keyword", "wiki", "faq"}

func faqAllowed(item *Item, q Query) bool {
	if item.Negatives == nil || strings.TrimSpace(q.OriginalQuestion) == "" {
		return false
	}
	for _, negative := range item.Negatives {
		n := strings.TrimSpace(negative)
		if strings.EqualFold(n, strings.TrimSpace(q.OriginalQuestion)) || strings.EqualFold(n, q.Query) {
			return false
		}
	}
	return true
}

func wikiSource(item *Item, byID map[string]*Item) (*Item, bool) {
	if len(item.Sources) == 0 {
		return nil, false
	}
	var source *Item
	for _, ref := range item.Sources {
		doc := byID[ref.ID]
		if doc == nil || doc.Kind != "document" || ref.Revision != doc.Revision {
			return nil, false
		}
		if ref.ID == item.SourceID && item.PassageRef != "" {
			source = doc
		}
	}
	if source == nil {
		source = item
	}
	return source, true
}

// Filter before scoring, not after the Top K cut. Each binding has its own
// document namespace. A page can never borrow a source from another KB.
func (e *Engine) candidates(p *Product, q Query) map[string][]row {
	pool := make(map[string][]row)
	for i := range p.Bindings {
		b := &p.Bindings[i]
		if b.Purpose != q.Purpose || !b.Scope.Covers(q.Version) {
			continue
		}
		allowed := map[string]*Item{}
		for j := range b.Items {
			item := &b.Items[j]
			if published(item) && item.Scope.Covers(q.Version) {
				allowed[item.ID] = item
			}
		}
		for j := range b.Items {
			item := allowed[b.Items[j].ID]
			if item == nil {
				continue
			}
			r := row{b, item, item}
			switch item.Kind {
			case "document":
				if e.group != "B" {
					pool["vector"] = append(pool["vector"], r)
					pool["keyword"] = append(pool["keyword"], r)
				}
			case "faq":
				if e.group == "D" && q.Purpose == "answer" && faqAllowed(item, q) {
					pool["faq"] = append(pool["faq"], r)
				}
			case "wiki":
				if e.group == "A" {
					continue
				}
				if source, ok := wikiSource(item, allowed); ok {
					r.source = source
					pool["wiki"] = append(pool["wiki"], r)
				}
			}
		}
	}
	return pool
}

type hit struct {
	row
	fallbackOrder int
	score         float64
	paths         []string
	wiki          *Item
}

func (e *Engine) Search(ctx context.Context, q Query) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	product, err := e.product(q.ProductID)
	if err != nil {
		return Result{}, err
	}
	q.Query = strings.TrimSpace(q.Query)
	if q.Purpose == "" {
		q.Purpose = "answer"
	}
	if q.VersionRole == "" {
		q.VersionRole = "current"
	}
	if q.Query == "" || (q.Purpose != "answer" && q.Purpose != "identify") || !slices.Contains([]string{"current", "previous", "target"}, q.VersionRole) {
		return Result{}, errors.New("invalid knowledge query")
	}
	result := Result{
		Status: "empty", ProductID: q.ProductID, Version: q.Version, VersionRole: q.VersionRole,
		Routes: map[string]string{}, Verification: "clear", Rerank: "skipped",
		Facts: []json.RawMessage{}, MustKeep: []Evidence{}, Evidence: []Evidence{}, Leads: []Evidence{}, Gaps: []string{},
	}
	pool := e.candidates(product, q)
	// Document and FAQ vectors share a model. Keyword and Wiki can still
	// succeed when the model request fails or times out.
	var queryVector func() ([]float32, error)
	if e.embedder != nil {
		queryVector = sync.OnceValues(func() ([]float32, error) {
			timed, cancel := context.WithTimeout(ctx, e.timeout)
			defer cancel()
			return e.embedder.Embed(timed, q.Query)
		})
	}
	type response struct {
		route string
		hits  []hit
		err   error
	}
	responses := make(chan response, len(routes))
	for _, route := range routes {
		go func() {
			c, cancel := context.WithTimeout(ctx, e.timeout)
			defer cancel()
			hits, err := e.recall(c, route, pool[route], q.Query, queryVector)
			responses <- response{route, hits, err}
		}()
	}
	byRoute := make(map[string][]hit)
	var successes, failures int
	for range routes {
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case res := <-responses:
			state := "empty"
			switch {
			case len(pool[res.route]) == 0:
				state = "skipped"
			case res.err != nil:
				state = "error"
				if errors.Is(res.err, context.DeadlineExceeded) {
					state = "timeout"
				}
				failures++
			default:
				successes++
				if len(res.hits) > 0 {
					state = "hit"
				}
				byRoute[res.route] = res.hits
			}
			result.Routes[res.route] = state
		}
	}
	for _, route := range routes {
		if state := result.Routes[route]; state == "error" || state == "timeout" {
			result.Gaps = append(result.Gaps, route+" "+state)
		}
	}
	switch {
	case successes == 0:
		result.Status = "unavailable"
		if failures > 0 {
			result.Status = "error"
		}
		result.Verification = "needs_verification"
		result.Gaps = append(result.Gaps, "no available source in scope")
	case failures > 0:
		result.Status = "partial"
	}
	candidates := fuse(byRoute)
	if len(candidates) > 0 {
		e.rerank(ctx, q, candidates, &result)
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(result.Evidence) > 0 && result.Status == "empty" {
		result.Status = "ok"
	}
	return result, nil
}

func (e *Engine) rerank(ctx context.Context, q Query, hits []hit, res *Result) {
	docs := make([]string, len(hits))
	for i, h := range hits {
		docs[i] = h.source.Title + "\n" + h.source.Content
	}
	scores := make([]float64, len(hits))
	if e.ranker == nil {
		res.Rerank = "offline"
		query := terms(q.Query)
		for i, d := range docs {
			scores[i] = coverage(query, terms(d))
		}
	} else {
		c, cancel := context.WithTimeout(ctx, e.timeout)
		defer cancel()
		ranked, err := e.ranker.Rerank(c, q.Query, docs)
		valid := err == nil && len(ranked) == len(docs)
		seen := make([]bool, len(docs))
		for _, r := range ranked {
			if r.Index < 0 || r.Index >= len(docs) || seen[r.Index] || math.IsNaN(r.RelevanceScore) || math.IsInf(r.RelevanceScore, 0) {
				valid = false
				break
			}
			scores[r.Index] = r.RelevanceScore
			seen[r.Index] = true
		}
		if !valid {
			res.Status = "partial"
			res.Rerank = "fallback"
			res.Gaps = append(res.Gaps, "rerank unavailable")
			slices.SortFunc(hits, func(a, b hit) int { return cmp.Compare(a.fallbackOrder, b.fallbackOrder) })
			for _, h := range hits {
				res.Leads = append(res.Leads, e.reference(q, h, false))
			}
			return
		}
		res.Rerank = "ok"
	}
	for i := range hits {
		hits[i].score = scores[i]
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return cmp.Compare(b.score, a.score) })
	for _, h := range hits {
		if h.score < e.lead {
			continue
		}
		if h.score >= e.accept && h.source.Kind != "wiki" && q.Purpose == "answer" {
			res.Evidence = append(res.Evidence, e.reference(q, h, true))
		} else {
			res.Leads = append(res.Leads, e.reference(q, h, false))
		}
	}
}

func (e *Engine) reference(q Query, h hit, full bool) Evidence {
	i := h.source
	fingerprint := digest(q.ProductID, h.binding.KBID, h.binding.Scope, h.binding.Purpose, i)
	id := digest(q.ProductID, q.ObjectRef, q.VersionRole, q.Version, q.Purpose, e.group, fingerprint)
	out := Evidence{
		ID: "E" + id[:24], SourceType: i.Kind, Title: i.Title, SourceRef: h.binding.KBID + "/" + i.ID,
		SourceRevision: i.Revision, ReviewStatus: "approved", MatchedBy: h.paths, ApplicableTo: cmp.Or(q.Version, "all"),
	}
	if full {
		out.Excerpt = i.Content
	}
	switch i.Kind {
	case "document":
		out.DocumentID = cmp.Or(i.DocumentID, i.ID)
	case "faq":
		out.PublicationRef = fingerprint
		out.ContentHash = fingerprint
		out.ItemID = i.ID
		out.IndexRevision = fingerprint
	}
	if h.wiki != nil {
		out.PageRef = h.wiki.ID
		out.PassageRef = h.wiki.PassageRef
		out.PublicationRef = digest(q.ProductID, h.binding.KBID, h.binding.Scope, h.wiki)
	}
	return out
}
