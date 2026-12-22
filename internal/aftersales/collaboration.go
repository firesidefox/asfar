package aftersales

import (
	"slices"
	"strings"
	"unicode"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/aftersales/roster"
	"gorm.io/gorm"
)

type collaborationDecision struct {
	target    string
	users     []string
	notice    string
	addressed bool
}

func validCollaborationID(id string) bool {
	return id != "" && len(id) <= 512 && !strings.EqualFold(id, "all") && !strings.ContainsAny(id, "@＠") &&
		strings.IndexFunc(id, unicode.IsSpace) < 0 && strings.IndexFunc(id, unicode.IsControl) < 0
}

func (s *Service) collaboration(tx *gorm.DB, group roster.Group, m ingress.Message) collaborationDecision {
	if !m.Mentioned || !slices.Contains(group.CollaboratorIDs, m.ReplyStaffID) ||
		ingress.UserIdentity(s.cfg.CorpID, m.ReplyStaffID) != m.UserID {
		return collaborationDecision{}
	}
	invalid := collaborationDecision{notice: "无法确认所提及人员的会话，请重新提及机器人和一位明确的会话方。"}
	if m.UnresolvedMentions {
		return invalid
	}
	var targets, collaborators []string
	for _, mention := range m.HumanMentions {
		id := mention.StaffID
		if id == "" {
			// Opaque DingTalk IDs do not identify an existing staff-keyed
			// conversation. Only accept an alias confirmed by the directory.
			b := s.cfg.Binding
			people, err := roster.DirectoryPeopleByIdentity(tx, b.TenantID, b.ChannelID, "dingtalk:"+b.BotID, s.cfg.CorpID)
			if err != nil {
				return invalid
			}
			for _, candidate := range []string{mention.UserID, mention.DingTalkID} {
				if person := people[ingress.UserIdentity(s.cfg.CorpID, candidate)]; person.StaffID != "" {
					id = person.StaffID
					break
				}
			}
		}
		if !validCollaborationID(id) {
			return invalid
		}
		if id == m.ReplyStaffID {
			continue
		}
		if slices.Contains(group.CollaboratorIDs, id) {
			if !slices.Contains(collaborators, id) {
				collaborators = append(collaborators, id)
			}
		} else if !slices.Contains(targets, id) {
			targets = append(targets, id)
		}
	}
	// As in the Demo, zero or multiple non-collaborator targets leave the
	// question in the sender's own conversation.
	if len(targets) != 1 {
		if len(m.HumanMentions) > 0 && strings.TrimSpace(m.AddressedText) == "" && len(m.Images) == 0 {
			return collaborationDecision{notice: "请补充要协助排查的问题或图片。"}
		}
		return collaborationDecision{addressed: len(m.HumanMentions) > 0}
	}
	switch strings.TrimSpace(m.AddressedText) {
	case "/clear", "/new", "/stop":
		return collaborationDecision{notice: "协作模式不能清除或停止他人的会话，请会话方本人执行该指令。"}
	case "":
		if len(m.Images) == 0 {
			return collaborationDecision{notice: "请补充要协助排查的问题或图片。"}
		}
	}
	if s.cfg.MaxMentions > 0 && len(collaborators)+2 > s.cfg.MaxMentions {
		return collaborationDecision{notice: "本群单次提醒人数已达上限，请减少协作提及人员后重试。"}
	}
	return collaborationDecision{addressed: true, target: targets[0], users: append([]string{targets[0], m.ReplyStaffID}, collaborators...)}
}
