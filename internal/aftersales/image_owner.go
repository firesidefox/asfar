package aftersales

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// This candidate belongs only to the encrypted conversation, never to
// modelInput. Do not retain a thread, previous images or model replies.
type screenOwner struct {
	CaseID, Original string
	Device           catalog.Observation
	Facts            []string
	AskedAt          int64
}

const screenOwnerQuestion = "这张截图是刚才同一台设备、同一个问题的吗？如果是，请回复「同一台设备」。如果是新问题，请以「新问题，」开头写明产品和现象。无需重发截图。"

var sameScreen = regexp.MustCompile(`^(?:这(?:张(?:图|截图))?)?(?:是|就是)?(?:同一台设备|(?:刚才|上次|上面)的?(?:同一台设备|那台设备))(?:[，, ]?同一个问题)?(?:的(?:图|截图))?[。！!]?$`)
var screenCaption = regexp.MustCompile(`[，,。 ]+补(?:发|充)?(?:脱敏)?(?:报错|现场)?(?:截图|截屏|图片|照片|图)[。！!]?$`)
var newScreen = regexp.MustCompile(`^新问题[，,：:]\s*\S`)
var noScreenRequest = regexp.MustCompile(`(?:无需|不用|不要|不需要|不必|请勿|禁止|(?:^|[^分])别|不建议|不便|不能|无法)[^，,。！？；;\n]{0,30}(?:截图|截屏|图片|照片)`)
var screenInstruction = regexp.MustCompile(`(?:^|[，,。；;：:\n]|请|麻烦|能否|需要)\s*(?:您|你)?(?:再|继续|帮忙|分别)?(?:发|回传|提供|补发|补充|补一|上传|贴出)[^，,。！？；;\n]{0,32}(?:截图|截屏|图片|照片)`)

func confirmsScreenCaption(text string) bool {
	return sameScreen.MatchString(screenCaption.ReplaceAllString(strings.TrimSpace(text), ""))
}

// Only the delivered request can justify the same-device shortcut. A
// citation title or a statement about an existing screenshot cannot.
func (prev conversation) requestedScreen() bool {
	if q := prev.Question; q != nil {
		return len(q.Options) == 0 && !noScreenRequest.MatchString(q.Question) &&
			(q.Field == "screenshot" || screenInstruction.MatchString(q.Question))
	}
	if !prev.LastComposed {
		return false
	}
	body := inlineText(previousGuidance(prev.LastGuidance))
	return screenInstruction.MatchString(body) && !noScreenRequest.MatchString(body)
}

func screenLimit(err error) bool {
	return errors.Is(err, codex.ErrProviderUsageLimit) || errors.Is(err, codex.ErrProviderQuota) ||
		errors.Is(err, codex.ErrProviderRateLimit)
}

// Ask only if the isolated turn still needs identification. On a limit
// before any tool call we can ask about ownership, never interpret the image.
func (tools *turnTools) needsScreenOwner(r codex.Result, err error) bool {
	if len(r.Images)+len(r.Escalations) != 0 {
		return false
	}
	if err != nil {
		return screenLimit(err) && !tools.called && len(r.AnswerItems) == 0 && r.ThreadID == "" && r.Usage == (codex.Usage{})
	}
	if len(r.AnswerItems) != 1 || len(tools.facts) != 0 || tools.issueReply != "" {
		return false
	}
	q := r.AnswerItems[0]
	return q.Kind == "clarify" && len(q.Options) == 0 && q.ImageVersionHint == nil &&
		(q.Field == "product" || q.Field == "product_id" || q.Field == "affected_object")
}

func (s *Service) screenCandidate(p *modelInput, m ingress.Message, prev, next conversation, previousSeq int64) *screenOwner {
	now := s.now()
	if len(m.QuotedImages) != 0 || len(m.Images) != 1 ||
		len(next.Pictures) != 1 || len(p.Missing)+len(next.Site) != 0 || p.Previous != nil ||
		prev.Revision != next.Revision || prev.Snapshot != next.Snapshot || prev.AcceptedSeq != previousSeq ||
		!prev.recentReply(m) || now-prev.AskedAt > (10*time.Minute).Milliseconds() ||
		len(prev.Pictures) != 0 || !prev.requestedScreen() ||
		prev.CaseID == "" || prev.Original == "" || len(prev.Facts) >= 8 || len(prev.Site) != 1 ||
		pairedProbe.MatchString(prev.Original) || standbyPair.MatchString(prev.Original) {
		return nil
	}
	o, pic := prev.Site[0], next.Pictures[0]
	if o.Role != "current" || o.VersionStatus == "conflict" || o.Source == "" || o.ObjectRef == "" ||
		pic.MessageRef != next.CaseID || pic.Expires <= now || !p.onlyProduct(o.ProductID, prev.Original) {
		return nil
	}
	// OCR is not proof of identity. Keep conflicting labels on the
	// ordinary identification path, without offering a device shortcut.
	label := pic.OCR + "\n" + pic.Text
	if !p.onlyProduct(o.ProductID, label) || releaseUpdate.MatchString(label) ||
		o.ProductID == "nsag" && otherDiagnosticGateway.MatchString(label) {
		return nil
	}
	for _, observed := range catalog.Observe(s.cfg.Products, label, pic.ObjectRef, m.CreatedAt) {
		if observed.ProductID != o.ProductID || observed.Role != o.Role || observed.Version != "" && observed.Version != o.Version {
			return nil
		}
	}
	return &screenOwner{CaseID: prev.CaseID, Original: prev.Original, Device: o, Facts: prev.Facts, AskedAt: prev.AskedAt}
}

// Only an explicit answer to the delivered question may reuse the image.
// The intervening clarification must not extend the original reply window.
func (p *modelInput) confirmScreen(m ingress.Message, prev, next *conversation, previousSeq, now int64) {
	candidate := prev.PendingScreen
	if candidate == nil || prev.Question == nil || prev.Question.Question != screenOwnerQuestion ||
		prev.Revision != next.Revision || prev.Snapshot != next.Snapshot || prev.AcceptedSeq != previousSeq ||
		!prev.recentReply(m) || now-candidate.AskedAt > (10*time.Minute).Milliseconds() ||
		m.CreatedAt-candidate.AskedAt > (10*time.Minute).Milliseconds() || len(m.Images)+len(m.QuotedImages) != 0 ||
		len(prev.Pictures) != 1 || prev.Pictures[0].MessageRef != prev.CaseID || prev.Pictures[0].Expires <= now ||
		requestsHandoff(m) || ticketMention.MatchString(m.Text) {
		return
	}
	pic := prev.Pictures[0]
	text := strings.TrimSpace(m.Text)
	switch {
	case sameScreen.MatchString(text) && len(p.Site) == 0 && p.onlyProduct(candidate.Device.ProductID, candidate.Original):
		o := candidate.Device
		o.ObjectRef = pic.ObjectRef
		prev.CaseID, prev.Original, prev.Facts = candidate.CaseID, candidate.Original, candidate.Facts
		prev.Site = catalog.Observations{o}
		p.Previous = &previousCase{Original: prev.Original, Question: prev.Question, Facts: prev.Facts}
	case newScreen.MatchString(text):
		// Keep the image on its own ticket. No earlier observations or
		// pending question enter this new incident.
		next.CaseID, next.Pictures = prev.CaseID, prev.Pictures
		if len(p.Site) == 1 && p.Site[0].Role == "current" {
			p.Site[0].ObjectRef = pic.ObjectRef
		}
	}
}

func (next *conversation) askScreenOwner(owner *screenOwner, seq int64) output {
	next.PendingScreen, next.AcceptedSeq = owner, seq
	next.Question = &codex.AnswerItem{Kind: "clarify", Field: "image_owner", Question: screenOwnerQuestion}
	return output{Body: screenOwnerQuestion, Next: next, Snapshot: next.Snapshot}
}
