package aftersales

import (
	"context"
	"fmt"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/aftersales/source"
	"github.com/mark3labs/mcp-go/mcp"
)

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
	m, err := tools.site.Source(p, q, module)
	if err != nil || module == "" || !tools.canVerifySource(p, q, m) {
		return mcp.NewToolResultError("当前版本没有已核实的对应源码快照"), nil
	}
	query := strings.TrimSpace(req.GetString("query", ""))
	if len([]rune(query)) < 2 || len([]rune(query)) > 128 || privacy.Text(query) != query {
		return mcp.NewToolResultError("请用具体技术标识或日志原文查询"), nil
	}
	tools.mu.Lock()
	allowed := strings.Contains(tools.question+"\n"+strings.Join(tools.answers, "\n"), query)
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
	var hits []source.ContextLocation
	for _, r := range p.Resources {
		if r.Kind != "repository" || r.SourceDisabled || r.Ref != m.RepositoryRef {
			continue
		}
		if r.GitURL != "" && tools.service.cfg.ProductSourceContext != nil {
			var sha string
			sha, hits, err = tools.service.cfg.ProductSourceContext(ctx, p.ID, r, m, query)
			if sha != m.CommitSHA {
				err = catalog.ErrSource
			}
		} else if r.GitURL == "" && tools.service.cfg.ReadSourceContext != nil {
			hits, err = tools.service.cfg.ReadSourceContext(ctx, m, query)
		} else {
			err = catalog.ErrSource
		}
		break
	}
	if err != nil {
		tools.activity("source_verify", "unavailable")
		return mcp.NewToolResultError("源码查证暂不可用，不能由此判断功能不存在"), nil
	}
	if len(hits) == 0 {
		tools.mu.Lock()
		tools.rememberSourceMiss(query)
		tools.mu.Unlock()
		tools.activity("source_verify", "no_match")
		return toolJSON(map[string]any{"status": "no_match", "scope": "仅当前版本、模块和关键词；不能据此判断功能不存在"})
	}
	var result []retrieval.Evidence
	tools.mu.Lock()
	defer tools.mu.Unlock()
	for _, hit := range hits {
		if !hit.Valid() || hit.Excerpt == "" {
			continue
		}
		ev := retrieval.Evidence{ID: fmt.Sprintf("source/%s/%s/%d", m.CommitSHA, hit.File, hit.Line), SourceType: "source", Title: fmt.Sprintf("%s %s · %s 标准实现查证", strings.ToUpper(p.ID), q.Version, module), Excerpt: hit.Excerpt, SourceRef: fmt.Sprintf("%s/%s/%s/%s/%d", p.ID, module, m.CommitSHA, hit.File, hit.Line), SourceRevision: m.CommitSHA, ApplicableTo: q.Version, ReviewStatus: "source_verified", Readable: true}
		tools.retainOriginal(retrieval.Query{ProductID: p.ID, Version: q.Version, VersionRole: q.Role, ObjectRef: q.ObjectRef}, &ev)
		ev.SourceRef = ""
		result = append(result, ev)
	}
	if len(result) == 0 {
		tools.rememberSourceMiss(query)
		tools.activity("source_verify", "no_match")
		return toolJSON(map[string]any{"status": "no_match", "scope": "当前版本和模块未取得可用源码上下文"})
	}
	tools.activity("source_verify", "read")
	return toolJSON(map[string]any{"status": "read", "evidence": result, "scope": "仅证明本版本标准实现；不证明现场安装、运行状态或根因；依据需与正式资料及现场证据核对"})
}

// Only unresolved terms supplied by the user are maintenance candidates.
// A miss in an implementation search is not a negative capability proof.
func (tools *turnTools) rememberSourceMiss(term string) {
	if len([]rune(term)) >= 4 && strings.Contains(tools.question, term) {
		tools.sourceMissTerms = append(tools.sourceMissTerms, term)
	}
}

func (tools *turnTools) unresolvedSourceTerm() string {
	completed := false
	for _, ok := range tools.searchOK {
		completed = completed || ok
	}
	if !completed {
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
