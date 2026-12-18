package aftersales

import (
	"regexp"
	"slices"
	"strings"
	"time"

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
	Recent                                                  []string `json:",omitempty"`
	LastGuidance                                            string
	LastComposed                                            bool
	AcceptedSeq                                             int64
}

type previousCase struct {
	Original string            `json:"original"`
	Question *codex.AnswerItem `json:"pending_question,omitempty"`
	Selected *codex.Option     `json:"selected,omitempty"`
	Facts    []string          `json:"answers,omitempty"`
}

type modelInput struct {
	Guide         string                  `json:"product_guide,omitempty"`
	Skills        []string                `json:"product_skills,omitempty"`
	LastReply     string                  `json:"last_delivered_reply,omitempty"`
	Matters       []duty.Registration     `json:"existing_matters,omitempty"`
	PreviousUsage string                  `json:"previously_verified_usage,omitempty"`
	Site          catalog.Observations    `json:"observations,omitempty"`
	MessageRef    string                  `json:"message_ref"`
	Products      []retrieval.ProductInfo `json:"available_products,omitempty"`
	Defaults      []string                `json:"group_default_products,omitempty"`
	Images        []imageRef              `json:"images,omitempty"`
	Missing       []int                   `json:"missing_images,omitempty"`
	Previous      *previousCase           `json:"previous_case,omitempty"`
	Manual        []manualSection         `json:"manual,omitempty"`
	RepairHint    string                  `json:"repair_hint,omitempty"`
	Recent        []string                `json:"recent_messages,omitempty"`
	IssueLookup   bool                    `json:"issue_lookup,omitempty"`
	History       []Issue                 `json:"checked_history,omitempty"`
	// Keep the current request after history and retrieved material, including on repair.
	Message string `json:"message"`
}

// For a single-product handbook only. This is a short transcript of user
// messages, never trusted observations, selected options or tool credentials.
// Only a confirmed reply saves next in this sender's session.
func (p *modelInput) remember(m ingress.Message, prior conversation, next *conversation) {
	if m.CreatedAt > prior.AskedAt && m.CreatedAt-prior.AskedAt <= (10*time.Minute).Milliseconds() &&
		(!m.Quoted || m.ReplyToBot && m.QuotedID != "" && m.QuotedID == prior.ReplyID) {
		p.Recent = prior.Recent
	}
	next.Recent = append(slices.Clone(p.Recent), m.Text)
	if len(next.Recent) > 3 {
		next.Recent = next.Recent[len(next.Recent)-3:]
	}
}

var faultTime = regexp.MustCompile(`^(今天|昨天|前天|昨晚|[0-9]{1,2}月[0-9]{1,2}[号日])?(早上|上午|中午|下午|傍晚|晚上|凌晨)?([0-9]{1,2}|[一二三四五六七八九十]{1,3})(点(半|[0-9]{1,2}分)?|[:：][0-9]{2})(左右)?$`)
var versionAnswer = regexp.MustCompile(`^[vV]?[0-9]+(\.[0-9]+){0,4}\.(?:[0-9]+|[xX])$`)
var namedVersionAnswer = regexp.MustCompile(`(?i)^[a-z0-9_-]+\s*(?:主机|备机)?\s*(?:现场|当前|目标|升级前)?\s*(?:版本号?|版)?\s*(?:是|为|:|：)?\s*v?[0-9]+(\.[0-9]+){0,4}\.(?:[0-9]+|x)$`)

// A failed step needs both an explicit reference and an outcome. Match the
// whole response so a new question in the same message starts a fresh case.
var stepFeedback = regexp.MustCompile(`^(?:我)?(?:已(?:经)?)?(?:按(?:照)?|根据)?(?:上述|上面|刚才|之前|你(?:刚才)?(?:说|给|建议)?)的?(?:步骤|建议|方法|方案|第\s*[一二三四五六七八九十0-9]+\s*步)` +
	`(?:排查|检查|操作|处理|验证|尝试|试|做)(?:过|了|完)?(?:之后|后)?[，,\s]*(?:仍然?|还是|依旧|依然)\s*(?:报错|失败|不行|未恢复|没(?:有)?解决|无法登录|[45][0-9]{2})[。.!！]?$`)
var requestImage = regexp.MustCompile(`(?:发|提供|补|上传|贴).{0,16}(?:截图|截屏|图片|照片)`)
var linkedImage = regexp.MustCompile(`^(?:(?:按(?:照)?(?:刚才|你|上面)?的?要求)?补(?:充|发)?|这是刚才的)(?:脱敏)?(?:报错|故障|现场|界面)?(?:截图|截屏|图片|照片|图)(?:如下)?[。.!！]?$`)

func (p *modelInput) match(m ingress.Message, prev conversation) *previousCase {
	if m.CreatedAt <= prev.AskedAt || len(prev.Facts) >= 8 {
		return nil
	}
	if m.Quoted && (!m.ReplyToBot || m.QuotedID == "" || m.QuotedID != prev.ReplyID) {
		return nil
	}
	text := strings.TrimSpace(m.Text)
	out := &previousCase{Original: prev.Original, Question: prev.Question, Facts: prev.Facts}
	if prev.Question == nil {
		if prev.LastGuidance != "" && len(m.Images) == 0 && stepFeedback.MatchString(text) {
			return out
		}
		return nil
	}
	if len(m.Images) > 0 {
		q := prev.Question
		if len(q.Options) == 0 && (q.Field == "screenshot" || requestImage.MatchString(q.Question)) &&
			(m.Quoted && text == "" || linkedImage.MatchString(text)) {
			return out
		}
		return nil
	}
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
		if p.exactProduct(text) != "" {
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

func (p *modelInput) exactProduct(text string) string {
	var id string
	for _, product := range p.Products {
		for _, name := range append([]string{product.ID, product.Name}, product.Aliases...) {
			if strings.EqualFold(name, text) && text != "" {
				if id != "" {
					return ""
				}
				id = product.ID
				break
			}
		}
	}
	return id
}

func (p *modelInput) differentProduct(prior, rows catalog.Observations, label string) bool {
	if len(prior) == 0 {
		return false
	}
	known := func(id string) bool {
		return slices.ContainsFunc(prior, func(old catalog.Observation) bool { return old.ProductID == id })
	}
	// An isolated product label can rule out continuity even if it is
	// insufficient for a trusted version observation.
	if id := p.exactProduct(strings.TrimSpace(label)); id != "" && !known(id) {
		return true
	}
	for _, row := range rows {
		if !known(row.ProductID) {
			return true
		}
	}
	return false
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
