package aftersales

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/aftersales/source"
	"github.com/mark3labs/mcp-go/mcp"
)

var reportedAlert = regexp.MustCompile(`(?:告警|报错|错误|提示)\s*[：:]\s*([^，,。！？?；;\n]{6,100})`)
var alertFailure = regexp.MustCompile(`阈值|超过|失败|异常|无法|超时|拒绝|错误|中断`)
var implementationIdentifier = regexp.MustCompile(`[A-Za-z][A-Za-z0-9]*(?:[-_‑–—][A-Za-z0-9]+){2,}`)
var identifierQuestion = regexp.MustCompile(`配置|设置|开启|选项|字段|哪里|在哪|支持|开关|默认`)
var interfaceModule = regexp.MustCompile(`(?i)(?:^|[-_])(?:console|frontend|web|ui)(?:$|[-_])`)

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
		if declinedRelease.MatchString(answer) {
			return false
		}
	}
	return q.Version != "" && catalog.Role(q.Role) == "current" && tools.releaseReader(p, m, q.Version, q.ObjectRef)
}

func (tools *turnTools) offerSourceVerification() bool {
	for _, p := range tools.service.cfg.Products {
		if !p.Enabled {
			continue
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
	observation, selectionErr := tools.site.Resolve(q)
	if selectionErr != nil {
		return mcp.NewToolResultError("请先确认当前设备版本"), nil
	}
	q.ObjectRef = observation.ObjectRef
	query := strings.TrimSpace(req.GetString("query", ""))
	if len([]rune(query)) < 2 || len([]rune(query)) > 128 || privacy.Text(query) != query {
		return mcp.NewToolResultError("请用具体技术标识或日志原文查询"), nil
	}
	tools.mu.Lock()
	reportedText := tools.question + "\n" + tools.message + "\n" + strings.Join(tools.answers, "\n")
	reported := strings.Contains(reportedText, query) || reportedImplementationIdentifier(reportedText, query)
	allowed := reported
	for _, c := range tools.evidence {
		if c.product == p.ID && c.role == q.Role && (q.ObjectRef == "" || c.object == q.ObjectRef) && strings.Contains(c.item.Excerpt, query) {
			allowed = true
			break
		}
	}
	tools.sourceCalls++
	calls := tools.sourceCalls
	tools.mu.Unlock()
	if !allowed || calls > 4 {
		return mcp.NewToolResultError("请使用本轮问题或已读取依据中的具体术语，避免全库盲查"), nil
	}
	var modules []catalog.Module
	if module != "" {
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
	for _, m := range modules {
		if ctx.Err() != nil || len(result) >= 4 {
			break
		}
		hits, err := tools.readVerificationSource(ctx, p, m, query)
		if err != nil {
			partial = true
			continue
		}
		for _, hit := range hits {
			if !hit.Valid() || hit.Excerpt == "" || len(result) >= 4 {
				continue
			}
			ev := retrieval.Evidence{ID: fmt.Sprintf("source/%s/%s/%d", m.CommitSHA, hit.File, hit.Line), SourceType: "source", Title: fmt.Sprintf("%s %s · %s 标准实现查证", strings.ToUpper(p.ID), q.Version, m.ModuleID), Excerpt: "文件：" + hit.File + "\n" + hit.Excerpt, SourceRef: fmt.Sprintf("%s/%s/%s/%s/%d", p.ID, m.ModuleID, m.CommitSHA, hit.File, hit.Line), SourceRevision: m.CommitSHA, ApplicableTo: q.Version, ReviewStatus: "source_verified", Readable: true}
			tools.mu.Lock()
			tools.retainOriginal(retrieval.Query{ProductID: p.ID, Version: q.Version, VersionRole: q.Role, ObjectRef: q.ObjectRef}, &ev)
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
		tools.mu.Lock()
		tools.rememberSourceMiss(query)
		tools.mu.Unlock()
		tools.activity("source_verify", "no_match")
		return toolJSON(map[string]any{"status": "no_match", "scope": "仅当前版本、已查模块和关键词；不能据此判断功能不存在"})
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
