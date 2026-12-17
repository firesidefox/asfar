package aftersales

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/privacy"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/google/uuid"
)

func (s *Service) execute(ctx context.Context, t turn, in input, prior conversation) (output, error) {
	if err := s.checkAgent(ctx); err != nil {
		return output{}, err
	}
	m := in.Message
	next := conversation{CaseID: uuid.NewString(), Original: m.Text, Snapshot: s.cfg.Snapshot, Revision: t.BindingRevision, Instance: s.instance}
	p := modelInput{Message: m.Text, MessageRef: t.ID}
	if s.cfg.Knowledge != nil {
		p.Products = s.cfg.Knowledge.Products()
		for _, id := range s.cfg.Groups[t.ChatID] {
			for _, product := range p.Products {
				if id == product.ID {
					p.Defaults = append(p.Defaults, id)
					break
				}
			}
		}
	}
	var request codex.Input
	if prior.Revision == t.BindingRevision && prior.Snapshot == s.cfg.Snapshot {
		// Repeat only a previously accepted text-only extract from the same
		// immutable publication. Never regenerate steps from SDK memory.
		if prior.LastGuidance != "" && !m.Quoted && len(m.Images) == 0 && m.CreatedAt > prior.AskedAt {
			switch strings.TrimSpace(m.Text) {
			case "重复刚才的步骤", "重复一下", "再发一次":
				var unknown int64
				if err := s.cfg.DB.WithContext(ctx).Model(&turn{}).Where("state_id=? AND session_epoch=? AND binding_revision=? AND seq>? AND kind='question' AND status='unknown'", t.StateID, t.SessionEpoch, t.BindingRevision, prior.AcceptedSeq).Count(&unknown).Error; err != nil {
					return output{}, err
				}
				body := prior.LastGuidance
				if unknown > 0 {
					body = "有一条回复的投递状态未知，以下是上次确认已送达的步骤。\n" + body
				}
				return output{Body: body, Snapshot: s.cfg.Snapshot}, nil
			}
		}
		p.Previous = p.match(m, prior)
	}
	if s.cfg.Runtime == nil {
		return output{}, ErrRuntime
	}
	if p.Previous != nil {
		next.CaseID, next.Original = prior.CaseID, prior.Original
		next.Facts = append(prior.Facts, m.Text)
		if prior.Instance == s.instance {
			request.ThreadID = prior.ThreadID
		}
		for _, pic := range prior.Pictures {
			if pic.Expires <= s.now() {
				return output{Body: "原图已失效，请补发对应设备的脱敏截图。", Snapshot: s.cfg.Snapshot}, nil
			}
			if choice := p.Previous.Selected; choice != nil && choice.ImageNo != 0 && choice.ObjectRef != pic.ObjectRef {
				continue
			}
			next.Pictures = append(next.Pictures, pic)
		}
	} else {
		pics, err := s.pictures(ctx, t, in, &p)
		if err != nil {
			return output{}, err
		}
		next.Pictures = pics
	}
	for _, pic := range next.Pictures {
		p.Images = append(p.Images, pic.imageRef)
	}
	prompt, err := json.Marshal(p)
	if err != nil {
		return output{}, err
	}
	request.Prompt = string(prompt)
	cleanup, err := stageImages(next.Pictures, &request)
	if err != nil {
		return output{}, err
	}
	defer cleanup()
	if err := s.current(ctx, t); err != nil {
		return output{}, err
	}
	tools := turnTools{service: s, turn: t, question: next.Original, evidence: make(map[string]citation)}
	closeTools, err := tools.start(ctx, &request)
	if err != nil {
		return output{}, err
	}
	defer closeTools()
	res, err := s.cfg.Runtime.Run(ctx, request)
	if err != nil {
		return output{}, err
	}
	if err := res.Validate(); err != nil {
		return output{}, err
	}
	if len(res.Escalations) > 0 || len(res.Images) > 4 {
		return output{}, ErrUnverified
	}
	var lines []string
	if len(p.Missing) > 0 {
		lines = append(lines, missingNotice(p.Missing))
	}
	tools.mu.Lock()
	defer tools.mu.Unlock()
	used := make(map[string]bool)
	for _, item := range res.AnswerItems {
		if item.Kind == "guidance" {
			// P0 renders only the reviewed extract, never a generated claim.
			for _, id := range item.EvidenceIDs {
				c, ok := tools.evidence[id]
				if !ok || c.item.Excerpt == "" {
					return output{}, ErrUnverified
				}
				if !used[id] {
					lines = append(lines, c.item.Excerpt+"〔"+c.product+" · "+c.item.Title+"〕")
					used[id] = true
				}
			}
			continue
		}
		if item.Kind != "clarify" || next.Question != nil || !validOptions(item.Options, next.Pictures) || privacy.Text(item.Question) != item.Question {
			return output{}, ErrUnverified
		}
		next.Question = &item
		lines = append(lines, item.Question)
	}
	if next.Question == nil {
		next.Pictures = nil
	}
	if len(p.Missing) == 0 && !tools.called && next.Question != nil {
		next.ThreadID = res.ThreadID
	}
	out := output{Body: strings.Join(lines, "\n"), Next: &next, Snapshot: s.cfg.Snapshot}
	if next.Question == nil && len(p.Missing) == 0 && len(res.Images) == 0 && len(used) > 0 {
		next.LastGuidance = out.Body
		next.AcceptedSeq = t.Seq
	}
	for _, id := range res.Images {
		im, ok := tools.approvedImage(id, used)
		if !ok {
			return output{}, ErrUnverified
		}
		out.Images = append(out.Images, im)
	}
	return out, nil
}
