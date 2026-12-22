package aftersales

import (
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
)

var (
	issuePatch         = regexp.MustCompile(`(?i)\bv?([0-9]{1,3}(?:\.[0-9]{1,3}){3})(?:-|[ \t]+)patch([0-9]{3})\b`)
	issuePatchFragment = regexp.MustCompile(`(?i)(?:^|[^a-z])patch[ \t]*[0-9]|[0-9][ \t-]+patch\b`)
	issuePackageSuffix = regexp.MustCompile(`^(?:[/\\+-]|\.\w)`)
)

// Constrain only the NSAG patch directory. The product and resource
// checks use the original observation, never a patch as a standard release.
func (q *IssueQuery) scopePatch(message string) bool {
	text := catalog.WithoutConfigExamples(message)
	ticket := q.ID != "" || q.IndexTicketID() != ""
	// Manuals also spell a directory as "7.0.29.2 patch005". Normalize
	// both sides without changing the observed device version.
	requested := issuePatch.ReplaceAllString(q.Query, "${1}-patch$2")
	// A partial number or a second shorthand patch must not silently
	// widen a ticket lookup or select just the first directory.
	if issuePatchFragment.MatchString(issuePatch.ReplaceAllString(text, " ")) {
		return false
	}
	var patch string
	matches := issuePatch.FindAllStringSubmatchIndex(text, -1)
	for _, m := range matches {
		// A package path or a longer build name is not a directory request.
		if m[0] > 0 && strings.ContainsRune(`./\+-`, rune(text[m[0]-1])) ||
			issuePackageSuffix.MatchString(text[m[1]:]) {
			continue
		}
		// A comparison can read each directory separately. A ticket
		// number alone does not select one of several patches.
		candidate := text[m[2]:m[3]] + "-patch" + text[m[4]:m[5]]
		if ticket && patch != "" && candidate != patch {
			return false
		}
		patch = candidate
		if !ticket && patch == requested {
			break
		}
	}
	if patch == "" {
		// Package names alone neither identify a directory nor authorize
		// falling back to every patch under the base release.
		return len(matches) == 0
	}
	if !ticket && requested != patch {
		return false
	}
	base, _, _ := strings.Cut(patch, "-patch")
	if q.Version != "" && q.Version != base && q.Version != patch {
		return false
	}
	if !ticket {
		q.Query = patch
	}
	q.Version = patch
	return true
}
