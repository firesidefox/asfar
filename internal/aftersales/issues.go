package aftersales

import (
	"context"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/mark3labs/mcp-go/mcp"
)

// A tenant's adapter must limit its read to this project and version and
// return only sanitized records. IDs are project-local, never URLs.
type IssueQuery struct {
	ProductID, Project, Version string
	Query, ID                   string
}

type Issue struct {
	ID       string `json:"issue_id"`
	Summary  string `json:"summary"`
	Details  string `json:"details,omitempty"`
	Verified bool   `json:"verified"`
}

var issueID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,95}$`)

func (tools *turnTools) issues(ctx context.Context, req mcp.CallToolRequest, product catalog.Product) (*mcp.CallToolResult, error) {
	read := tools.service.cfg.ReadIssues
	o, err := tools.site.Resolve(selection(req, ""))
	if read == nil || err != nil {
		return mcp.NewToolResultError("工单不可用或设备不明确"), nil
	}
	q := IssueQuery{ProductID: product.ID, Version: o.Version}
	sanitize := privacy.Text
	if h := tools.service.cfg.Handbook; h != nil && h.ProductID == product.ID {
		sanitize = privacy.ManualText
	}
	var project string
	if req.Params.Name == "get_issue" {
		project, q.ID, _ = strings.Cut(req.GetString("issue_id", ""), "/")
		if project == "" || !issueID.MatchString(q.ID) {
			return mcp.NewToolResultError("工单标识无效"), nil
		}
	} else {
		q.Query = sanitize(strings.TrimSpace(req.GetString("query", "")))
		if q.Query == "" || len(q.Query) > 4096 {
			return mcp.NewToolResultError("请指定检索内容"), nil
		}
	}
	rows := []Issue{}
	for _, r := range product.Resources {
		if r.Kind != "issue" || !r.Scope.Covers(o.Version) || project != "" && project != r.Ref {
			continue
		}
		q.Project = r.Ref
		items, err := read(ctx, q)
		if err != nil {
			return mcp.NewToolResultError("未能完整查询工单"), nil
		}
		for _, item := range items {
			if !issueID.MatchString(item.ID) || q.ID != "" && item.ID != q.ID {
				continue
			}
			item.ID = r.Ref + "/" + item.ID
			item.Summary = sanitize(item.Summary)
			if q.ID != "" {
				item.Details = sanitize(item.Details)
				if h := tools.service.cfg.Handbook; h != nil && h.ProductID == product.ID && item.Verified && len(item.Details)+len(item.Summary) <= 4096 {
					tools.mu.Lock()
					if len(tools.history) < 5 {
						tools.history = append(tools.history, item)
					}
					tools.mu.Unlock()
				}
				return toolJSON(item)
			}
			item.Details = ""
			rows = append(rows, item)
			if len(rows) == 20 {
				return toolJSON(rows)
			}
		}
	}
	if project != "" || q.Project == "" {
		return mcp.NewToolResultError("没有适用的工单项目或工单"), nil
	}
	return toolJSON(rows)
}
