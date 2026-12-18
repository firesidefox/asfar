package aftersales

import (
	"context"
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
)

// A tenant's adapter must limit its read to this project and version and
// return only sanitized records. IDs are project-local, never URLs.
type IssueQuery struct {
	ProductID, Project, Version string
	Query, ID                   string
	Explicit                    bool // The user named this ticket, independent of model/tool output.
}

type Issue struct {
	ID       string `json:"issue_id"`
	Summary  string `json:"summary"`
	Details  string `json:"details,omitempty"`
	Verified bool   `json:"verified"`
}

var issueID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,95}$`)
var ticketMention = regexp.MustCompile(`(?i)(?:工单(?:号)?[：:]?\s*|redmine\s*|/issues/|[#＃]\s*)([1-9][0-9]{0,8})(?:[^0-9a-z_.-]|$)`)

func explicitTicket(question, id string) bool {
	for _, match := range ticketMention.FindAllStringSubmatch(question, -1) {
		if match[1] == id {
			return true
		}
	}
	return false
}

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
		q.Explicit = explicitTicket(tools.question, q.ID)
	} else {
		q.Query = sanitize(strings.TrimSpace(req.GetString("query", "")))
		if q.Query == "" || len(q.Query) > 4096 {
			return mcp.NewToolResultError("请指定检索内容"), nil
		}
	}
	rows := []Issue{}
	start, limit := req.GetInt("start", 1), 20
	if start < 1 {
		return mcp.NewToolResultError("起始位置从 1 开始"), nil
	}
	if product.ID == "nsag" && strings.Contains(q.Query, "-patch") {
		limit = 50
	}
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
				if q.Explicit && q.Project == "nsag-redmine" && q.ProductID == "nsag" && tools.service.cfg.ComposeGuidance {
					// A status notice is rendered verbatim. It cannot answer a
					// product question or substantiate the resolution of a case.
					id := uuid.NewString()
					tools.mu.Lock()
					if tools.issueNotices == nil {
						tools.issueNotices = make(map[string]string)
					}
					tools.issueNotices[id] = "工单 #" + q.ID + " · " + item.Summary + "\n" + item.Details
					tools.mu.Unlock()
					return toolJSON(struct {
						Issue
						ID string `json:"evidence_id"`
					}{item, id})
				}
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
			if start > 1 {
				start--
				continue
			}
			rows = append(rows, item)
			if len(rows) == limit {
				return toolJSON(rows)
			}
		}
	}
	if project != "" || q.Project == "" {
		return mcp.NewToolResultError("没有适用的工单项目或工单"), nil
	}
	return toolJSON(rows)
}
