package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/im/dingtalk"
)

type supportCardAPI interface {
	CreateSupportCard(context.Context, string, string, string, map[string]string, dingtalk.SupportCardQuestion) (dingtalk.SupportCardReceipt, error)
	UpdateSupportCardProgress(context.Context, string, string, string, dingtalk.SupportCardQuestion) error
	CloseSupportCard(context.Context, string, string, string, bool, dingtalk.SupportCardQuestion) error
	FinishSupportCard(context.Context, string, string, dingtalk.SupportDelivery, string, dingtalk.SupportCardQuestion) error
	MarkSupportCardUnconfirmed(context.Context, string, string) error
}

type supportCardStore interface {
	ProgressTurns(context.Context, []string) ([]aftersales.ProgressTurn, error)
	ProgressCards(context.Context, []string) ([]aftersales.ProgressCard, error)
	ProgressCard(context.Context, string) (aftersales.ProgressCard, bool, error)
	ReserveProgressCard(context.Context, string, string, []string) (bool, error)
	AdvanceProgressCard(context.Context, string, string, string, string) (bool, error)
}

type progressCards struct {
	options options
	api     supportCardAPI
	service supportCardStore
	locks   [64]sync.Mutex
	stages  sync.Map
	shown   sync.Map
}

func (p *progressCards) lock(id string) func() {
	mutex := p.turnLock(id)
	mutex.Lock()
	return mutex.Unlock
}

func (p *progressCards) turnLock(id string) *sync.Mutex {
	return &p.locks[int(sha256.Sum256([]byte(id))[0])%len(p.locks)]
}

func cardTrackID(turnID string) string { return "support-" + turnID }

func progressQuestion(t aftersales.ProgressTurn) dingtalk.SupportCardQuestion {
	return dingtalk.SupportCardQuestion{ChatID: t.ChatID, MessageID: t.SourceMessageID, Preview: t.QuestionPreview, AskerID: t.ReplyToUserID, AskerName: t.AskerName}
}

// Diagnostics contain only bounded stage identifiers. Never put raw model
// reasoning, arguments, customer inputs or errors into the conversation.
func (p *progressCards) observe(d aftersales.Diagnostic) {
	var stage string
	switch {
	case d.Stage == "retrieval" || strings.HasPrefix(d.Stage, "retrieval_"):
		stage = "正在检索产品知识库…"
	case d.Stage == "source_tool" || d.Stage == "source_verify" || d.Stage == "read_document" || d.Stage == "product_context":
		stage = "正在核对技术资料…"
	case d.Stage == "verification" || d.Stage == "citation_repair" || d.Stage == "guidance" || d.Stage == "runtime":
		stage = "正在校验和整理答案…"
	}
	if stage != "" {
		p.stages.Store(d.Turn, stage)
	}
}

func (p *progressCards) advance(ctx context.Context, id, from, to, messageID string) bool {
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	ok, err := p.service.AdvanceProgressCard(write, id, from, to, messageID)
	if err != nil {
		log.Print("support_card_registry outcome=unavailable")
	}
	return err == nil && ok
}

// The service's reservation commits before the first external call. On a
// restart an uncertain creation is never replayed as a new group message.
func (p *progressCards) start(ctx context.Context, t aftersales.ProgressTurn) {
	if t.ChatID != p.options.chat || len(t.AtUserIDs) > p.options.maxMentions {
		return
	}
	if len(t.MentionNames) != len(t.AtUserIDs) {
		return
	}
	if err := (dingtalk.SupportDelivery{Text: "正在思考…", AtUserIDs: t.AtUserIDs, MaxBytes: p.options.maxBytes, MaxMentions: p.options.maxMentions}).ValidatePayload(); err != nil {
		return
	}
	ok, err := p.service.ReserveProgressCard(ctx, t.TurnID, p.options.cardTemplate, t.AtUserIDs)
	if err != nil || !ok {
		return
	}
	call, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	question := progressQuestion(t)
	r, err := p.api.CreateSupportCard(call, p.options.cardTemplate, cardTrackID(t.TurnID), t.ChatID, t.MentionNames, question)
	if err != nil {
		// A rejected create/deliver may leave a progress-only card. Closing by
		// stable ID is safe because no business answer was ever handed to it.
		p.close(ctx, aftersales.ProgressCard{TurnID: t.TurnID, Template: p.options.cardTemplate, Status: "creating"}, "将通过群消息回复。", false, question)
		log.Print("support_card_create outcome=fallback")
		return
	}
	if p.advance(ctx, t.TurnID, "creating", "open", r.CarrierID) {
		// The template's pending view is renderer-owned. Schedule the first
		// visible progress row as soon as the card can be updated, even when
		// the agent has yet to report a more specific stage.
		p.stages.LoadOrStore(t.DiagnosticID, "正在思考…")
		log.Print("support_card_create outcome=delivered")
	}
}

func (p *progressCards) close(ctx context.Context, c aftersales.ProgressCard, text string, failed bool, question dingtalk.SupportCardQuestion) {
	if c.Status != "closing" && !p.advance(ctx, c.TurnID, c.Status, "closing", "") {
		return
	}
	call, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := p.api.CloseSupportCard(call, c.Template, cardTrackID(c.TurnID), text, failed, question); err != nil {
		p.advance(ctx, c.TurnID, "closing", "failed", "")
		log.Print("support_card_close outcome=unconfirmed")
		return
	}
	p.advance(ctx, c.TurnID, "closing", "closed", "")
	log.Print("support_card_close outcome=closed")
}

func (p *progressCards) tick(ctx context.Context) {
	cards, err := p.service.ProgressCards(ctx, nil)
	if err != nil {
		log.Print("support_card_registry outcome=unavailable")
		return
	}
	tracked := make([]string, 0, len(cards))
	for _, c := range cards {
		tracked = append(tracked, c.TurnID)
	}
	turns, err := p.service.ProgressTurns(ctx, tracked)
	if err != nil {
		return
	}
	for _, t := range turns {
		mutex := p.turnLock(t.TurnID)
		if !mutex.TryLock() {
			continue
		}
		p.syncTurn(ctx, t)
		mutex.Unlock()
		if t.Status != "queued" && t.Status != "running" && t.Status != "committed" {
			p.stages.Delete(t.DiagnosticID)
			p.shown.Delete(t.TurnID)
		}
	}
}

func (p *progressCards) syncTurn(ctx context.Context, t aftersales.ProgressTurn) {
	c, exists, err := p.service.ProgressCard(ctx, t.TurnID)
	if err != nil {
		return
	}
	if !exists {
		if t.Status == "queued" || t.Status == "running" {
			p.start(ctx, t)
		}
		return
	}
	question := progressQuestion(t)
	if c.Status == "creating" || c.Status == "closing" {
		p.close(ctx, c, "将通过群消息回复。", false, question)
		return
	}
	if c.Status == "answering" && t.Status != "queued" && t.Status != "running" && t.Status != "committed" {
		p.unconfirmed(ctx, c)
		return
	}
	if c.Status != "open" {
		return
	}
	switch t.Status {
	case "queued", "running", "committed":
		stage, present := p.stages.Load(t.DiagnosticID)
		shown, _ := p.shown.Load(t.TurnID)
		if present && stage != shown && time.Since(time.UnixMilli(c.UpdatedMS)) >= 800*time.Millisecond {
			call, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := p.api.UpdateSupportCardProgress(call, c.Template, cardTrackID(t.TurnID), stage.(string), question)
			cancel()
			if err == nil {
				p.shown.Store(t.TurnID, stage)
				log.Print("support_card_progress outcome=updated")
			}
		}
	case "sent":
		p.close(ctx, c, "已通过群消息回复。", false, question)
	case "cancelled":
		p.close(ctx, c, "本轮处理已取消。", true, question)
	default:
		p.close(ctx, c, "本轮处理已结束，请查看回复状态。", true, question)
	}
}

func (p *progressCards) unconfirmed(ctx context.Context, c aftersales.ProgressCard) {
	call, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := p.api.MarkSupportCardUnconfirmed(call, c.Template, cardTrackID(c.TurnID)); err != nil {
		log.Print("support_card_close outcome=unconfirmed")
	}
	p.advance(ctx, c.TurnID, "answering", "unconfirmed", "")
}

func (p *progressCards) run(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		p.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (p *progressCards) sender(fallback aftersales.Sender) aftersales.Sender {
	return func(ctx context.Context, d aftersales.Delivery) aftersales.Confirmation {
		if d.ChatID != p.options.chat || len(d.Images) != len(d.MediaIDs) || p.options.validateDelivery(d) != nil {
			return fallback(ctx, d)
		}
		unlock := p.lock(d.TurnID)
		defer unlock()
		defer p.stages.Delete(fmt.Sprintf("%x", sha256.Sum256([]byte(d.TurnID)))[:16])
		defer p.shown.Delete(d.TurnID)
		c, exists, err := p.service.ProgressCard(ctx, d.TurnID)
		if err != nil {
			return aftersales.Confirmation{Status: "unknown"}
		}
		question := dingtalk.SupportCardQuestion{ChatID: d.ChatID, MessageID: d.MessageID, Preview: d.QuestionPreview, AskerID: d.ReplyToUserID, AskerName: d.AskerName}
		// The developer roster is resolved at final handoff. Keep the real
		// R&D notification at that time, even if it happens to include the
		// same person who was mentioned on the progress card.
		if d.ProductID != "" {
			if exists && (c.Status == "creating" || c.Status == "open" || c.Status == "closing") {
				p.close(ctx, c, "将通过群消息回复并提醒研发。", false, question)
			}
			return fallback(ctx, d)
		}
		// A short, directly verified answer may reach the outbox before the
		// progress poller. Reserve and deliver its card here if still eligible.
		if !exists {
			turns, err := p.service.ProgressTurns(ctx, []string{d.TurnID})
			if err == nil {
				for _, t := range turns {
					if t.TurnID == d.TurnID {
						p.start(ctx, t)
						break
					}
				}
			}
			c, exists, err = p.service.ProgressCard(ctx, d.TurnID)
			if err != nil {
				return aftersales.Confirmation{Status: "unknown"}
			}
		}
		if !exists {
			return fallback(ctx, d)
		}
		if c.Status == "answered" {
			// The final card was accepted before the prior outbox transaction
			// could be recorded; never publish the same ordinary reply again.
			return aftersales.Confirmation{Status: "sent"}
		}
		if c.Status == "answering" || c.Status == "unconfirmed" {
			// A formal answer may already be visible. Preserve the unknown
			// receipt rather than sending a duplicate ordinary reply.
			return aftersales.Confirmation{Status: "unknown"}
		}
		if c.Status == "creating" || c.Status == "closing" {
			p.close(ctx, c, "将通过群消息回复。", false, question)
		}
		if c.Status != "open" {
			return fallback(ctx, d)
		}
		req := p.options.request(d)
		if !req.CardSuitable(c.Template, c.AtUserIDs) {
			// The card already @mentioned the initial participants. A newly
			// determined developer or unsupported image needs the old delivery.
			p.close(ctx, c, "将通过群消息回复。", false, question)
			return fallback(ctx, d)
		}
		if !p.advance(ctx, d.TurnID, "open", "answering", "") {
			return aftersales.Confirmation{Status: "unknown"}
		}
		quoteToken := ingress.CardQuoteToken(p.options.key, d.TurnID)
		if err := p.api.FinishSupportCard(ctx, c.Template, cardTrackID(d.TurnID), req, quoteToken, question); err != nil {
			log.Print("support_card_answer outcome=unknown")
			p.unconfirmed(ctx, c)
			return aftersales.Confirmation{Status: "unknown"}
		}
		if !p.advance(ctx, d.TurnID, "answering", "answered", "") {
			return aftersales.Confirmation{Status: "unknown"}
		}
		log.Print("support_card_answer outcome=sent")
		// The card carrier ID is a delivery receipt, not the group's message
		// ID. Preserve it in the card registry without fabricating a quote ID.
		return aftersales.Confirmation{Status: "sent"}
	}
}
