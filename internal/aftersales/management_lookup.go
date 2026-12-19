package aftersales

import (
	"cmp"
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
)

var remoteMaintenance = regexp.MustCompile(`(?:^|[，,。；;！？?\s])(?:假如是|如果是|用于|需要|打算|想|从|在)?(?:远程|外地|异地)(?:实施(?:人员?)?)?(?:临时)?(?:维护|运维|访问)`)
var accessHeading = regexp.MustCompile(`(?m)^ {0,3}#{1,6}[ \t]+`)

// A long description of the site can miss the access recommendation
// entirely. Keep the current product, release, object and publication.
func (tools *turnTools) includeManagementRoute(ctx context.Context, q retrieval.Query, r *retrieval.Result) []retrieval.Evidence {
	if q.ProductID != "nsag" || q.VersionRole != "current" || q.Purpose != "answer" || len(tools.site) > 1 ||
		tools.probe != unspecified || tools.displayProduct != "" || tools.service.cfg.Handbook != nil ||
		(r.Status != "empty" && r.Status != "ok") || r.NoEligibleSources || r.Verification != "clear" ||
		!managementAccess.MatchString(tools.question) {
		return nil
	}
	for _, o := range tools.site {
		if o.ProductID != q.ProductID || catalog.Role(o.Role) != "current" || o.ObjectRef != q.ObjectRef || o.Version != q.Version ||
			o.VersionStatus == "conflict" || o.Version != "" && o.VersionStatus != "confirmed" {
			return nil
		}
	}
	inputs := tools.question + "\n" + strings.Join(tools.answers, "\n")
	preferRemote := q.Version != "" && q.ObjectRef != "" && len(tools.site) == 1 && remoteMaintenance.MatchString(inputs)
	selected := tools.includeRankedPassage(ctx, q, r, "远程运维 管理页面 L3VPN OneConnect 原管理地址", "management_lookup", func(hits []retrieval.Evidence) (*retrieval.Evidence, *retrieval.Evidence) {
		var general, navigation *retrieval.Evidence
		for i := range hits {
			h := &hits[i]
			if !h.Readable || h.SourceType != "document" || h.ReviewStatus != "approved" || h.ApplicableTo != cmp.Or(q.Version, "all") {
				continue
			}
			if q.Version != "" && accessTunnel(h.Excerpt) {
				return h, nil
			}
			if general == nil && strings.Contains(h.Excerpt, "远程运维优先受控管理通道") {
				if !preferRemote {
					return h, nil
				}
				general = h
			}
			if navigation == nil && preferRemote && accessAcceptance.MatchString(inputs) &&
				strings.Contains(h.Excerpt, "管理") && strings.Contains(h.Excerpt, "远程运维") && strings.Contains(h.Excerpt, "](") {
				navigation = h
			}
		}
		return nil, cmp.Or(general, navigation)
	})
	if selected == nil || !preferRemote || !accessAcceptance.MatchString(inputs) || selected.MatchStart < 1 || selected.DocumentID == "" {
		return nil
	}
	return tools.managementProcedure(ctx, q, *selected)
}

func accessTunnel(text string) bool {
	return strings.Contains(text, "建立 L3VPN 后使用原管理地址") && strings.Contains(text, "OneConnect")
}

func accessVerification(text string) bool {
	return strings.Contains(text, "验证管理员登录") && strings.Contains(text, "按原值恢复本次新增资源或授权") &&
		strings.Contains(text, "验证未通过且既有业务未受影响时")
}

// A search hit is a starting point, not a grant for adjacent steps. Read
// one page, optionally following one scoped heading, before the draft.
func (tools *turnTools) managementProcedure(ctx context.Context, q retrieval.Query, hit retrieval.Evidence) []retrieval.Evidence {
	begin := time.Now()
	engine := tools.service.cfg.Knowledge
	page, err := engine.ReadGitDocument(ctx, q, hit.DocumentID, hit.MatchStart)
	if err != nil || len(page.Passages) == 0 || page.Passages[0].ID != hit.ID {
		tools.activity("management_procedure", "unavailable")
		return nil
	}
	if !accessTunnel(page.Passages[0].Excerpt) {
		var target retrieval.RelatedDocument
		for _, link := range page.Related {
			if link.Start > 0 && strings.Contains(link.Anchor, "管理页面") && strings.Contains(strings.ToLower(link.Anchor), "l3vpn") {
				if target.DocumentID != "" {
					tools.activity("management_procedure", "ambiguous")
					return nil
				}
				target = link
			}
		}
		if target.DocumentID == "" {
			tools.activity("management_procedure", "no_link")
			return nil
		}
		page, err = engine.ReadGitDocument(ctx, q, target.DocumentID, target.Start)
		if err != nil {
			tools.activity("management_procedure", "unavailable")
			return nil
		}
	}
	var route *retrieval.Evidence
	for i := range page.Passages {
		part := &page.Passages[i]
		if !approvedNSAGDocument(q.ProductID, part) || part.ApplicableTo != q.Version {
			return nil
		}
		if route == nil && accessTunnel(part.Excerpt) {
			route = part
			continue
		}
		if route == nil {
			continue
		}
		// A later chapter can contain a different recovery procedure.
		// The next heading may also follow the last instruction in a chunk.
		section := accessHeading.Split(part.Excerpt, 2)
		if accessVerification(section[0]) {
			steps := []retrieval.Evidence{*route, *part}
			tools.documentsRead("management_procedure", "matched", begin, steps, 0, 0)
			return steps
		}
		if len(section) > 1 {
			break
		}
	}
	tools.activity("management_procedure", "incomplete")
	return nil
}
