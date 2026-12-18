package aftersales

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
)

var explicitPort = regexp.MustCompile(`\b([1-9][0-9]{0,4})[ \t]*端口|端口[ \t]*[：:]?[ \t]*([1-9][0-9]{0,4})\b`)
var standaloneNumber = regexp.MustCompile(`\b[0-9]+\b`)

func commandPort(message string) string {
	if !commandFailure.MatchString(message) || strings.Count(message, "端口") != 1 {
		return ""
	}
	text := concreteValue.ReplaceAllString(message, "…")
	m := explicitPort.FindStringSubmatch(text)
	// Skip ranges and lists instead of guessing which listener was meant.
	if m == nil || len(standaloneNumber.FindAllString(text, 2)) != 1 {
		return ""
	}
	port := m[1] + m[2]
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return ""
	}
	return port
}

func portRow(hits []retrieval.Evidence, port string) *retrieval.Evidence {
	for i := range hits {
		e := &hits[i]
		if !e.Readable || e.SourceType != "document" || e.ReviewStatus != "approved" {
			continue
		}
		for _, line := range strings.Split(e.Excerpt, "\n") {
			row, ok := strings.CutPrefix(strings.TrimSpace(line), "|")
			column, _, end := strings.Cut(row, "|")
			if ok && end && strings.TrimSpace(column) == "本机端口 "+port {
				return e
			}
		}
	}
	return nil
}

// A command and its listener may have different version histories. Preserve
// the scoped component search and surface the exact table row before Git
// excerpts are compacted. This grants no new scope and forces no citation.
func (tools *turnTools) includeCommandPort(ctx context.Context, q retrieval.Query, r *retrieval.Result) {
	if r.Status != "ok" || r.Verification != "clear" || tools.service.cfg.Handbook != nil || tools.probe != unspecified ||
		len(tools.site) != 1 || q.Purpose != "answer" || q.VersionRole != "current" || q.Version == "" || strings.HasSuffix(q.Version, ".x") {
		return
	}
	port := commandPort(tools.message)
	if port == "" {
		return
	}
	tools.portLookup.Do(func() {
		row := portRow(r.Evidence, port)
		if row == nil && q.Query != port {
			q.Query = port
			extra, err := tools.service.cfg.Knowledge.Search(ctx, q)
			if err != nil || extra.Status != "ok" || extra.Verification != "clear" {
				tools.activity("port_lookup", "unavailable")
				return
			}
			row = portRow(extra.Evidence, port)
		}
		if row == nil {
			tools.activity("port_lookup", "no_exact_row")
			return
		}
		// compactGitHits keeps the first readable passage per document.
		r.Evidence = append([]retrieval.Evidence{*row}, r.Evidence...)
		tools.activity("port_lookup", "matched")
	})
}
