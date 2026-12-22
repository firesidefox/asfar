package aftersales

import (
	"context"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
)

// Probe only questions covered by the complete checklist or access intake.
// A missing row must leave the agent's lookup budget and citation grants
// intact. In particular, do not copy the locks or share the evidence map.
func (tools *turnTools) directPlanningCheck(ctx context.Context, p modelInput, inputs string) (string, int) {
	if tools.service.cfg.Knowledge == nil || !tools.singleCurrentNSAG() || tools.skipRecovery(p) {
		return "", 0
	}
	access := tools.directAccessPlan(p)
	inventory := p.standbyInventory() && p.Previous.Original == tools.question &&
		len(tools.answers) == 1 && tools.answers[0] == tools.message
	if !access && !inventory && !(p.Previous == nil && tools.directDeploymentPlan(p)) {
		return "", 0
	}
	pre := turnTools{
		service: tools.service, turn: tools.turn, site: tools.site, question: tools.question,
		message: tools.message, answers: tools.answers, evidence: make(map[string]citation),
	}
	if inventory {
		// Read the new question against a fresh page, retaining both turns
		// in inputs for the usual exclusions and publication checks.
		pre.question = pre.message
	}
	body, _, link := pre.planFromOriginals(ctx, p, inputs)
	return body, link
}

// Called before running the model or after its tools have closed. Never
// combine a partial model answer or earlier tool grants with a fresh plan.
func (tools *turnTools) planFromOriginals(ctx context.Context, p modelInput, inputs string) (string, string, int) {
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if tools.called || tools.service.cfg.Knowledge == nil || !tools.singleCurrentNSAG() || len(p.Manual) != 0 ||
		tools.skipRecovery(p) || !p.onlyProduct("nsag", inputs) || otherDiagnosticGateway.MatchString(inputs) ||
		sourceRequest.MatchString(inputs) || ticketMention.MatchString(inputs) || strings.Contains(inputs, "工单") ||
		tools.service.current(ctx, tools.turn) != nil || !tools.service.publicationCurrent(ctx) {
		return "", "", 0
	}
	if (p.Previous == nil && tools.standbyPlanning() || p.Previous != nil && tools.directDeploymentPlan(p)) &&
		!alreadyJoined.MatchString(inputs) && !standbyExtra.MatchString(inputs) {
		body, link := tools.readStandbyPlan(ctx, p)
		return body, "deployment_check", link
	}
	if needsAccessVersion(tools.site) && tools.accessPlanSupported(p) {
		return tools.readAccessPlan(ctx, p), "access_intake", 0
	}
	return "", "", 0
}

func (tools *turnTools) readStandbyPlan(ctx context.Context, p modelInput) (string, int) {
	q := tools.knowledgeQuery(tools.site[0], "answer", standbyPlanTerms)
	match := func(q retrieval.Query, h *retrieval.Evidence) bool {
		return approvedNSAGDocument(q.ProductID, h) && h.ApplicableTo == q.Version &&
			strings.Contains(h.Excerpt, "热备模式") && strings.Contains(h.Excerpt, "首次组建")
	}
	id := tools.preloadPage(ctx, &p, q, "deployment_lookup", match, func(doc retrieval.DocumentPage) []retrieval.Evidence {
		// The interface row can be on the next page of the same chapter.
		for _, part := range doc.Passages {
			for row := range strings.SplitSeq(part.Excerpt, "\n") {
				if !standbyRole.MatchString(strings.TrimSpace(inlineText(row))) {
					continue
				}
				if extra := tools.nextInterface(ctx, q, part.DocumentID, doc, strings.TrimSpace(row)); extra != nil {
					return append(doc.Passages, *extra)
				}
				return doc.Passages
			}
		}
		return nil
	})
	if id == "" {
		return "", 0
	}
	return tools.checkedStandbyPlan([]string{id}, "")
}

func (tools *turnTools) readAccessPlan(ctx context.Context, p modelInput) string {
	q := tools.knowledgeQuery(tools.site[0], "answer", managementRouteTerms)
	id := tools.preloadOriginal(ctx, &p, q, "management_lookup", func(q retrieval.Query, h *retrieval.Evidence) bool {
		return approvedNSAGDocument(q.ProductID, h) && h.ApplicableTo == "all" && strings.Contains(h.Excerpt, "远程运维优先受控管理通道")
	}, "")
	if id == "" {
		return ""
	}
	ids := []string{id}
	if keyAccessComparison(tools.message) {
		auth := tools.managementAuthentication(ctx, q, nil)
		if auth == nil || tools.service.current(ctx, tools.turn) != nil || !tools.service.publicationCurrent(ctx) {
			return ""
		}
		tools.retainOriginal(q, auth)
		ids = append(ids, auth.ID)
	}
	return tools.accessIntake(p, ids)
}
