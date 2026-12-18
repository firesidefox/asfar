package aftersales

import (
	"cmp"
	"context"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
)

// A long description of the site can miss the access recommendation
// entirely. Keep the current product, release, object and publication.
func (tools *turnTools) includeManagementRoute(ctx context.Context, q retrieval.Query, r *retrieval.Result) {
	if q.ProductID != "nsag" || q.VersionRole != "current" || q.Purpose != "answer" || len(tools.site) > 1 ||
		tools.probe != unspecified || tools.displayProduct != "" || tools.service.cfg.Handbook != nil ||
		(r.Status != "empty" && r.Status != "ok") || r.NoEligibleSources || r.Verification != "clear" ||
		!managementAccess.MatchString(tools.question) {
		return
	}
	for _, o := range tools.site {
		if o.ProductID != q.ProductID || catalog.Role(o.Role) != "current" || o.ObjectRef != q.ObjectRef || o.Version != q.Version ||
			o.VersionStatus == "conflict" || o.Version != "" && o.VersionStatus != "confirmed" {
			return
		}
	}
	tools.includePassage(ctx, q, r, "远程运维 管理页面 L3VPN OneConnect 原管理地址", "management_lookup", func(hits []retrieval.Evidence) *retrieval.Evidence {
		for i := range hits {
			h := &hits[i]
			if !h.Readable || h.SourceType != "document" || h.ReviewStatus != "approved" || h.ApplicableTo != cmp.Or(q.Version, "all") {
				continue
			}
			if strings.Contains(h.Excerpt, "远程运维优先受控管理通道") ||
				q.Version != "" && strings.Contains(h.Excerpt, "建立 L3VPN 后使用原管理地址") && strings.Contains(h.Excerpt, "OneConnect") {
				return h
			}
		}
		return nil
	})
}
