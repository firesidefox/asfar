package aftersales

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// One short-lived loopback endpoint per SDK execution. The caller cannot set
// a tenant, channel, knowledge base, publication group or original question.
type turnTools struct {
	service  *Service
	turn     turn
	question string
	mu       sync.Mutex
	called   bool
	evidence map[string]citation
}
type citation struct {
	product string
	item    retrieval.Evidence
}

func (tools *turnTools) start(ctx context.Context, request *codex.Input) (func(), error) {
	if tools.service.cfg.Knowledge == nil {
		return func() {}, nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	key := uuid.NewString()
	request.MCP = &codex.Endpoint{URL: "http://" + listener.Addr().String() + "/mcp", Token: key}
	catalog := server.NewMCPServer("weknora-after-sales", "1", server.WithToolCapabilities(false), server.WithRecovery())
	// These three tools only query an immutable catalog. mcp-go defaults to
	// destructive/open-world hints, which require an interactive approval.
	readOnly := func(t *mcp.Tool) {
		mcp.WithReadOnlyHintAnnotation(true)(t)
		mcp.WithDestructiveHintAnnotation(false)(t)
		mcp.WithIdempotentHintAnnotation(true)(t)
		mcp.WithOpenWorldHintAnnotation(false)(t)
	}
	product := mcp.WithString("product_id", mcp.Required(), mcp.Description("已启用的产品 ID"))
	catalog.AddTool(mcp.NewTool("list_products", readOnly, mcp.WithDescription("列出已启用的售后产品及别名")), tools.call)
	catalog.AddTool(mcp.NewTool("get_product", readOnly, mcp.WithDescription("核对一个产品 ID"), product), tools.call)
	catalog.AddTool(mcp.NewTool("search_product_knowledge", readOnly, mcp.WithDescription("在一个产品的已审核通用资料中查证。跨产品时分别查询。仅 evidence 可引用，leads 仅用于导航。"), product, mcp.WithString("query", mcp.Required())), tools.call)
	handler := server.NewStreamableHTTPServer(catalog, server.WithStateLess(true))
	srv := &http.Server{
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context { return ctx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.Path != "/mcp" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+key)) != 1 {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if tools.service.current(r.Context(), tools.turn) != nil {
				w.WriteHeader(http.StatusGone)
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			handler.ServeHTTP(w, r)
		}),
	}
	go func() { _ = srv.Serve(listener) }()
	return func() { _ = srv.Close(); _ = listener.Close() }, nil
}

func toolJSON(x any) (*mcp.CallToolResult, error) {
	data, err := json.Marshal(x)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(string(data)), nil
}

func (tools *turnTools) call(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	tools.mu.Lock()
	tools.called = true
	tools.mu.Unlock()
	s := tools.service
	engine := s.cfg.Knowledge
	product := req.GetString("product_id", "")
	switch req.Params.Name {
	case "list_products":
		return toolJSON(engine.Products())
	case "get_product":
		for _, p := range engine.Products() {
			if p.ID == product {
				return toolJSON(p)
			}
		}
		return mcp.NewToolResultError("产品未启用"), nil
	case "search_product_knowledge":
		// Fail closed on attempts to pass an inferred version or override scope.
		for k := range req.GetArguments() {
			if k != "query" && k != "product_id" {
				return mcp.NewToolResultError("不支持的查询字段"), nil
			}
		}
		query := privacy.Text(strings.TrimSpace(req.GetString("query", "")))
		if query == "" || len(query) > 4096 {
			return mcp.NewToolResultError("请指定检索内容"), nil
		}
		result, err := engine.Search(ctx, retrieval.Query{ProductID: product, Query: query, OriginalQuestion: tools.question})
		if err != nil || s.current(ctx, tools.turn) != nil {
			return mcp.NewToolResultError("产品或资料不可用"), nil
		}
		tools.mu.Lock()
		defer tools.mu.Unlock()
		images := map[string][]string{}
		for i := range result.Evidence {
			e := &result.Evidence[i]
			e.ID = uuid.NewString()
			e.Excerpt = privacy.Text(e.Excerpt)
			e.Title = privacy.Text(e.Title)
			tools.evidence[e.ID] = citation{product, *e}
			for _, im := range s.cfg.ReplyImages {
				if im.matches(tools.evidence[e.ID], s.cfg.Clock()) {
					images[e.ID] = append(images[e.ID], im.ID)
				}
			}
		}
		for i := range result.Leads {
			result.Leads[i].Title = privacy.Text(result.Leads[i].Title)
		}
		return toolJSON(struct {
			retrieval.Result
			Images map[string][]string `json:"images_by_evidence,omitempty"`
		}{result, images})
	}
	return mcp.NewToolResultError("工具不可用"), nil
}
