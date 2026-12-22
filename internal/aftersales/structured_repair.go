package aftersales

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// A malformed SDK answer has no trustworthy list of citations. Rank only
// approved passages seen in this turn, and never infer which product,
// client, object or release the model meant if it looked at several.
func (tools *turnTools) recoveryCitations() []string {
	return tools.rankRecoveryCitations(false)
}

func (tools *turnTools) rankRecoveryCitations(originalsOnly bool) []string {
	ids, _ := tools.recoverySelection(originalsOnly, nil)
	return ids
}

// Keep refusal reasons separate from the retriever's hit count. A document
// can be readable while the combined selection is unsafe to recompose.
func (tools *turnTools) recoverySelection(originalsOnly bool, defaults []string) ([]string, string) {
	return tools.recoverySelectionFrom(originalsOnly, defaults, tools.evidence, false)
}

// A field turn may inspect several search routes before opening the useful
// originals. Search leads are not candidates for an interrupted answer.
func (tools *turnTools) fieldRecoverySelection(p modelInput) ([]string, string) {
	if !tools.fieldDirectEligible(p) || tools.clientLookup || len(tools.fieldHandoffs) != 0 {
		return nil, "mixed_context"
	}
	originals := make(map[string]citation)
	for id, c := range tools.evidence {
		if !c.original {
			continue
		}
		if !fieldOriginal(c) {
			return nil, "ineligible_source"
		}
		originals[id] = c
	}
	return tools.recoverySelectionFrom(true, p.Defaults, originals, true)
}

func (tools *turnTools) recoverySelectionFrom(originalsOnly bool, defaults []string, evidence map[string]citation, field bool) ([]string, string) {
	site := tools.site
	// Only a preloaded current-release probe can ignore the historical
	// role. Validate every passage below, including later tool results.
	if tools.probe != unspecified && tools.preloadQuery != "" && len(site) == 2 {
		if current, ok := probeDevice(site); ok {
			site = catalog.Observations{current}
			originalsOnly = true
		}
	}
	if tools.otherCall || len(site) > 1 || len(tools.facts) > 0 || len(tools.sources) > 0 || len(tools.issueNotices) > 0 || len(tools.history) > 0 {
		return nil, "mixed_context"
	}
	// Client searches can return historical leads with no usable page.
	// After such a lookup require an actual read, either from the one
	// named client or from its gateway's Git manual, never a blend.
	var client string
	if tools.clientLookup {
		client = singleClient(tools.clientContext())
		if client == "" || tools.probe != unspecified {
			return nil, "mixed_context"
		}
		if len(site) == 0 && len(defaults) == 1 && defaults[0] == "nsag" {
			// Compare against the default publication only. Do not infer
			// an observed device, version or role from the client name.
			site = catalog.Observations{{ProductID: "nsag"}}
		} else if !tools.singleCurrentNSAG() {
			return nil, "mixed_context"
		}
		originalsOnly = true
	}
	var first citation
	var implementationVersion string
	for _, c := range evidence {
		e := c.item
		switch {
		case e.Excerpt == "":
			return nil, "ineligible_source"
		case e.SourceType == "client":
			if client == "" || !c.original || !e.Readable || e.ReviewStatus != "client_guidance" || e.ApplicableTo != "client:"+client {
				return nil, "ineligible_source"
			}
		case (e.ReviewStatus == "source_verified" || e.ReviewStatus == "reference_verified") && c.original && e.Readable && e.SourceRevision != "":
			// A verified current-release implementation can complement the
			// manual during an isolated, tool-free structure repair.
		case e.ReviewStatus != "approved" || e.SourceType != "document":
			return nil, "ineligible_source"
		case tools.clientLookup && e.ApplicableTo != cmp.Or(site[0].Version, "all"):
			return nil, "mixed_scope"
		}
		if first.item.Excerpt == "" {
			first = c
		}
		if c.product != first.product || c.role != first.role || c.object != first.object ||
			(e.ApplicableTo != first.item.ApplicableTo && (!field || !composableScope(e, first.item))) {
			return nil, "mixed_scope"
		}
		if field && e.ReviewStatus == "source_verified" {
			if implementationVersion != "" && implementationVersion != e.ApplicableTo {
				return nil, "mixed_scope"
			}
			implementationVersion = e.ApplicableTo
		}
		if !e.Readable {
			// An ordinary published document can accompany Git hits. It
			// never grants a readable original. Limit the entire repair to
			// relevant originals already opened in this same scope.
			if !tools.singleCurrentNSAG() || c.original || e.DocumentID == "" || len(e.MatchedBy) == 0 || e.PageRef != "" || e.PassageRef != "" {
				return nil, "ineligible_source"
			}
			for _, route := range e.MatchedBy {
				if route != "keyword" && route != "vector" {
					return nil, "ineligible_source"
				}
			}
			originalsOnly = true
		}
	}
	var passages []retrieval.Passage
	byRank := make(map[string]string, len(evidence))
	for id, c := range evidence {
		if originalsOnly && !c.original {
			continue
		}
		e := c.item
		// PassageIndex uses the ID to break equal scores. Prefer an opened
		// search hit, then stable source and excerpt digests. Keep the exact
		// local handle for identity, never grant a citation by digest.
		key := fmt.Sprintf("%t:%s:%x:%s", !c.openedHit, c.sourceHash, sha256.Sum256([]byte(e.Excerpt)), id)
		byRank[key] = id
		passages = append(passages, retrieval.Passage{ID: key, Title: e.Title, Text: e.Excerpt})
	}
	if len(passages) == 0 {
		return nil, "no_passages"
	}
	for _, o := range site {
		if o.VersionStatus == "conflict" || o.ProductID != first.product ||
			tools.preloadQuery != "" && o.Version != first.item.ApplicableTo ||
			o.ObjectRef != first.object || catalog.Role(o.Role) != first.role {
			return nil, "site_mismatch"
		}
	}
	queries := []string{tools.message, tools.question, strings.Join(tools.answers, " ")}
	if tools.preloadQuery != "" {
		// A short observation need not repeat the manual's terminology.
		// Rank only this turn's eligible passages, with the same query
		// that located the opened original.
		queries = []string{tools.message, tools.preloadQuery, tools.question}
	}
	limit := maxRepairPassages
	port := tools.recoveryPort(first)
	if port != "" || first.product == "nsag" && first.role == "current" && managementAccess.MatchString(tools.question) {
		// Use the existing fusion window to keep an exact port definition
		// or an opened management hit.
		limit = 20
	}
	a, b := tools.listenerPair[0], tools.listenerPair[1]
	paired := port != "" && tools.evidence[a].original && tools.evidence[b].original &&
		hasPortRow(tools.evidence[a].item, port)
	if paired {
		queries = append(queries, "本机端口 "+port)
	} else if port == "" && tools.accessPair[0] != "" {
		a, b = tools.accessPair[0], tools.accessPair[1]
		paired = tools.evidence[a].original && tools.evidence[b].original
	}
	ranked := retrieval.NewPassageIndex(passages).Search(queries, limit)
	var ids []string
	retained := false
	if paired {
		// Keep the verified pair together if either passage ranks, without
		// expanding the repair budget or selecting a new scope.
		for _, hit := range ranked {
			if id := byRank[hit.ID]; id == a || id == b {
				ids, retained = []string{a, b}, true
				break
			}
		}
	}
	for _, hit := range ranked {
		id := byRank[hit.ID]
		if paired && (id == a || id == b) {
			continue
		}
		preferred := tools.evidence[id].openedHit
		if port != "" {
			preferred = hasPortRow(tools.evidence[id].item, port)
		}
		if len(ids) == maxRepairPassages {
			if retained {
				break
			}
			if preferred {
				ids[len(ids)-1] = id
				break
			}
			continue
		}
		ids = append(ids, id)
		retained = retained || preferred
	}
	if len(ids) == 0 {
		return nil, "no_ranked_match"
	}
	return ids, ""
}

func (tools *turnTools) singleCurrentNSAG() bool {
	if len(tools.site) != 1 || tools.probe != unspecified {
		return false
	}
	o := tools.site[0]
	return o.ProductID == "nsag" && catalog.Role(o.Role) == "current" && o.ObjectRef != "" && o.VersionStatus != "conflict"
}

// A well-formed but unissued handle cannot identify a passage. Discard
// the entire answer and select afresh only from originals already read.
// A document ID, a repair label or any other malformed value is ineligible.
// Called under tools.mu after the MCP server closes.
func (tools *turnTools) unissuedCitation(item codex.AnswerItem) bool {
	// An explicit client alone can be scoped by the group's one default.
	// recoverySelection checks that default before a new call is allowed.
	if item.Kind != "guidance" || !tools.singleCurrentNSAG() && !(tools.clientLookup && len(tools.site) == 0) {
		return false
	}
	missing := false
	for _, id := range item.EvidenceIDs {
		if _, ok := tools.evidence[id]; ok {
			continue
		}
		if len(id) != len("ev_000000000000000") || !passageHandle.MatchString(id) || tools.missingEvidenceReason(id) != "unknown_evidence" {
			return false
		}
		missing = true
	}
	return missing
}

// Return a candidate to the normal validation pipeline, not a deliverable.
// No tool can be invoked during the correction, including escalation.
func (tools *turnTools) recoverStructure(ctx context.Context, p modelInput, req codex.Input) (codex.Result, string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	return tools.rebuildAnswer(ctx, p, req, false)
}

// An incomplete model turn may leave independently read originals. Finish
// only from those passages, with a fresh tool-free request and citation IDs.
func (tools *turnTools) recoverTimedOutAnswer(ctx context.Context, p modelInput, req codex.Input) (codex.Result, string) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	res, failure := tools.rebuildAnswer(ctx, p, req, true)
	outcome := failure
	if outcome == "" {
		outcome = "valid_structure"
	}
	tools.activity("timeout_recovery", outcome)
	return res, failure
}

func (tools *turnTools) skipRecovery(p modelInput) bool {
	text := tools.question + "\n" + tools.message
	return len(p.Matters) > 0 || len(p.Missing) > 0 || tools.renewRef != "" || tools.handoffSummary != "" ||
		strings.Contains(text, "研发") || strings.Contains(text, "转研") || strings.Contains(diagnosticContent(text), "兼容") ||
		certificateIssuer.MatchString(text) && claimText.MatchString(text)
}

// Caller holds tools.mu. Neither the rejected draft nor its IDs are inputs.
func (tools *turnTools) rebuildAnswer(ctx context.Context, p modelInput, req codex.Input, originalsOnly bool) (codex.Result, string) {
	start := time.Now()
	outcome := "skipped"
	stage := "structure_repair"
	if originalsOnly {
		stage = "citation_repair"
	}
	defer func() {
		tools.service.observe(tools.turn, start, Diagnostic{Stage: stage, Outcome: outcome})
	}()
	if tools.skipRecovery(p) {
		return codex.Result{}, outcome
	}
	ids, reason := tools.recoverySelection(originalsOnly, p.Defaults)
	if len(ids) == 0 && originalsOnly && tools.fieldDirectEligible(p) {
		ids, reason = tools.fieldRecoverySelection(p)
	}
	if len(ids) == 0 {
		tools.activity("repair_scope", reason)
		outcome = "no_eligible_passages"
		return codex.Result{}, outcome
	}
	p.RepairHint = "仅根据本轮所附段落重新回答当前问题，返回一个 guidance。产品步骤以原文为准，现场部署只采用用户确认的情况。不要把资料里的设备数量、主备角色、版本或示例当成现场事实。"
	if p.Guide != "" && !slices.ContainsFunc(ids, func(id string) bool { return !fieldOriginal(tools.evidence[id]) }) {
		p.ReviewDraft = "本轮答复结构无效，请根据已打开的原文重新给出现场答复。"
	}
	if tools.evidence[ids[0]].item.SourceType == "client" {
		p.RepairHint += "客户端正文只用于该客户端的一般操作指导。网关版本不能证明客户端版本或兼容性。"
	}
	res, failure := tools.repairPublished(ctx, p, req, ids)
	outcome = failure
	if outcome == "" {
		outcome = "valid_structure"
	}
	return res, failure
}
