package aftersales

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/clientkb"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/mark3labs/mcp-go/mcp"
)

type ClientKnowledge interface {
	Search(context.Context, string, string, int) ([]clientkb.Hit, error)
	Read(context.Context, string, string, int) (clientkb.Page, error)
}

func clientGuidance(h clientkb.Hit) bool {
	return h.Answerable && (h.Kind == "catalog" || h.Kind == "support")
}

func clientPageID(q retrieval.Query, key string, start int) string {
	return fmt.Sprintf("%s:%d:%s:%s:%s", key, start, q.ObjectRef, q.VersionRole, q.Version)
}

var namedClient = regexp.MustCompile(`(?i:\b(?:One[ \t]*Connect|SSL[ \t]*(?:Client|Proxy)|SCP|TBSG)\b)`)
var clientCorrection = correctionPattern(namedClient)
var clientQuestions = strings.NewReplacer("能不能", "能否", "要不要", "是否", "需不需要", "是否", "用不用", "是否", "查不查", "是否查")
var clientList = namedClient.String() + `(?:\s*(?:、|/|与|和|及|以及|跟)\s*` + namedClient.String() + `)*`
var onlyClient = regexp.MustCompile(`(?:^|[，,。；;：:\s])(?:请|先)?` + onlyLookup + `\s*` + clientList)
var excludedClient = regexp.MustCompile(declineLookup + `\s*` + clientList + `|` + clientList +
	`\s*(?:的?(?:手册|资料|知识库|客户端))?\s*[也都]?(?:先|暂时)?` + declineLookup + `\s*(?:[，,。；;！？!?]|$)`)
var authRole = regexp.MustCompile(`主要认证|主认证|二次认证`)

func correctionPattern(name *regexp.Regexp) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[，,。；;：:\n])\s*不是\s*` + name.String() + `\s*[,，]\s*是\s*` + name.String() + `\s*(?:[，,。；;！!：:\n]|$)`)
}

func clientsIn(text string) []string {
	text = tbsgGateway.ReplaceAllString(text, " ")
	return namedClient.FindAllString(strings.ToLower(clientkb.CompactNames(text)), -1)
}

// A nil scope allows discovery. An explicitly narrowed, empty scope does not.
func (tools *turnTools) clientContext() []string {
	names := tools.latestNames(namedClient, clientCorrection)
	clients := names[:0]
	for _, name := range names {
		if !slices.Contains(clients, name) {
			clients = append(clients, name)
		}
	}
	return clients
}

// A follow-up can identify or correct the client or module. Only use user
// messages from this case, never the assistant's suggestions or tool queries.
func (tools *turnTools) latestNames(name, correction *regexp.Regexp) []string {
	var excluded []string
	var sawClientExample bool
	var subject string
	find := func(text string) []string {
		subject = text
		if name == namedClient {
			// Names and corrections must use the same view. Parse structured
			// examples before normalizing display names.
			subject = catalog.WithoutLogExamples(text, namedClient.FindAllString(text, -1))
			if subject != text && len(clientsIn(text)) > 0 {
				sawClientExample = true
			}
			text = clientkb.CompactNames(tbsgGateway.ReplaceAllString(subject, " "))
			text = clientQuestions.Replace(text)
			// Declining a source-code check still permits reading the manual.
			text = declinedSource.ReplaceAllStringFunc(text, func(phrase string) string {
				return strings.Join(clientsIn(phrase), " ")
			})
			text = excludedClient.ReplaceAllStringFunc(text, func(phrase string) string {
				excluded = append(excluded, clientsIn(phrase)...)
				return " "
			})
			if only := onlyClient.FindAllString(text, -1); len(only) > 0 {
				text = strings.Join(only, " ")
			}
			return clientsIn(text)
		}
		// Excluding one module narrows a previous comparison. It does
		// not select that module in place of all previously named ones.
		subject = catalog.WithoutLogExamples(text, name.FindAllString(text, -1))
		text = excludedModule.ReplaceAllString(subject, " ")
		return name.FindAllString(strings.ToLower(text), -1)
	}
	var names []string
	for _, answer := range slices.Backward(tools.answers) {
		if names = find(answer); len(names) > 0 {
			break
		}
	}
	if len(names) == 0 {
		names = find(tools.question)
	}
	// Narrow only a standalone correction. Keep comparisons and questions
	// about possible alternatives in the original multi-client scope.
	if len(names) == 2 && correction.MatchString(subject) {
		names = names[1:]
	}
	// A client example can leave an earlier selection intact, but alone it
	// cannot select a client or authorize a search across all clients.
	if len(names) == 0 && (sawClientExample || len(excluded) > 0) {
		return []string{}
	}
	// Apply exclusions to the latest selection only. Removing its last
	// client must not revive an earlier client or trigger a global search.
	if len(excluded) > 0 {
		names = slices.DeleteFunc(names, func(n string) bool { return slices.Contains(excluded, n) })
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

// Normalize only known display spellings, never qualifiers or model names.
func clientSentence(text string) string {
	return namedClient.ReplaceAllStringFunc(clientkb.CompactNames(manualSentence(text)), strings.ToLower)
}

// A shared matrix can name the underlying implementation and several
// unrelated clients. Keep cross-client statements with their qualifiers.
func (tools *turnTools) clientAnswerScope(text string, ids []string) bool {
	first := tools.evidence[ids[0]].item
	if delivered, _ := deliveryIdentity(tools.message); delivered != "" {
		original := matrixExplanation("产品身份", tools.message, delivered, first.Excerpt)
		return original != "" && text == inlineText(original) && len(ids) == 1 && tools.evidence[ids[0]].original &&
			first.SourceType == "client" && first.ApplicableTo == "client:"+delivered && clientMatrixTitle.MatchString(first.Title)
	}
	if first.SourceType != "client" {
		return true
	}
	client := strings.TrimPrefix(first.ApplicableTo, "client:")
	scope := tools.clientContext()
	if scope != nil && !slices.Contains(scope, client) {
		return false
	}
	names := clientsIn(text)
	if len(names) == 0 {
		return len(scope) <= 1
	}
	if singleClient(names) == client {
		return true
	}
	if !slices.Contains(names, client) {
		return false
	}
	quoted := make(map[string]bool)
	for _, id := range ids {
		for line := range strings.SplitSeq(inlineText(tools.evidence[id].item.Excerpt), "\n") {
			for sentence := range strings.SplitAfterSeq(line, "。") {
				s, complete := strings.CutSuffix(sentence, "。")
				if complete && slices.Contains(clientsIn(s), client) {
					quoted[clientSentence(s)] = true
				}
			}
		}
	}
	for _, sentence := range strings.FieldsFunc(text, func(r rune) bool { return r == '。' || r == '\n' }) {
		for _, name := range clientsIn(sentence) {
			if name != client && !quoted[clientSentence(sentence)] {
				return false
			}
		}
	}
	return true
}

// A product manual may describe how the same input is used at two
// different login stages. Keep the entire sentence and its scope. This
// check cannot authorize a version claim or promote a search hit.
func (tools *turnTools) loginScope(text string, ids []string) bool {
	if !authRole.MatchString(text) {
		return true
	}
	subject := tools.clientContext()
	if subject == nil {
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

func (tools *turnTools) retainClientPage(q retrieval.Query, page clientkb.Page, start int, origin string, begin time.Time) retrieval.Evidence {
	client := page.Product
	key := "client:" + client + ":" + page.ID
	// Isolate each client from other clients and version-specific gateway
	// excerpts. Only this page can support an operational explanation.
	e := retrieval.Evidence{
		ID:         clientPageID(q, key, start),
		SourceType: "client", Title: client + " · " + page.Title, Excerpt: page.Text,
		ReviewStatus: "client_guidance", ApplicableTo: "client:" + client, Readable: true,
	}
	tools.recordDocuments(origin, "client_read", "ok", begin, []retrieval.Evidence{e}, 0, 0)
	if text, from, to, part := page.OriginalSpan(); part == start && e.Excerpt == text[from:to] {
		e.OriginalSpan = &retrieval.OriginalSpan{
			Source: key + "\x00" + q.Version, Text: text, Start: from, End: to, Part: part,
		}
	}
	tools.mu.Lock()
	tools.retainOriginal(q, &e)
	tools.mu.Unlock()
	return e
}

var clientTopic = regexp.MustCompile(`(?:^|[，。！?,!？；;\s])(?:请|麻烦)?(?:帮忙|帮我)?(?:查阅|查询|查|核对|找)(?:一下)?客户端(?:知识库|手册|资料)(?:里|中)?的?\s*[“「"]([^”」"\r\n]{2,64})[”」"]`)
var clientTopicPrefix = regexp.MustCompile(`^(` + namedClient.String() + `)[ \t:：]+`)

// Only an unambiguous original can answer a matrix question directly. Other
// explicit requests still supply the scoped page to the regular model turn.
func (tools *turnTools) preloadClientTopic(ctx context.Context, p *modelInput) string {
	s := tools.service
	if s.cfg.ClientKnowledge == nil || s.cfg.Knowledge == nil || !tools.singleCurrentNSAG() ||
		p.Previous != nil || len(p.Manual)+len(p.Missing) > 0 || tools.skipRecovery(*p) ||
		strings.Contains(tools.message, "工单") || ticketMention.MatchString(tools.message) {
		return ""
	}
	matches := clientTopic.FindAllStringSubmatch(tools.message, 2)
	if len(matches) > 1 {
		return ""
	}
	scope := tools.clientContext()
	client := singleClient(scope)
	matrix := matrixTopic(tools.message)
	if delivered, _ := deliveryIdentity(tools.message); delivered != "" {
		client, matrix = delivered, "产品身份"
	}
	topic := matrix
	compare := len(scope) > 1 && client == "" && len(matches) == 0
	if compare {
		topic, matrix = comparisonTopic(tools.message), ""
	} else if len(matches) == 1 {
		topic = strings.TrimSpace(matches[0][1])
		// The client's name can be inside the quotes. Remove only a
		// separate scope label, keeping the exact topic for both checks.
		if prefix := clientTopicPrefix.FindStringSubmatch(topic); matrix == "" && prefix != nil &&
			strings.EqualFold(clientkb.CompactNames(prefix[1]), client) {
			topic = topic[len(prefix[0]):]
		}
		if !strings.Contains(topic, matrix) {
			matrix = ""
		}
	}
	if !compare && client == "" || topic == "" || privacy.Text(topic) != topic || !s.publicationCurrent(ctx) {
		return ""
	}
	q := tools.knowledgeQuery(tools.site[0], "answer", "")
	if _, err := s.cfg.Knowledge.GitReferences(q); err != nil {
		return ""
	}
	if compare {
		p.ClientComparison = scope
		for _, name := range scope {
			tools.openClientTopic(ctx, p, q, name, topic, "", true)
		}
		return ""
	}
	return tools.openClientTopic(ctx, p, q, client, topic, matrix, false)
}

func (tools *turnTools) openClientTopic(ctx context.Context, p *modelInput, q retrieval.Query, client, topic, matrix string, compare bool) string {
	s := tools.service
	start := time.Now()
	hits, err := s.cfg.ClientKnowledge.Search(ctx, client, topic, 8)
	if err != nil {
		tools.documentsRead("client_search", "unavailable", start, nil, 0, 0)
		return ""
	}
	var candidates []clientkb.Hit
	phrase := clientkb.CompactHanTopic(topic)
	containsTopic := func(s string) bool {
		return strings.Contains(s, topic) || phrase != "" && strings.Contains(s, phrase)
	}
	for _, h := range hits {
		if compare && h.Kind != "support" {
			continue
		}
		if matrix != "" && (h.Kind != "catalog" || !clientMatrixTitle.MatchString(h.Title)) {
			continue
		}
		if clientGuidance(h) && h.Product == client && h.MatchStart > 0 && containsTopic(h.Excerpt) {
			candidates = append(candidates, h)
			// For comparison only prefill a passage for the model. Prefer
			// the full client-specific phrase over a generic status label.
			if compare && strings.Contains(h.Excerpt, "客户端"+topic) {
				candidates = []clientkb.Hit{h}
				break
			}
		}
	}
	if len(candidates) == 0 || !compare && len(candidates) != 1 {
		tools.documentsRead("client_search", "no_unique_match", start, nil, len(hits), 0)
		return ""
	}
	h := candidates[0]
	tools.documentsRead("client_search", "guidance_found", start, nil, len(hits), 0)
	key := "client:" + client + ":" + h.ID
	if h.MatchStart > 1 {
		id := clientPageID(q, key, h.MatchStart)
		tools.service.observe(tools.turn, time.Time{}, Diagnostic{Origin: "host", Stage: "client_match", Outcome: "later_page", Sources: []string{sourceHash(retrieval.Evidence{ID: id})}})
	}
	start = time.Now()
	page, err := s.cfg.ClientKnowledge.Read(ctx, client, h.ID, h.MatchStart)
	if err != nil || page.Product != client || page.ID != h.ID || !clientGuidance(page.Hit) ||
		(matrix != "" || compare) && (page.Kind != h.Kind || page.Title != h.Title) ||
		!containsTopic(privacy.Text(page.Text)) || s.current(ctx, tools.turn) != nil || !s.publicationCurrent(ctx) {
		tools.documentsRead("client_read", "unavailable", start, nil, 0, 0)
		return ""
	}
	e := tools.retainClientPage(q, page, h.MatchStart, "host", start)
	tools.clientLookup = true
	p.Manual = append(p.Manual, manualSection{ID: e.ID, Title: e.Title, Text: e.Excerpt})
	if matrix == "" {
		return ""
	}
	text := matrixExplanation(matrix, tools.message, client, e.Excerpt)
	if text == "" {
		return ""
	}
	item := codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: []string{e.ID}}
	body, reason := tools.publishedGuidance(item)
	if body != "" {
		reason = "accepted"
	}
	tools.citations("client_identity", reason, time.Time{}, item.EvidenceIDs)
	return body
}

// Rank each requested client before applying the shared result limit. An
// unscoped search can otherwise crowd out one side of a comparison.
func searchClientScope(ctx context.Context, kb ClientKnowledge, scope []string, query string) ([]clientkb.Hit, error) {
	const limit = 8
	if scope == nil {
		scope = []string{""} // Discovery when the caller has not named any client.
	}
	var groups [][]clientkb.Hit
	for _, client := range scope {
		hits, err := kb.Search(ctx, client, query, limit)
		if err != nil {
			return nil, err
		}
		if client != "" && slices.ContainsFunc(hits, func(h clientkb.Hit) bool { return h.Product != client }) {
			return nil, ErrUnverified
		}
		groups = append(groups, hits)
	}
	var hits []clientkb.Hit
	for rank := range limit {
		for _, group := range groups {
			if rank < len(group) {
				hits = append(hits, group[rank])
				if len(hits) == limit {
					if len(groups) > 1 {
						for _, ranked := range groups {
							keepClientPage(hits, ranked)
						}
					}
					return hits, nil
				}
			}
		}
	}
	return hits, nil
}

// Interleaving can leave a client with only leads even though its own
// results included a matching page. Use its last slot, never another
// client's slot. A title match alone does not identify a page.
func keepClientPage(hits, ranked []clientkb.Hit) {
	usable := func(h clientkb.Hit) bool { return clientGuidance(h) && h.MatchStart > 0 }
	i := slices.IndexFunc(ranked, usable)
	if i <= 0 {
		return
	}
	last := -1
	for j, h := range hits {
		if h.Product != ranked[i].Product {
			continue
		}
		if usable(h) {
			return
		}
		last = j
	}
	if last >= 0 {
		hits[last] = ranked[i]
	}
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
	scope := tools.clientContext()
	if scope != nil && len(scope) == 0 {
		return mcp.NewToolResultError("请明确可以查阅的客户端"), nil
	}
	if client != "" && len(scope) > 0 && !slices.Contains(scope, client) {
		return mcp.NewToolResultError("请选择提问中明确的客户端"), nil
	}
	if req.Params.Name == "search_client_knowledge" {
		if client != "" {
			scope = []string{client}
		}
		query := privacy.Text(strings.TrimSpace(req.GetString("query", "")))
		if query == "" || len(query) > 512 {
			return mcp.NewToolResultError("请使用简短的客户端关键词"), nil
		}
		begin := time.Now()
		hits, err := searchClientScope(ctx, cfg.ClientKnowledge, scope, query)
		if err != nil {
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
		// Record the suggested later pages separately. A matching digest
		// cannot issue a citation or count as an opened page.
		suggested := Diagnostic{Origin: "mcp", Stage: "client_match", Outcome: "later_page"}
		tools.mu.Lock()
		if len(hits) == 0 && !tools.closed && ctx.Err() == nil {
			tools.emptyClientSearches++
		}
		for _, h := range hits {
			key := "client:" + h.Product + ":" + h.ID
			tools.allowDocument(q, key)
			if h.MatchStart > 1 && clientGuidance(h) && len(suggested.Sources) < 8 {
				id := clientPageID(q, key, h.MatchStart)
				suggested.Sources = append(suggested.Sources, sourceHash(retrieval.Evidence{ID: id}))
			}
		}
		tools.mu.Unlock()
		if len(suggested.Sources) > 0 {
			tools.service.observe(tools.turn, time.Time{}, suggested)
		}
		return toolJSON(hits)
	}
	id := req.GetString("id", "")
	start, valid := readStart(req)
	if !valid {
		return mcp.NewToolResultError("请传入正整数页号"), nil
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
		e := tools.retainClientPage(q, page, start, "mcp", begin)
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
