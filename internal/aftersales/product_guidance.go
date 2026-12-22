package aftersales

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

type productQuestion struct {
	ID   string `json:"product_id"`
	Text string `json:"question"`
}

var (
	separateQuestions    = regexp.MustCompile(`^(?:请|麻烦)?(?:分别|分开|各自)(?:看看|看一下|排查|核对|查一下|处理)?[：:，,\s]*`)
	questionBoundary     = regexp.MustCompile(`\s*(?:以及|和|与|[、，,。；;\n])\s*`)
	productOpening       = regexp.MustCompile(`^\*\*([a-zA-Z0-9_-]+)[ ：][^*\n]+\*\*`)
	productErrorQuestion = regexp.MustCompile(`错误(?:提示|信息|代码|码|原文)|报错(?:提示|信息|内容|原文)|状态码`)
	productErrorAnswer   = regexp.MustCompile(`(?i)^(?:(报错|错误(?:码|代码|提示)?|返回|提示)\s*[是为:：]?\s*)?(?:E[0-9]{3,6}|HTTP\s*[45][0-9]{2}|([45][0-9]{2}))[。.!！]?$`)
	productTimeQuestion  = regexp.MustCompile(`时间|什么时候|几点|何时`)
)

func productPrefix(product catalog.Product, text string) int {
	prefix := 0
	for _, name := range append([]string{product.ID, product.Name}, product.Aliases...) {
		if len(name) > prefix && len(text) >= len(name) && strings.EqualFold(text[:len(name)], name) {
			prefix = len(name)
		}
	}
	return prefix
}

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
			prefix := productPrefix(product, part)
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

// Do not turn a shared symptom into two unrelated incidents, or silently
// drop one of the products when no independent clauses could be identified.
func (tools *turnTools) needsProductSplit(p modelInput) bool {
	return len(p.ProductQuestions) == 0 && len(tools.site) == 2 && tools.site[0].ProductID != tools.site[1].ProductID &&
		separateQuestions.MatchString(tools.message) && !tools.clientLookup && !tools.skipRecovery(p)
}

func (tools *turnTools) failedQuestion(p modelInput) *productQuestion {
	if len(p.ProductQuestions) != 2 {
		return nil
	}
	failed := tools.failedProducts()
	if len(failed) != 1 {
		return nil
	}
	for i := range p.ProductQuestions {
		if p.ProductQuestions[i].ID == failed[0] {
			return &p.ProductQuestions[i]
		}
	}
	return nil
}

// The question may identify which product was requested, but it can never
// establish its version or supply a new observation for retrieval.
func namesFailedProduct(products []catalog.Product, question, id string) bool {
	names := catalog.Observe(products, inlineText(question), "", 0)
	return len(names) == 1 && names[0].ProductID == id && names[0].Version == ""
}

// A release question for one failed product should not hide a separate
// answer backed by the other product's opened originals.
func (tools *turnTools) independentVersionQuestion(p modelInput, failed *productQuestion, res codex.Result) bool {
	if failed == nil || len(res.AnswerItems) != 2 || len(res.Images)+len(res.Escalations)+len(tools.facts) != 0 {
		return false
	}
	ask, answer := res.AnswerItems[0], res.AnswerItems[1]
	if answer.Kind == "clarify" {
		ask, answer = answer, ask
	}
	if ask.Kind != "clarify" || (ask.Field != "version" && ask.Field != "product_version") ||
		len(ask.Options) != 0 || !strings.Contains(ask.Question, "版本") ||
		!namesFailedProduct(tools.service.cfg.Products, ask.Question, failed.ID) || !p.onlyProduct(failed.ID, ask.Question) {
		return false
	}
	device, err := tools.site.Resolve(catalog.Selection{ProductID: failed.ID})
	if err != nil || device.Source == "" || device.Version != "" || !p.versionSubject(ask.Question, device) {
		return false
	}
	for _, q := range p.ProductQuestions {
		if q.ID != failed.ID {
			return tools.productScope(q, answer) != nil
		}
	}
	return false
}

// Do not resume the whole two-product turn. Accept only an answer to
// the failed side's own question, without reusing the other side's facts.
func (p *modelInput) productFollowup(m ingress.Message, prev *conversation, products []catalog.Product) *previousCase {
	q, ask := prev.PendingProduct, prev.Question
	if q == nil || ask == nil || !prev.recentReply(m) || len(prev.Site) != 2 ||
		len(ask.Options)+len(m.Images)+len(m.QuotedImages) != 0 || newTopic.MatchString(m.Text) ||
		!p.onlyProduct(q.ID, m.Text) || !p.onlyProduct(q.ID, ask.Question) {
		return nil
	}
	device, err := prev.Site.Resolve(catalog.Selection{ProductID: q.ID})
	if err != nil || device.Source == "" || device.ObjectRef == "" || device.VersionStatus == "conflict" {
		return nil
	}
	product, ok := catalog.Find(products, q.ID)
	if !ok {
		return nil
	}
	text := strings.TrimSpace(m.Text)
	if prefix := productPrefix(product, text); prefix > 0 {
		if len(p.Site) != 1 || p.Site[0].ProductID != q.ID {
			return nil
		}
		text = strings.TrimLeft(text[prefix:], " ，,：:")
	} else if !namesFailedProduct(products, ask.Question, q.ID) {
		return nil
	}
	switch ask.Field {
	case "error", "error_code", "error_message":
		code := productErrorAnswer.FindStringSubmatch(text)
		// A bare number could be a port or an issue number.
		if !productErrorQuestion.MatchString(ask.Question) || code == nil || code[1] == "" && code[2] != "" {
			return nil
		}
	case "time", "fault_time", "occurred_at":
		if !productTimeQuestion.MatchString(ask.Question) || !faultTime.MatchString(text) {
			return nil
		}
	case "version", "product_version":
		// Reuse the single-device checks for a named reply, including
		// role, object identity and provenance of the new observation.
		scoped := *prev
		scoped.Site = catalog.Observations{device}
		if device.Version != "" || !p.versionSubject(ask.Question, device) || p.match(m, scoped) == nil {
			return nil
		}
	default:
		return nil
	}
	prev.Original, prev.Site = q.Text, catalog.Observations{device}
	prev.ThreadID, prev.Facts = "", nil
	return &previousCase{Original: q.Text, Question: ask}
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

// Never repair disjoint drafts together. A single labelled section may
// stand alone if the other was omitted. Two submitted sections must both
// pass their checks, including ownership of every citation.
func (tools *turnTools) productGuidance(p modelInput, items []codex.AnswerItem) string {
	if len(items) != 1 && len(items) != 2 {
		return ""
	}
	var bodies, ids []string
	var omitted string
	for _, q := range p.ProductQuestions {
		i := slices.IndexFunc(items, func(item codex.AnswerItem) bool {
			m := productOpening.FindStringSubmatch(strings.TrimSpace(item.Text))
			return m != nil && strings.EqualFold(m[1], q.ID)
		})
		if i < 0 && len(items) == 1 && omitted == "" {
			omitted = q.ID
			continue
		}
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
	if omitted != "" {
		bodies = append(bodies, strings.ToUpper(omitted)+" 的问题本轮尚未核实，请单独追问。")
	}
	body := strings.Join(bodies, "\n\n")
	if len(body) > 3000 {
		return ""
	}
	if omitted != "" {
		tools.activity("product_answer", "partial")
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
