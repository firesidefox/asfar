package aftersales

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// A successful webhook receipt may have no message ID. In that case even
// a quote from this bot cannot be attributed to the current conversation.
func (prev conversation) quoteStatus(m ingress.Message, revision int64, snapshot string) string {
	switch {
	case !m.ReplyToBot:
		return "unverified_sender"
	case m.QuotedID == "":
		return "missing_reference"
	case prev.CaseID == "" || prev.Revision != revision || prev.Snapshot != snapshot:
		return "stale"
	case prev.ReplyID == "":
		return "missing_receipt"
	case m.QuotedID != prev.ReplyID:
		return "other_message"
	case !prev.recentReply(m):
		return "stale"
	}
	return "verified"
}

// Ask for the missing question only for dependent fragments. A complete
// question can stand on its own without carrying over any quoted context.
func dependentQuote(m ingress.Message) bool {
	text := strings.TrimSpace(m.Text)
	if requestsHandoff(m) || shortTransfer.MatchString(handoffText(text)) {
		return true
	}
	if len(m.Images) > 0 || newTopic.MatchString(text) {
		return false
	}
	return text == "" || sameScreen.MatchString(text) || faultTime.MatchString(text) || statusTime.MatchString(text) || displayReply.MatchString(text) ||
		versionAnswer.MatchString(text) || imageSelection.MatchString(text) || siteNode.MatchString(text) ||
		stepFeedback.MatchString(text) || stepQuestion.MatchString(text) || accessMethod.MatchString(text)
}

func (s *Service) repeatGuidance(ctx context.Context, t turn, m ingress.Message, prior conversation, adjacent bool) (output, error) {
	body := prior.LastGuidance
	ticketID := prior.CaseID
	if !adjacent {
		// An intervening failure may have saved a new case with
		// the previous answer. Archive the repeat with its own ticket.
		var accepted turn
		db := s.cfg.DB.WithContext(ctx)
		const scope = "state_id=? AND session_epoch=? AND binding_revision=? AND kind='question'"
		if err := db.Select("ticket_id").Where(scope, t.StateID, t.SessionEpoch, t.BindingRevision).
			Where("seq=?", prior.AcceptedSeq).Take(&accepted).Error; err != nil {
			return output{}, err
		}
		ticketID = accepted.TicketID
		var unknown int64
		if err := db.Model(&turn{}).Where(scope, t.StateID, t.SessionEpoch, t.BindingRevision).
			Where("seq>? AND seq<? AND status='unknown'", prior.AcceptedSeq, t.Seq).Count(&unknown).Error; err != nil {
			return output{}, err
		}
		if unknown > 0 {
			body = "有一条回复的投递状态未知，以下是上次确认已送达的步骤。\n" + body
		}
	}
	repeat := output{Body: body, Composed: prior.LastComposed, LinkIndex: prior.LastLinkIndex, Snapshot: s.cfg.Snapshot, TicketCaseID: ticketID, passages: prior.LastSources}
	for _, id := range prior.LastImageIDs {
		i := slices.IndexFunc(s.cfg.ReplyImages, func(im PublishedImage) bool { return im.ID == id && im.Expires.After(s.cfg.Clock()) })
		if i < 0 {
			return output{Body: "上次答复的配图已失效，无法完整重发。请重新描述需要核对的步骤。", Snapshot: s.cfg.Snapshot, TicketCaseID: ticketID}, nil
		}
		repeat.Images = append(repeat.Images, s.cfg.ReplyImages[i])
	}
	// Renew only on a confirmed delivery, never across a gap.
	if adjacent && prior.recentReply(m) {
		prior.AcceptedSeq, prior.ThreadID = t.Seq, ""
		repeat.Next = &prior
	}
	return repeat, nil
}

func (s *Service) execute(ctx context.Context, t turn, in input, prior conversation) (result output, runErr error) {
	if err := s.checkAgent(ctx); err != nil {
		return output{}, err
	}
	m := in.Message
	next := conversation{CaseID: t.ID, Original: m.Text, Snapshot: s.cfg.Snapshot, Revision: t.BindingRevision, Instance: s.instance}
	var imageNotice string
	defer func() {
		result.imageNotice = imageNotice
		if result.TicketCaseID == "" {
			result.TicketCaseID = next.CaseID
		}
	}()
	p := modelInput{Message: m.Text, MessageRef: t.ID, Site: catalog.Observe(s.cfg.Products, m.Text, t.ID, m.CreatedAt)}
	if s.cfg.ComposeGuidance && m.Quoted {
		status := prior.quoteStatus(m, t.BindingRevision, s.cfg.Snapshot)
		s.observe(t, time.Time{}, Diagnostic{Stage: "quote_context", Outcome: status})
		if status != "verified" {
			if needsQuotedScreen(m) {
				return output{Body: quotedScreenNotice, Snapshot: s.cfg.Snapshot}, nil
			}
			if dependentQuote(m) {
				return output{Body: "无法确认这条引用对应哪个问题。请直接 @ 我，在同一条消息里写上原问题和补充信息。", Snapshot: s.cfg.Snapshot}, nil
			}
			prior = conversation{}
		}
	}
	previousSeq, err := s.previousSequence(ctx, t, prior.AcceptedSeq)
	if err != nil {
		return output{}, err
	}
	defaults := s.cfg.Groups[t.ChatID]
	var renewRef string
	linked := false
	if s.cfg.CorpID != "" {
		g, err := s.group(s.cfg.DB.WithContext(ctx), t.ChatID)
		if err != nil {
			return output{}, err
		}
		defaults = g.DefaultProducts
		text := handoffText(m.Text)
		original := handoffText(prior.Original)
		sameCase := prior.CaseID != "" && prior.Revision == t.BindingRevision && len(m.Images) == 0 &&
			(!m.Quoted || m.ReplyToBot && m.QuotedID != "" && m.QuotedID == prior.ReplyID)
		// Apply the same receipt and product checks when a command follows
		// an unchanged report. Never strip facts from an unrelated incident.
		command := text
		if sameCase {
			if tail := repeatedHandoffCommand(original, text, s.cfg.Products); tail != "" {
				command = tail
			}
		}
		renew := renewRequest.FindStringSubmatch(command)
		query := statusQuery.FindStringSubmatch(command)
		// A product and a transfer verb can look up an existing event, but
		// cannot identify a new incident. Verified quotes have their own path.
		var short []string
		if !m.Quoted && len(m.Images)+len(m.QuotedImages) == 0 {
			short = shortTransfer.FindStringSubmatch(text)
		}
		const declined = "本轮不新增研发通知。"
		refused := query != nil && query[2] != ""
		if sameCase {
			related := prior.handoffRequest(m)
			linked = related && (prior.LastGuidance != "" || prior.ProbeRequest != "" || prior.HandoffOnly) &&
				prior.Snapshot == s.cfg.Snapshot && prior.AcceptedSeq == previousSeq
			product, reference := handoffReference(m)
			repeat := reference || short != nil || text != "" && original == text ||
				command != text && quotedTransfer.MatchString(command)
			if query != nil || renew != nil || repeat {
				regs, err := registrations(s.cfg.DB.WithContext(ctx), t, prior.CaseID)
				if err != nil {
					return output{}, err
				}
				if query != nil || len(regs) > 0 && repeat && renew == nil {
					if query != nil {
						product = query[1]
					} else if short != nil {
						product = short[1]
					}
					if product != "" {
						regs = slices.DeleteFunc(regs, func(r duty.Registration) bool {
							return !strings.EqualFold(r.ProductID, product)
						})
					}
					body := prior.progress(regs)
					if refused && len(regs) == 0 {
						body = declined
					}
					return output{Body: body, Snapshot: s.cfg.Snapshot, TicketCaseID: prior.CaseID}, nil
				}
				if renew != nil {
					if prior.Snapshot != s.cfg.Snapshot {
						return output{Body: prior.progress(regs), Snapshot: s.cfg.Snapshot, TicketCaseID: prior.CaseID}, nil
					}
					targets, notice := renewalTarget(s.cfg.Products, regs, original, renew[1], renew[2])
					if notice != "" {
						return output{Body: notice, Snapshot: s.cfg.Snapshot, TicketCaseID: prior.CaseID}, nil
					}
					p.Matters = targets
					renewRef = targets[0].MatterRef
					next.CaseID, next.Original = prior.CaseID, prior.Original
					p.Site = prior.Site
				}
			}
		} else if refused {
			return output{Body: declined, Snapshot: s.cfg.Snapshot}, nil
		} else if renew != nil || query != nil {
			return output{Body: "当前会话未找到可关联的转研事项。", Snapshot: s.cfg.Snapshot}, nil
		}
		if short != nil && prior.ScopeNotice == "" {
			missing := "故障现象和已做的排查"
			if short[1] == "" {
				missing = "是哪个产品、" + missing
			}
			return output{Body: "当前问题没有可查询的转研记录。请在同一条消息中说明" + missing + "，并注明需要转研。", Snapshot: s.cfg.Snapshot}, nil
		}
	}
	if s.canClarifyIssue(m) && bareIssue.MatchString(m.Text) {
		next.Question = &codex.AnswerItem{Kind: "clarify", Field: "product", Question: s.issueProductQuestion(defaults)}
		next.AcceptedSeq = t.Seq
		return output{Body: next.Question.Question, Next: &next, Snapshot: s.cfg.Snapshot}, nil
	}
	if s.cfg.ComposeGuidance && s.cfg.Handbook == nil && !m.Quoted && len(m.Images)+len(m.QuotedImages) == 0 &&
		productListRequest.MatchString(strings.TrimSpace(m.Text)) {
		pending := prior.Revision == t.BindingRevision && prior.Snapshot == s.cfg.Snapshot && prior.AcceptedSeq == previousSeq && prior.pendingProduct(m)
		if pending {
			next.CaseID, next.Original, next.Question = prior.CaseID, prior.Original, prior.Question
			next.Site, next.Facts, next.Pictures = prior.Site, prior.Facts, prior.Pictures
			next.SingleProductScreen = prior.SingleProductScreen
			next.AcceptedSeq, next.ProductAskedAt = t.Seq, prior.ProductAskedAt
			if next.ProductAskedAt == 0 {
				next.ProductAskedAt = prior.AskedAt
			}
		}
		return output{Body: s.productList(pending && prior.pendingIssue(m)), Next: &next, Snapshot: s.cfg.Snapshot}, nil
	}
	if s.cfg.Knowledge != nil || len(s.cfg.Products) > 0 {
		p.Products = s.products()
		for _, id := range defaults {
			for _, product := range p.Products {
				if id == product.ID {
					p.Defaults = append(p.Defaults, id)
					break
				}
			}
		}
	}
	defaultIssue := false
	if s.canClarifyIssue(m) && len(p.Site) == 0 {
		text := catalog.WithoutConfigExamples(m.Text)
		if id := singleTicket(text); id != "" && standaloneIssueLookup(text) {
			if len(p.Defaults) != 1 {
				// Keep only the number for a subsequent index lookup. An
				// earlier message cannot authorize a live lookup after a reply.
				next.Original = "工单 #" + id
				next.Question = &codex.AnswerItem{Kind: "clarify", Field: "product", Question: s.issueProductQuestion(defaults)}
				next.AcceptedSeq = t.Seq
				return output{Body: next.Question.Question, Next: &next, Snapshot: s.cfg.Snapshot}, nil
			}
			defaultIssue = p.Defaults[0] == "nsag"
		}
	}
	if s.cfg.ComposeGuidance {
		var recent conversation
		if prior.Revision == t.BindingRevision && prior.Snapshot == s.cfg.Snapshot && prior.AcceptedSeq == previousSeq && prior.recentReply(m) {
			recent = prior
		}
		if slices.Contains(p.Defaults, "nsag") && len(p.Site) == 0 && len(m.Images)+len(m.QuotedImages) == 0 {
			if raw, release := compactGatewayRelease(m.Text); raw != "" {
				next.Question = &codex.AnswerItem{Kind: "clarify", Field: "version", Question: "这里的 " + raw + " 是指网关版本 " + release + "，还是设备编号？请确认后再核对适用的配置。"}
				next.AcceptedSeq = t.Seq
				return output{Body: next.Question.Question, Next: &next, Snapshot: s.cfg.Snapshot}, nil
			}
			if _, release := compactGatewayRelease(recent.Original); release != "" && recent.Question != nil && recent.Question.Field == "version" &&
				compactVersionConfirmed.MatchString(strings.TrimSpace(m.Text)) && p.exactProduct("ssl-"+release[:1]) == "" {
				message := "已确认是 " + release + " 版本网关。当前接入的 NSAG 7 系资料不适用于该版本，请通过该旧系网关的售后渠道核对具体配置参数。"
				next.ScopeNotice, next.AcceptedSeq = message, t.Seq
				return output{Body: message, Next: &next, Snapshot: s.cfg.Snapshot}, nil
			}
		}
		if referral := p.gatewayReferral(m, recent); referral != "" {
			next.ScopeNotice, next.AcceptedSeq = referral, t.Seq
			if recent.LastGuidance != "" && gatewayCorrection.MatchString(strings.TrimSpace(m.Text)) {
				referral = "我撤回此前针对 NSAG 7 系的操作建议，请勿在这台设备上执行。\n\n" + referral
			}
			s.observe(t, time.Time{}, Diagnostic{Stage: "product_scope", Outcome: "redirect"})
			return output{Body: referral, Next: &next, Snapshot: s.cfg.Snapshot}, nil
		}
		p.observeGatewayBase(m, s.cfg.Products)
		if fault := p.correctedFault(m, recent); fault != "" {
			// Start a fresh case. Only the symptom belongs to the corrected product.
			prior = conversation{CaseID: t.ID, Original: fault}
			p.Previous = &previousCase{Original: fault}
		}
	}
	var request codex.Input
	var redirectedProbe string
	if prior.Revision == t.BindingRevision && prior.Snapshot == s.cfg.Snapshot {
		// Repeat only accepted guidance from the same immutable publication.
		// Never regenerate steps or reuse channel media IDs from SDK memory.
		if prior.LastGuidance != "" && !m.Quoted && len(m.Images) == 0 && m.CreatedAt > prior.AskedAt {
			switch strings.TrimSpace(m.Text) {
			case "重复刚才的步骤", "重复一下", "再发一次":
				return s.repeatGuidance(ctx, t, m, prior, prior.AcceptedSeq == previousSeq)
			}
		}
		// A failed delivery may leave an older extract available for repeat.
		// Only the immediately preceding accepted guidance can take feedback.
		if prior.PendingProduct != nil {
			if prior.AcceptedSeq == previousSeq && s.cfg.ComposeGuidance && s.cfg.Handbook == nil {
				p.Previous = p.productFollowup(m, &prior, s.cfg.Products)
			}
		} else if prior.PendingScreen == nil && (prior.AcceptedSeq == previousSeq ||
			prior.Question != nil && (m.Quoted || len(prior.Pictures) == 0 && !prior.requestedScreen())) {
			// A failed new upload can leave an older question in storage.
			// A bare image number cannot select from it across that gap.
			if s.cfg.ComposeGuidance && s.cfg.Handbook == nil && s.cfg.ReadIssues != nil &&
				prior.Question != nil && (prior.Question.Field == "product" || prior.Question.Field == "product_id") &&
				len(prior.Site) == 0 && ticketMention.MatchString(prior.Original) {
				if prior.AcceptedSeq == previousSeq && s.canClarifyIssue(m) && p.continuesIssue(m, prior) {
					p.Previous = &previousCase{Original: prior.Original, Question: prior.Question}
				}
			} else if s.cfg.ComposeGuidance && s.cfg.Handbook == nil && prior.pendingProduct(m) && len(prior.Pictures) == 1 &&
				len(prior.Question.Options)+len(m.Images) == 0 && len(p.Site) > 0 {
				if prior.AcceptedSeq == previousSeq && p.bindScreenProduct(m, prior, s.cfg.Products) {
					p.Previous = &previousCase{Original: prior.Original, Question: prior.Question, Facts: prior.Facts}
					// Reattach this screen once in the now confirmed product
					// scope. The identification thread already has its pixels.
					prior.ThreadID = ""
				}
			} else {
				p.Previous = p.match(m, prior)
				if s.cfg.ComposeGuidance && len(prior.Pictures) == 0 && p.Previous == nil && prior.AcceptedSeq == previousSeq &&
					(p.confirmsProduct(m, prior) || p.continuesNodeSource(m, prior) || p.continuesDeviceSource(m, prior)) {
					p.Previous = &previousCase{Original: prior.Original, Question: prior.Question, Facts: prior.Facts}
				}
			}
			if version := p.confirmedImageVersion(m, prior); prior.AcceptedSeq == previousSeq && version != "" {
				pic := prior.Pictures[0]
				outcome := "confirmed"
				if version != prior.PendingImageVersion {
					outcome = "corrected"
				}
				s.observe(t, time.Time{}, Diagnostic{Stage: "image_version", Outcome: outcome})
				p.Previous = &previousCase{Original: prior.Original, Question: prior.Question, Facts: prior.Facts}
				p.Site = catalog.Observations{{ProductID: "nsag", Role: "current", ObjectRef: pic.ObjectRef,
					Version: version, Source: t.ID, At: m.CreatedAt}}
				// The confirmed image replaces only an unversioned product mention.
				prior.Site = nil
			}
			if s.cfg.ComposeGuidance && p.Previous == nil && prior.AcceptedSeq == previousSeq &&
				(p.bindInstalledAccessVersion(m, prior) || p.answersAccessClarification(m, prior)) {
				p.Previous = &previousCase{Original: prior.Original, Question: prior.Question, Facts: prior.Facts}
			}
			// An intervening failed turn leaves the old clarification stored.
			// A bare node cannot identify which question it answers.
			if !m.Quoted && prior.AcceptedSeq != previousSeq && p.standbyField(m.Text) != "" {
				p.Previous = nil
			}
			if linked {
				p.Previous = &previousCase{Original: prior.Original, Facts: prior.Facts}
				// The optional product prefix is not another device.
				p.Site = nil
			} else if s.cfg.ComposeGuidance && p.Previous == nil && p.continuesDiagnostic(m, prior) {
				p.Previous = &previousCase{Original: prior.Original, Facts: prior.Facts}
				// Keep only this message's independently observed scope.
				prior.Site = nil
			}
			if s.cfg.ComposeGuidance && !linked && prior.AcceptedSeq == previousSeq && p.bindDiagnosticReport(m, prior) {
				p.Previous = &previousCase{Original: prior.Original, Facts: prior.Facts}
				if prior.UnresolvedDiagnostic {
					prior.Site = nil
				}
			}
			if s.cfg.ComposeGuidance && prior.Question == nil && (prior.LastComposed || prior.ProbeRequest != "") {
				if p.Previous == nil && s.cfg.Handbook == nil {
					redirectedProbe = p.redirectProbe(m, prior)
				}
				if redirectedProbe != "" {
					p.Previous = &previousCase{Original: prior.Original}
				} else if p.Previous == nil && (prior.ProbeRequest != menuReleaseCheck || prior.AcceptedSeq == previousSeq) {
					p.Previous = p.continueGuidance(m, prior)
				}
				if p.Previous != nil && redirectedProbe == "" {
					last := previousGuidance(prior.LastGuidance)
					if prior.ProbeRequest != "" {
						last = prior.ProbeRequest
					}
					p.LastReply = privacy.ManualText(last)
				}
			}
			if s.cfg.ComposeGuidance && p.Previous == nil && prior.AcceptedSeq == previousSeq && p.quotesUnresolved(m, prior) {
				p.Previous = &previousCase{Original: prior.Original, Facts: prior.Facts}
			}
			if s.cfg.ComposeGuidance && s.cfg.Handbook == nil && p.Previous == nil && prior.AcceptedSeq == previousSeq && p.fieldContinuation(m, prior) {
				p.Previous = &previousCase{Original: prior.Original, Facts: prior.Facts}
				if prior.LastComposed {
					p.LastReply = privacy.ManualText(previousGuidance(prior.LastGuidance))
				}
			}
		}
	}
	if s.cfg.ComposeGuidance && s.cfg.Handbook == nil && prior.PendingScreen != nil {
		p.confirmScreen(m, &prior, &next, previousSeq, s.now())
	}
	if s.cfg.ComposeGuidance && s.cfg.Handbook == nil && p.needsProduct(m) {
		next.Question = &codex.AnswerItem{Kind: "clarify", Field: "product", Question: productScopeQuestion}
		next.AcceptedSeq = t.Seq
		s.observe(t, time.Time{}, Diagnostic{Stage: "product_scope", Outcome: "clarify"})
		body := next.Question.Question + "\n\n" + p.productListHint(*next.Question)
		return output{Body: body, Next: &next, Snapshot: s.cfg.Snapshot}, nil
	}
	if s.cfg.Runtime == nil {
		return output{}, ErrRuntime
	}
	// Give the model recent user observations as conversational context even
	// when deterministic continuation did not recognize the wording. Do not
	// inherit scope, evidence, the SDK thread, or any rejected draft.
	if s.cfg.ComposeGuidance && s.cfg.Handbook == nil && p.Previous == nil &&
		prior.AcceptedSeq == previousSeq && prior.Revision == t.BindingRevision && prior.Snapshot == s.cfg.Snapshot &&
		prior.recentReply(m) && contextReference.MatchString(m.Text) && len(m.Images)+len(m.QuotedImages) == 0 &&
		!newTopic.MatchString(m.Text) && !requestsHandoff(m) &&
		!p.differentProduct(prior.Site, p.Site, m.Text) && (prior.LastComposed || prior.HandoffOnly || prior.UnresolvedDiagnostic) {
		p.Recent = append([]string{prior.Original}, prior.Facts...)
	}
	// A follow-up to a delivered step may need the single screen from
	// that case. Never carry its pixels into a handoff or a new upload.
	reviewScreen := prior.LastComposed && len(prior.Pictures) == 1 && len(prior.Pictures[0].Data) > 0 &&
		len(m.QuotedImages) == 0 && !linked && !requestsHandoff(m)
	if p.Previous != nil && len(m.Images) == 0 && (prior.Question != nil || s.cfg.ImageOCR != nil || reviewScreen) {
		// Keep replay's SDK resume contract. Free-form guidance must not
		// inherit the other devices' screenshots from the original thread.
		choice := p.Previous.Selected
		if prior.Question != nil && prior.Instance == s.instance && s.cfg.ImageOCR == nil && (!s.cfg.ComposeGuidance || choice == nil || choice.ImageNo == 0) {
			request.ThreadID = prior.ThreadID
		}
		for _, pic := range prior.Pictures {
			if choice != nil && choice.ImageNo != 0 && choice.ObjectRef != pic.ObjectRef {
				continue
			}
			if pic.Expires <= s.now() {
				if prior.Question == nil {
					continue
				}
				return output{Body: "原图已失效，请补发对应设备的脱敏截图。", Snapshot: s.cfg.Snapshot, TicketCaseID: prior.CaseID}, nil
			}
			next.Pictures = append(next.Pictures, pic)
		}
	} else if len(next.Pictures) == 0 {
		pics, err := s.pictures(ctx, t, in, &p)
		if err != nil {
			return output{}, err
		}
		next.Pictures = pics
		if len(p.Missing) > 0 {
			imageNotice = missingNotice(p.Missing, s.cfg.Image != nil)
			if len(pics) == 0 && imageOnlyRequest.MatchString(strings.TrimSpace(m.Text)) {
				if p.Previous != nil {
					next.CaseID = prior.CaseID
				}
				return output{Body: imageNotice, Snapshot: s.cfg.Snapshot}, nil
			}
		}
	}
	if s.cfg.ComposeGuidance && s.cfg.Handbook == nil && s.cfg.ImageOCR == nil && p.Previous != nil &&
		prior.Question == nil && len(next.Pictures)+len(m.Images)+len(m.QuotedImages) == 0 &&
		prior.AcceptedSeq == previousSeq && prior.fieldRecentReply(m) && !linked && !requestsHandoff(m) {
		// A continuation such as "继续" can refer to several images in the
		// preceding report. Preserve their original attachment identities;
		// do not reuse unrelated images or interpret them as a new upload.
		for _, pic := range prior.RecentPictures {
			if pic.Expires > s.now() && len(pic.Data) != 0 &&
				(len(next.Pictures) == 0 || pic.MessageRef == next.Pictures[0].MessageRef) {
				next.Pictures = append(next.Pictures, pic)
			}
		}
	}
	for _, pic := range next.Pictures {
		p.Images = append(p.Images, pic.imageRef)
	}
	next.Site = p.Site
	if p.Previous == nil && prior.Revision == t.BindingRevision && prior.Snapshot == s.cfg.Snapshot &&
		prior.VerifiedUsage != "" && m.CreatedAt > prior.AskedAt && len(m.Images) == 0 && !m.Quoted {
		if corrected, ok := prior.Site.Correct(s.cfg.Products, m.Text, t.ID, m.CreatedAt); ok {
			next.CaseID, next.Site, p.PreviousUsage = prior.CaseID, corrected, prior.VerifiedUsage
		}
	}
	imageText := map[string]string{}
	identifiedImages := 0
	for _, pic := range next.Pictures {
		if pic.Text == "" {
			continue
		}
		imageText[pic.ObjectRef] = pic.Text
		if pic.MessageRef != t.ID {
			continue
		}
		rows := catalog.Observe(s.cfg.Products, pic.Text, pic.ObjectRef, m.CreatedAt)
		if len(rows) > 0 {
			identifiedImages++
		}
		if p.Previous != nil && p.differentProduct(prior.Site, rows, pic.Text) {
			p.Previous = nil
		}
		for i := range rows {
			rows[i].ObjectRef = pic.ObjectRef
		}
		next.Site = next.Site.Merge(rows)
	}
	// A caption can explicitly answer the screenshot request in the upload
	// itself. Retain the user's device observation, never an old attachment
	// or SDK thread. A bare upload still goes through isolated identification.
	if s.cfg.ComposeGuidance && s.cfg.Handbook == nil && len(m.Images) == 1 &&
		confirmsScreenCaption(m.Text) {
		if owner := s.screenCandidate(&p, m, prior, next, previousSeq); owner != nil {
			o := owner.Device
			o.ObjectRef = next.Pictures[0].ObjectRef
			next.Site = catalog.Observations{o}
			p.Previous = &previousCase{Original: owner.Original, Question: prior.Question, Facts: owner.Facts}
			if prior.LastComposed {
				p.LastReply = privacy.ManualText(previousGuidance(prior.LastGuidance))
			}
		}
	}
	if redirectedProbe != "" {
		// Retain device continuity in the prompt, but start a fresh
		// investigation and handoff history for the requested path.
		next.Original = redirectedProbe
	} else if p.Previous != nil {
		next.CaseID, next.Original = prior.CaseID, prior.Original
		if prior.SingleProductScreen && len(next.Pictures) == 1 && strings.TrimSpace(next.Original) == "" {
			// The first upload had no caption. Use the operator's first
			// description for retrieval, never the OCR or the model prompt.
			next.Original = m.Text
		}
		answer := m.Text
		if field := p.standbyField(answer); field != "" && siteNode.MatchString(strings.TrimSpace(answer)) {
			answer = field + "：" + answer
		}
		next.Facts = append(prior.Facts, answer)
		versionRequested := s.cfg.ComposeGuidance && prior.accessVersionReply(m.Text) ||
			prior.Question != nil && (prior.Question.Field == "version" || prior.Question.Field == "product_version")
		if versionRequested && len(next.Site) == 0 && versionAnswer.MatchString(strings.TrimSpace(m.Text)) && p.versionForSite(prior) {
			var old catalog.Observation
			if prior.PendingVersion != nil {
				var err error
				old, err = prior.Site.Resolve(*prior.PendingVersion)
				if err != nil {
					return output{}, err
				}
			} else {
				old = prior.Site[0]
			}
			old.Version = strings.ToLower(strings.TrimLeft(strings.TrimSpace(m.Text), "vV"))
			old.Build, old.Branch = "", ""
			old.Source = t.ID
			old.At = m.CreatedAt
			next.Site = catalog.Observations{old}
		}
		base := prior.Site
		if identifiedImages < len(m.Images) {
			// A missing or unidentified screenshot can continue the question,
			// but cannot confirm the previous device or its version.
			base = nil
		} else if selected := p.Previous.Selected; selected != nil && selected.ImageNo > 0 {
			base = nil
			for _, o := range prior.Site {
				if o.ObjectRef == selected.ObjectRef {
					base = append(base, o)
				} else if len(prior.Site) == 1 && o.Source == selected.MessageRef &&
					o.Version == "" && s.sharedPictureProduct(prior.Original, o) {
					// A product named for the whole question can anchor the
					// user's next version reply. Never borrow another picture's label.
					o.ObjectRef = selected.ObjectRef
					base = append(base, o)
				}
			}
		}
		next.Site = base.Merge(next.Site)
	}
	next.Site.Annotate(s.cfg.Products)
	p.Site = next.Site
	tools := turnTools{caseID: next.CaseID, renewRef: renewRef, imageText: imageText, site: next.Site, answers: next.Facts, previousUsage: p.PreviousUsage, facts: make(map[string]fact), service: s, turn: t, question: next.Original, evidence: make(map[string]citation)}
	tools.message = m.Text
	if s.cfg.ComposeGuidance && s.cfg.Handbook == nil {
		text := tools.message
		if p.Previous != nil && tools.question != tools.message {
			text = tools.question + "\n" + tools.message
		}
		tools.exampleOnly = catalog.ExampleOnly(s.cfg.Products, text, tools.site, p.Defaults)
	}
	tools.issueDefault = defaultIssue
	if p.Previous != nil && p.LastReply != "" && prior.LastComposed &&
		displayReply.MatchString(strings.TrimSpace(m.Text)) && len(m.Images)+len(m.QuotedImages) == 0 &&
		!ambiguousMenu.MatchString(prior.Original) && !deviceLabel.MatchString(prior.Original) {
		tools.displayProduct = prior.MenuProduct
	}
	if linked && p.Previous != nil {
		tools.handoffSummary = prior.followupSummary(handoffText(m.Text))
	} else if s.cfg.CorpID != "" && p.Previous == nil && len(p.Matters) == 0 && next.handoffTarget() {
		if report := directHandoffReport(m); report != "" && p.onlyProduct(next.Site[0].ProductID, report) {
			p.HandoffHint = "本轮末句明确请求研发介入。确认责任对象后先调用 escalate，保留提问人的现象及复测反馈。用工具返回的 event_id 和 matter_ref 确认登记。仅转研时 answer_items 和 images 为空数组，不生成技术引用，不声称通知已发出。"
			tools.handoffSummary = "提问人反馈「" + report + "」。"
		}
	}
	// Only prefetch for a single, unambiguous product in its own service group.
	if h := s.cfg.Handbook; h != nil && len(p.Products) == 1 && p.Products[0].ID == h.ProductID && slices.Contains(p.Defaults, h.ProductID) {
		// Never bring a previous thread's H identifiers into a new retrieval.
		request.ThreadID = ""
		if prior.Revision != t.BindingRevision || prior.Snapshot != s.cfg.Snapshot || p.differentProduct(prior.Site, p.Site, m.Text) {
			prior = conversation{}
		}
		p.remember(m, prior, &next)
		if o, err := p.Site.Resolve(catalog.Selection{ProductID: h.ProductID}); err == nil {
			q := tools.knowledgeQuery(o, "answer", m.Text)
			if p.Previous == nil && len(p.Recent) > 0 {
				q.OriginalQuestion = strings.Join(p.Recent, " ")
			}
			if h.library != nil && len(p.Defaults) == 1 && slices.Contains(q.AllowedKBs, h.KBID) {
				tools.libraryReady, request.Library = true, true
				p.Guide = h.guide
				// Carry delivered prose as context, never prior evidence or SDK tool grants.
				if len(p.Recent) > 0 && prior.AcceptedSeq == previousSeq {
					last := previousGuidance(prior.LastGuidance)
					p.LastReply = privacy.ManualText(last)
				}
			} else {
				p.Manual = tools.manualSearch(q)
			}
		}
	}
	request.Handbook = s.cfg.Handbook != nil
	request.ComposeGuidance = s.cfg.ComposeGuidance
	var observations string
	var heartbeat bool
	if request.ComposeGuidance {
		checkedReply := func(body string) output {
			tools.activity("answer_path", "host_direct")
			next.LastGuidance, next.LastComposed, next.AcceptedSeq = body, true, t.Seq
			return output{Body: body, Composed: true, Next: &next, Snapshot: s.cfg.Snapshot}
		}
		textOnly := !request.Handbook && len(m.Images)+len(m.QuotedImages) == 0
		menuReport := textOnly && !m.Quoted && len(next.Pictures)+len(p.Missing) == 0 && !requestsHandoff(m)
		if menuReport && p.Previous == nil && p.PreviousUsage == "" {
			p.ProductQuestions = tools.productQuestions(p)
		}
		recent := prior.AcceptedSeq == previousSeq && prior.recentReply(m)
		if menuReport && p.Previous == nil && p.PreviousUsage == "" {
			var previousOwner string
			if recent && prior.Revision == t.BindingRevision && prior.Snapshot == s.cfg.Snapshot &&
				prior.LastComposed && prior.Question == nil && prior.LastGuidance != "" {
				previousOwner = prior.ManagementOwner
			}
			if body, owner, follow := tools.managementComparison(ctx, p, previousOwner); body != "" {
				if follow {
					tools.activity("reply_context", "continued")
				} else {
					tools.activity("reply_context", "independent")
				}
				next.ManagementOwner = owner
				return checkedReply(body), nil
			}
		}
		// A verified quote only proves the reference. Record the actual
		// choice after image checks and history selection. A renewal or
		// handbook transcript alone is not an independent new question.
		switch {
		case p.Previous != nil:
			tools.activity("reply_context", "continued")
		case len(p.Recent) > 0 && !request.Handbook:
			tools.activity("reply_context", "context_hint")
		case p.PreviousUsage != "":
			tools.activity("reply_context", "corrected")
		case len(p.Matters) == 0 && len(p.Recent) == 0 && next.CaseID == t.ID:
			tools.activity("reply_context", "independent")
		}
		observations = tools.question + "\n" + strings.Join(tools.answers, "\n")
		tools.consoleDenial = menuReport && tools.standaloneMenuDenial(p)
		if !tools.consoleDenial {
			tools.probe = currentProbe(tools.question, tools.answers)
		}
		if textOnly && recent && tools.singleCurrentNSAG() {
			if prompt := p.standbyConfirmation(&next, prior.LastComposed); prompt != "" {
				tools.activity("deployment_review", "site_confirmation")
				next.ProbeRequest, next.AcceptedSeq = prompt, t.Seq
				return output{Body: prompt, Next: &next, Snapshot: s.cfg.Snapshot}, nil
			}
		}
		if menuReport && (p.Previous == nil || recent && prior.LastComposed) {
			if body := tools.confirmMenuSwitch(ctx, p); body != "" {
				if len(tools.site) == 0 {
					next.MenuProduct = "nsag"
				}
				return checkedReply(body), nil
			}
			if request.ThreadID == "" && p.PreviousUsage == "" {
				if body, link := tools.directPlanningCheck(ctx, p, observations); body != "" {
					next.LastLinkIndex = link
					out := checkedReply(body)
					out.LinkIndex = link
					return out, nil
				}
			}
		}
		p.ProbeTarget = tools.probe.hint(observations)
		heartbeat = menuReport && tools.probe != unspecified && !tools.skipRecovery(p) &&
			p.onlyProduct("nsag", observations) && next.heartbeatReport()
		if heartbeat && tools.probe == bothLinks && p.Previous == nil {
			tools.preloadPair(ctx, &p)
		}
		if heartbeat && tools.probe == peerLink &&
			(p.Previous == nil || redirectedProbe != "" || remainingProbe(m.Text) == peerLink) {
			tools.preloadProbe(ctx, &p, false)
			if tools.preloadQuery == heartbeatKeywords {
				p.ProbeTarget += "已打开当前版本两节点只读检查的原文。引用 manual 的 evidence_id，对照两端去往对端心跳地址的出接口和双向探测结果。未报告其他异常时不展开网段冲突、数据库或端口。"
			}
		}
		if tools.probe == applicationEndpoint && pairedProbe.MatchString(tools.question) && echoOnly(observations) {
			report := observeProbe(observations)
			p.ProbeObservations = &report
			if !request.Handbook && len(next.Pictures)+len(m.Images)+len(m.QuotedImages) == 0 && !requestsHandoff(m) {
				capture := report.RequestSeen || report.RequestMiss != "" || report.OtherRequest != "" || report.ReplySent || report.Ingress != ""
				if capture && p.Previous != nil && prior.AcceptedSeq == previousSeq && prior.recentReply(m) {
					tools.preloadProbe(ctx, &p, true)
				} else if !capture && heartbeat && p.Previous != nil && remainingProbe(m.Text) == applicationEndpoint {
					// The operator cleared the heartbeat fault. Open the current
					// network comparison again, even when both probes failed.
					tools.preloadProbe(ctx, &p, false)
				} else if !capture && p.Previous == nil && gatewayEcho(observations) {
					tools.preloadProbe(ctx, &p, false)
					if tools.probeNetwork != "" && report.initial() {
						// Focus the first comparison on the opened version row. Packet
						// correlation and corrections belong to later observations.
						p.ProbeTarget = "目标链路是到业务后端。本轮先做两台网关本机的 ICMP 对照。manual 已打开本版本的主备网络原文，优先直接引用。原文未给出完整命令时省略命令。没有问菜单时不展开页面、端口和抓包细节。" +
							peerPlanHint + "说明怎样核对两端实际源地址、出接口、路由和邻居，再看同次请求在后端是否收到、是否发出响应。询问实际业务影响，区分本机与转发路径。尽量在 300 字以内写清。"
					}
				}
			}
		}
		if textOnly && !m.Quoted && !requestsHandoff(m) {
			if body := tools.missingReleaseSource(p); body != "" {
				return checkedReply(body), nil
			}
			tools.preloadVersionPolicy(ctx, &p)
			if body := tools.checkedVersionPolicy(p); body != "" {
				return checkedReply(body), nil
			}
			if p.ProbeObservations != nil && (p.Previous == nil || recent && prior.LastComposed) {
				if body := tools.directGatewayReport(ctx, p, observations, next); body != "" {
					return checkedReply(body), nil
				}
			}
			if body := tools.preloadClientTopic(ctx, &p); body != "" {
				return checkedReply(body), nil
			}
			if len(next.Pictures) == 0 {
				if p.Previous == nil || recent && (prior.LastComposed || prior.ProbeRequest == proxyIncidentPause) {
					body, incident := tools.proxyPublication(ctx, &p)
					if body != "" {
						return checkedReply(body), nil
					}
					if incident {
						tools.activity("diagnostic_check", "unavailable")
						next.ProbeRequest, next.AcceptedSeq = proxyIncidentPause, t.Seq
						return output{Body: proxyIncidentPause, Next: &next, Snapshot: s.cfg.Snapshot}, nil
					}
				}
				tools.preloadDiagnostic(ctx, &p)
				if body := tools.commandComparison(p); body != "" {
					return checkedReply(body), nil
				}
			}
		}
		if !request.Handbook && !m.Quoted && !requestsHandoff(m) && prior.AcceptedSeq == previousSeq {
			tools.preloadProxyScreen(ctx, &p)
			tools.preloadPairScreen(ctx, &p, prior)
		}
		if !request.Handbook && prior.AcceptedSeq == previousSeq {
			p.ScreenTask = tools.screenTask(m, &p, prior, next)
			// The user asked what to capture. No model inference or knowledge
			// lookup is needed to ask for the two comparable sets of fields.
			if p.ScreenTask == "request_pair" || p.ScreenTask == "request_network" {
				if check := next.screenQuestion(m, &p, t.Seq, s.now()); check != nil {
					if p.ScreenTask == "request_pair" {
						check.Question.Question = "请同时发送主备两台设备的「服务监控」页面脱敏截图，保留完整页签列表和主备标识，配文「这是刚才的截图」。收到后再选图，核实所选设备的安装版本。"
					}
					tools.activity("screen_capture", strings.TrimPrefix(p.ScreenTask, "request_"))
					return output{Body: check.Question.Question, Next: check, Snapshot: check.Snapshot}, nil
				}
				p.ScreenTask = ""
			}
		}
		if p.ScreenTask != "" {
			// Keep any earlier model session (including unselected images)
			// out of these self-contained requests.
			request.ThreadID = ""
		} else if textOnly && request.ThreadID == "" && p.HandoffHint != "" && tools.explicitIncident(m, p, &next) {
			p.HandoffBrief = true
			tools.handoffBrief = true
		} else if menuReport && request.ThreadID == "" && tools.singleCurrentNSAG() && p.Previous == nil &&
			p.PreviousUsage == "" && p.HandoffHint == "" && len(p.Recent)+len(p.Matters)+len(p.Manual)+len(p.ProductQuestions) == 0 &&
			briefIncident.MatchString(strings.TrimSpace(m.Text)) {
			// There is no operation or specific error to look up yet.
			// Keep tools available, without injecting unrelated manuals.
			p.IncidentIntake = true
		} else if menuReport && request.ThreadID == "" && (heartbeat || redirectedProbe != "") && tools.focusProbe(&p, m.Text) {
			p.ProbeBrief = true
			tools.probeBrief = true
		} else if request.ThreadID == "" && tools.focusScreen(p) {
			p.ScreenBrief = true
			p.ScreenReviewOnly = p.panelSupplement(m)
		} else if !request.Handbook && request.ThreadID == "" && tools.unidentifiedPanel(m, p) &&
			next.screenQuestion(m, &p, t.Seq, s.now()) != nil {
			// A fresh, unattributed panel cannot establish a product. Keep
			// the upload, but wait for confirmation before granting tools.
			p.ScreenIntake = true
		} else {
			tools.attachGuide(&p)
		}
	}
	fieldPictures := next.Pictures
	if p.Guide != "" && request.ComposeGuidance && !request.Handbook {
		tools.fieldWorkflow = true
		if len(p.Site) == 1 {
			tools.fieldProduct = p.Site[0].ProductID
		} else if len(p.Site) == 0 && len(p.Defaults) == 1 {
			tools.fieldProduct = p.Defaults[0]
		}
		recent := prior
		if prior.Revision != t.BindingRevision || prior.Snapshot != s.cfg.Snapshot || prior.AcceptedSeq != previousSeq {
			recent = conversation{}
		}
		p.rememberField(m, recent, &next)
		if p.Previous != nil {
			tools.fieldReports = slices.Clone(p.Recent)
		}
		if s.cfg.ImageOCR == nil && len(next.Pictures) <= 4 && len(m.QuotedImages) == 0 && !requestsHandoff(m) {
			// Keep the bounded attachment history independent of the images
			// sent to the current model turn. A new screenshot must not erase
			// an earlier error report that a later explicit follow-up needs.
			if p.fieldDialogue(m, recent) && !linked && recent.Question == nil {
				next.RecentPictures = mergeFieldPictures(next.Pictures, recent.RecentPictures, s.now())
				if p.Previous != nil && (len(m.Images) == 0 || fieldImageComparison.MatchString(m.Text)) {
					fieldPictures = next.RecentPictures
					for _, pic := range fieldPictures[len(next.Pictures):] {
						p.Images = append(p.Images, pic.imageRef)
					}
				}
			} else {
				next.RecentPictures = mergeFieldPictures(next.Pictures, nil, s.now())
			}
		}
		// Preserve only the question history on an execution failure. This
		// lets the next explicit quote refer to the failed turn, without
		// storing a rejected model answer, evidence or device authorization.
		defer func() {
			if result.Next != nil {
				result.Next.Recent = next.Recent
				result.Next.RecentPictures = next.RecentPictures
				result.Next.FieldHistory = slices.Clone(next.FieldHistory)
				var delivered string
				if runErr == nil && len(result.Decisions) == 0 {
					delivered = result.Body
				}
				rememberFieldExchange(result.Next, p.MessageRef, m.Text, delivered)
				if result.Next.AcceptedSeq == 0 && len(next.Recent) != 0 {
					result.Next.AcceptedSeq = t.Seq
				}
			} else if runErr != nil && len(next.Recent) != 0 && !requestsHandoff(m) {
				result.Next = &conversation{CaseID: next.CaseID, Original: next.Original, Facts: next.Facts,
					Recent: next.Recent, RecentPictures: next.RecentPictures, FieldHistory: slices.Clone(next.FieldHistory), Revision: next.Revision, Snapshot: next.Snapshot, AcceptedSeq: t.Seq}
				rememberFieldExchange(result.Next, p.MessageRef, m.Text, "")
				result.verifiedStage = "field_history"
			}
		}()
		if p.confirmedFieldResolution(m) {
			if len(m.Images)+len(m.QuotedImages) == 0 {
				next.AcceptedSeq = t.Seq
				return output{Body: fieldResolutionReply, Next: &next, Snapshot: s.cfg.Snapshot}, nil
			}
			p.FieldResolution = true
		}
		if !p.FieldResolution {
			tools.preloadFieldAlert(ctx, &p)
		}
	}
	// The generic router still has access to the configured group products
	// for a bare upload. The Codex adapter limits its own image-only task.
	noTools := p.FieldResolution || p.ScreenIntake || p.ScreenReviewOnly || p.ScreenTask != "" && p.ScreenTask != "identify_image"
	p.IssueLookup = !noTools && !p.HandoffBrief && (request.Handbook || request.ComposeGuidance) && s.cfg.ReadIssues != nil
	tools.attachIssueIndex(&p, m, in.IssueIndexID)
	// Only the initial request may select an illustration for an opened
	// passage. Repairs reissue evidence IDs and must not inherit this map.
	promptInput := p
	if tools.fieldWorkflow && len(p.FieldHistory) != 0 {
		// Deduplicate reports that are actually present in the transcript.
		// Older saved conversations may have incomplete paired history.
		promptInput.Recent = slices.DeleteFunc(slices.Clone(p.Recent), func(msg string) bool {
			return slices.ContainsFunc(p.FieldHistory, func(exchange fieldExchange) bool { return exchange.Message == msg })
		})
		if slices.ContainsFunc(p.FieldHistory, func(exchange fieldExchange) bool { return exchange.Reply == privacy.ManualText(p.LastReply) }) {
			promptInput.LastReply = ""
		}
	}
	prompt, err := json.Marshal(struct {
		modelInput
		ImagesByEvidence map[string][]string `json:"images_by_evidence,omitempty"`
	}{promptInput, tools.manualImages(p.Manual)})
	if err != nil {
		return output{}, err
	}
	request.Prompt = string(prompt)
	if s.cfg.ImageOCR == nil {
		cleanup, err := stageImages(fieldPictures, &request)
		if err != nil {
			return output{}, err
		}
		defer cleanup()
		if len(request.Images) > 0 {
			tools.fieldImageReview = tools.fieldWorkflow
			s.observe(t, time.Time{}, Diagnostic{Stage: "image_input", Outcome: "direct", ImageCount: len(request.Images)})
		}
	}
	if err := s.current(ctx, t); err != nil {
		return output{}, err
	}
	closeTools := func() {}
	if !noTools {
		closeTools, err = tools.start(ctx, &request)
		if err != nil {
			return output{}, err
		}
	}
	start := time.Now()
	traceRuntime := s.cfg.ProductDB != nil || request.ComposeGuidance && !request.Handbook
	modelCtx := ctx
	cancelModel := func() {}
	reserved := false
	// Evidence-grounded guidance can finish from its own opened originals
	// if generation stalls, including an ordinary field reply with images.
	// Reserve the existing repair window
	// within the turn deadline; never rerun a tool or a pending handoff.
	fieldImages := tools.fieldDirectEligible(p) && len(request.Images) > 0
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) >= 90*time.Second &&
		request.ComposeGuidance && !request.Handbook && !request.Repair && !noTools &&
		(fieldImages || !m.Quoted && len(request.Images)+len(m.Images)+len(m.QuotedImages) == 0) &&
		request.ThreadID == "" && !p.ProbeBrief && !p.ScreenBrief && p.ScreenTask == "" &&
		p.HandoffHint == "" && !requestsHandoff(m) && !tools.skipRecovery(p) {
		reserve := 25 * time.Second
		if fieldImages {
			reserve = 40 * time.Second
		}
		modelCtx, cancelModel = context.WithDeadline(ctx, deadline.Add(-reserve))
		reserved = true
	}
	res, err := s.runModel(modelCtx, request)
	modelTimedOut := errors.Is(modelCtx.Err(), context.DeadlineExceeded)
	cancelModel()
	closeTools() // A correction must not reopen retrieval or register another matter.
	if request.ComposeGuidance && !request.Handbook && request.ThreadID == "" && len(res.Escalations)+len(res.Images) == 0 {
		check := next.screenQuestion(m, &p, t.Seq, s.now())
		if prior.AcceptedSeq == previousSeq {
			check = next.pairScreenQuestion(m, &p, prior, check, t.Seq, s.now())
		}
		if check != nil {
			defer func() {
				if result.Next == nil && len(res.Escalations)+len(res.Images) == 0 &&
					(errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, codex.ErrResult) || errors.Is(runErr, ErrUnverified)) &&
					(tools.readOnlyProbe() || errors.Is(runErr, context.DeadlineExceeded) && tools.emptyClientScreen(m, check)) {
					result = output{Next: check, Snapshot: check.Snapshot, verifiedStage: "screen_request"}
				}
			}()
		} else if p.ScreenFocus != "" && !m.Quoted && !requestsHandoff(m) {
			// Never resume a failed SDK turn. A verified network table and
			// original can support a separate, read-only comparison.
			defer func() {
				if result.Next != nil || len(res.Escalations)+len(res.Images) != 0 ||
					!(errors.Is(runErr, context.DeadlineExceeded) || errors.Is(runErr, codex.ErrResult) || errors.Is(runErr, ErrUnverified)) ||
					len(res.AnswerItems) > 1 || len(res.AnswerItems) == 1 && res.AnswerItems[0].Kind != "guidance" {
					return
				}
				tools.mu.Lock()
				defer tools.mu.Unlock()
				if body := tools.checkedNetworkRows(p); body != "" {
					check := &conversation{CaseID: next.CaseID, Revision: next.Revision, Original: next.Original,
						Instance: next.Instance, Snapshot: next.Snapshot, Site: next.Site, Facts: next.Facts,
						LastGuidance: body, LastComposed: true, AcceptedSeq: t.Seq}
					result = output{Next: check, Snapshot: check.Snapshot, verifiedCheck: body, verifiedStage: "proxy_screen_check"}
				}
			}()
		}
	}
	// Even with the current original in hand the SDK can time out. Discard
	// every model field. Keep only this user's observations for a read-only
	// check, never a pending tool action or a model thread.
	if (errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)) &&
		(tools.preloadQuery != "" || heartbeat) && len(res.Escalations)+len(res.Images) == 0 {
		check := next.packetFollowup()
		if check == "" && (heartbeat || redirectedProbe != "" && tools.preloadQuery == captureKeywords) {
			check = next.probeTimeout()
		}
		if check != "" && tools.readOnlyProbe() {
			if traceRuntime {
				s.observePhase(t, "runtime", start, context.DeadlineExceeded)
			}
			next.ProbeRequest, next.AcceptedSeq = check, t.Seq
			tools.activity("guidance", "fallback")
			return output{Next: &next, Snapshot: s.cfg.Snapshot}, context.DeadlineExceeded
		}
	}
	if err == nil {
		err = res.Validate()
	}
	if traceRuntime {
		s.observeModel(t, "runtime", start, res.Usage, err)
	}
	if reason := codex.ResultFailureReason(err); reason != "" {
		tools.activity("model_result", reason)
	}
	if p.FieldResolution && err == nil && len(res.AnswerItems) == 1 && res.AnswerItems[0].Kind == "resolution" && len(res.Escalations)+len(res.Images) == 0 && len(request.Images)+len(p.Images) > 0 {
		next.AcceptedSeq, next.ThreadID, next.Question = t.Seq, "", nil
		body := fieldResolutionObservation(res.AnswerItems[0].Text)
		tools.activity("field_resolution", "image_observed")
		return output{Body: body, Next: &next, Snapshot: s.cfg.Snapshot}, nil
	}
	// An explicit operator recovery report is already enough to close this
	// phase. If the image turn fails, do not claim to have read its pixels.
	if err != nil && ctx.Err() == nil && tools.fieldWorkflow && p.confirmedFieldResolution(m) &&
		len(res.Escalations)+len(res.Images)+len(tools.fieldHandoffs) == 0 && !tools.otherCall {
		next.AcceptedSeq, next.ThreadID = t.Seq, ""
		tools.activity("field_resolution", "operator_confirmed")
		return output{Body: fieldResolutionReply, Next: &next, Snapshot: s.cfg.Snapshot}, nil
	}
	if reserved && (errors.Is(err, context.DeadlineExceeded) || modelTimedOut) && ctx.Err() == nil &&
		len(res.AnswerItems)+len(res.Escalations)+len(res.Images) == 0 {
		fixed, failure := tools.recoverTimedOutAnswer(ctx, p, request)
		if failure == "" {
			res, err, request.Repair = fixed, nil, true
		}
	}
	// A prose repair cannot recover missing pixels. Keep the original failure
	// and ask for the three columns without reusing any model output.
	if (errors.Is(err, codex.ErrResult) || errors.Is(err, context.DeadlineExceeded)) &&
		request.ComposeGuidance && !request.Handbook && !request.Repair && request.ThreadID == "" &&
		len(request.Images) == 1 && len(res.AnswerItems)+len(res.Escalations)+len(res.Images) == 0 &&
		imageNotice == "" && !m.Quoted && len(m.QuotedImages) == 0 && !requestsHandoff(m) && tools.directPanel(p, next.Pictures) {
		check := &conversation{CaseID: next.CaseID, Revision: next.Revision, Original: next.Original,
			Instance: next.Instance, Snapshot: next.Snapshot, Site: next.Site, Facts: next.Facts, AcceptedSeq: t.Seq,
			Question: &codex.AnswerItem{Kind: "clarify", Field: "screenshot", Question: missingPanelRows}}
		return output{Next: check, Snapshot: check.Snapshot, verifiedStage: "screen_request"}, err
	}
	if request.ComposeGuidance && !request.Handbook && !request.Repair && len(m.Images) == 1 && ctx.Err() == nil {
		tools.mu.Lock()
		needsOwner := tools.needsScreenOwner(res, err)
		tools.mu.Unlock()
		if needsOwner && !m.Quoted && strings.TrimSpace(m.Text) == "" {
			if owner := s.screenCandidate(&p, m, prior, next, previousSeq); owner != nil {
				return next.askScreenOwner(owner, t.Seq), err
			}
			// A limit before any tool call must not discard a fresh upload.
			// With no confirmed owner, keep only this turn's image.
			if screenLimit(err) && request.ThreadID == "" {
				if check := next.screenQuestion(m, &p, t.Seq, s.now()); check != nil {
					return output{Next: check, Snapshot: check.Snapshot, verifiedStage: "screen_request"}, err
				}
			}
		}
	}
	// Keep the provider error for diagnostics. A completed ticket lookup
	// can supply its own receipt without a second read or any model text.
	if providerFailure(err) && ctx.Err() == nil && len(res.AnswerItems)+len(res.Escalations)+len(res.Images) == 0 {
		if receipt := tools.statusAfterFailure(m, p); receipt != "" {
			return output{issueReceipt: receipt, Snapshot: s.cfg.Snapshot}, err
		}
	}
	// The provider failed before making any tool call. Preserve the error
	// and discard the SDK state. Independent checks still require current
	// evidence, an unchanged scope and a valid delivery context.
	if providerFailure(err) && ctx.Err() == nil && request.ComposeGuidance && !request.Handbook && !m.Quoted &&
		res.ThreadID == "" && len(res.AnswerItems)+len(res.Escalations)+len(res.Images) == 0 &&
		(p.Previous == nil || prior.AcceptedSeq == previousSeq && prior.recentReply(m)) {
		if p.HandoffHint != "" && request.ThreadID == "" && res.Usage == (codex.Usage{}) {
			if out, ok := tools.directHandoff(ctx, m, p, &next, err); ok {
				return out, nil
			}
			return output{}, err
		}
		if tools.preloadQuery != "" {
			if check := tools.checkedProbeReport(ctx, p, observations, next); check != "" {
				next.AcceptedSeq = t.Seq
				if p.Previous == nil {
					next.LastGuidance, next.LastComposed = check, true
					return output{Next: &next, Snapshot: s.cfg.Snapshot, verifiedCheck: check, verifiedStage: "probe_check"}, err
				}
				next.ProbeRequest = check
				return output{Next: &next, Snapshot: s.cfg.Snapshot}, err
			}
		} else if request.ThreadID == "" && len(next.Pictures)+len(m.Images)+len(m.QuotedImages) == 0 {
			if res.Usage == (codex.Usage{}) && !requestsHandoff(m) {
				if check := tools.diagnosticAfterProviderFailure(ctx, p, err); check != "" {
					next.LastGuidance, next.LastComposed, next.AcceptedSeq = check, true, t.Seq
					return output{Next: &next, Snapshot: s.cfg.Snapshot, verifiedCheck: check, verifiedStage: "diagnostic_check"}, err
				}
			}
			if check, stage, link := tools.planFromOriginals(ctx, p, observations); check != "" {
				next.LastGuidance, next.LastComposed, next.AcceptedSeq, next.LastLinkIndex = check, true, t.Seq, link
				return output{Next: &next, Snapshot: s.cfg.Snapshot, verifiedCheck: check, verifiedStage: stage}, err
			}
		}
	}
	if errors.Is(err, codex.ErrTurn) && ctx.Err() == nil && request.ComposeGuidance && !request.Handbook &&
		len(res.AnswerItems)+len(res.Escalations)+len(res.Images)+len(next.Pictures)+len(m.QuotedImages) == 0 && !requestsHandoff(m) {
		if check := tools.failedAccessPrompt(p, observations); check != "" {
			next.ProbeRequest, next.AcceptedSeq = check, t.Seq
			return output{Next: &next, Snapshot: s.cfg.Snapshot}, err
		}
	}
	if request.ComposeGuidance && !request.Handbook && len(res.Escalations) == 0 && len(res.Images) == 0 &&
		errors.Is(err, codex.ErrResult) {
		if out, ok := tools.recoverUpgradeHandoff(ctx, m, &next); ok {
			return out, nil
		}
		if fixed, failure := tools.recoverStructure(ctx, p, request); failure == "" {
			res, err, request.Repair = fixed, nil, true
		} else if tools.probeBrief && ctx.Err() == nil && (failure == "timeout" || failure == "invalid_result" || failure == "invalid_citations") &&
			len(res.AnswerItems) == 0 && res.ThreadID == "" && tools.readOnlyProbe() {
			// Keep the original error and the operator's facts. The worker
			// independently rebuilds the check before delivering it.
			if check := next.probeFailure(invalidProbe); check != "" {
				next.ProbeRequest, next.AcceptedSeq = check, t.Seq
				tools.activity("guidance", "fallback")
				return output{Next: &next, Snapshot: s.cfg.Snapshot}, err
			}
		} else if failure == "no_eligible_passages" && p.Previous != nil && prior.AcceptedSeq == previousSeq &&
			prior.recentReply(m) && len(m.Images)+len(m.QuotedImages) == 0 && !requestsHandoff(m) && ctx.Err() == nil {
			// A failed reply must remain visible as a failure. Restore the
			// reported observations only if there was no tool decision.
			tools.mu.Lock()
			unused := !tools.called
			tools.mu.Unlock()
			if check := next.packetFollowup(); unused && check != "" {
				next.ProbeRequest, next.AcceptedSeq = check, t.Seq
				tools.activity("guidance", "fallback")
				return output{Next: &next, Snapshot: s.cfg.Snapshot}, err
			}
		} else if ctx.Err() == nil && len(next.Pictures)+len(m.Images)+len(m.QuotedImages) == 0 && !requestsHandoff(m) {
			if failure == "timeout" && !m.Quoted && res.ThreadID == "" && len(res.AnswerItems) == 0 {
				if check := tools.reportAfterRepairTimeout(ctx, p); check != "" {
					next.LastGuidance, next.LastComposed, next.AcceptedSeq = check, true, t.Seq
					return output{Next: &next, Snapshot: s.cfg.Snapshot, verifiedCheck: check}, err
				}
			}
			// A repair timeout or invalid citation is still a failure. Never
			// reuse the reply. Ask only for missing site facts when the
			// current turn independently opened the access recommendation.
			var check string
			switch failure {
			case "invalid_result":
				check = p.accessRequest(observations)
				if check == "" {
					check = tools.failedSiteQuestion(p)
					if check == menuReleaseCheck {
						next.MenuProduct = "nsag"
					}
				}
			case "invalid_citations", "runtime_error", "timeout":
				check = tools.failedAccessPrompt(p, observations)
			}
			if check != "" {
				next.ProbeRequest, next.AcceptedSeq = check, t.Seq
				return output{Next: &next, Snapshot: s.cfg.Snapshot}, err
			}
		}
	}
	if request.Handbook && ctx.Err() == nil && tools.needsManualRepair(&p, res, err) {
		if e := s.current(ctx, t); e != nil {
			return output{}, e
		}
		retry, e := json.Marshal(p)
		if e != nil {
			return output{}, e
		}
		request.Prompt = string(retry)
		request.ThreadID, request.MCP, request.Repair = "", nil, true
		res, err = s.runModel(ctx, request)
		if err == nil {
			err = res.Validate()
		}
	}
	if err != nil {
		return output{}, err
	}
	if tools.fieldWorkflow && len(tools.fieldHandoffs) == 1 {
		confirm := len(res.Escalations) == 0 && !slices.ContainsFunc(res.AnswerItems, func(item codex.AnswerItem) bool {
			return fieldDeclinesUpgradeHandoff.MatchString(item.Text)
		})
		if len(res.Escalations) == 1 {
			var decision duty.Decision
			confirm = json.Unmarshal(res.Escalations[0], &decision) == nil && decision.ProductID == tools.fieldHandoffs[0].ProductID &&
				len(decision.ConfirmRefs) == 1 && len(decision.CancelRefs) == 0
		}
		if confirm {
			// The model chose to transfer. The registered event supplies the
			// exact identifiers and reported failure when the final response
			// omitted its registration or used inconsistent redundant fields.
			if recovered, ok := tools.recoverUpgradeHandoff(ctx, m, &next); ok {
				if len(res.Escalations) == 0 {
					return recovered, nil
				}
				res.Escalations = recovered.Decisions
			}
		}
	}
	if len(res.Escalations) > 0 && s.cfg.CorpID == "" {
		return tools.rejectOutput("escalation_unavailable", ErrUnverified)
	}
	if len(res.Images) > 4 {
		return tools.rejectOutput("image_limit", ErrUnverified)
	}
	var lines []string
	if imageNotice != "" {
		lines = append(lines, imageNotice)
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	if request.ComposeGuidance && !request.Handbook {
		for _, part := range res.AnswerItems {
			if part.Kind == "clarify" {
				tools.observeClarification(part, len(res.AnswerItems) > 1)
			}
		}
	}
	if tools.fieldWorkflow && !request.Repair && len(res.AnswerItems) == 1 && len(res.Escalations)+len(res.Images) == 0 && !requestsHandoff(m) {
		item := res.AnswerItems[0]
		if item.Kind == "guidance" && slices.ContainsFunc(item.EvidenceIDs, func(id string) bool {
			_, known := tools.evidence[id]
			return !known && tools.missingEvidenceReason(id) == "unknown_evidence"
		}) {
			// An invalid handle cannot authorize any claim. Independently
			// review the candidate from its remaining current originals,
			// including a release implementation already opened this turn.
			ids := tools.reviewOriginals(ctx, p, item, "unverified_claim")
			if len(ids) != 0 {
				p.ReviewDraft = item.Text
				if fixed, failure := tools.repairPublished(ctx, p, request, ids); failure == "" {
					res, request.Repair = fixed, true
					tools.activity("citation_repair", "field_reviewed")
				}
			}
		}
	}
	if request.ComposeGuidance && !request.Handbook && !request.Repair && len(res.AnswerItems) == 1 &&
		len(res.Escalations)+len(res.Images)+len(next.Pictures)+len(m.QuotedImages) == 0 && !requestsHandoff(m) &&
		tools.unissuedCitation(res.AnswerItems[0]) {
		tools.activity("verification", "unknown_evidence")
		fixed, failure := tools.rebuildAnswer(ctx, p, request, true)
		if failure != "" {
			return output{}, ErrUnverified
		}
		res, request.Repair = fixed, true
	}
	if request.ComposeGuidance && !request.Handbook && !request.Repair &&
		len(res.Escalations)+len(res.Images)+len(next.Pictures)+len(m.QuotedImages) == 0 && !requestsHandoff(m) {
		if answer, ok := tools.accessBeforeVersion(p, res.AnswerItems); ok {
			res.AnswerItems, res.ThreadID = []codex.AnswerItem{answer}, ""
		}
	}
	used := make(map[string]bool)
	reported := make(map[string]bool)
	usages := make(map[string]bool)
	var suppressed, rejectedQuestion, located, matchedSource, withheld, ticketStatus bool
	checkClaims := len(s.cfg.Products) > 0
	compatibility := len(tools.facts) > 0 || strings.Contains(diagnosticContent(next.Original), "兼容")
	failedQuestion := tools.failedQuestion(p)
	// A general search hit is not a safe instruction while the model is
	// still asking which product or release the user has. Keep validating
	// citations but defer those instructions until the follow-up turn.
	awaitingScope := slices.ContainsFunc(res.AnswerItems, func(item codex.AnswerItem) bool {
		return item.Kind == "clarify" && (item.Field == "version" || item.Field == "product_version" ||
			item.Field == "product" || item.Field == "product_id")
	})
	if awaitingScope && !compatibility && tools.independentVersionQuestion(p, failedQuestion, res) {
		awaitingScope = false
	}
	var followUps []versionQuestion
	var excerpts []string
	for _, item := range res.AnswerItems {
		if p.ScreenReviewOnly && item.Kind == "clarify" && item.Field == "screenshot" {
			// An unreadable panel cannot justify a diagnosis embedded in a
			// question. Keep only the request for the missing observations.
			item.Question = missingPanelRows
			res.ThreadID = ""
		}
		if item.Kind == "resolution" {
			return tools.rejectOutput("unexpected_resolution", ErrUnverified)
		}
		if item.Kind == "network_panel" {
			if !request.ComposeGuidance || request.Handbook || request.Repair || len(request.Images) != 1 ||
				imageNotice != "" || m.Quoted || len(m.QuotedImages) != 0 || requestsHandoff(m) {
				return tools.rejectOutput("invalid_network_panel", ErrUnverified)
			}
			body := tools.transcribedPanel(p, next.Pictures, item.NetworkPanel)
			if body == "" {
				return tools.rejectOutput("invalid_network_panel", ErrUnverified)
			}
			next.LastGuidance, next.LastComposed, next.AcceptedSeq = body, true, t.Seq
			return output{Body: body, Composed: true, Next: &next, Snapshot: s.cfg.Snapshot}, nil
		}
		if item.Kind == "fact" || item.Kind == "" {
			line, err := tools.renderFact(item)
			if err != nil {
				if _, ok := tools.facts[item.VerificationRef]; !ok {
					return tools.rejectOutput("unknown_fact", err)
				}
				return tools.rejectOutput("fact_mismatch", err)
			}
			lines = append(lines, line)
			f := tools.facts[item.VerificationRef]
			reported[item.VerificationRef] = true
			if !slices.Contains(f.Missing, "product_or_usage") {
				usages[f.Usage] = true
			}
			if q, ok := tools.facts[item.VerificationRef].followUp(line); ok {
				followUps = append(followUps, q)
			}
			continue
		}
		if item.Kind == "guidance" {
			if s.cfg.Handbook != nil && len(item.EvidenceIDs) > 0 && strings.HasPrefix(item.EvidenceIDs[0], "H") {
				if tools.manualNeedsFact(m.Text, item.Text) {
					// Keep independently verified facts, never their manual paraphrase.
					suppressed = true
					continue
				}
				line, err := tools.manualAnswer(item)
				if err != nil {
					switch err {
					case errManualRelease:
						return tools.rejectOutput("manual_release", err)
					case errRestrictedManual:
						return tools.rejectOutput("manual_restricted", err)
					default:
						return tools.rejectOutput("manual_citation", err)
					}
				}
				if !awaitingScope {
					lines = append(lines, line)
					for _, id := range item.EvidenceIDs {
						used[id] = true
					}
				}
				continue
			}
			// A reviewed excerpt may explain an independent operation, but
			// cannot override a version or compatibility decision.
			for _, id := range item.EvidenceIDs {
				// A handle proves the lookup, but a later get can supersede
				// its status or fail. Only render the latest receipt.
				if tools.issueNotices[id] {
					if !ticketStatus && !awaitingScope {
						lines = append(lines, tools.issueReply)
						used[id], ticketStatus = true, true
					}
					continue
				}
				if hit, ok := tools.sources[id]; ok {
					if !used[id] {
						lines = append(lines, hit.label())
						used[id], located = true, true
						matchedSource = matchedSource || hit.statusText == ""
					}
					continue
				}
				c, ok := tools.evidence[id]
				if !ok {
					reason := tools.missingEvidenceReason(id)
					// Discard the entire uncited draft and SDK thread. A confirmed
					// product without a release can still advance the diagnosis.
					if (reason == "evidence_format" || reason == "unknown_evidence") && request.ComposeGuidance &&
						!request.Handbook && !request.Repair && !compatibility && len(res.AnswerItems) == 1 &&
						len(res.Escalations)+len(res.Images)+len(tools.evidence)+len(tools.sources)+len(tools.issueNotices) == 0 &&
						tools.singleCurrentNSAG() && p.missingInstalledVersion(m, prior, previousSeq) {
						tools.activity("verification", reason)
						tools.activity("product_scope", "version")
						next.Question = &codex.AnswerItem{Kind: "clarify", Field: "version",
							Question: "请补充这台 NSAG 的完整安装版本号，以便核对对应版本的排查步骤。"}
						next.AcceptedSeq = t.Seq
						return output{Body: next.Question.Question, Next: &next, Snapshot: s.cfg.Snapshot}, nil
					}
					// Keep the verification failure. Only a fixed question
					// based on the site details and a reviewed original may survive.
					if reason == "evidence_format" && request.ComposeGuidance && !request.Handbook && !request.Repair &&
						!compatibility && len(res.AnswerItems) == 1 && len(res.Escalations)+len(res.Images)+len(next.Pictures)+len(m.QuotedImages) == 0 &&
						!requestsHandoff(m) {
						if check := tools.failedAccessPromptLocked(p, observations); check != "" {
							tools.activity("verification", reason)
							next.ProbeRequest, next.AcceptedSeq = check, t.Seq
							return output{Next: &next, Snapshot: s.cfg.Snapshot}, ErrUnverified
						}
					}
					// Discard the entire draft, including any valid passages.
					// A paired probe can still ask for observations using only
					// the user's description. Never carry a model decision here.
					if request.ComposeGuidance && tools.probe != unspecified && pairedProbe.MatchString(tools.question) &&
						!compatibility && len(res.AnswerItems) == 1 && len(res.Escalations) == 0 && len(res.Images) == 0 &&
						len(p.Missing) == 0 && len(next.Pictures) == 0 && len(tools.evidence) > 0 &&
						len(tools.sources) == 0 && len(tools.issueNotices) == 0 && !requestsHandoff(m) {
						tools.activity("verification", reason)
						tools.activity("guidance", "fallback")
						next.ProbeRequest = tools.probe.fallback(observations)
						next.AcceptedSeq = t.Seq
						return output{Body: next.ProbeRequest, Next: &next, Snapshot: s.cfg.Snapshot}, nil
					}
					return tools.rejectOutput(reason, ErrUnverified)
				}
				if c.item.Excerpt == "" {
					return tools.rejectOutput("empty_evidence", ErrUnverified)
				}
				if awaitingScope {
					continue
				}
				// Full Git passages can contain unrelated sections, internal
				// links and examples. Only render the checked answer for them.
				if request.ComposeGuidance && c.item.Readable {
					if compatibility {
						suppressed = true
					} else {
						used[id], withheld = true, true
					}
					continue
				}
				if checkClaims && (reviewedClaim(c.item.Title, c.item.Excerpt) ||
					compatibility && !operationText.MatchString(c.item.Excerpt)) {
					suppressed = true
					continue
				}
				if !used[id] {
					lines = append(lines, c.item.Excerpt+"〔"+c.product+" · "+c.item.Title+"〕")
					if c.sourceHash != "" && !slices.Contains(excerpts, c.sourceHash) {
						excerpts = append(excerpts, c.sourceHash)
					}
					used[id] = true
				}
			}
			continue
		}
		if item.Kind != "clarify" {
			return tools.rejectOutput("unsupported_item", ErrUnverified)
		}
		if next.Question != nil {
			return tools.rejectOutput("duplicate_clarification", ErrUnverified)
		}
		if !validOptions(item.Options, next.Pictures) {
			return tools.rejectOutput("clarification_options", ErrUnverified)
		}
		if s.sanitizeMessage(item.Question) != item.Question {
			return tools.rejectOutput("clarification_restricted", ErrUnverified)
		}
		// Only this service may emit the citation and source-location markers
		// recognized by the group renderer. A model-authored clarification
		// cannot grant itself a verified heading.
		if strings.ContainsAny(item.Question, "〔〕") || strings.Contains(item.Question, " · 提交 ") {
			return tools.rejectOutput("clarification_citation", ErrUnverified)
		}
		if checkClaims && tools.sourceClaim(item) {
			tools.activity("clarification", "source_claim")
			res.ThreadID = ""
			q := "请补充现场报错原文或需要核对的具体行为。"
			if len(tools.sources) == 0 && !tools.branchAllowed("") {
				q = "本轮未核实指定分支的源码位置。请核对产品中心绑定的仓库和分支，以及最近一次拉取是否成功。"
			} else if len(tools.sources) == 0 {
				q = "本轮没有可核实的源码位置。" + q
			}
			item = codex.AnswerItem{Kind: "clarify", Field: "affected_object", Question: q}
		}
		// Report an explicit lookup even when the model only asks a follow-up.
		// Keep independent site questions, never an uncited ticket claim.
		if tools.issueReply != "" {
			if !ticketStatus && !awaitingScope {
				lines = append(lines, tools.issueReply)
				ticketStatus = true
			}
			if issueClarification.MatchString(item.Question) {
				continue
			}
		} else if request.ComposeGuidance && !request.Handbook && tools.singleCurrentNSAG() &&
			tools.unverifiedIssueQuestion(item.Question) {
			// Neither a reference nor a model claim is a lookup receipt.
			if !ticketStatus {
				note := "没有可核实的工单查询结果，未核实状态、正文或附件。"
				if issueLookupWithdrawn(tools.message) {
					note = "本轮未查询工单，未核实状态、正文或附件。"
					if issueClosure.MatchString(catalog.WithoutConfigExamples(tools.message)) {
						note = indexClosure + note
					}
				}
				lines = append(lines, note)
				ticketStatus = true
			}
			continue
		}
		// A generic device picker discards the packet history on the next
		// turn. When the node and pending check are known, use only the
		// reported observations and discard the draft and all its choices.
		if request.ComposeGuidance && item.Field == "affected_object" && p.Previous != nil &&
			tools.probe == applicationEndpoint && !request.Handbook && !compatibility &&
			len(res.AnswerItems) == 1 && len(res.Escalations)+len(res.Images)+len(next.Pictures)+len(p.Missing) == 0 &&
			!requestsHandoff(m) && probeOrigin(observations) != "发起端" {
			if check, _ := nextPacketCheck(observations); check != "" {
				tools.activity("clarification", "probe_progress")
				tools.activity("guidance", "fallback")
				next.ProbeRequest, next.AcceptedSeq = check, t.Seq
				return output{Body: check, Next: &next, Snapshot: s.cfg.Snapshot}, nil
			}
		}
		if reason := tools.probe.rejection(inlineText(item.Question), observations); reason != "" {
			return tools.rejectOutput(reason, ErrUnverified)
		}
		if checkClaims && claimText.MatchString(requestPrefix.ReplaceAllString(item.Question, "")) {
			// An asserted result embedded in a follow-up is still a claim.
			rejectedQuestion = true
			continue
		}
		if request.ComposeGuidance {
			// A question appended to a partial answer must concern the
			// failed side. It cannot add an unchecked 403 attribution.
			if failed := tools.failedProducts(); len(p.ProductQuestions) == 2 && len(res.AnswerItems) > 1 && len(failed) == 1 &&
				(!p.onlyProduct(failed[0], item.Question) || unsupportedDenialCause(observations, inlineText(item.Question))) {
				tools.activity("clarification", "product_mismatch")
				res.ThreadID = ""
				continue
			}
			if safe, reason := p.checkedClarification(item, observations); reason != "" {
				tools.activity("clarification", reason)
				// Resume only the delivered question, never the rejected SDK draft.
				item, res.ThreadID = safe, ""
			}
		}
		if request.ComposeGuidance && !request.Repair && !request.Handbook && len(res.AnswerItems) == 1 &&
			len(res.Escalations)+len(res.Images) == 0 && !compatibility && !requestsHandoff(m) {
			if version := p.imageVersionCandidate(next, item); version != "" {
				next.PendingImageVersion = version
				item.Question = fmt.Sprintf("图 %d 中读到的候选版本为 NSAG %s。请核对是否为本机当前安装版本，正确请回复「确认」，有出入请发产品名称和完整安装版本。", next.Pictures[0].Number, version)
				res.ThreadID = ""
				tools.activity("image_version", "pending")
			}
		}
		if item.ImageVersionHint != nil || request.ComposeGuidance && len(next.Pictures) > 0 &&
			(item.Field == "version" || item.Field == "product_version") && packageRelease.MatchString(item.Question) {
			// A model transcription is not a stored option or conversation fact.
			item.ImageVersionHint, res.ThreadID = nil, ""
			if next.PendingImageVersion == "" {
				item.Question = "请补充对应设备的产品名称和完整安装版本。"
				tools.activity("image_version", "ignored")
			}
		}
		if request.ComposeGuidance && !request.Handbook && len(res.AnswerItems) == 1 && len(res.Escalations)+len(res.Images) == 0 &&
			prior.AcceptedSeq == previousSeq && !compatibility {
			if p.ScreenTask == "compare_monitor" && s.cfg.ImageOCR == nil && item.Field == "affected_object" {
				item.Options = nil
				if !next.acceptMonitorRows(item.MonitorRows) && len(item.MonitorRows) > 0 {
					item.Question = "截图中的设备和页签还需要核实。请按发图顺序只回复「第一张」或「第二张」。"
				}
			}
			next.refinePairQuestion(m, &p, prior, &item, s.now())
		}
		item.MonitorRows = nil
		if p.ScreenTask != "" {
			res.ThreadID = ""
		}
		next.Question, next.AcceptedSeq = &item, t.Seq
		next.SingleProductScreen = (item.Field == "product" || item.Field == "product_id") &&
			len(m.Images) == 1 && len(next.Pictures) == 1 && len(p.Missing) == 0 && !m.Quoted
		lines = append(lines, item.Question)
		if request.ComposeGuidance && !request.Handbook && !m.Quoted && len(res.AnswerItems) == 1 &&
			len(res.Escalations)+len(res.Images)+len(next.Pictures)+len(p.Missing) == 0 && !requestsHandoff(m) {
			if hint := p.productListHint(item); hint != "" {
				lines = append(lines, hint)
			}
		}
	}
	if matchedSource {
		lines = append(lines, "以上仅为关键词命中的源码位置，无法据此确认功能或故障原因。本轮未在线核实上游是否有更新。")
	}
	if len(usages) == 1 {
		for usage := range usages {
			next.VerifiedUsage = usage
		}
	}
	var gap string
	if request.ComposeGuidance && !request.Handbook && !compatibility && !awaitingScope &&
		!ticketStatus && !located && !suppressed && !requestsHandoff(m) &&
		len(res.Escalations)+len(res.Images)+len(p.Missing)+len(p.Images)+len(m.QuotedImages)+len(next.Pictures) == 0 {
		gap = tools.incompleteSearch(used)
	}
	if gap != "" {
		// Validate the independent answer on its own. Only next.Question
		// can contain a checked, resumable follow-up, never the raw draft.
		res.AnswerItems = slices.DeleteFunc(res.AnswerItems, func(item codex.AnswerItem) bool {
			return item.Kind == "clarify"
		})
	} else if rejectedQuestion {
		suppressed = true
	}
	if len(reported) < len(tools.facts) || suppressed && len(reported) == 0 {
		lines = append(lines, "版本或兼容性结论尚待核验，普通资料不能作为确认依据。")
	}
	if next.Question == nil && len(followUps) == 1 {
		q := followUps[0]
		next.PendingVersion = &q.slot
		next.Question = &codex.AnswerItem{Kind: "clarify", Field: "version", Question: q.text}
	}
	var screen []picture
	if next.Question == nil && s.cfg.ImageOCR == nil {
		// Keep only an original single image or the one selected during
		// clarification, with its original object, number and expiration.
		if len(next.Pictures) == 1 && len(m.QuotedImages) == 0 {
			screen = next.Pictures
		}
		next.Pictures = nil
	}
	if len(p.Missing) == 0 && !tools.called && !suppressed && next.Question != nil && !noTools {
		next.ThreadID = res.ThreadID
	}
	out := output{Body: strings.Join(lines, "\n\n"), Next: &next, Snapshot: s.cfg.Snapshot, Decisions: res.Escalations, proofs: maps.Clone(tools.facts), Joint: len(reported) > 0}
	out.handoffSummary = tools.handoffSummary
	if next.Question != nil && gap == "" && request.ComposeGuidance && !request.Handbook && !request.Repair &&
		!compatibility && !suppressed && !located && !ticketStatus && !requestsHandoff(m) &&
		len(res.Escalations)+len(res.Images)+len(next.Pictures)+len(m.Images)+len(m.QuotedImages)+len(p.Images) == 0 {
		if body, index := tools.answerBeforePagePrompt(p, *next.Question, res.AnswerItems); body != "" {
			tools.activity("clarification", "unrelated_page")
			out.Body, out.Composed, out.LinkIndex = body, true, index
			next.Question, next.ThreadID = nil, ""
		}
	}
	// Consider a draft only after every ID has passed the normal publication
	// checks. Keep only individually reviewed excerpts as a fallback.
	var imageRefs []string
	if !out.Composed && (gap == "" || withheld) && request.ComposeGuidance && len(res.AnswerItems) > 0 && len(res.Escalations) == 0 && (len(res.Images) == 0 || withheld) &&
		len(p.Missing) == 0 && !compatibility && !suppressed && !located && len(used) > 0 {
		p.allowScreenCheck = p.ScreenBrief && withheld && out.Body == "" && len(res.Images) == 0 && len(res.AnswerItems) == 1
		if body, index, refs := tools.composePublished(ctx, p, request, res.AnswerItems); body != "" {
			out.Body, out.Composed, out.LinkIndex, imageRefs = body, true, index, refs
		}
	}
	if !out.Composed && tools.fieldWorkflow && p.confirmedFieldResolution(m) &&
		len(res.Escalations)+len(res.Images)+len(tools.fieldHandoffs) == 0 && !tools.otherCall {
		next.AcceptedSeq, next.Question, next.ThreadID = t.Seq, nil, ""
		tools.activity("field_resolution", "operator_confirmed")
		return output{Body: fieldResolutionReply, Next: &next, Snapshot: s.cfg.Snapshot}, nil
	}
	if withheld && !out.Composed && out.Body == "" {
		if request.ComposeGuidance && !request.Handbook && !suppressed && !compatibility &&
			len(res.Images)+len(res.Escalations) == 0 && len(res.AnswerItems) == 1 && res.AnswerItems[0].Kind == "guidance" {
			if body := tools.checkedNetworkRows(p); body != "" {
				out.Body, out.Composed = body, true
			}
		}
	}
	if withheld && !out.Composed && out.Body == "" {
		tools.activity("guidance", "fallback")
		out.Body = tools.probe.fallback(observations)
		if out.Body != "" && next.Question == nil && len(res.Escalations) == 0 && len(res.Images) == 0 {
			next.ProbeRequest, next.AcceptedSeq = out.Body, t.Seq
		}
		if out.Body == "" {
			access := p.accessRequest(observations)
			wiring := p.wiringRequest(tools.question, m.Text)
			switch {
			case p.Previous != nil && tools.commandOnlyFailure():
				out.Body = "成功只说明本次请求正常，不能据此判断其他路由。先保留服务现状，不因这一条命令报错做变更。请只读核对命令是否适用于当前版本和实际部署的组件。"
				if strings.Contains(tools.question, "路由") {
					out.Body += "若仍需查管理路由，请按实际组件只读核对目标路由与对应请求。"
				}
			case commandFailure.MatchString(m.Text) && !commandImpact.MatchString(strings.TrimSpace(m.Text)) && !businessResult.MatchString(observations):
				out.Body = commandCheck
			case tools.needsProductSplit(p):
				pair := strings.ToUpper(tools.site[0].ProductID) + " 和 " + strings.ToUpper(tools.site[1].ProductID)
				out.Body = "请分别说明 " + pair + " 各自在哪一步报错，并附上脱敏后的完整提示，以便逐台核对。"
			case wiring != "":
				out.Body = wiring
			case access != "":
				out.Body = access
			case p.LastReply == "" && pageFailure.MatchString(m.Text) && !strings.ContainsAny(observations, "→>"):
				out.Body = "我还无法核实这一步。请补充当前所在页面的名称和脱敏后的完整提示。"
			default:
				out.Body = "现有依据还不足以给出可靠结论，请先保留当前配置。"
				if tools.beforeStandbyJoin() {
					out.Body = "暂未核实同步范围，先暂停组建，保留现网通路。分别备份两端配置，逐项对照在用业务资源、绑定和策略，标明哪一端缺少哪些依赖。确认同步方向和回退办法前，不要覆盖配置或切换。"
				} else if p.DiagnosticFocus != "" && next.Question == nil && (p.Previous == nil || prior.UnresolvedDiagnostic) &&
					len(res.Escalations)+len(res.Images)+len(next.Pictures) == 0 && !requestsHandoff(m) {
					next.UnresolvedDiagnostic, next.AcceptedSeq = true, t.Seq
				}
				if s.cfg.CorpID != "" && next.handoffTarget() && len(res.Escalations)+len(res.Images)+len(next.Pictures) == 0 && !requestsHandoff(m) {
					out.Body += "\n\n如需研发核对，请回复“刚才这个问题请转研发”。"
					next.HandoffOnly, next.AcceptedSeq = true, t.Seq
				}
			}
			if (siteChecks[out.Body] != nil || out.Body == accessVersionCheck) && next.Question == nil && len(res.Escalations) == 0 && len(res.Images)+len(next.Pictures) == 0 {
				next.ProbeRequest, next.AcceptedSeq = out.Body, t.Seq
			}
		}
	}
	if gap != "" && out.Body != "" && (!withheld || out.Composed) {
		out.Body += "\n\n" + gap
		if out.Composed && next.Question != nil {
			// Preserve one paragraph for the validated clarification after
			// the service notice, both on the wire and in the resumed turn.
			if strings.ContainsAny(next.Question.Question, "\r\n") {
				next.Question.Question = strings.Join(strings.Fields(next.Question.Question), " ")
			}
			out.Body += "\n\n" + next.Question.Question
			next.PendingProduct = failedQuestion
		}
	}
	if s.cfg.CorpID != "" && unsupportedNotice.MatchString(out.Body) {
		return tools.rejectOutput("unsupported_notice", ErrUnverified)
	}
	for _, id := range res.Images {
		if awaitingScope {
			break
		}
		im, ok := tools.approvedImage(id, used)
		if !ok {
			return tools.rejectOutput("unapproved_image", ErrUnverified)
		}
		// Git passages are withheld until the text passes review. A repair
		// can drop a passage without invalidating the remaining answer.
		if withheld && !slices.ContainsFunc(imageRefs, func(ref string) bool {
			return im.matches(tools.evidence[ref], s.cfg.Clock())
		}) {
			continue
		}
		out.Images = append(out.Images, im)
	}
	if term := tools.unresolvedSourceTerm(); term != "" && request.ComposeGuidance && !located && !ticketStatus &&
		!compatibility && len(p.Missing) == 0 && len(res.Escalations) == 0 && !requestsHandoff(m) {
		out.gapReason = "knowledge_gap"
		if strings.Contains(out.Body, term) && unverifiedAbsence.MatchString(out.Body) {
			out.Body = "本轮已查阅相关正式资料并查证匹配版本源码，尚未核实「" + term + "」的字段定义和适用范围。该项需要进一步查证。若有该字段的原始文档或交付版本，请提供出处以便继续核对。"
			out.Composed, out.LinkIndex, out.Images = false, 0, nil
			next.Question, next.ThreadID = nil, ""
		}
	}
	// A repair can drop the requested illustration. Save exactly the text
	// and images that survived review so a repeat sends the same answer.
	if out.Composed && len(out.Images)+len(p.Images)+len(m.QuotedImages) == 0 {
		out.Body = withoutImageHint(out.Body)
	}
	if next.Question == nil && gap == "" && len(p.Missing) == 0 && (len(used) > 0 || out.Composed) && !located && !ticketStatus && !suppressed && len(tools.facts) == 0 && (!withheld || out.Composed) {
		next.LastGuidance = out.Body
		next.LastLinkIndex = out.LinkIndex
		next.LastComposed = out.Composed
		if out.Composed && screen != nil {
			next.Pictures = screen
		}
		for _, im := range out.Images {
			next.LastImageIDs = append(next.LastImageIDs, im.ID)
		}
		if out.Composed && len(p.Images)+len(m.QuotedImages) == 0 {
			if id := tools.menuProduct(); p.Previous == nil || id == prior.MenuProduct {
				next.MenuProduct = id
			}
		}
		next.AcceptedSeq = t.Seq
	}
	// A selected notice or file location is not proof of delivery or of
	// the cause of the incident. Delivery gets its own event.
	if located && !ticketStatus && next.Question == nil && !suppressed && len(next.Site) == 2 &&
		len(res.Escalations)+len(res.Images)+len(p.Images)+len(p.Missing)+len(m.QuotedImages) == 0 &&
		!requestsHandoff(m) && !directTransfer.MatchString(handoffText(m.Text)) {
		next.SourceNodes, next.AcceptedSeq = true, t.Seq
	}
	if ticketStatus {
		tools.activity("issue_reply", "notice")
	}
	if out.gapReason == "" && tools.knowledgeChecked && request.ComposeGuidance && !compatibility && !ticketStatus && !located && !awaitingScope &&
		len(p.Missing) == 0 && len(res.Escalations) == 0 && !requestsHandoff(m) && knowledgeLimitation.MatchString(out.Body) {
		out.gapReason = "knowledge_gap"
	}
	if out.gapReason == "" && request.ComposeGuidance && !out.Composed && !compatibility && !ticketStatus && !located && !awaitingScope &&
		len(p.Missing) == 0 && len(res.Escalations) == 0 && !requestsHandoff(m) &&
		(withheld || gap != "" || next.Question == nil && tools.knowledgeChecked && len(used) == 0) {
		switch {
		case gap != "" || len(tools.failedProducts()) > 0:
			out.gapReason = "source_unavailable"
		case len(used) == 0 && tools.knowledgeChecked:
			out.gapReason = "knowledge_gap"
		case withheld:
			out.gapReason = "answer_quality"
		}
	}
	if !out.Composed {
		out.passages = excerpts
	}
	if matchedSource {
		tools.activity("source_reply", "locations")
	} else if located {
		tools.activity("source_reply", "status")
	}
	return out, nil
}

const symptom = `(?:无法登录|服务不可用)`

var (
	knowledgeLimitation = regexp.MustCompile(`(?:资料|文档|手册|源码)(?:中|里)?[，、, ]*(?:尚)?(?:未见|未记载|没有记载|未覆盖|未找到|未查到|没有关于|未能核实|无法核实|无法确认|不足以确认)`)
	unverifiedAbsence   = regexp.MustCompile(`没有名为|不存在名为|没有(?:该|此)字段|不存在(?:该|此)字段|因此不存在|因此不支持|不支持该字段`)
	pageFailure         = regexp.MustCompile(`(?:页面|界面|管理台|菜单).{0,24}(?:没有选项|报错|失败|没有权限|卡住|点不了|无法保存)`)
	wiringPlan          = regexp.MustCompile(`(?:进场前|还没(?:有)?(?:接线|开始配置)|尚未(?:接线|配置)|首次组建|(?:首次|第一次)(?:组|做|部署|搭建)(?:双机)?热备)[^\n]{0,100}(?:连线|接线|接口|地址|网段)|(?:还没|尚未)接线`)
	// Match the command and its error together. A later observation such
	// as a missing menu option may concern a different operation.
	commandFailure = regexp.MustCompile(`(?i)(?:命令|\b(?:docker|podman|kubectl|systemctl)[ \t]+[\w-]+)[^。！？；;，,\n]{0,80}[，,：:\s]*` +
		`(?:(?:提示|显示|返回|输出)[：:\s]*(?:找不到|不存在|没有|异常|错误)|报错|执行失败|no such|not found|failed|error)`)
	deviceLabel = regexp.MustCompile(`(?i)(?:图(?:片)?|设备|节点|网关)\s*[一二三四甲乙丙丁a-d1-4]|[一二三四1-4]\s*(?:台|张|号|个)|[主备](?:机|节点)|[左右上下](?:边|图|侧)`)
	claimText   = regexp.MustCompile(`(?i)兼容|支持|适配|可用|能否|已(?:经)?(?:修复|解决)|已知缺陷|compatib|support(ed|s)?\b` +
		`|(?:可以?|能够?|无法|允许|禁止)\s*(?:(?:使用|用|通过|以)[^，。；！？,;!?\n]+)?(?:正常|直接)?登录` +
		`|版本号?(?:是|为)\s*v?\d+\.\d+`)
	operationText = regexp.MustCompile(`点击|选择|打开|进入|导入|导出|查看|检查|核对|对比|下载|上传|填写|保存`)
	requestPrefix = regexp.MustCompile(`^\s*(?:请问[，,\s]*)?[您你]?能否\s*(?:补充|提供|上传|发来|补发)`)
	releaseScope  = regexp.MustCompile(`(?i)(?:版本|升级|降级|\d+\.(?:\d+|x))[^，。；！？,;!?\n]*` + symptom)
	faultTitle    = regexp.MustCompile(`(?:^|[\s：:·/（【_-])(?:用户|客户端)?` + symptom)
	faultContext  = regexp.MustCompile(`(?:(?:如果|若|当)(?:用户)?|提示|报错|出现)[:：]?\s*[“「"]?` + symptom +
		`|` + symptom + `(?:[”」"]?时|问题|故障|排查)`)
)

// Only reviewed steps may describe a symptom. Remove just its label from
// the check so a second claim in the same sentence still requires proof.
func reviewedClaim(title, excerpt string) bool {
	return reviewedClaimMatch(title, excerpt) != ""
}

func reviewedClaimMatch(title, excerpt string) string {
	if diagnosticIssue.MatchString(excerpt) && strings.Contains(excerpt, "先确认") {
		title = strings.ReplaceAll(title, "内容兼容与", "内容与")
		excerpt = diagnosticContent(excerpt)
	}
	if operationText.MatchString(excerpt) {
		title = strings.ReplaceAll(title, "售后支持", "")
		if !releaseScope.MatchString(title) {
			title = faultContext.ReplaceAllString(title, "")
			title = faultTitle.ReplaceAllString(title, "")
		}
		if !releaseScope.MatchString(excerpt) {
			excerpt = faultContext.ReplaceAllString(excerpt, "")
		}
	}
	if match := claimText.FindString(title); match != "" {
		return match
	}
	return claimText.FindString(excerpt)
}

// A device label in a later clause ("NSAG 登录失败，想看其中一台的日志")
// does not qualify the product in the opening clause. Conversely, never
// transfer a product mentioned only alongside one particular device.
func (s *Service) sharedPictureProduct(text string, o catalog.Observation) bool {
	if !deviceLabel.MatchString(text) {
		return true
	}
	i := strings.IndexAny(text, "，,。；;：:\n")
	if i < 0 || deviceLabel.MatchString(text[:i]) {
		return false
	}
	opening := catalog.Observe(s.cfg.Products, text[:i], o.Source, o.At)
	return len(opening) == 1 && opening[0].ProductID == o.ProductID
}

func productListLabel(product retrieval.ProductInfo) string {
	code := strings.ToUpper(product.ID)
	name := strings.Join(strings.Fields(product.Name), " ")
	if name != "" && !strings.EqualFold(name, code) {
		code += " · " + name
	}
	return code
}

// Keep directory suggestions separate from the stored clarification.
// Only enabled group defaults are candidates for an ambiguous first turn.
func (p *modelInput) productListHint(item codex.AnswerItem) string {
	if (item.Field != "product" && item.Field != "product_id") || p.Previous != nil || len(p.Site)+len(item.Options) != 0 ||
		len(p.Products) == 0 || len(p.Defaults) == 1 || strings.Contains(item.Question, "产品列表") {
		return ""
	}
	const hint = "不确定时，可回复“产品列表”查看已接入的产品。"
	if len(p.Defaults) == 0 || len(p.Defaults) > 5 {
		return hint
	}
	var labels []string
	for _, product := range p.Products {
		if slices.Contains(p.Defaults, product.ID) {
			labels = append(labels, productListLabel(product))
		}
	}
	return "本群常用产品有 " + strings.Join(labels, "、") + "。" + hint
}

func (s *Service) productList(issue bool) string {
	var rows []string
	for _, product := range s.products() {
		rows = append(rows, productListLabel(product))
	}
	if len(rows) == 0 {
		return "当前没有已启用的售后产品，请联系管理员核对产品配置。"
	}
	prompt := "请回复对应的产品编码。"
	if issue {
		prompt = "请回复这张工单对应的产品编码和问题简述。"
	}
	return "已启用的售后产品\n\n" + strings.Join(rows, "\n") + "\n\n" + prompt
}

func (s *Service) products() []retrieval.ProductInfo {
	if len(s.cfg.Products) == 0 {
		if s.cfg.Knowledge == nil {
			return nil
		}
		return s.cfg.Knowledge.Products()
	}
	var active []retrieval.ProductInfo
	for _, p := range s.cfg.Products {
		if p.Enabled {
			active = append(active, retrieval.ProductInfo{ID: p.ID, Name: p.Name, Aliases: p.Aliases})
		}
	}
	return active
}
