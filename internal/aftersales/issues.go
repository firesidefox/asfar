package aftersales

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
)

// A tenant's adapter must limit its read to this project and version and
// return only sanitized records. IDs are project-local, never URLs.
type IssueQuery struct {
	ProductID, Project, Version string
	Query, ID                   string
	Explicit                    bool // The current message names one ticket and allows a live lookup.
	ReadBody                    bool
	HistorySearch, Historical   bool
	Attachment                  string
}

type Issue struct {
	ID              string `json:"issue_id"`
	Summary         string `json:"summary"`
	Details         string `json:"details,omitempty"`
	Verified        bool   `json:"verified"`
	StatusState     string `json:"status_state,omitempty"`
	BodyState       string `json:"body_state,omitempty"`
	AttachmentState string `json:"attachment_state,omitempty"`
}

// Query intent is derived from the current message. Neither the model nor
// an adapter can add a request or put an arbitrary error in the trace.
func (tools *turnTools) issueReads(q IssueQuery, item *Issue) {
	if q.ProductID != "nsag" || q.Project != "nsag-redmine" || !q.Explicit || q.ID == "" {
		item.StatusState, item.BodyState, item.AttachmentState = "", "", ""
		return
	}
	switch item.StatusState {
	case "read", "forbidden", "unavailable", "login_required", "index_only":
	default:
		item.StatusState = "index_only"
	}
	tools.activity("issue_status", item.StatusState)
	record := func(stage, state string, requested bool) string {
		if !requested {
			return ""
		}
		switch state {
		case "read", "unverified", "forbidden", "unavailable", "login_required", "not_read":
		default:
			state = "not_read"
		}
		tools.activity(stage, state)
		return state
	}
	item.BodyState = record("issue_body", item.BodyState, q.ReadBody)
	item.AttachmentState = record("issue_attachment", item.AttachmentState, q.Attachment != "")
}

var issueID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,95}$`)

// A patch listing or free text cannot establish an index miss.
var indexTicketQuery = regexp.MustCompile(`(?i)^(?:(?:redmine|工单)\s*)?#?([1-9][0-9]{0,8})$`)

// IndexTicketID keeps the index reader and the search receipt on the
// same query grammar. It never authorizes a live lookup.
func (q IssueQuery) IndexTicketID() string {
	if match := indexTicketQuery.FindStringSubmatch(strings.TrimSpace(q.Query)); match != nil && q.ID == "" {
		return match[1]
	}
	return ""
}

// Capture an invalid suffix instead of consuming a valid separator. The
// separator itself may introduce another ticket, as in "#12#34".
var ticketMention = regexp.MustCompile(`(?i)(?:工单(?:号)?[：:]?\s*|redmine\s*|/issues/|[#＃]\s*)([1-9][0-9]{0,8})([0-9a-z_.-]?)`)

// Only a whole trusted URL with an optional generic request counts as a
// bare reference. Never strip a product, restriction or another issue.
const issueCourtesy = `(?:请|麻烦)?(?:帮我|帮忙)?(?:查看|看看|看(?:一?下)?)(?:这个问题|这个工单|这张工单)?`
const trustedIssueURL = `https://dev\.koal\.com/issues/([1-9][0-9]{0,8})`

var (
	issueLink = regexp.MustCompile(`^\s*(?:` + issueCourtesy + `[\s，,：:]+)?` + trustedIssueURL +
		`(?:[\s，,。]+` + issueCourtesy + `[。！]?)?\s*$`)
	symptomIssueLink = regexp.MustCompile(`[，,。；;\n]\s*工单[：:]?\s*` + trustedIssueURL + `。?\s*$`)
	bareIssue        = regexp.MustCompile(`^(?:工单\s*)?[#＃][1-9][0-9]{0,8}$`)
	issueChange      = regexp.MustCompile(`取消|撤销|暂停|停止|不查|别查|不再|不用|不要|算了|换单|另.*单|不是|[＃#]`)
)

func (s *Service) canClarifyIssue(m ingress.Message) bool {
	return s.cfg.ComposeGuidance && s.cfg.Handbook == nil && s.cfg.ReadIssues != nil &&
		!m.Quoted && len(m.Images)+len(m.QuotedImages) == 0
}

func (prev conversation) pendingIssue(m ingress.Message) bool {
	return prev.pendingProduct(m) && bareIssue.MatchString(prev.Original) &&
		len(prev.Site)+len(prev.Facts)+len(prev.Question.Options) == 0
}

func (s *Service) issueProductQuestion(defaults []string) string {
	var candidates []string
	for _, product := range s.products() {
		if slices.Contains(defaults, product.ID) {
			candidates = append(candidates, strings.ToUpper(product.ID))
		}
	}
	const detail = "请回复产品名称和工单标题或问题简述，无需重发链接。可回复“产品列表”查看已接入的产品。"
	switch len(candidates) {
	case 0:
		return "暂无法确认工单涉及哪个产品。" + detail
	case 1:
		return "这张工单是否涉及 " + candidates[0] + "？" + detail
	default:
		return "请确认工单涉及的产品（" + strings.Join(candidates, "、") + "）。" + detail
	}
}

// Carry only the index reference. The reader still checks the current
// message independently before accessing a status, body or attachment.
func (p *modelInput) continuesIssue(m ingress.Message, prev conversation) bool {
	text := catalog.WithoutConfigExamples(m.Text)
	if !prev.pendingIssue(m) ||
		newTopic.MatchString(text) || ticketMention.MatchString(text) || issueChange.MatchString(text) ||
		issueLookupWithdrawn(m.Text) || strings.Contains(text, types.RedactedMemoryPlaceholder) || requestsHandoff(m) || len(p.Site) > 1 {
		return false
	}
	if len(p.Site) == 1 {
		return p.onlyProduct(p.Site[0].ProductID, m.Text)
	}
	return p.exactProduct(strings.TrimSpace(text)) != ""
}

const sameClause = `[^。？！?!，,；;\n]{0,36}`

const (
	issueDecline = `(?:不用|不要|不必|不需要|别|勿|禁止|无需|无须|不许|不能|不)\s*(?:再)?(?:去)?\s*`
	issueLookup  = `(?:查询|查看|查阅|查|看下|看看|看|访问|读取?|核对|打开)(?:一下)?\s*`
	issueStatus  = `(?:实时|当前|最新)?(?:状态|进度)`
	issueRef     = `(?:工单|(?:(?:这|那)一?[张个条]?|该|本)(?:工单|单子?))`
	issueCancel  = `(?:取消|撤销|暂停|停止)\s*(?:这次|本次|本轮)?`
	issueLocal   = `(?:本地|离线)\s*`
	issueIndex   = `(?:` + issueLocal + `的?(?:工单)?(?:索引|快照|缓存|记录|资料|结果)|索引)`
	issueEnd     = `了?\s*(?:[，,。？！?!；;\n]|$)`
	indexClosure = "仅凭本地索引无法确认工单是否关闭。"
	issueDetails = `(?:(?:正文和)?附件(?:\s+[a-zA-Z0-9_.-]+)?|正文)`
)

var (
	// An offline-only request permits the index despite a ban on live
	// access. It must never override a cancellation of the lookup itself.
	cancelLookup = regexp.MustCompile(issueCancel + `(?:工单|` + issueIndex + `)?` + issueLookup +
		`|` + issueDecline + `在?` + issueLocal + issueLookup +
		`|` + issueDecline + issueLookup + `(?:` + issueIndex + `|(?:` + issueRef + `\s*)?(?:[#＃]|/issues/)|(?:` + issueRef + `|它|单子?)?` + issueEnd + `)`)
	doNotQuery = regexp.MustCompile(`(?i)` + cancelLookup.String() + `|` + issueDecline +
		`(?:联网|(?:` + issueLookup + `)?(?:实时|在线|线上)?(?:` + issueRef + `|redmine|kws\b|[#＃]|/issues/)|` +
		issueLookup + `(?:它的?)?` + issueStatus + `)` +
		`|` + issueCancel + `(?:实时|在线|线上)(?:工单)?` + issueLookup +
		`|` + issueDecline + `(?:使用|用|调用|通过)\s*(?:kws|redmine)\b`)
	indexOnly = regexp.MustCompile(`(?:只|仅)(?:` + issueLookup + `)?` + sameClause + `(?:` + issueIndex + `|` + issueLocal + `(?:工单)?` + issueEnd + `)` +
		`|` + issueLocal + issueLookup + `|` + issueDecline + `(?:在线|线上|联网|实时)\s*` + issueLookup)
	statusRequest   = regexp.MustCompile(issueLookup + sameClause + issueStatus)
	declinedDetails = regexp.MustCompile(`(?:^|[，,。；;\n])\s*(?:` +
		issueDetails + `\s*(?:暂时|先)?` + issueDecline + issueLookup + `了?|` +
		`(?:请|先|暂时)?` + issueDecline + issueLookup + issueRef + `的?\s*` + issueDetails +
		`)\s*(?:[，,。？！?!；;]|$)`)
	doNotRead   = regexp.MustCompile(`不用|不要|不必|不许|不需|不能|勿|禁止|无需|无须|(?:不|别)\s*(?:再|去)?(?:看|读|查|下载|访问|分析|核对|打开)|(?:只|仅)` + sameClause + `(?:状态|进度)|(?:状态|进度)(?:即可|就行|就好)`)
	bodyRequest = regexp.MustCompile(`(?:` + issueLookup + `|分析|看一看)` + sameClause + `(?:正文|处理记录|工单内容|处理经过|工单详情|公开备注)`)
	fileRequest = regexp.MustCompile(`(?:` + issueLookup + `|分析|看一看)` + sameClause + `附件[\s：:「“]*([a-zA-Z0-9\p{Han}][a-zA-Z0-9\p{Han}_.-]{0,75}\.(?i:log|txt))(?:[\s」”，。？！、,?!]|$)`)
	textFiles   = regexp.MustCompile(`(?i)\.(?:log|txt)\b`)
	// A clarification may ask about the site, but it has no citation with
	// which to report a lookup, the contents of a file or a ticket status.
	issueSubject = regexp.MustCompile(`(?i)工单|redmine|[#＃]\s*\d|附件|正文|日志(?:显示|中有|里有)|处理记录|备注|` +
		`(?:^|[，,。；;\n])\s*(?:` + issueRef + `|它)?\s*已经?(?:关闭|解决|处理|受理|修复)` + issueEnd)
	issueClarification = regexp.MustCompile(issueSubject.String() + `|不存在|无权限|没有权限|` +
		`(?:已经?|未能?|无法|没能|成功)(?:查|核验|确认|读|下载|关闭|解决|修复|受理)`)
	issueClosure = regexp.MustCompile(`(?:是否|确定|确认|判断|工单|它)\s*(?:工单|它)?(?:已经?)?关闭(?:了吗?|吗|\s*[？?。]|$)`)
)

func singleTicket(message string) string {
	matches := ticketMention.FindAllStringSubmatch(message, 2)
	if len(matches) == 1 && matches[0][2] == "" {
		return matches[0][1]
	}
	return ""
}

// A separate "附件暂时不要查" clause can qualify an explicit status
// request. Apply the same qualification to a preliminary index search.
func issueStatusScope(message string) string {
	if statusRequest.MatchString(message) || indexOnly.MatchString(message) {
		return declinedDetails.ReplaceAllString(message, "。")
	}
	return message
}

func issueLookupWithdrawn(message string) bool {
	message = catalog.WithoutConfigExamples(message)
	scope := issueStatusScope(message)
	if indexOnly.MatchString(message) {
		return cancelLookup.MatchString(scope)
	}
	return doNotQuery.MatchString(scope)
}

// Tool parameters cannot request body or attachment access. Use only the
// current user's message, never an earlier turn, quote or model instruction.
func (q *IssueQuery) request(message string) {
	q.ReadBody, q.Attachment = false, ""
	// Example values cannot select another ticket, grant extra reads or
	// cancel the status and attachment requests outside the example.
	message = catalog.WithoutConfigExamples(message)
	status := issueStatusScope(message)
	q.Explicit = q.ID != "" && singleTicket(message) == q.ID && !doNotQuery.MatchString(status) && !indexOnly.MatchString(message)
	if !q.Explicit || status != message || doNotRead.MatchString(message) {
		return
	}
	q.ReadBody = bodyRequest.MatchString(message)
	if match := fileRequest.FindStringSubmatch(message); match != nil && len(textFiles.FindAllString(message, 2)) == 1 && !strings.Contains(match[1], "..") {
		q.Attachment = match[1]
	}
}

// A link beside an incident description is an index lead, not an explicit
// request for status or attachments. Never put it back into tools.message.
func (tools *turnTools) attachIssueIndex(p *modelInput, m ingress.Message, id string) {
	text := catalog.WithoutConfigExamples(m.Text)
	if id == "" || !tools.service.canClarifyIssue(m) || !tools.singleCurrentNSAG() ||
		p.Previous != nil || tools.site[0].Source != p.MessageRef || !p.onlyProduct("nsag", m.Text) ||
		strings.Count(text, types.RedactedMemoryPlaceholder) != 1 || issueLookupWithdrawn(m.Text) ||
		issueChange.MatchString(text) || ticketMention.MatchString(text) || requestsHandoff(m) {
		return
	}
	product, ok := catalog.Find(tools.service.cfg.Products, "nsag")
	if ok && slices.ContainsFunc(product.Resources, func(r catalog.Resource) bool {
		return r.Kind == "issue" && r.Ref == "nsag-redmine" && r.Scope.Covers(tools.site[0].Version)
	}) {
		tools.issueIndexID = id
		p.IssueIndexHint = "关联工单 nsag-redmine/" + id + "，仅供查本地索引。未查证实时状态、正文或附件。请继续处理现场现象。"
	}
}

// An index hit can answer a question about a specific ticket, including
// the bare number from a product clarification. Never authorize live
// access or issue a technical citation based on that match.
func (tools *turnTools) indexTicket() string {
	if tools.issueIndexID != "" {
		return tools.issueIndexID
	}
	text := catalog.WithoutConfigExamples(tools.message)
	if bareIssue.MatchString(tools.question) && !ticketMention.MatchString(text) {
		return singleTicket(tools.question)
	}
	return singleTicket(text)
}

func (tools *turnTools) unverifiedIssueQuestion(question string) bool {
	text := catalog.WithoutConfigExamples(tools.message)
	if ticketMention.MatchString(text) && issueLookupWithdrawn(tools.message) {
		return issueSubject.MatchString(question) || issueClosure.MatchString(text)
	}
	// Do not let the model present an example ticket as an actual lookup.
	return issueSubject.MatchString(question) && (tools.indexTicket() != "" ||
		text != tools.message && ticketMention.MatchString(tools.message))
}

// Keep recovery limited to status and index questions. Remove the one
// explicit ticket first, then require every remaining clause to be about
// that lookup. A separate technical question still needs an answer.
var issueStatusOnly = regexp.MustCompile(`(?i)^(?:[\s,，。；;：:？?!！]|NSAG|工单|请问?|麻烦|帮我|帮忙|的|能否?|能不能|是否|它|已经?|了|吗|怎么样|如何|是什么|现在|目前|只|仅|先|暂时|` +
	issueLookup + `|` + issueStatus + `|` + issueIndex + `|确认|` + issueClosure.String() + `|` + issueDecline + `(?:联网|线上|在线|实时))+$`)

var (
	issueDetailWords = regexp.MustCompile(issueDetails)
	issueCAOwner     = regexp.MustCompile(`(?i)\bCA\b\s*(?:[vV]?[0-9.]+\s*)?(?:的?\s*(?:工单|redmine|[#＃])|(?:与|和|、|及)\s*NSAG\b)`)
)

// Only let a dedicated group supply an omitted product for a standalone
// lookup. Unknown product names and unrelated questions must not disappear.
func standaloneIssueLookup(text string) bool {
	if issueLookupWithdrawn(text) {
		return false
	}
	scope := ticketMention.ReplaceAllString(text, "")
	scope = issueDetailWords.ReplaceAllString(scope, "")
	scope = issuePatch.ReplaceAllString(scope, "")
	return issueStatusOnly.MatchString(scope)
}

func (tools *turnTools) statusAfterFailure(m ingress.Message, p modelInput) string {
	text := catalog.WithoutConfigExamples(m.Text)
	if !tools.service.canClarifyIssue(m) || p.Previous != nil || requestsHandoff(m) || p.HandoffHint != "" ||
		m.ReplyToBot || m.QuotedID != "" || m.QuotedText != "" || len(p.Missing) != 0 ||
		!tools.singleCurrentNSAG() || tools.site[0].Source != tools.turn.ID || singleTicket(text) == "" ||
		issueLookupWithdrawn(m.Text) || !issueStatusOnly.MatchString(ticketMention.ReplaceAllString(text, "")) {
		return ""
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if !tools.closed || tools.nonIssueCall || !tools.called {
		return ""
	}
	return tools.issueReply
}

// A miss or a failed reader has a safe explanation, but cannot issue an
// evidence handle. A search must never replace a get_issue receipt,
// regardless of which request finished first.
func (tools *turnTools) rememberIssue(id, handle, note string, search bool) bool {
	if !tools.service.cfg.ComposeGuidance || id == "" || id != tools.indexTicket() {
		return false
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	// A late reader cannot change the receipt after the runtime has exited.
	if tools.closed || search && tools.issueReply != "" {
		return false
	}
	tools.issueReply = "工单 #" + id + " · " + note
	if handle != "" {
		if tools.issueNotices == nil {
			tools.issueNotices = make(map[string]bool)
		}
		tools.issueNotices[handle] = true
	}
	return true
}

func (tools *turnTools) issues(ctx context.Context, req mcp.CallToolRequest, product catalog.Product) (*mcp.CallToolResult, error) {
	read := tools.service.cfg.ReadIssues
	o, err := tools.site.Resolve(selection(req, ""))
	if read == nil || err != nil {
		return mcp.NewToolResultError("工单不可用或设备不明确"), nil
	}
	// Stop both lookup tools before selecting a reader. A withdrawal is
	// not an empty search result. Explicit offline requests still use the index.
	if product.ID == "nsag" && issueLookupWithdrawn(tools.message) {
		tools.activity("issue_status", "withdrawn")
		return mcp.NewToolResultError("用户已取消工单查询，本轮未读取工单。请按用户要求继续处理其他问题。"), nil
	}
	// Resolve accepts a product with no observations for ordinary manual
	// searches. A model-selected product cannot establish ticket ownership.
	text := catalog.WithoutConfigExamples(tools.message)
	if slices.ContainsFunc(tools.site, func(site catalog.Observation) bool { return site.ProductID != product.ID }) ||
		catalog.NamesOtherProduct(tools.service.cfg.Products, tools.message, product.ID) ||
		product.ID == "nsag" && (otherDiagnosticGateway.MatchString(text) || issueCAOwner.MatchString(text)) {
		return mcp.NewToolResultError("请先确认这张工单所属的产品，本轮未查询该产品的工单"), nil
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
		q.request(tools.message)
	} else {
		q.Query = sanitize(strings.TrimSpace(req.GetString("query", "")))
		if q.Query == "" || len(q.Query) > 4096 {
			return mcp.NewToolResultError("请指定检索内容"), nil
		}
	}
	rows := []Issue{}
	start, valid := readStart(req)
	if !valid {
		return mcp.NewToolResultError("起始位置须为正整数"), nil
	}
	limit := 20
	if product.ID == "nsag" && strings.Contains(q.Query, "-patch") {
		limit = 50
	}
	// Earlier projects can consume the offset, so check the requested
	// page before iterating over any of their results.
	var searchID string
	if start == 1 {
		searchID = q.IndexTicketID()
	}
	for _, r := range product.Resources {
		if r.Kind != "issue" || !r.Scope.Covers(o.Version) || project != "" && project != r.Ref {
			continue
		}
		q.Project = r.Ref
		nsag := q.ProductID == "nsag" && q.Project == "nsag-redmine"
		if nsag && o.Source == "" && !tools.issueDefault {
			return mcp.NewToolResultError("请先确认这张工单所属的产品，本轮未查询该产品的工单"), nil
		}
		var indexID string
		if nsag && !q.Explicit && tools.service.cfg.ComposeGuidance {
			indexID = tools.indexTicket()
		}
		named := nsag && q.ID != "" && (q.Explicit || q.ID == indexID)
		searched := searchID != "" && searchID == indexID
		local := named && !q.Explicit
		scoped := q
		if nsag && !scoped.scopePatch(tools.message) {
			return mcp.NewToolResultError("请按用户明确指定的完整补丁号核对工单目录"), nil
		}
		exactPatch := nsag && issuePatch.MatchString(scoped.Version)
		items, err := read(ctx, scoped)
		// A response to an exact lookup must not expose rows for a
		// different ticket or be mistaken for an empty index.
		if err != nil || searched && (len(items) > 1 || len(items) == 1 && items[0].ID != searchID) {
			if searched || local {
				tools.activity("issue_index", "unavailable")
				tools.rememberIssue(indexID, "", "本次未能完整查询本地索引，未核实实时状态、正文或附件。", searched)
			} else if named {
				tools.activity("issue_lookup", "unavailable")
				tools.rememberIssue(q.ID, "", "本次未能完整查询工单，无法核实状态、正文或附件。", false)
			}
			return mcp.NewToolResultError("未能完整查询工单"), nil
		}
		// A resolved product and a successful empty lookup say nothing
		// about live access. A reader returning another ID is not a miss.
		if len(items) == 0 && (searched || named) {
			id, stage, scope := indexID, "issue_index", "本地索引"
			if named && !local {
				id, stage, scope = q.ID, "issue_lookup", "当前可查范围"
			}
			miss := scope + "未匹配该工单，无法据此判断工单是否存在、实时状态或访问权限。"
			if exactPatch {
				miss = "本地补丁目录 " + scoped.Version + " 未匹配该工单，无法据此判断其他目录的收录情况或现场是否生效。"
			}
			tools.activity(stage, "no_match")
			tools.rememberIssue(id, "", miss, searched)
			if named {
				return mcp.NewToolResultError(miss), nil
			}
		} else if searched {
			tools.activity("issue_index", "matched")
		}
		for _, item := range items {
			if !issueID.MatchString(item.ID) || q.ID != "" && item.ID != q.ID {
				continue
			}
			if q.ID == "" && start > 1 {
				start--
				continue
			}
			if item.ID == indexID {
				note := "本地索引已匹配，未读取工单正文、附件或实时状态。"
				if exactPatch {
					note = "本地补丁目录 " + scoped.Version + " 已收录该工单，无法据此确认现场是否安装或生效。未读取工单正文、附件或实时状态。"
				}
				if issueClosure.MatchString(catalog.WithoutConfigExamples(tools.message)) {
					note = indexClosure + note
				}
				if tools.rememberIssue(item.ID, "", note, q.ID == "") {
					tools.activity("issue_status", "index_only")
				}
			}
			tools.issueReads(q, &item)
			item.ID = r.Ref + "/" + item.ID
			item.Summary = sanitize(item.Summary)
			if q.ID != "" {
				item.Details = sanitize(item.Details)
				if named && q.Explicit && tools.service.cfg.ComposeGuidance {
					// A status notice is rendered verbatim. It cannot answer a
					// product question or substantiate the resolution of a case.
					id := uuid.NewString()
					if !tools.rememberIssue(q.ID, id, item.Summary+"\n"+item.Details, false) {
						return mcp.NewToolResultError("请核对本轮需要查询的工单编号"), nil
					}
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
