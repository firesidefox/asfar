package aftersales

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/aftersales/source"
	"github.com/mark3labs/mcp-go/mcp"
)

var reportedAlert = regexp.MustCompile(`(?:告警|报错|错误|提示)\s*[：:]\s*([^，,。！？?；;\n]{6,100})`)
var alertFailure = regexp.MustCompile(`阈值|超过|失败|异常|无法|超时|拒绝|错误|中断`)
var implementationIdentifier = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*(?:[-_‑–—][A-Za-z0-9]+){2,}`)
var identifierQuestion = regexp.MustCompile(`配置|设置|开启|选项|字段|哪里|在哪|支持|开关|默认`)
var interfaceModule = regexp.MustCompile(`(?i)(?:^|[-_])(?:console|frontend|web|ui)(?:$|[-_])`)
var dynamicAlertValue = regexp.MustCompile(`[:：]\s*[0-9]+[^\n]*$`)

// Diagnostic messages often append a measured value at runtime. Search the
// fixed original wording so it can match the string in the implementation.
func fixedSourceTerm(query string) string {
	term := strings.TrimSpace(query)
	if alertFailure.MatchString(term) {
		fixed := strings.TrimSpace(dynamicAlertValue.ReplaceAllString(term, ""))
		if len([]rune(fixed)) >= 6 {
			return fixed
		}
	}
	return term
}

// The model sometimes supplies several error fragments separated by spaces.
// Try the full literal first, then at most two individual useful literals
// within the same selected reference module. This is not a wider repo search.
func referenceSourceTerms(query string) []string {
	terms := []string{query}
	for _, term := range strings.Fields(query) {
		if len(terms) == 3 {
			break
		}
		if len([]rune(term)) < 4 || slices.Contains(terms, term) || privacy.Text(term) != term {
			continue
		}
		terms = append(terms, term)
	}
	return terms
}

func implementationSpelling(s string) string {
	return strings.ToLower(strings.NewReplacer("-", "_", "‑", "_", "–", "_", "—", "_").Replace(s))
}

func reportedImplementationIdentifier(message, query string) bool {
	if !implementationIdentifier.MatchString(query) {
		return false
	}
	return slices.ContainsFunc(implementationIdentifier.FindAllString(message, -1), func(term string) bool {
		return implementationSpelling(term) == implementationSpelling(query)
	})
}

// When the operator supplies an exact installed release and a distinctive
// alert, locate its implementation before the model can confuse it with a
// nearby document topic. This is a read-only, bounded source lookup and the
// answer can still supplement it with the product manual.
func (tools *turnTools) preloadFieldAlert(ctx context.Context, p *modelInput) {
	if p.Guide == "" || p.HandoffHint != "" || p.ProbeBrief || len(p.Site) != 1 || !tools.offerSourceVerification() {
		return
	}
	match := reportedAlert.FindStringSubmatch(p.Message)
	var query string
	if len(match) == 2 && alertFailure.MatchString(match[1]) {
		query = strings.TrimSpace(match[1])
	} else if identifierQuestion.MatchString(p.Message) {
		query = implementationSpelling(implementationIdentifier.FindString(p.Message))
	}
	if query == "" {
		return
	}
	o := p.Site[0]
	product, ok := catalog.Find(tools.service.cfg.Products, o.ProductID)
	if !ok || o.Version == "" || o.Role != "current" {
		return
	}
	var req mcp.CallToolRequest
	req.Params.Arguments = map[string]any{"query": query}
	result, err := tools.verifySource(ctx, req, product, catalog.Selection{ProductID: o.ProductID, Version: o.Version, Role: o.Role, ObjectRef: o.ObjectRef})
	if err != nil || result == nil || result.IsError {
		return
	}
	var ids []string
	for id, c := range tools.evidence {
		if c.original && c.item.ReviewStatus == "source_verified" && c.product == o.ProductID && c.object == o.ObjectRef && c.item.ApplicableTo == o.Version {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		c := tools.evidence[id]
		p.Manual = append(p.Manual, manualSection{ID: id, Title: c.item.Title, Text: c.item.Excerpt})
	}
	if len(ids) != 0 {
		tools.activity("alert_source", "opened")
	}
}

// Implementation verification is independent of a request to show a source
// location. It still requires the unique confirmed current release and an
// explicitly configured read-only repository with a fixed module commit.
func (tools *turnTools) canVerifySource(p catalog.Product, q catalog.Selection, m catalog.Module) bool {
	if tools.service.cfg.ReadSourceContext == nil && tools.service.cfg.ProductSourceContext == nil {
		return false
	}
	for answer := range tools.sourceInstructions() {
		if declinedRelease.MatchString(answer) || manualOnly.MatchString(answer) || declinedSource.MatchString(excludedModule.ReplaceAllString(answer, " ")) {
			return false
		}
	}
	return q.Version != "" && catalog.Role(q.Role) == "current" && tools.releaseReader(p, m, q.Version, q.ObjectRef)
}

// The catalog can answer a standard-release question even when the installed
// version is unknown. A reference query cannot create an observation, select
// a different device, or override a version already reported by the user.
func (tools *turnTools) referenceRelease(p catalog.Product, q catalog.Selection) (catalog.Version, catalog.Observation, bool) {
	if !tools.fieldWorkflow || tools.fieldProduct != p.ID || catalog.Role(q.Role) != "current" || q.Version == "" || len(tools.site) > 1 {
		return catalog.Version{}, catalog.Observation{}, false
	}
	selection := q
	selection.Version = ""
	o, err := tools.site.Resolve(selection)
	if err != nil || o.Version != "" || o.VersionStatus == "conflict" {
		return catalog.Version{}, catalog.Observation{}, false
	}
	var found catalog.Version
	for _, v := range p.Versions {
		if v.Version != q.Version || v.Status == "draft" || v.ID == "" || len(v.Modules) == 0 {
			continue
		}
		if found.ID != "" {
			return catalog.Version{}, catalog.Observation{}, false
		}
		found = v
	}
	return found, o, found.ID != ""
}

func (tools *turnTools) offerSourceVerification() bool {
	for _, p := range tools.service.cfg.Products {
		if !p.Enabled {
			continue
		}
		for _, v := range p.Versions {
			q := catalog.Selection{ProductID: p.ID, Version: v.Version, Role: "current"}
			if release, o, ok := tools.referenceRelease(p, q); ok {
				q.ObjectRef = o.ObjectRef
				if slices.ContainsFunc(release.Modules, func(m catalog.Module) bool { return tools.canVerifySource(p, q, m) }) {
					return true
				}
			}
		}
		for _, o := range tools.site {
			if o.ProductID != p.ID || o.Role != "current" || o.VersionStatus != "confirmed" {
				continue
			}
			q := catalog.Selection{ProductID: p.ID, Version: o.Version, Role: o.Role, ObjectRef: o.ObjectRef}
			if v, ok := o.Release(p); ok {
				for _, m := range v.Modules {
					if tools.canVerifySource(p, q, m) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (tools *turnTools) verifySource(ctx context.Context, req mcp.CallToolRequest, p catalog.Product, q catalog.Selection) (*mcp.CallToolResult, error) {
	module := req.GetString("module_id", "")
	standardReference := req.GetBool("standard_reference", false)
	var observation catalog.Observation
	var release catalog.Version
	if standardReference {
		var ok bool
		release, observation, ok = tools.referenceRelease(p, q)
		if !ok || module == "" {
			return mcp.NewToolResultError("只能在现场版本未知时选择已登记的标准参考版本和明确模块"), nil
		}
	} else {
		var selectionErr error
		observation, selectionErr = tools.site.Resolve(q)
		if selectionErr != nil {
			return mcp.NewToolResultError("请先确认当前设备版本"), nil
		}
	}
	q.ObjectRef = observation.ObjectRef
	query := fixedSourceTerm(req.GetString("query", ""))
	if len([]rune(query)) < 2 || len([]rune(query)) > 128 || privacy.Text(query) != query {
		return mcp.NewToolResultError("请用具体技术标识或日志原文查询"), nil
	}
	tools.mu.Lock()
	reportedText := tools.question + "\n" + tools.message + "\n" + strings.Join(tools.answers, "\n")
	reported := strings.Contains(reportedText, query) || reportedImplementationIdentifier(reportedText, query)
	// A selected product/module/release already bounds a read-only source
	// query. Let the field agent investigate the relevant implementation
	// identifier or UI label even if the operator did not know its name.
	fieldModule := tools.fieldWorkflow && tools.fieldProduct == p.ID && module != ""
	allowed := reported || fieldModule && len([]rune(query)) >= 4
	for _, c := range tools.evidence {
		if c.product == p.ID && c.role == q.Role && (q.ObjectRef == "" || c.object == q.ObjectRef) && strings.Contains(c.item.Excerpt, query) {
			allowed = true
			break
		}
	}
	tools.sourceCalls++
	calls := tools.sourceCalls
	tools.mu.Unlock()
	limit := 4
	if fieldModule {
		limit = 6
	}
	if !allowed || calls > limit {
		return mcp.NewToolResultError("请使用明确模块及具体字段、接口或错误原文，避免全库盲查"), nil
	}
	var modules []catalog.Module
	if standardReference {
		for _, m := range release.Modules {
			if m.ModuleID == module && tools.canVerifySource(p, q, m) {
				modules = append(modules, m)
			}
		}
	} else if module != "" {
		m, err := tools.site.Source(p, q, module)
		if err == nil && tools.canVerifySource(p, q, m) {
			modules = append(modules, m)
		}
	} else if reported && len([]rune(query)) >= 6 {
		// A literal alert can originate in a different component than the
		// one named by the user. Search the release's configured modules once
		// for that precise report rather than guessing the owning module.
		if v, ok := observation.Release(p); ok {
			for _, m := range v.Modules {
				if tools.canVerifySource(p, q, m) {
					modules = append(modules, m)
				}
			}
		}
	}
	if len(modules) == 0 {
		return mcp.NewToolResultError("当前版本没有可查证的对应源码；模块未知时请使用现场完整报错原文"), nil
	}
	if module == "" && reportedImplementationIdentifier(reportedText, query) && identifierQuestion.MatchString(reportedText) {
		// For an explicitly named configuration field, inspect its UI
		// implementation before backend defaults and forwarding behavior.
		slices.SortStableFunc(modules, func(a, b catalog.Module) int {
			switch {
			case interfaceModule.MatchString(a.ModuleID) && !interfaceModule.MatchString(b.ModuleID):
				return -1
			case !interfaceModule.MatchString(a.ModuleID) && interfaceModule.MatchString(b.ModuleID):
				return 1
			default:
				return 0
			}
		})
	}
	if module == "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
	}
	var result []retrieval.Evidence
	partial := false
	terms := []string{query}
	if standardReference {
		terms = referenceSourceTerms(query)
	}
	for _, m := range modules {
		if ctx.Err() != nil || len(result) >= 4 {
			break
		}
		var hits []source.ContextLocation
		var err error
		for _, term := range terms {
			hits, err = tools.readVerificationSource(ctx, p, m, term)
			if err != nil || len(hits) > 0 || ctx.Err() != nil {
				break
			}
		}
		if err != nil {
			partial = true
			continue
		}
		for _, hit := range hits {
			if !hit.Valid() || hit.Excerpt == "" || len(result) >= 4 {
				continue
			}
			ev := retrieval.Evidence{ID: fmt.Sprintf("source/%s/%s/%d", m.CommitSHA, hit.File, hit.Line), SourceType: "source", Title: fmt.Sprintf("%s %s · %s 标准实现查证", strings.ToUpper(p.ID), q.Version, m.ModuleID), Excerpt: "文件：" + hit.File + "\n" + hit.Excerpt, SourceRef: fmt.Sprintf("%s/%s/%s/%s/%d", p.ID, m.ModuleID, m.CommitSHA, hit.File, hit.Line), SourceRevision: m.CommitSHA, ApplicableTo: q.Version, ReviewStatus: "source_verified", Readable: true}
			if standardReference {
				ev.Title += "（参考版本）"
				ev.Excerpt = "标准参考版本 " + q.Version + "，现场版本未确认。\n" + ev.Excerpt
			}
			tools.mu.Lock()
			tools.retainOriginal(retrieval.Query{ProductID: p.ID, Version: q.Version, VersionRole: q.Role, ObjectRef: q.ObjectRef}, &ev)
			if standardReference {
				c := tools.evidence[ev.ID]
				c.standardReference = true
				tools.evidence[ev.ID] = c
			}
			tools.mu.Unlock()
			ev.SourceRef = ""
			result = append(result, ev)
		}
	}
	if len(result) == 0 {
		if partial || ctx.Err() != nil {
			tools.activity("source_verify", "unavailable")
			return mcp.NewToolResultError("源码查证部分不可用，不能由此判断功能不存在"), nil
		}
		if standardReference {
			tools.activity("source_verify", "reference_no_match")
			return toolJSON(map[string]any{"status": "no_match", "scope": "仅所选参考发布版本、模块和关键词未命中。请核对短的固定错误原文、接口路径或配置字段，省略动态数值与标点；不能由此断言现场能力或限制。"})
		}
		tools.mu.Lock()
		tools.rememberSourceMiss(query)
		tools.mu.Unlock()
		tools.activity("source_verify", "no_match")
		return toolJSON(map[string]any{"status": "no_match", "scope": "仅当前版本、已查模块和关键词；不能据此判断功能不存在"})
	}
	if standardReference {
		tools.activity("source_verify", "reference_read")
		return toolJSON(map[string]any{"status": "read", "evidence": result, "scope": "仅供指定标准参考版本使用，现场版本尚未确认；需要明确参考版本及适用条件，不得断言现场已安装或具有该配置。"})
	}
	tools.activity("source_verify", "read")
	return toolJSON(map[string]any{"status": "read", "evidence": result, "scope": "仅证明本版本标准实现；不证明现场安装、运行状态或根因；依据需与正式资料及现场证据核对"})
}

func (tools *turnTools) readVerificationSource(ctx context.Context, p catalog.Product, m catalog.Module, query string) ([]source.ContextLocation, error) {
	for _, r := range p.Resources {
		if r.Kind != "repository" || r.SourceDisabled || r.Ref != m.RepositoryRef {
			continue
		}
		if r.GitURL != "" && tools.service.cfg.ProductSourceContext != nil {
			sha, hits, err := tools.service.cfg.ProductSourceContext(ctx, p.ID, r, m, query)
			if sha != m.CommitSHA {
				err = catalog.ErrSource
			}
			return hits, err
		} else if r.GitURL == "" && tools.service.cfg.ReadSourceContext != nil {
			return tools.service.cfg.ReadSourceContext(ctx, m, query)
		}
	}
	return nil, catalog.ErrSource
}

// Only unresolved terms supplied by the user are maintenance candidates.
// A miss in an implementation search is not a negative capability proof.
func (tools *turnTools) rememberSourceMiss(term string) {
	if len([]rune(term)) >= 4 && strings.Contains(tools.question, term) {
		tools.sourceMissTerms = append(tools.sourceMissTerms, term)
	}
}

func (tools *turnTools) unresolvedSourceTerm() string {
	if !tools.knowledgeChecked {
		return ""
	}
	for _, term := range tools.sourceMissTerms {
		matched := false
		for _, c := range tools.evidence {
			if strings.Contains(c.item.Excerpt, term) {
				matched = true
				break
			}
		}
		if !matched {
			return term
		}
	}
	return ""
}
