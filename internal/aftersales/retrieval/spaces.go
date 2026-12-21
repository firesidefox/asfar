package retrieval

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"
)

type querySpace struct {
	vectors map[*Item][]float32
	query   func() ([]float32, error)
}

type bucket struct {
	name    string
	rows    []row
	hits    []hit
	err     error
	elapsed int64
}

func quota(route string) int {
	if route == "wiki" || route == "faq" {
		return 5
	}
	return 20
}

func partitions(route string, rows []row) []*bucket {
	if len(rows) == 0 {
		return nil
	}
	if route != "vector" && route != "faq" {
		return []*bucket{{rows: rows}}
	}
	grouped := make(map[string][]row)
	for _, r := range rows {
		for _, space := range r.binding.spaces() {
			grouped[space] = append(grouped[space], r)
		}
	}
	var buckets []*bucket
	for _, name := range slices.Sorted(maps.Keys(grouped)) {
		buckets = append(buckets, &bucket{name: name, rows: grouped[name]})
	}
	return buckets
}

// collect executes one search per route and vector space. A query vector is
// shared only by documents and FAQ in the same space and the same request.
func (e *Engine) collect(ctx context.Context, q Query, pool map[string][]row, result *Result) map[string][]hit {
	timed, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	plan := map[string][]*bucket{}
	spaces := map[string]*querySpace{}
	var n int
	for _, route := range routes {
		plan[route] = partitions(route, pool[route])
		n += len(plan[route])
	}
	type response struct {
		bucket  *bucket
		hits    []hit
		err     error
		elapsed int64
	}
	done := make(chan response, n)
	for _, route := range routes {
		for _, group := range plan[route] {
			space := spaces[group.name]
			if idx, ok := e.spaces[group.name]; ok && space == nil {
				space = &querySpace{idx.vectors, sync.OnceValues(func() ([]float32, error) {
					return idx.embedder.Embed(timed, q.Query)
				})}
				spaces[group.name] = space
			}
			if e.nativeSemantic && (route == "vector" || route == "faq") && group.name != "default" && space == nil {
				group.err = errors.New("configured semantic index unavailable")
				done <- response{bucket: group, err: group.err}
				continue
			}
			group.err = context.DeadlineExceeded // default for a missing response
			group.elapsed = e.timeout.Milliseconds()
			go func() {
				start := time.Now()
				hits, err := e.recall(timed, route, group.rows, q.Query, space)
				if timed.Err() == nil {
					done <- response{group, hits, err, time.Since(start).Milliseconds()}
				}
			}()
		}
	}
wait:
	for range n {
		select {
		case <-timed.Done():
			// Keep replies that made it into the channel before timeout.
			for len(done) > 0 {
				res := <-done
				res.bucket.hits, res.bucket.err, res.bucket.elapsed = res.hits, res.err, res.elapsed
			}
			break wait
		case res := <-done:
			res.bucket.hits, res.bucket.err, res.bucket.elapsed = res.hits, res.err, res.elapsed
		}
	}
	return summarize(plan, q.RequiredKBs, result)
}

func summarize(plan map[string][]*bucket, required []string, result *Result) map[string][]hit {
	byRoute := map[string][]hit{}
	seen := map[string]bool{}
	var successes, failures int
	for _, route := range routes {
		buckets := plan[route]
		byRoute[route] = interleave(buckets, quota(route))
		selected := map[*Item]bool{}
		for _, h := range byRoute[route] {
			selected[h.item] = true
		}
		ok, failed := 0, 0
		state := "skipped"
		for _, b := range buckets {
			a := GroupAudit{Route: route, Space: b.name, ElapsedMS: b.elapsed, Ranks: map[string]int{}, Status: "empty"}
			for _, r := range b.rows {
				id := r.binding.KBID
				if !slices.Contains(a.KBIDs, id) {
					seen[id] = true
					a.KBIDs = append(a.KBIDs, id)
					a.Required = a.Required || slices.Contains(required, id)
				}
			}
			for i, h := range b.hits {
				a.Ranks[h.binding.ref(h.item.ID)] = i + 1
				if selected[h.item] {
					a.Selected++
				}
				a.Status = "hit"
			}
			if len(b.hits) > 0 || b.err == nil {
				ok++
			}
			if b.err != nil {
				failed++
				state = "error"
				if errors.Is(b.err, context.DeadlineExceeded) {
					state = "timeout"
				}
				a.Status = state
				if len(b.hits) > 0 {
					a.Status = "partial"
				}
				if a.Required {
					result.Verification = "needs_verification"
				}
			}
			result.Groups = append(result.Groups, a)
		}
		switch {
		case ok > 0 && failed > 0:
			state = "partial"
		case len(byRoute[route]) > 0:
			state = "hit"
		case ok > 0:
			state = "empty"
		}
		successes += ok
		failures += failed
		result.Routes[route] = state
		if failed > 0 {
			result.Gaps = append(result.Gaps, route+" "+state)
		}
	}
	for _, id := range required {
		if !seen[id] {
			result.Verification = "needs_verification"
			break
		}
	}
	if result.Verification == "needs_verification" {
		result.Gaps = append(result.Gaps, "required source not verified")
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
	return byRoute
}

// Take one distinct fragment per space per pass. A replica can improve the
// original rank used for RRF, but it never takes a second slot.
func interleave(buckets []*bucket, limit int) []hit {
	if len(buckets) == 0 {
		return nil
	}
	if len(buckets) == 1 {
		return buckets[0].hits
	}
	var hits []hit
	selected := map[*Item]int{}
	positions := make([]int, len(buckets))
	for {
		prev := len(hits)
		for i, b := range buckets {
			for positions[i] < len(b.hits) {
				h := b.hits[positions[i]]
				positions[i]++
				h.rank = positions[i]
				if j, ok := selected[h.item]; ok {
					hits[j].rank = min(h.rank, hits[j].rank)
					continue
				}
				if len(hits) < limit {
					selected[h.item] = len(hits)
					hits = append(hits, h)
					break
				}
			}
		}
		if prev == len(hits) {
			return hits
		}
	}
}
