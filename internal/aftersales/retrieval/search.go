package retrieval

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
)

// For mapped Wiki passages, source is the approved original. An unmapped
// page is only a navigation lead and may never become answer evidence.
type row struct {
	binding *Binding
	item    *Item
	source  *Item
	passage string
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

func validWikiSources(item *Item, byID map[string]*Item) bool {
	if len(item.Sources) == 0 {
		return false
	}
	for _, ref := range item.Sources {
		doc := byID[ref.ID]
		if doc == nil || doc.Kind != "document" || ref.Revision != doc.Revision {
			return false
		}
	}
	return true
}

// Score all paragraphs, including unmapped ones. Choosing the closest
// *mapped* paragraph would incorrectly attribute a hit when its source
// mapping was never reviewed or has been removed.
func matchedPassage(page *Item, query string) (string, string) {
	if len(page.Passages) == 0 {
		if strings.Contains(strings.TrimSpace(page.Content), "\n") {
			return "", ""
		}
		return page.SourceID, page.PassageRef
	}
	var winner string
	var best float64
	tokens := terms(query)
	for line := range strings.SplitSeq(page.Content, "\n") {
		line = strings.TrimSpace(line)
		score := coverage(tokens, terms(line))
		switch {
		case score > best:
			best, winner = score, line
		case score == best:
			winner = ""
		}
	}
	if winner == "" {
		return "", ""
	}
	refs := map[string]bool{}
	var chosen WikiPassage
	for _, p := range page.Passages {
		if p.Ref == "" || refs[p.Ref] {
			return "", ""
		}
		refs[p.Ref] = true
		if strings.TrimSpace(p.Text) == winner {
			if chosen.Ref != "" {
				return "", ""
			}
			chosen = p
		}
	}
	return chosen.SourceID, chosen.Ref
}

// Search and direct reads both resolve Wiki sources in this binding alone.
func (b *Binding) allowedItems(q Query) map[string]*Item {
	if b.Purpose != q.Purpose || (q.AllowedKBs != nil && !slices.Contains(q.AllowedKBs, b.KBID)) || !b.Scope.Covers(q.Version) {
		return nil
	}
	allowed := map[string]*Item{}
	for j := range b.Items {
		item := &b.Items[j]
		if published(item) && item.Scope.Covers(q.Version) {
			allowed[item.ID] = item
		}
	}
	return allowed
}

// Filter before scoring, not after the Top K cut.
func (e *Engine) candidates(p *Product, q Query) map[string][]row {
	pool := make(map[string][]row)
	for i := range p.Bindings {
		b := &p.Bindings[i]
		allowed := b.allowedItems(q)
		if len(allowed) == 0 {
			continue
		}
		for j := range b.Items {
			item := allowed[b.Items[j].ID]
			if item == nil {
				continue
			}
			r := row{binding: b, item: item, source: item}
			switch item.Kind {
			case "document":
				if e.group != "B" {
					if !e.nativeSemantic || b.EmbeddingModelID != "" {
						pool["vector"] = append(pool["vector"], r)
					}
					pool["keyword"] = append(pool["keyword"], r)
				}
			case "faq":
				if e.group == "D" && q.Purpose == "answer" && faqAllowed(item, q) {
					pool["faq"] = append(pool["faq"], r)
				}
			case "wiki":
				if e.group == "A" || !validWikiSources(item, allowed) {
					continue
				}
				id, passage := matchedPassage(item, q.Query)
				if passage != "" && slices.ContainsFunc(item.Sources, func(s Source) bool { return s.ID == id }) {
					r.source = allowed[id]
					r.passage = passage
				}
				pool["wiki"] = append(pool["wiki"], r)
			}
		}
	}
	return pool
}

type hit struct {
	row
	rank          int // one-based rank within a vector space
	fallbackOrder int
	score         float64
	semanticScore float64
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
	result.NoEligibleSources = len(pool) == 0
	byRoute := e.collect(ctx, q, pool, &result)
	if err := ctx.Err(); err != nil {
		return Result{}, err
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
		git := technicalQuery(q.Query)
		for i, d := range docs {
			h := hits[i]
			if git.all != nil && q.Purpose == "answer" && h.source.GitPath != "" && h.source.Kind == "document" && h.wiki == nil {
				// Recall can also match aliases. Only use returned text here.
				scores[i] = git.score(gitTerms(d).terms)
			} else {
				scores[i] = coverage(query, terms(d))
			}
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
		if h.score < e.lead && e.nativeSemantic && h.semanticScore >= 0.55 {
			res.Leads = append(res.Leads, e.reference(q, h, false))
			continue
		}
		if h.score < e.lead {
			continue
		}
		faqBlocked := h.source.Kind == "faq" && (res.Status == "partial" || res.Verification != "clear")
		if h.score >= e.accept && h.source.Kind != "wiki" && q.Purpose == "answer" && !faqBlocked {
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
		ID: "E" + id[:24], SourceType: i.Kind, Title: i.Title, SourceRef: h.binding.ref(i.ID),
		SourceRevision: i.Revision, ReviewStatus: "approved", MatchedBy: h.paths, ApplicableTo: cmp.Or(q.Version, "all"),
	}
	if full {
		out.Excerpt = i.Content
	}
	switch i.Kind {
	case "document":
		out.DocumentID = cmp.Or(i.DocumentID, i.ID)
		out.Readable = i.GitPath != "" && e.group != "B" && q.Purpose == "answer"
		if out.Readable {
			out.Title = h.binding.citationTitle(i, q.Version)
			out.MatchStart = i.GitPart
		}
	case "faq":
		out.PublicationRef = fingerprint
		out.ContentHash = fingerprint
		out.ItemID = i.ID
		out.IndexRevision = fingerprint
	}
	if h.wiki != nil {
		out.PageRef = h.wiki.ID
		out.PassageRef = h.passage
		out.PublicationRef = digest(q.ProductID, h.binding.KBID, h.binding.Scope, h.wiki)
	}
	return out
}
