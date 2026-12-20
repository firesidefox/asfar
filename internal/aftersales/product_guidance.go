package aftersales

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
)

type productQuestion struct {
	ID   string `json:"product_id"`
	Text string `json:"question"`
}

var (
	separateQuestions = regexp.MustCompile(`^(?:请|麻烦)?(?:分别|分开|各自)(?:看看|看一下|排查|核对|查一下|处理)?[：:，,\s]*`)
	questionBoundary  = regexp.MustCompile(`\s*(?:以及|和|与|[、，,。；;\n])\s*`)
	productOpening    = regexp.MustCompile(`^\*\*([a-zA-Z0-9_-]+)[ ：][^*\n]+\*\*`)
)

// A bare pair of names is not two independent incidents. Use the order
// of the clauses, since versioned observations may precede bare names.
func (tools *turnTools) productQuestions(p modelInput) []productQuestion {
	if len(tools.site) != 2 || tools.site[0].ProductID == tools.site[1].ProductID ||
		!separateQuestions.MatchString(tools.message) || tools.skipRecovery(p) {
		return nil
	}
	text := separateQuestions.ReplaceAllString(tools.message, "")
	parts := questionBoundary.Split(strings.TrimRight(text, "。！!？? \t\n"), 3)
	if len(parts) != 2 {
		return nil
	}
	var questions []productQuestion
	for _, part := range parts {
		for _, o := range tools.site {
			if o.Role != "current" || o.Source != tools.turn.ID || !p.onlyProduct(o.ProductID, part) {
				continue
			}
			product, ok := catalog.Find(tools.service.cfg.Products, o.ProductID)
			if !ok {
				return nil
			}
			names := append([]string{product.ID, product.Name}, product.Aliases...)
			prefix := 0
			for _, name := range names {
				if len(name) > prefix && len(part) >= len(name) && strings.EqualFold(part[:len(name)], name) {
					prefix = len(name)
				}
			}
			if prefix == 0 || strings.Trim(concreteValue.ReplaceAllString(part[prefix:], ""), " ：:") == "" {
				continue
			}
			questions = append(questions, productQuestion{ID: o.ProductID, Text: part})
		}
	}
	if len(questions) != 2 || questions[0].ID == questions[1].ID {
		return nil
	}
	return questions
}

// A product can use only its own opened originals. Restrict the input for
// any repair as well, so it cannot inherit another incident's observations.
func (tools *turnTools) productScope(q productQuestion, item codex.AnswerItem) *turnTools {
	o, err := tools.site.Resolve(catalog.Selection{ProductID: q.ID})
	if err != nil || !tools.searchOK[searchTarget{q.ID, o.ObjectRef}] || item.Kind != "guidance" ||
		len(item.EvidenceIDs) == 0 || len(item.EvidenceIDs) > maxRepairPassages {
		return nil
	}
	scoped := &turnTools{service: tools.service, turn: tools.turn, site: catalog.Observations{o},
		question: q.Text, message: q.Text, probe: currentProbe(q.Text, nil), evidence: map[string]citation{}}
	for _, id := range item.EvidenceIDs {
		c := tools.evidence[id]
		if c.product != q.ID || c.object != o.ObjectRef || c.role != "current" || !c.original ||
			c.item.SourceType != "document" || !c.item.Readable || c.item.ReviewStatus != "approved" ||
			c.item.ApplicableTo != tools.evidence[item.EvidenceIDs[0]].item.ApplicableTo || scoped.evidence[id].original {
			return nil
		}
		scoped.evidence[id] = c
	}
	return scoped
}

// Applied both to the first draft and to a corrected single-product reply.
func (tools *turnTools) productDraft(item codex.AnswerItem) (string, string) {
	id := tools.site[0].ProductID
	p := modelInput{Products: tools.service.products()}
	if !p.onlyProduct(id, item.Text) || strings.Contains(item.Text, "**来源**") {
		return "", "product_mismatch"
	}
	// The four letters of a product code alone cannot prove relevance.
	prose := quotedTitle.ReplaceAllString(inlineText(item.Text), " ")
	product, _ := catalog.Find(tools.service.cfg.Products, id)
	for _, name := range append([]string{product.Name, product.ID}, product.Aliases...) {
		if name != "" {
			prose = regexp.MustCompile("(?i)"+regexp.QuoteMeta(name)).ReplaceAllString(prose, " ")
		}
	}
	if borrowedProcedure.MatchString(prose) {
		return "", "product_mismatch"
	}
	// HTTP statuses and port numbers are not covered by the ordinary
	// version/hostname check. Resolve them only within this incident.
	numbers := standaloneNumber.FindAllString(tools.question, -1)
	for _, ref := range item.EvidenceIDs {
		c := tools.evidence[ref]
		if !c.original || !mentionsExcerpt(prose, c.item.Excerpt) {
			return "", "passage_not_used"
		}
		numbers = append(numbers, standaloneNumber.FindAllString(c.item.Excerpt, -1)...)
	}
	for _, n := range standaloneNumber.FindAllString(prose, -1) {
		if len(n) >= 3 && !slices.Contains(numbers, n) {
			return "", "unsupported_value"
		}
	}
	return tools.draftGuidance(item)
}

// Never repair disjoint drafts together. Record both citation sets once,
// only after both checks succeeded.
func (tools *turnTools) productGuidance(p modelInput, items []codex.AnswerItem) string {
	if len(items) != 2 {
		return ""
	}
	var bodies, ids []string
	for _, q := range p.ProductQuestions {
		i := slices.IndexFunc(items, func(item codex.AnswerItem) bool {
			m := productOpening.FindStringSubmatch(strings.TrimSpace(item.Text))
			return m != nil && strings.EqualFold(m[1], q.ID)
		})
		if i < 0 || len(ids)+len(items[i].EvidenceIDs) > maxRepairPassages {
			return ""
		}
		item := items[i]
		scoped := tools.productScope(q, item)
		if scoped == nil {
			return ""
		}
		body, reason := scoped.productDraft(item)
		if body == "" {
			tools.citations("guidance", reason, time.Time{}, item.EvidenceIDs)
			return ""
		}
		ids = append(ids, item.EvidenceIDs...)
		bodies = append(bodies, withoutImageHint(body))
	}
	body := strings.Join(bodies, "\n\n")
	if len(body) > 3000 {
		return ""
	}
	tools.citations("guidance", "accepted", time.Time{}, ids)
	return body
}

// The first section of a multi-product reply is not the last answer to
// either product. Keep both labelled sections, omitting server citations.
func previousGuidance(body string) string {
	var parts []string
	for _, section := range strings.Split(body, "〕\n\n") {
		text, _, _ := strings.Cut(section, "〔")
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n\n")
}
