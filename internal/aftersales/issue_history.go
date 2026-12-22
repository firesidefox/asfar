package aftersales

import (
	"context"
	"fmt"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/mark3labs/mcp-go/mcp"
)

func (tools *turnTools) historyTool(ctx context.Context, req mcp.CallToolRequest, p catalog.Product, q catalog.Selection) (*mcp.CallToolResult, error) {
	read := tools.service.cfg.ReadIssues
	if !tools.service.cfg.HistoricalIssues || read == nil || p.ID != "nsag" || issueLookupWithdrawn(tools.message) {
		return mcp.NewToolResultError("历史工单检索不可用或已取消"), nil
	}
	o, err := tools.site.Resolve(q)
	if err != nil || o.Source == "" {
		return mcp.NewToolResultError("请先确定实际产品"), nil
	}
	bound := false
	for _, r := range p.Resources {
		if r.Kind == "issue" && r.Ref == "nsag-redmine" && r.Scope.Covers(o.Version) {
			bound = true
			break
		}
	}
	if !bound {
		return mcp.NewToolResultError("当前产品未配置工单来源"), nil
	}
	grant := wikiGrant{Product: o.ProductID, Role: o.Role, Object: o.ObjectRef, Version: o.Version}
	query := IssueQuery{ProductID: p.ID, Project: "nsag-redmine", Version: o.Version}
	if req.Params.Name == "search_historical_issues" {
		text := strings.TrimSpace(req.GetString("query", ""))
		if text == "" || len([]rune(text)) > 96 || privacy.Text(text) != text || !strings.Contains(tools.question+"\n"+strings.Join(tools.answers, "\n"), text) {
			return mcp.NewToolResultError("请使用本轮实际报错、现象或关键词"), nil
		}
		tools.mu.Lock()
		if tools.historyGrants == nil {
			tools.historyGrants = map[string]wikiGrant{}
		}
		tools.historySearchCalls++
		calls, failed := tools.historySearchCalls, tools.historySearchState
		tools.mu.Unlock()
		if failed != "" {
			return toolJSON(map[string]any{"status": failed, "note": "本轮工单查证源已报告访问故障，恢复后再查询"})
		}
		if calls > 2 {
			return mcp.NewToolResultError("本轮历史查询已达两次，请继续其他证据路径"), nil
		}
		query.Query, query.HistorySearch = text, true
		rows, err := read(ctx, query)
		if err != nil {
			status := "unavailable"
			if strings.Contains(err.Error(), "history_search_login_required") {
				status = "login_required"
			}
			tools.mu.Lock()
			tools.historySearchState = status
			tools.mu.Unlock()
			tools.activity("history_search", status)
			return toolJSON(map[string]any{"status": status, "note": "未取得历史工单记录"})
		}
		tools.mu.Lock()
		for _, r := range rows {
			tools.historyGrants[r.ID] = grant
		}
		tools.mu.Unlock()
		tools.activity("history_search", "bounded")
		return toolJSON(map[string]any{"status": "bounded", "issues": rows, "note": "仅为本次范围内匹配候选，正文需进一步读取"})
	}
	id := strings.TrimSpace(req.GetString("issue_id", ""))
	tools.mu.Lock()
	g, allowed := tools.historyGrants[id]
	tools.mu.Unlock()
	if !allowed || g != grant {
		return mcp.NewToolResultError("请先查本轮同一产品的历史候选"), nil
	}
	query.ID, query.Historical, query.ReadBody = id, true, true
	rows, err := read(ctx, query)
	if err != nil || len(rows) != 1 || rows[0].ID != id {
		tools.activity("history_read", "unavailable")
		return toolJSON(map[string]any{"status": "unavailable"})
	}
	row := rows[0]
	tools.activity("history_read", row.BodyState)
	if row.BodyState != "read" {
		return toolJSON(map[string]any{"status": row.BodyState, "issue": row})
	}
	ev := retrieval.Evidence{ID: "history/" + id, SourceType: "issue_history", Title: "历史工单 #" + id, Excerpt: privacy.Text(row.Details), SourceRef: "nsag-redmine/" + id, SourceRevision: "historical-record", ApplicableTo: o.Version, ReviewStatus: "history_verified", Readable: true}
	tools.mu.Lock()
	tools.retainOriginal(retrieval.Query{ProductID: p.ID, Version: o.Version, VersionRole: o.Role, ObjectRef: o.ObjectRef}, &ev)
	tools.mu.Unlock()
	return toolJSON(map[string]any{"status": "read", "evidence": ev, "note": fmt.Sprintf("历史工单 # %s 的已读取记录；不得用于证明当前现场原因或修复结果", id)})
}
