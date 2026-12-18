package aftersales

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/clientkb"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/mark3labs/mcp-go/mcp"
)

type ClientKnowledge interface {
	Search(context.Context, string, string, int) ([]clientkb.Hit, error)
	Read(context.Context, string, string, int) (clientkb.Page, error)
}

// Clients are associated materials of the selected NSAG publication. A
// gateway version never establishes a client's build or compatibility.
func (tools *turnTools) clientTool(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	cfg := tools.service.cfg
	o, err := tools.site.Resolve(selection(req, ""))
	if !cfg.ComposeGuidance || err != nil || o.ProductID != "nsag" || cfg.Knowledge == nil || cfg.ClientKnowledge == nil {
		return mcp.NewToolResultError("请确认关联客户端的网关范围"), nil
	}
	q := tools.knowledgeQuery(o, "answer", "")
	if _, err := cfg.Knowledge.GitReferences(q); err != nil {
		return mcp.NewToolResultError("当前范围没有关联客户端库"), nil
	}
	client := req.GetString("client", "")
	if req.Params.Name == "search_client_knowledge" {
		query := privacy.Text(strings.TrimSpace(req.GetString("query", "")))
		if query == "" || len(query) > 512 {
			return mcp.NewToolResultError("请使用简短的客户端关键词"), nil
		}
		begin := time.Now()
		hits, err := cfg.ClientKnowledge.Search(ctx, client, query, 8)
		if err != nil {
			tools.activity("client_search", "unavailable")
			return mcp.NewToolResultError("无法检索当前客户端"), nil
		}
		outcome := "leads_only"
		if len(hits) == 0 {
			outcome = "empty"
		}
		tools.documentsRead("client_search", outcome, begin, nil, len(hits), 0)
		tools.mu.Lock()
		defer tools.mu.Unlock()
		for _, h := range hits {
			tools.allowDocument(q, "client:"+h.Product+":"+h.ID)
		}
		return toolJSON(hits)
	}
	id := req.GetString("id", "")
	start := req.GetInt("start", 1)
	key := "client:" + client + ":" + id
	tools.mu.Lock()
	allowed := tools.documents[documentGrant(q, key)]
	tools.mu.Unlock()
	if !allowed || start < 1 {
		return mcp.NewToolResultError("请使用本次客户端检索给出的产品和文档"), nil
	}
	begin := time.Now()
	page, err := cfg.ClientKnowledge.Read(ctx, client, id, start)
	if err != nil || page.Product != client || page.ID != id {
		tools.activity("client_read", "unavailable")
		return mcp.NewToolResultError("未找到所选客户端资料或页码"), nil
	}
	result := map[string]any{"page": page, "reference_only": true}
	if page.Answerable && (page.Kind == "catalog" || page.Kind == "support") && page.Text != "" {
		// Isolate each client from other clients and version-specific gateway
		// excerpts. Only this page can support an operational explanation.
		e := retrieval.Evidence{
			ID:         fmt.Sprintf("%s:%d:%s:%s:%s", key, start, q.ObjectRef, q.VersionRole, q.Version),
			SourceType: "client", Title: client + " · " + page.Title, Excerpt: page.Text,
			ReviewStatus: "client_guidance", ApplicableTo: "client:" + client, Readable: true,
		}
		tools.documentsRead("client_read", "ok", begin, []retrieval.Evidence{e}, 0, 0)
		tools.mu.Lock()
		tools.retainEvidence(q, &e)
		tools.mu.Unlock()
		result["evidence_id"] = e.ID
		result["reference_only"] = false
	} else {
		tools.documentsRead("client_read", "reference_only", begin, nil, 1, 0)
	}
	return toolJSON(result)
}
