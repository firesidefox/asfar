package aftersales

import (
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/duty"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
)

// Only confirmed deliveries become usable conversation context. A restarted
// worker can restore the question without replaying the original SDK thread.
type conversation struct {
	VerifiedUsage                                           string
	PendingVersion                                          *catalog.Selection
	Site                                                    catalog.Observations
	CaseID, ThreadID, Instance, Snapshot, Original, ReplyID string
	Revision, AskedAt                                       int64
	Question                                                *codex.AnswerItem
	Pictures                                                []picture
	Facts                                                   []string
	LastGuidance                                            string
	AcceptedSeq                                             int64
}

type previousCase struct {
	Original string            `json:"original"`
	Question *codex.AnswerItem `json:"pending_question"`
	Selected *codex.Option     `json:"selected,omitempty"`
	Facts    []string          `json:"answers,omitempty"`
}

type modelInput struct {
	Matters       []duty.Registration     `json:"existing_matters,omitempty"`
	PreviousUsage string                  `json:"previously_verified_usage,omitempty"`
	Site          catalog.Observations    `json:"observations,omitempty"`
	Message       string                  `json:"message"`
	MessageRef    string                  `json:"message_ref"`
	Products      []retrieval.ProductInfo `json:"available_products,omitempty"`
	Defaults      []string                `json:"group_default_products,omitempty"`
	Images        []imageRef              `json:"images,omitempty"`
	Missing       []int                   `json:"missing_images,omitempty"`
	Previous      *previousCase           `json:"previous_case,omitempty"`
}

var faultTime = regexp.MustCompile(`^(今天|昨天|前天|昨晚|[0-9]{1,2}月[0-9]{1,2}[号日])?(早上|上午|中午|下午|傍晚|晚上|凌晨)?([0-9]{1,2}|[一二三四五六七八九十]{1,3})(点(半|[0-9]{1,2}分)?|[:：][0-9]{2})(左右)?$`)
var versionAnswer = regexp.MustCompile(`^[vV]?[0-9]+(\.[0-9]+){0,4}\.(?:[0-9]+|[xX])$`)
var namedVersionAnswer = regexp.MustCompile(`(?i)^[a-z0-9_-]+\s*(?:主机|备机)?\s*(?:现场|当前|目标|升级前)?\s*(?:版本号?|版)?\s*(?:是|为|:|：)?\s*v?[0-9]+(\.[0-9]+){0,4}\.(?:[0-9]+|x)$`)

func (p *modelInput) match(m ingress.Message, prev conversation) *previousCase {
	if prev.Question == nil || m.CreatedAt <= prev.AskedAt || len(m.Images) > 0 || len(prev.Facts) >= 8 {
		return nil
	}
	if m.Quoted && (!m.ReplyToBot || m.QuotedID == "" || m.QuotedID != prev.ReplyID) {
		return nil
	}
	text := strings.TrimSpace(m.Text)
	out := &previousCase{Original: prev.Original, Question: prev.Question, Facts: prev.Facts}
	if len(prev.Question.Options) > 0 {
		for i, o := range prev.Question.Options {
			if strings.EqualFold(text, o.Label) {
				if out.Selected != nil {
					return nil
				}
				out.Selected = &prev.Question.Options[i]
			}
		}
		if out.Selected == nil {
			return nil
		}
		return out
	}
	switch prev.Question.Field {
	case "product", "product_id":
		matches := 0
		for _, product := range p.Products {
			for _, name := range append([]string{product.ID, product.Name}, product.Aliases...) {
				if strings.EqualFold(name, text) && text != "" {
					matches++
					break
				}
			}
		}
		if matches == 1 {
			return out
		}
	case "fault_time", "time", "occurred_at":
		if faultTime.MatchString(text) {
			return out
		}
	case "version", "product_version":
		if versionAnswer.MatchString(text) {
			return out
		}
		if q := prev.PendingVersion; q != nil && len(p.Site) == 1 && namedVersionAnswer.MatchString(text) {
			o := p.Site[0]
			if o.ProductID == q.ProductID && o.Role == q.Role && o.ObjectRef == q.ObjectRef && o.Version != "" {
				return out
			}
		}
	case "purpose":
		if (m.Quoted || text == "给用户登录用" || text == "证书登录" || text == "登录" || strings.EqualFold(text, "https")) && text != "" && len(text) < 120 {
			return out
		}
	}
	return nil
}

func validOptions(options []codex.Option, images []picture) bool {
	labels := map[string]bool{}
	for _, o := range options {
		k := strings.ToLower(strings.TrimSpace(o.Label))
		if labels[k] {
			return false
		}
		labels[k] = true
		if o.MessageRef == "" && o.ImageNo == 0 && o.ObjectRef == "" {
			continue
		}
		found := false
		for _, pic := range images {
			if pic.MessageRef == o.MessageRef && pic.Number == o.ImageNo && pic.ObjectRef == o.ObjectRef {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
