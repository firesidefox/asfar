package retrieval

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Numeric releases are compared component by component. A custom label
// must be explicit: it cannot be inferred from a standard version range.
var customRelease = regexp.MustCompile(`^[\pL0-9]+([._+-][\pL0-9]+)*$`)
var hasLetter = regexp.MustCompile(`\pL`)

func validRelease(v string, allowSeries bool) bool {
	if len(v) > 128 {
		return false
	}
	parts, series := release(v)
	if parts != nil {
		return !series || allowSeries
	}
	return !strings.HasSuffix(strings.ToLower(v), ".x") && hasLetter.MatchString(v) && customRelease.MatchString(v)
}

// Validate rejects ambiguous operator input. A missing declaration in an
// imported draft is allowed to exist but cannot pass publication review.
func (s Scope) Validate() error {
	if !s.defined() {
		return errors.New("请明确选择通用、系列、版本或完整区间")
	}
	if s.All && (len(s.Series)+len(s.Include) > 0 || s.From != "" || s.Until != "") {
		return errors.New("通用范围不能同时指定其他包含条件")
	}
	for _, line := range s.Series {
		if _, series := release(line); !series || len(line) > 128 {
			return errors.New("版本系列应为 7.x 或 7.0.x 等格式")
		}
	}
	if s.From != "" || s.Until != "" {
		lo, wildLo := release(s.From)
		hi, wildHi := release(s.Until)
		if lo == nil || hi == nil || wildLo || wildHi || len(s.From) > 128 || len(s.Until) > 128 || slices.Compare(lo, hi) >= 0 {
			return errors.New("版本区间需提供递增的数字版本上下界")
		}
	}
	for _, v := range s.Include {
		if !validRelease(v, false) {
			return errors.New("包含项需填写具体版本或定制构建标识")
		}
	}
	for _, v := range s.Exclude {
		if !validRelease(v, true) {
			return errors.New("排除项需填写具体版本或版本系列")
		}
	}
	return nil
}

func (s Scope) excludesSeries(target []uint64) bool {
	for _, v := range s.Exclude {
		if parts, series := release(v); series && prefix(parts, target) {
			return true
		}
	}
	return false
}

// Overlaps checks possible exceptions; it must never grant positive coverage.
// Unknown site versions leave every declared release in consideration.
func (s Scope) Overlaps(v string) bool {
	if !s.defined() {
		return false
	}
	if v == "" {
		return true
	}
	target, series := release(v)
	if !series {
		return s.Covers(v)
	}
	if s.excludesSeries(target) {
		return false
	}
	if s.All {
		return true
	}
	for _, id := range s.Include {
		if parts, _ := release(id); prefix(target, parts) && s.Covers(id) {
			return true
		}
	}
	for _, line := range s.Series {
		if parts, wild := release(line); wild && (prefix(parts, target) || prefix(target, parts)) && !s.excludesSeries(parts) {
			return true
		}
	}
	// A range intersects a series when its first candidate is below the
	// exclusive upper bound and still inside the requested series.
	lo, _ := release(s.From)
	hi, _ := release(s.Until)
	if lo == nil || hi == nil {
		return false
	}
	first := append(slices.Clone(target), 0)
	if slices.Compare(first, lo) < 0 {
		first = lo
	}
	return prefix(target, first) && slices.Compare(first, hi) < 0
}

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
