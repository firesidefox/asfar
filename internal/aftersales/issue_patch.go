package aftersales

import (
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
)

var (
	issuePatch         = regexp.MustCompile(`(?i)\bv?([0-9]{1,3}(?:\.[0-9]{1,3}){3}-patch[0-9]{3})\b`)
	issuePackageSuffix = regexp.MustCompile(`^(?:[/+-]|\.\w)`)
)

// Constrain only the NSAG patch directory. The product and resource
// checks use the original observation, never a patch as a standard release.
func (q *IssueQuery) scopePatch(message string) bool {
	text := catalog.WithoutConfigExamples(message)
	ticket := q.ID != "" || q.IndexTicketID() != ""
	requested := strings.TrimPrefix(strings.ToLower(q.Query), "v")
	var patch string
	for _, m := range issuePatch.FindAllStringSubmatchIndex(text, -1) {
		// A package path or a longer build name is not a directory request.
		if m[0] > 0 && strings.ContainsRune("./+-", rune(text[m[0]-1])) ||
			issuePackageSuffix.MatchString(text[m[1]:]) {
			continue
		}
		// A comparison can read each directory separately. A ticket
		// number alone does not select one of several patches.
		candidate := strings.ToLower(text[m[2]:m[3]])
		if ticket && patch != "" && candidate != patch {
			return false
		}
		patch = candidate
		if !ticket && patch == requested {
			break
		}
	}
	if patch == "" {
		return true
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
