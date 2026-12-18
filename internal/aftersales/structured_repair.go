package aftersales

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
)

// A malformed SDK answer has no trustworthy list of citations. Rank only
// approved Git passages seen in this turn, and never infer which product,
// object or release the model meant if it looked at several.
func (tools *turnTools) recoveryCitations() []string {
	if tools.otherCall || len(tools.site) > 1 || len(tools.facts) > 0 || len(tools.sources) > 0 || len(tools.issueNotices) > 0 || len(tools.history) > 0 {
		return nil
	}
	var first citation
	var passages []retrieval.Passage
	byRank := make(map[string]string, len(tools.evidence))
	for id, c := range tools.evidence {
		e := c.item
		if !e.Readable || e.ReviewStatus != "approved" || e.SourceType != "document" || e.Excerpt == "" {
			return nil
		}
		if len(passages) == 0 {
			first = c
		}
		if c.product != first.product || c.role != first.role || c.object != first.object || e.ApplicableTo != first.item.ApplicableTo {
			return nil
		}
		// PassageIndex uses the ID to break equal scores. Prefer an opened
		// search hit, then stable source and excerpt digests. Keep the exact
		// local handle for identity, never grant a citation by digest.
		key := fmt.Sprintf("%t:%s:%x:%s", !c.openedHit, c.sourceHash, sha256.Sum256([]byte(e.Excerpt)), id)
		byRank[key] = id
		passages = append(passages, retrieval.Passage{ID: key, Title: e.Title, Text: e.Excerpt})
	}
	for _, o := range tools.site {
		if o.VersionStatus == "conflict" || o.ProductID != first.product ||
			o.ObjectRef != first.object || catalog.Role(o.Role) != first.role {
			return nil
		}
	}
	queries := []string{tools.message, tools.question, strings.Join(tools.answers, " ")}
	limit := maxRepairPassages
	if first.product == "nsag" && first.role == "current" && managementAccess.MatchString(tools.question) {
		// Use the existing fusion window to keep one relevant original
		// alongside general access guidance. Never add an unranked hit.
		limit = 20
	}
	var ids []string
	opened := false
	for _, hit := range retrieval.NewPassageIndex(passages).Search(queries, limit) {
		id := byRank[hit.ID]
		if len(ids) == maxRepairPassages {
			if opened {
				break
			}
			if tools.evidence[id].openedHit {
				ids[len(ids)-1] = id
				break
			}
			continue
		}
		ids = append(ids, id)
		opened = opened || tools.evidence[id].openedHit
	}
	return ids
}

// Return a candidate to the normal validation pipeline, not a deliverable.
// No tool can be invoked during the correction, including escalation.
func (tools *turnTools) recoverStructure(ctx context.Context, p modelInput, req codex.Input) (codex.Result, string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	start := time.Now()
	outcome := "skipped"
	defer func() {
		tools.service.observe(tools.turn, start, Diagnostic{Stage: "structure_repair", Outcome: outcome})
	}()
	text := tools.question + "\n" + tools.message
	if len(p.Matters) > 0 || len(p.Missing) > 0 || tools.renew || tools.handoffSummary != "" ||
		strings.Contains(text, "研发") || strings.Contains(text, "转研") || strings.Contains(diagnosticContent(text), "兼容") ||
		certificateIssuer.MatchString(text) && claimText.MatchString(text) {
		return codex.Result{}, outcome
	}
	ids := tools.recoveryCitations()
	if len(ids) == 0 {
		outcome = "no_eligible_passages"
		return codex.Result{}, outcome
	}
	p.RepairHint = "上次应答结构无效。仅根据本轮所附段落回答当前问题，返回一个 guidance。产品步骤以原文为准，现场部署只采用用户确认的情况。不要把资料里的设备数量、主备角色、版本或示例当成现场事实。"
	res, failure := tools.repairPublished(ctx, p, req, ids)
	outcome = failure
	if outcome == "" {
		outcome = "valid_structure"
	}
	return res, failure
}
