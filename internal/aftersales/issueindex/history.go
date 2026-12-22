package issueindex

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"

	a "github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
)

// A bounded subject search uses the local operator's KWS identity. Only
// candidates confirmed by the immutable product scope+project index leave
// this package. A partial remote page is never an exhaustive miss.
func (idx *Index) searchHistory(ctx context.Context, path, home string, q a.IssueQuery) ([]a.Issue, error) {
	text := strings.TrimSpace(q.Query)
	if q.ProductID != "nsag" || q.Project != Project || q.ID != "" || len([]rune(text)) < 2 || len([]rune(text)) > 96 || strings.IndexFunc(text, unicode.IsControl) >= 0 || privacy.Text(text) != text {
		return nil, fmt.Errorf("invalid historical lookup")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	cmd := kwsCommand(ctx, home, path, "redmine", "issue", "search", "--instance", "dev", "--subject", text, "--status-id", "*", "--limit", "50", "--json")
	var out, stderr boundedOutput
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("history_search_%s", kwsFailure(stderr.buf.Bytes()))
	}
	var reply struct {
		OK   bool `json:"ok"`
		Data struct {
			Issues []struct {
				ID      int              `json:"id"`
				Subject string           `json:"subject"`
				Private bool             `json:"is_private"`
				Project struct{ ID int } `json:"project"`
			} `json:"issues"`
		} `json:"data"`
	}
	if json.Unmarshal(out.buf.Bytes(), &reply) != nil || !reply.OK {
		return nil, fmt.Errorf("history_search_unavailable")
	}
	var items []a.Issue
	seen := map[int]bool{}
	for _, row := range reply.Data.Issues {
		if row.Private || seen[row.ID] || row.ID <= 0 || row.Project.ID <= 0 {
			continue
		}
		project, ok := idx.scopedProject(row.ID)
		if !ok || project != row.Project.ID {
			continue
		}
		title := []rune(strings.TrimSpace(privacy.RepositoryText(row.Subject)))
		title = title[:min(len(title), 120)]
		if len(title) == 0 {
			continue
		}
		seen[row.ID] = true
		items = append(items, a.Issue{ID: strconv.Itoa(row.ID), Summary: string(title), StatusState: "history_candidate"})
		if len(items) == 8 {
			break
		}
	}
	return items, nil
}

func (idx *Index) scopedProject(id int) (int, bool) {
	project := 0
	for _, r := range idx.rows[id] {
		if r.Role != "" && r.Project > 0 {
			if project != 0 && project != r.Project {
				return 0, false
			}
			project = r.Project
		}
	}
	return project, project != 0
}
