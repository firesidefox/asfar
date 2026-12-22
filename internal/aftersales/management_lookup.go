package aftersales

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

var remoteMaintenance = regexp.MustCompile(`(?:^|[，,。；;！？?\s]|换成|改为)(?:假如是|如果是|用于|需要|打算|想|从|在)?(?:远程|外地|异地)(?:实施(?:人员?)?|同事)?(?:临时)?(?:维护|运维|访问)`)
var accessHeading = regexp.MustCompile(`(?m)^ {0,3}#{1,6}[ \t]+`)

const managementRouteTerms = "远程运维 管理页面 L3VPN OneConnect 原管理地址"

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
	selected := tools.includeRankedPassage(ctx, q, r, managementRouteTerms, "management_lookup", func(hits []retrieval.Evidence) (*retrieval.Evidence, *retrieval.Evidence) {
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
	if selected == nil || selected.MatchStart < 1 || selected.DocumentID == "" {
		return nil
	}
	if q.Version == "" && needsAccessVersion(tools.site) && (remoteMaintenance.MatchString(inputs) || tools.openAccessProposal() || tools.intranetPreflight()) {
		// Open only the all-version recommendation. The linked configuration
		// page can belong to a specific release and must wait for a version.
		begin := time.Now()
		page, err := tools.service.cfg.Knowledge.ReadGitDocument(ctx, q, selected.DocumentID, selected.MatchStart)
		if err != nil || len(page.Passages) == 0 || page.Passages[0].ID != selected.ID ||
			!approvedNSAGDocument(q.ProductID, &page.Passages[0]) || page.Passages[0].ApplicableTo != "all" ||
			!strings.Contains(page.Passages[0].Excerpt, "远程运维优先受控管理通道") {
			tools.documentsRead("management_direction", "unavailable", begin, nil, 0, 0)
			return nil
		}
		tools.documentsRead("management_direction", "matched", begin, page.Passages[:1], 0, 0)
		return page.Passages[:1]
	}
	if !preferRemote || !accessAcceptance.MatchString(inputs) {
		return nil
	}
	return tools.managementProcedure(ctx, q, *selected)
}

func certificateProxyBoundary(text string) bool {
	return strings.Contains(text, "要求浏览器提交硬件 UKey 证书") &&
		strings.Contains(text, "HTTP 反向代理不能取得 UKey 私钥") &&
		strings.Contains(text, "透传整段 TLS") && strings.Contains(text, "直接完成证书握手")
}

// Called only alongside the one opened, all-version recommendation. A
// tunnel recommendation alone says nothing about the peer's TLS session.
func (tools *turnTools) managementAuthentication(ctx context.Context, q retrieval.Query, hits []retrieval.Evidence) *retrieval.Evidence {
	inputs := tools.question + "\n" + strings.Join(tools.answers, "\n")
	if !accessComparison(inputs) || !proxyCertificateQuestion(loginDenied.ReplaceAllString(inputs, "")) {
		return nil
	}
	begin := time.Now()
	find := func(h retrieval.Evidence) bool {
		return approvedNSAGDocument(q.ProductID, &h) && h.ApplicableTo == "all" &&
			h.DocumentID != "" && h.MatchStart > 0 && certificateProxyBoundary(h.Excerpt)
	}
	// Reuse an existing result when possible. A separate search for the
	// authentication condition keeps the original object and KB bindings.
	i := slices.IndexFunc(hits, find)
	if i < 0 {
		q.Query = "后端 HTTPS 管理端口 硬件 UKey TCP 透传"
		result, err := tools.service.cfg.Knowledge.Search(ctx, q)
		if err != nil || result.Status != "ok" || result.Verification != "clear" || result.NoEligibleSources {
			tools.documentsRead("management_authentication", "unavailable", begin, nil, 0, 0)
			return nil
		}
		hits = result.Evidence
		i = slices.IndexFunc(hits, find)
	}
	if i >= 0 {
		h := hits[i]
		page, err := tools.service.cfg.Knowledge.ReadGitDocument(ctx, q, h.DocumentID, h.MatchStart)
		if err == nil && len(page.Passages) > 0 && page.Passages[0].ID == h.ID && find(page.Passages[0]) {
			tools.documentsRead("management_authentication", "matched", begin, page.Passages[:1], 0, 0)
			return &page.Passages[0]
		}
	}
	tools.documentsRead("management_authentication", "no_exact_row", begin, nil, 0, 0)
	return nil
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
		tools.documentsRead("management_procedure", "unavailable", begin, nil, 0, 0)
		return nil
	}
	if !accessTunnel(page.Passages[0].Excerpt) {
		var target retrieval.RelatedDocument
		for _, link := range page.Related {
			if link.Start > 0 && strings.Contains(link.Anchor, "管理页面") && strings.Contains(strings.ToLower(link.Anchor), "l3vpn") {
				if target.DocumentID != "" {
					tools.documentsRead("management_procedure", "ambiguous", begin, nil, 0, 0)
					return nil
				}
				target = link
			}
		}
		if target.DocumentID == "" {
			tools.documentsRead("management_procedure", "no_link", begin, nil, 0, 0)
			return nil
		}
		page, err = engine.ReadGitDocument(ctx, q, target.DocumentID, target.Start)
		if err != nil {
			tools.documentsRead("management_procedure", "unavailable", begin, nil, 0, 0)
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
	tools.documentsRead("management_procedure", "incomplete", begin, nil, 0, 0)
	return nil
}

// The route and acceptance instructions must still be cited together,
// for the same installation and within the opened chapter.
func (tools *turnTools) accessSection(ids []string) string {
	steps := tools.accessSteps[:]
	if steps[0] == "" || !slices.Contains(ids, steps[0]) || !slices.Contains(ids, steps[1]) ||
		!tools.singleCurrentNSAG() || !strings.Contains(tools.question, "本机") ||
		!strings.Contains(tools.question, "临时") || !remoteMaintenance.MatchString(tools.question) ||
		!accessAcceptance.MatchString(tools.question) {
		return ""
	}
	o := tools.site[0]
	route, check := tools.evidence[steps[0]], tools.evidence[steps[1]]
	if o.VersionStatus != "confirmed" || o.Version == "" || !route.original || !check.original ||
		route.item.DocumentID == "" || route.item.DocumentID != check.item.DocumentID {
		return ""
	}
	for _, id := range ids {
		c := tools.evidence[id]
		if !approvedNSAGDocument(c.product, &c.item) || c.role != "current" || c.object != o.ObjectRef ||
			c.item.ApplicableTo != o.Version || c.item.DocumentID != route.item.DocumentID {
			return ""
		}
	}
	return accessHeading.Split(check.item.Excerpt, 2)[0]
}

const accessReturnEvidence = "同一台网关回访自身管理地址时，需要核对实际策略、路由、回包、管理监听和来源访问限制。"

func (tools *turnTools) includeAccessReturnCheck(text string, ids []string) string {
	if tools.accessSteps[0] == "" || !strings.Contains(text, "原管理地址") ||
		!strings.Contains(text, "L3VPN") || !strings.Contains(text, "管理员登录") ||
		strings.Contains(text, "回程") || strings.Contains(text, "回包") ||
		!strings.Contains(tools.accessSection(ids), accessReturnEvidence) {
		return text
	}
	return text + "\n\n若连接 VPN 后无法访问本机管理地址，请核对实际策略、路由和回程、管理监听及来源访问限制。"
}

// A structural repair and a content repair both spend the single rewrite.
// Discard the rejected prose. Keep only a direction or procedure still
// cited by the repaired answer and verified against current originals.
func (tools *turnTools) checkedAccessAfterRepair(p modelInput, item codex.AnswerItem, reason string) string {
	if len(item.EvidenceIDs) == 0 || (reason != "unverified_claim" && reason != "private_or_invalid" && reason != "management_access") {
		return ""
	}
	if tools.planningAccess(p) {
		if answer, ok := tools.accessDirection(item.EvidenceIDs, p.LastReply); ok {
			body, outcome := tools.publishedGuidance(answer)
			if body != "" {
				outcome = "accepted"
			}
			tools.citations("access_verification", outcome, time.Time{}, answer.EvidenceIDs)
			return body
		}
	}
	return tools.accessVerificationCheck(p, item.EvidenceIDs)
}

// Version-specific steps require both parts of the same procedure.
func (tools *turnTools) accessVerificationCheck(p modelInput, ids []string) string {
	section := tools.accessSection(ids)
	if section == "" || tools.skipRecovery(p) {
		return ""
	}
	steps := tools.accessSteps[:]
	route := tools.evidence[steps[0]]
	// Preserve the exact scope of the authorization and recovery condition.
	// A partial match or a later heading cannot supply the missing steps.
	const grant = "把目标 NSAG 的实际管理 IP 和 HTTPS 管理端口作为 VPN 资源，按运维用户或组最小范围授权。"
	const restore = "验证未通过且既有业务未受影响时，按原值恢复本次新增资源或授权"
	_, after, found := strings.Cut(section, "\n配置前保留可用的独立管理通道，按最小范围授权，记录本次资源和授权原值。用授权测试账号连接 VPN，打开实际管理地址并验证管理员登录。"+restore)
	if !found || !(strings.HasPrefix(after, "。") || strings.HasPrefix(after, "；")) ||
		!strings.Contains(strings.ReplaceAll(route.item.Excerpt, "**", ""), "远程运维接入（推荐优先）：在登录 OneConnect、建立 L3VPN 后使用原管理地址，"+grant) ||
		!strings.Contains(section, accessReturnEvidence) {
		return ""
	}
	login := "验证管理员登录"
	if strings.Contains(strings.ToLower(loginDenied.ReplaceAllString(tools.question, "")), "ukey") {
		login = "用 UKey 单独验证管理员登录"
	}
	text := "**临时维护本机管理台，优先通过 OneConnect 建立 L3VPN，访问原管理地址。**\n\n" +
		"1. 保留独立管理通道，记录本次资源和授权原值。" + grant + "\n" +
		"2. 用授权测试账号连接 VPN，打开原管理地址，" + login + "。\n" +
		"3. 若本机回访不通，核对策略、路由、回程、管理端口监听和来源访问限制。\n" +
		"4. " + restore + "。维护结束后收回临时权限。"
	body, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: text, EvidenceIDs: steps})
	if body != "" {
		reason = "accepted"
	}
	tools.citations("access_verification", reason, time.Time{}, steps)
	return body
}
