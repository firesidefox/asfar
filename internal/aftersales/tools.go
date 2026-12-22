package aftersales

import (
	"cmp"
	"context"
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	business "github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// One short-lived loopback endpoint per SDK execution. The caller cannot set
// a tenant, channel, knowledge base, publication group or original question.
type turnTools struct {
	caseID             string
	handoffSummary     string
	handoffBrief       bool
	fieldWorkflow      bool
	fieldProduct       string
	fieldImageReview   bool
	fieldReports       []string
	fieldHandoffs      []duty.Decision
	renewRef           string
	imageText          map[string]string
	wiki               map[wikiGrant]bool
	documents          map[wikiGrant]bool
	site               business.Observations
	exampleOnly        []string
	answers            []string
	previousUsage      string
	facts              map[string]fact
	service            *Service
	probe              probeTarget
	probeBrief         bool      // this read-only turn cannot register a handoff
	probePair          [2]string // heartbeat and backend originals for this turn
	probeNetwork       string    // turn-local handle of the version-checked network row
	turn               turn
	question           string
	message            string
	mu                 sync.Mutex
	extraLookup        sync.Once
	interfaceRead      sync.Once // A keyword retry must not consume the adjacent-page read.
	preloadQuery       string    // keywords of the original opened before the first model call
	displayProduct     string
	consoleDenial      bool // current unquoted report, independent of any preceding menu conversation
	called             bool
	closed             bool // reject late SDK requests once the model has returned
	otherCall          bool
	nonIssueCall       bool
	clientLookup       bool
	libraryReady       bool
	history            []Issue
	historyGrants      map[string]wikiGrant
	historySearchCalls int
	historySearchState string
	issueNotices       map[string]bool // handles for the single ticket named in this turn
	issueIndexID       string          // a scoped, turn-local link beside the user's symptom
	issueDefault       bool            // standalone ticket lookup in a dedicated NSAG group
	issueReply         string          // latest scoped lookup, including a miss without a citation handle
	evidence           map[string]citation
	knowledgeChecked   bool                  // a completed current-product knowledge lookup for this turn
	searchOK           map[searchTarget]bool // explicit current products only; absence means no completed search
	evidenceRefs       map[string]string
	accessSteps        [2]string         // route and verification from a single scoped chapter
	accessPair         [2]string         // opened management direction and certificate boundary
	accessText         map[string]string // opened management passages by scoped retrieval ID
	listenerPair       [2]string         // scoped handles for the matched local and adjacent HTTPS rows
	manualRefs         map[string]manualSection
	sources            map[string]sourceEvidence
	sourceCalls        int
	sourceMissTerms    []string
	// Count the whole turn, including rejected and unfinished requests.
	dispatches          int
	emptyClientSearches int
}
type citation struct {
	product           string
	item              retrieval.Evidence
	role, object      string
	passageID         string // scoped retrieval ID before assignment of a turn-local handle
	sourceHash        string
	openedHit         bool
	original          bool   // this exact grant was returned by a scoped original read
	standardReference bool   // release lookup without an observed installed version
	parentOriginal    string // exact opened parent of a linked supporting material
}

func (tools *turnTools) start(ctx context.Context, request *codex.Input) (func(), error) {
	if tools.service.cfg.Knowledge == nil && len(tools.service.cfg.Products) == 0 {
		return func() {}, nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	key := uuid.NewString()
	request.MCP = &codex.Endpoint{URL: "http://" + listener.Addr().String() + "/mcp", Token: key}
	catalog := server.NewMCPServer("weknora-after-sales", "1", server.WithToolCapabilities(false), server.WithRecovery())
	// These tools only query an immutable catalog. mcp-go defaults to
	// destructive/open-world hints, which require an interactive approval.
	readOnly := func(t *mcp.Tool) {
		mcp.WithReadOnlyHintAnnotation(true)(t)
		mcp.WithDestructiveHintAnnotation(false)(t)
		mcp.WithIdempotentHintAnnotation(true)(t)
		mcp.WithOpenWorldHintAnnotation(false)(t)
	}
	product := mcp.WithString("product_id", mcp.Required(), mcp.Description("已启用的产品 ID"))
	catalog.AddTool(mcp.NewTool("list_products", readOnly, mcp.WithDescription("列出已启用的售后产品及别名")), tools.call)
	tools.registerProducts(catalog, readOnly, product)
	if tools.libraryReady {
		tools.registerFiles(catalog, readOnly)
	}
	if tools.service.cfg.CorpID != "" && !tools.probeBrief {
		tools.registerEscalation(catalog, product)
	}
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
	return func() {
		tools.mu.Lock()
		tools.closed = true
		called := tools.called
		tools.mu.Unlock()
		_ = srv.Close()
		_ = listener.Close()
		// A dispatched tool can fail before retrieval emits a diagnostic.
		// Record one marker at SDK return, never tool names or arguments.
		if request.ComposeGuidance && !request.Handbook {
			if called {
				tools.activity("mcp_dispatch", "called")
			} else {
				tools.activity("mcp_dispatch", "idle")
			}
		}
	}, nil
}

func toolJSON(x any) (*mcp.CallToolResult, error) {
	data, err := json.Marshal(x)
	if err != nil {
		return nil, err
	}
	return mcp.NewToolResultText(string(data)), nil
}

// A Git document is opened by document_id and match_start. Keep the chunk
// identity, revision and ranking routes on the retained citation, not in
// the model's search result. Wiki and other retrieval modes keep their
// original source references.
func searchHitView(hit *retrieval.Evidence, published bool, nav gitNavigation) any {
	if hit == nil {
		return nil
	}
	if !published || !hit.Readable || hit.SourceType != "document" || hit.PageRef != "" {
		return hit
	}
	return struct {
		*retrieval.Evidence
		MatchStart       int      `json:"match_start,omitempty"`
		AdditionalStarts []int    `json:"additional_starts,omitempty"`
		SourceRef        string   `json:"source_ref,omitempty"`
		SourceRevision   string   `json:"source_revision,omitempty"`
		MatchedBy        []string `json:"matched_by,omitempty"`
	}{Evidence: hit, MatchStart: cmp.Or(nav.start, hit.MatchStart), AdditionalStarts: nav.additional}
}

func searchHitViews(hits []retrieval.Evidence, published bool, entries map[string]gitNavigation) []any {
	views := make([]any, len(hits))
	for i := range hits {
		views[i] = searchHitView(&hits[i], published, entries[hits[i].DocumentID])
	}
	return views
}

func (tools *turnTools) call(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	if !tools.service.publicationCurrent(ctx) {
		return mcp.NewToolResultError("资料发布已变更，请重新核查"), nil
	}
	result, err := tools.dispatch(ctx, req)
	if tools.service.current(ctx, tools.turn) != nil || !tools.service.publicationCurrent(ctx) {
		return mcp.NewToolResultError("本次查询已失效"), nil
	}
	return result, err
}

type searchTarget struct{ product, object string }

// Called under tools.mu. A successful search, even with no hits, rules out
// reporting that the product's knowledge service was unavailable this turn.
func (tools *turnTools) recordProductSearch(q retrieval.Query, ok bool) {
	if tools.closed || q.Purpose != "answer" || q.VersionRole != "current" {
		return
	}
	tools.knowledgeChecked = tools.knowledgeChecked || ok
	if len(tools.site) < 2 {
		return
	}
	for _, o := range tools.site {
		if o.ProductID == q.ProductID && o.ObjectRef == q.ObjectRef && o.Source == tools.turn.ID && o.Role == "current" {
			if tools.searchOK == nil {
				tools.searchOK = make(map[searchTarget]bool)
			}
			target := searchTarget{o.ProductID, o.ObjectRef}
			tools.searchOK[target] = ok || tools.searchOK[target]
			return
		}
	}
}

func (tools *turnTools) failedProducts() []string {
	if len(tools.searchOK) < 2 {
		return nil
	}
	// Do not call the entire product unavailable if another object
	// belonging to that product returned a result.
	available := make(map[string]bool)
	for target, ok := range tools.searchOK {
		available[target.product] = ok || available[target.product]
	}
	var failed []string
	for id, ok := range available {
		if !ok {
			failed = append(failed, id)
		}
	}
	slices.Sort(failed)
	return failed
}

// Only an actual error on one side and a cited result on the other side
// can produce this notice. Never copy a model's diagnosis or failure text.
func (tools *turnTools) incompleteSearch(used map[string]bool) string {
	failed := tools.failedProducts()
	if len(failed) == 0 {
		return ""
	}
	for id := range used {
		if c, ok := tools.evidence[id]; ok && c.role == "current" && tools.searchOK[searchTarget{c.product, c.object}] {
			return strings.ToUpper(strings.Join(failed, "、")) + " 资料暂不可用，尚未核实对应问题。请稍后单独重试。"
		}
	}
	return ""
}

func (tools *turnTools) dispatch(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	tools.mu.Lock()
	if tools.closed {
		tools.mu.Unlock()
		return mcp.NewToolResultError("本次查询已失效"), nil
	}
	tools.called = true
	tools.dispatches++
	switch req.Params.Name {
	case "search_issues", "get_issue", "get_product", "list_products":
	default:
		tools.nonIssueCall = true
	}
	published := tools.service.cfg.ComposeGuidance && tools.service.cfg.Handbook == nil
	switch req.Params.Name {
	case "search_product_knowledge", "read_document", "list_files", "read_file", "search_files":
	case "search_client_knowledge", "read_client_document":
		if published && tools.service.cfg.ClientKnowledge != nil {
			tools.clientLookup = true
		} else {
			tools.otherCall = true
		}
	case "search_issues", "get_issue":
		if published {
			tools.otherCall = true
		}
	case "verify_release_source":
		// Field verification returns scoped, read-only originals. Location
		// lookup and handoff tools still invalidate ordinary answer recovery.
		if !published || !tools.fieldWorkflow {
			tools.otherCall = true
		}
	case "read_product_reference", "search_product_references":
		if !published {
			tools.otherCall = true
		}
	case "list_products", "get_product", "get_version", "wiki_index", "wiki_search", "wiki_read_page":
		// A library lookup often starts with the catalog. The one-shot
		// repair can use only subsequent approved passages and no tools.
		if !tools.libraryReady && !published {
			tools.otherCall = true
		}
	default:
		tools.otherCall = true
	}
	tools.mu.Unlock()
	s := tools.service
	engine := s.cfg.Knowledge
	product := req.GetString("product_id", "")
	if slices.Contains(tools.exampleOnly, product) || slices.Contains(tools.exampleOnly, req.GetString("related_product_id", "")) {
		// The catalog and identification bindings can help clarify the
		// target. A sample alone cannot select an answer or an action.
		identify := req.Params.Name == "search_product_knowledge" && req.GetString("purpose", "") == "identify"
		if !identify && req.Params.Name != "get_product" && req.Params.Name != "list_products" {
			tools.mcpActivity("product_context", "example_only")
			return mcp.NewToolResultError("该产品只在示例或对照环境中出现。请按现场产品查证，无法确认时先问提问人。"), nil
		}
	}
	switch req.Params.Name {
	case "list_files", "read_file", "search_files":
		return tools.fileTool(req)
	case "escalate":
		return tools.escalate(ctx, req)
	case "list_products":
		return toolJSON(s.products())
	case "get_product":
		if len(s.cfg.Products) > 0 {
			return tools.product(ctx, req)
		}
		for _, p := range s.products() {
			if p.ID == product {
				return toolJSON(p)
			}
		}
		return mcp.NewToolResultError("产品未启用"), nil
	case "search_product_knowledge":
		// Fail closed on attempts to pass an inferred version or override scope.
		for k := range req.GetArguments() {
			if k != "query" && k != "product_id" && k != "version" && k != "version_role" && k != "purpose" && k != "object_ref" && k != "evidence_refs" && k != "image_ref" {
				return mcp.NewToolResultError("不支持的查询字段"), nil
			}
		}
		if engine == nil {
			tools.mcpActivity("retrieval", "unconfigured")
			return mcp.NewToolResultError("无可用知识库"), nil
		}
		if len(s.cfg.Products) > 0 {
			if _, ok := business.Find(s.cfg.Products, product); !ok {
				return mcp.NewToolResultError("产品未启用"), nil
			}
		}
		selected := selection(req, "")
		sanitize := privacy.Text
		if h := s.cfg.Handbook; h != nil && h.ProductID == product {
			sanitize = privacy.ManualText
		} else if s.cfg.ComposeGuidance && product == "nsag" {
			sanitize = privacy.PublishedText
		}
		query := sanitize(strings.TrimSpace(req.GetString("query", "")))
		if ref := req.GetString("image_ref", ""); ref != "" {
			label, ok := tools.imageText[ref]
			if !ok || selected.ObjectRef != "" && selected.ObjectRef != ref {
				return mcp.NewToolResultError("无法确认截图归属"), nil
			}
			selected.ObjectRef = ref
			selected.Refs = append(selected.Refs, ref)
			if query == "" {
				query = label
			}
		}
		observed, err := tools.site.Resolve(selected)
		if err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		if query == "" || len(query) > 4096 {
			return mcp.NewToolResultError("请指定检索内容"), nil
		}
		q := tools.knowledgeQuery(observed, req.GetString("purpose", "answer"), query)
		start := time.Now()
		result, err := engine.Search(ctx, q)
		if err != nil || s.current(ctx, tools.turn) != nil {
			if err != nil && ctx.Err() == nil {
				tools.mu.Lock()
				tools.recordProductSearch(q, false)
				tools.mu.Unlock()
			}
			tools.mcpActivity("retrieval", "unavailable")
			return mcp.NewToolResultError("产品或资料不可用"), nil
		}
		for _, route := range []string{"vector", "keyword", "wiki"} {
			if status := result.Routes[route]; status != "" {
				tools.mcpActivity("retrieval_"+route, status)
			}
		}
		var omitted int
		var entryStarts map[string]gitNavigation
		var networkRow string
		var steps, listeners []retrieval.Evidence
		var auth, listener *retrieval.Evidence
		if s.cfg.ComposeGuidance {
			ranked := len(result.Evidence)
			listeners = tools.includeCommandPort(ctx, q, &result)
			tools.includeVersionMethod(ctx, q, &result)
			networkRow = tools.includeProbePassage(ctx, q, &result)
			tools.includeMenuRow(ctx, q, &result)
			steps = tools.includeManagementRoute(ctx, q, &result)
			tools.includeStandbyPlan(ctx, q, &result)
			if len(steps) == 1 {
				auth = tools.managementAuthentication(ctx, q, result.Evidence)
			}
			// includeRankedPassage prepends an exact match, such as the
			// applicable release boundary. Keep its precise entry point.
			var exactDocument string
			if len(result.Evidence) > ranked {
				exactDocument = result.Evidence[0].DocumentID
			}
			omitted, entryStarts = compactGitHits(&result, tools.probe)
			delete(entryStarts, exactDocument)
		}
		tools.mcpDocumentsRead("retrieval", retrievalOutcome(result, omitted), start, result.Evidence, len(result.Leads), omitted)
		tools.mu.Lock()
		defer tools.mu.Unlock()
		// All eligible retrieval routes can fail without a Go error.
		// Empty, out-of-scope and partial results aren't an outage.
		tools.recordProductSearch(q, result.Status != "error")
		images := map[string][]string{}
		if len(steps) > 0 {
			tools.accessText = make(map[string]string, len(steps))
			for _, step := range steps {
				tools.accessText[step.ID] = step.Excerpt
			}
			if auth != nil {
				tools.accessText[auth.ID] = auth.Excerpt
			}
		}
		// The retrieval ID includes product, object, version, scope and
		// passage revision. Give repeated hits one opaque ID within this turn.
		for i := range result.Evidence {
			e := &result.Evidence[i]
			// Only the actual pair opened in this search gets original
			// handles. Never upgrade another excerpt of the same table.
			if len(listeners) == 2 && e.ID == listeners[0].ID && e.Excerpt == listeners[0].Excerpt {
				listener = &listeners[1]
				tools.retainOriginal(q, e)
				tools.retainOriginal(q, listener)
				tools.listenerPair = [2]string{e.ID, listener.ID}
				tools.includeImages(images, e.ID)
				continue
			}
			// Git search includes text from the preceding chunk. For a
			// passage already opened in this scope, show only the original
			// and issue one handle. Never alias a partial or different hit.
			if original := tools.accessText[e.ID]; original != "" && strings.Contains(e.Excerpt, original) {
				e.Excerpt = original
			}
			isNetwork := networkRow != "" && e.ID == networkRow
			tools.retainEvidence(q, e)
			if isNetwork {
				tools.probeNetwork = e.ID
			}
			tools.includeImages(images, e.ID)
		}
		for i := range result.Leads {
			tools.retainLead(q, &result.Leads[i])
		}
		// Keep the original steps distinct from the one excerpt per
		// document retained in ordinary search results.
		for i := range steps {
			tools.retainOriginal(q, &steps[i])
		}
		if auth != nil {
			tools.retainOriginal(q, auth)
			tools.includeImages(images, auth.ID)
		}
		var direction *retrieval.Evidence
		switch len(steps) {
		case 1:
			direction, steps = &steps[0], nil
			if auth != nil {
				tools.accessPair = [2]string{direction.ID, auth.ID}
			}
		case 2:
			tools.accessSteps = [2]string{steps[0].ID, steps[1].ID}
		}
		return toolJSON(struct {
			retrieval.Result
			Evidence       []any               `json:"evidence"`
			Leads          []any               `json:"leads"`
			Images         map[string][]string `json:"images_by_evidence,omitempty"`
			Manual         []manualSection     `json:"manual,omitempty"`
			Direction      any                 `json:"management_direction,omitempty"`
			Authentication any                 `json:"management_authentication,omitempty"`
			Steps          []any               `json:"management_procedure,omitempty"`
			Listener       any                 `json:"management_listener,omitempty"`
		}{
			Result: result, Evidence: searchHitViews(result.Evidence, published, entryStarts), Leads: searchHitViews(result.Leads, published, nil),
			Images: images, Manual: tools.manualSearch(q),
			Direction: searchHitView(direction, published, gitNavigation{}), Authentication: searchHitView(auth, published, gitNavigation{}),
			Steps: searchHitViews(steps, published, nil), Listener: searchHitView(listener, published, gitNavigation{}),
		})
	}
	return tools.product(ctx, req)
}
