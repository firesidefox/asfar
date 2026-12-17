package retrieval

import (
	"slices"
	"strconv"
	"strings"
)

// Without a positive applicability declaration even a reviewer checkbox is
// not enough to send a passage to the indexing model.
func (s Scope) defined() bool {
	return s.All || len(s.Include) > 0 || len(s.Series) > 0 || (s.From != "" && s.Until != "")
}

// Covers is deliberately conservative for an unknown version or a series:
// a single applicable exclusion makes the whole series unsafe for direct use.
func (s Scope) Covers(v string) bool {
	if v == "" {
		return s.All && len(s.Exclude) == 0
	}
	target, series := release(v)
	for _, ex := range s.Exclude {
		parts, wild := release(ex)
		if ex == v || (wild && prefix(parts, target)) || (series && prefix(target, parts)) {
			return false
		}
	}
	if slices.Contains(s.Include, v) {
		return true
	}
	// Numeric ranges and general releases do not imply support for custom builds.
	if target == nil {
		return false
	}
	if s.All {
		return true
	}
	for _, line := range s.Series {
		if parts, wild := release(line); wild && prefix(parts, target) {
			return true
		}
	}
	lo, wildLo := release(s.From)
	hi, wildHi := release(s.Until)
	return !series && lo != nil && hi != nil && !wildLo && !wildHi &&
		slices.Compare(lo, target) <= 0 && slices.Compare(target, hi) < 0
}

func prefix(a, b []uint64) bool {
	return len(a) > 0 && len(a) <= len(b) && slices.Equal(a, b[:len(a)])
}

func release(s string) ([]uint64, bool) {
	name, series := strings.CutSuffix(s, ".x")
	var parts []uint64
	for part := range strings.SplitSeq(name, ".") {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil || strconv.FormatUint(n, 10) != part {
			return nil, false
		}
		parts = append(parts, n)
	}
	return parts, series
}
