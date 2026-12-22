package aftersales

import (
	"context"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/mark3labs/mcp-go/mcp"
)

// Even a replay can have a broader raw index than the product bindings.
func (tools *turnTools) knowledgeQuery(o catalog.Observation, purpose, query string) retrieval.Query {
	if purpose == "" {
		purpose = "answer"
	}
	q := retrieval.Query{ProductID: o.ProductID, Version: o.Version, VersionRole: o.Role, ObjectRef: o.ObjectRef, Purpose: purpose, Query: query, OriginalQuestion: tools.question}
	if len(tools.service.cfg.Products) > 0 {
		q.AllowedKBs = []string{}
		p, _ := catalog.Find(tools.service.cfg.Products, o.ProductID)
		for _, r := range p.Resources {
			if (r.Kind == "document" || r.Kind == "faq") && r.Purpose == purpose && r.Scope.Covers(o.Version) {
				q.AllowedKBs = append(q.AllowedKBs, r.Ref)
			}
		}
		// For an unspecified installed version, the only supported catalog
		// series can provide conditional product-family guidance. It is a
		// retrieval scope, never an observation or a release/source identity.
		if o.Version == "" && o.VersionStatus != "conflict" && purpose == "answer" &&
			tools.service.cfg.ComposeGuidance && tools.service.cfg.Knowledge != nil {
			guide, _ := tools.service.cfg.Knowledge.GitWorkflow(q)
			if series := onlyPublishedSeries(p); guide != "" && series != "" {
				q.Version = series
				q.AllowedKBs = []string{}
				for _, r := range p.Resources {
					if (r.Kind == "document" || r.Kind == "faq") && r.Purpose == purpose && r.Scope.Covers(series) {
						q.AllowedKBs = append(q.AllowedKBs, r.Ref)
					}
				}
			}
		}
	}
	return q
}

func onlyPublishedSeries(p catalog.Product) string {
	series := ""
	for _, v := range p.Versions {
		if v.Status != "active" && v.Status != "retired" {
			continue
		}
		if !strings.HasSuffix(v.Series, ".x") || series != "" && v.Series != series {
			return ""
		}
		series = v.Series
	}
	return series
}

type wikiGrant struct{ Product, Role, Object, Version, Page, Doc string }

// GetInt can silently read page one or truncate a fractional position.
// Only an omitted start means the beginning of a document.
func readStart(req mcp.CallToolRequest) (int, bool) {
	arg, present := req.GetArguments()["start"]
	if !present {
		return 1, true
	}
	n, ok := arg.(float64)
	return int(n), ok && n >= 1 && float64(int(n)) == n
}

func (tools *turnTools) browse(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	engine := tools.service.cfg.Knowledge
	o, err := tools.site.Resolve(selection(req, ""))
	if err != nil || engine == nil {
		return mcp.NewToolResultError("请确认产品、设备和版本"), nil
	}
	q := tools.knowledgeQuery(o, "answer", "")
	kind, id := "wiki", ""
	grant := wikiGrant{Product: o.ProductID, Role: o.Role, Object: o.ObjectRef, Version: o.Version}
	switch req.Params.Name {
	case "read_document":
		kind, id = "document", req.GetString("document_id", "")
		if id == "" {
			return mcp.NewToolResultError("缺少文档引用"), nil
		}
		if engine.Group() != "B" {
			tools.mu.Lock()
			ok := tools.documents[documentGrant(q, id)]
			tools.mu.Unlock()
			if ok {
				start, valid := readStart(req)
				if !valid {
					return mcp.NewToolResultError("请传入正整数段号"), nil
				}
				return tools.readGitDocument(ctx, q, id, start)
			}
		}
		grant.Page, grant.Doc = req.GetString("source_ref", ""), id
		if tools.service.cfg.Handbook != nil && engine.Group() != "B" && grant.Page == "" && strings.HasPrefix(id, "manual:") {
			sections, ok := tools.readManual(q, id, req.GetString("direction", "next"))
			if !ok {
				return mcp.NewToolResultError("本轮手册引用无效或已到章节边界"), nil
			}
			return toolJSON(sections)
		}
		if engine.Group() == "B" || grant.Page != "" {
			tools.mu.Lock()
			allowed := tools.wiki[grant]
			tools.mu.Unlock()
			if !allowed {
				return mcp.NewToolResultError("缺少同一对象和版本的有效 Wiki 来源"), nil
			}
		}
	case "wiki_read_page":
		id = req.GetString("page_ref", "")
		if id == "" {
			return mcp.NewToolResultError("缺少页面引用"), nil
		}
	case "wiki_search":
		q.Query = privacy.Text(strings.TrimSpace(req.GetString("query", "")))
		if q.Query == "" {
			return mcp.NewToolResultError("缺少检索词"), nil
		}
	}
	entries, err := engine.Browse(ctx, q, kind, id)
	if err != nil || id != "" && len(entries) != 1 {
		return mcp.NewToolResultError("没有符合范围的已发布资料"), nil
	}
	if kind == "wiki" {
		status := "empty"
		if len(entries) > 0 {
			status = "matched"
		}
		tools.mcpActivity(req.Params.Name, status)
	}
	for i := range entries {
		e := &entries[i]
		e.Title, e.Content = privacy.Text(e.Title), privacy.Text(e.Content)
		if kind == "wiki" && id != "" {
			tools.mu.Lock()
			if tools.wiki == nil {
				tools.wiki = map[wikiGrant]bool{}
			}
			for _, doc := range e.Documents {
				tools.allowDocument(q, doc.DocumentID)
			}
			for _, doc := range e.Sources {
				grant.Page, grant.Doc = id, doc.ID
				tools.wiki[grant] = true
			}
			tools.mu.Unlock()
		}
	}
	return toolJSON(entries)
}
