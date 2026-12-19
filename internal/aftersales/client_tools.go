package aftersales

import (
	"context"
	"fmt"
	"regexp"
	"slices"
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

func clientGuidance(h clientkb.Hit) bool {
	return h.Answerable && (h.Kind == "catalog" || h.Kind == "support")
}

var namedClient = regexp.MustCompile(`(?i:\b(?:OneConnect|SSLClient|SSLProxy|SCP|TBSG)\b)`)
var clientCorrection = correctionPattern(namedClient)
var authRole = regexp.MustCompile(`主要认证|主认证|二次认证`)

func correctionPattern(name *regexp.Regexp) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[，,。；;：:\n])\s*不是\s*` + name.String() + `\s*[,，]\s*是\s*` + name.String() + `\s*(?:[，,。；;！!：:\n]|$)`)
}

func clientsIn(text string) []string {
	text = tbsgGateway.ReplaceAllString(text, " ")
	return namedClient.FindAllString(strings.ToLower(text), -1)
}

func (tools *turnTools) clientContext() []string {
	return tools.latestNames(namedClient, clientCorrection)
}

// A follow-up can identify or correct the client or module. Only use user
// messages from this case, never the assistant's suggestions or tool queries.
func (tools *turnTools) latestNames(name, correction *regexp.Regexp) []string {
	find := func(text string) []string {
		if name == namedClient {
			return clientsIn(text)
		}
		// Excluding one module narrows a previous comparison. It does
		// not select that module in place of all previously named ones.
		text = excludedModule.ReplaceAllString(text, " ")
		return name.FindAllString(strings.ToLower(text), -1)
	}
	subject := tools.question
	var names []string
	for _, answer := range slices.Backward(tools.answers) {
		if names = find(answer); len(names) > 0 {
			subject = answer
			break
		}
	}
	if len(names) == 0 {
		names = find(subject)
	}
	// Narrow only a standalone correction. Keep comparisons and questions
	// about possible alternatives in the original multi-client scope.
	if len(names) == 2 && correction.MatchString(subject) {
		return names[1:]
	}
	return names
}

func singleClient(names []string) string {
	var client string
	for _, name := range names {
		if client != "" && client != name {
			return ""
		}
		client = name
	}
	return client
}

// A product manual may describe how the same input is used at two
// different login stages. Keep the entire sentence and its scope. This
// check cannot authorize a version claim or promote a search hit.
func (tools *turnTools) loginScope(text string, ids []string) bool {
	if !authRole.MatchString(text) {
		return true
	}
	subject := tools.clientContext()
	if len(subject) == 0 {
		return true
	}
	client := singleClient(subject)
	if client == "" || singleClient(clientsIn(text)) != client {
		return false
	}
	sentences := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == '。' || r == '\n' })
	}
	quoted := make(map[string]bool)
	for _, id := range ids {
		c := tools.evidence[id]
		git := c.original && approvedNSAGDocument(c.product, &c.item)
		pageRead := c.product == "nsag" && c.item.SourceType == "client" && c.item.Readable &&
			c.item.ReviewStatus == "client_guidance" && c.item.ApplicableTo == "client:"+client
		if !(git || pageRead) || c.role != "current" {
			continue
		}
		page := inlineText(c.item.Excerpt)
		if singleClient(clientsIn(c.item.Title+" "+page)) != client || !authRole.MatchString(page) {
			continue
		}
		for _, term := range []string{"新版", "目标平台", "发布包"} {
			if strings.Contains(page, term) && !strings.Contains(text, term) {
				return false
			}
		}
		for line := range strings.SplitSeq(page, "\n") {
			// The end of a chunk can cut a sentence in half.
			for sentence := range strings.SplitAfterSeq(line, "。") {
				if s, complete := strings.CutSuffix(sentence, "。"); complete && authRole.MatchString(s) {
					quoted[strings.TrimSpace(s)] = true
				}
			}
		}
	}
	for _, sentence := range sentences(text) {
		if authRole.MatchString(sentence) && !quoted[strings.TrimSpace(sentence)] {
			return false
		}
	}
	return true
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
		if scope := singleClient(tools.clientContext()); scope != "" {
			if client != "" && client != scope {
				return mcp.NewToolResultError("请选择提问中明确的客户端"), nil
			}
			client = scope
		}
		query := privacy.Text(strings.TrimSpace(req.GetString("query", "")))
		if query == "" || len(query) > 512 {
			return mcp.NewToolResultError("请使用简短的客户端关键词"), nil
		}
		begin := time.Now()
		hits, err := cfg.ClientKnowledge.Search(ctx, client, query, 8)
		if err != nil || client != "" && slices.ContainsFunc(hits, func(h clientkb.Hit) bool { return h.Product != client }) {
			tools.mcpActivity("client_search", "unavailable")
			return mcp.NewToolResultError("无法检索当前客户端"), nil
		}
		outcome := "leads_only"
		if len(hits) == 0 {
			outcome = "empty"
		}
		for _, hit := range hits {
			if clientGuidance(hit) {
				// Only a subsequent scoped read can grant a citation.
				outcome = "guidance_found"
				break
			}
		}
		tools.mcpDocumentsRead("client_search", outcome, begin, nil, len(hits), 0)
		tools.mu.Lock()
		defer tools.mu.Unlock()
		for _, h := range hits {
			tools.allowDocument(q, "client:"+h.Product+":"+h.ID)
		}
		return toolJSON(hits)
	}
	id := req.GetString("id", "")
	start := 1
	if arg, present := req.GetArguments()["start"]; present {
		// GetInt truncates fractional pages and defaults invalid input to
		// page one. Neither should grant evidence for a different page.
		n, ok := arg.(float64)
		if !ok || n < 1 || float64(int(n)) != n {
			return mcp.NewToolResultError("请传入正整数页号"), nil
		}
		start = int(n)
	}
	key := "client:" + client + ":" + id
	tools.mu.Lock()
	allowed := tools.documents[documentGrant(q, key)]
	tools.mu.Unlock()
	if !allowed {
		return mcp.NewToolResultError("请使用本次客户端检索给出的产品和文档"), nil
	}
	begin := time.Now()
	page, err := cfg.ClientKnowledge.Read(ctx, client, id, start)
	if err != nil || page.Product != client || page.ID != id {
		tools.mcpActivity("client_read", "unavailable")
		return mcp.NewToolResultError("未找到所选客户端资料或页码"), nil
	}
	result := map[string]any{"page": page, "reference_only": true}
	if start > 1 {
		result["previous_start"] = start - 1
	}
	if clientGuidance(page.Hit) && page.Text != "" {
		// Isolate each client from other clients and version-specific gateway
		// excerpts. Only this page can support an operational explanation.
		e := retrieval.Evidence{
			ID:         fmt.Sprintf("%s:%d:%s:%s:%s", key, start, q.ObjectRef, q.VersionRole, q.Version),
			SourceType: "client", Title: client + " · " + page.Title, Excerpt: page.Text,
			ReviewStatus: "client_guidance", ApplicableTo: "client:" + client, Readable: true,
		}
		tools.mcpDocumentsRead("client_read", "ok", begin, []retrieval.Evidence{e}, 0, 0)
		if text, from, to, part := page.OriginalSpan(); part == start && e.Excerpt == text[from:to] {
			e.OriginalSpan = &retrieval.OriginalSpan{
				Source: key + "\x00" + q.Version, Text: text, Start: from, End: to, Part: part,
			}
		}
		tools.mu.Lock()
		tools.retainOriginal(q, &e)
		tools.mu.Unlock()
		result["evidence_id"] = e.ID
		result["reference_only"] = false
	} else {
		tools.mcpDocumentsRead("client_read", "reference_only", begin, nil, 1, 0)
		result["next_step"] = "本页仅作线索，不能引用 id。优先用 read_client_document 读取同一客户端中直接相关且 answerable=true 的资料，有 match_start 时传给 start。" +
			"如没有相关资料或正文未覆盖，沿用当前范围，用客户端名和问题关键词调用 search_product_knowledge（product_id=nsag），再用 read_document 读 Git 原文。" +
			"只引用实际读到的一类正式资料。仍缺现场条件时用 clarify 针对性追问。"
	}
	return toolJSON(result)
}
