package aftersales

import (
	"regexp"
	"strings"

	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
)

var (
	askCapture   = regexp.MustCompile(`截(?:取|图)?(?:哪(?:些|几个|张)|什么)|(?:什么|哪些|哪张)(?:页面的?)?(?:截图|截屏|图片)`)
	askToShow    = regexp.MustCompile(`给你看什么[呢啊？?。 ]*$`)
	capturePanel = regexp.MustCompile(`(?i)\bF12\b|开发者工具|网络面板`)
	oneOfPair    = regexp.MustCompile(`其中一台|其中一侧|哪一台|哪个节点`)
)

// Recover a question from the operator's own request and upload metadata.
// Never promote a rejected model option, attribution or SDK thread.
func (c conversation) screenQuestion(m ingress.Message, p *modelInput, seq, now int64) *conversation {
	if m.Quoted || len(m.QuotedImages)+len(p.Missing)+len(p.Matters) != 0 ||
		requestsHandoff(m) || ticketMention.MatchString(m.Text) || c.Snapshot == "" ||
		len(c.Pictures) != len(m.Images) || len(c.Facts) >= 8 {
		return nil
	}
	for _, pic := range c.Pictures {
		if pic.Expires <= now || pic.MessageRef != p.MessageRef || pic.ObjectRef == "" {
			return nil
		}
	}
	q := &codex.AnswerItem{Kind: "clarify"}
	switch len(c.Pictures) {
	case 0:
		if p.Previous != nil || len(c.Site) != 1 || c.Site[0].Role != "current" || c.Site[0].VersionStatus == "conflict" ||
			noScreenRequest.MatchString(m.Text) {
			return nil
		}
		q.Field = "screenshot"
		switch {
		case pairedProbe.MatchString(m.Text) && oneOfPair.MatchString(m.Text) &&
			(askCapture.MatchString(m.Text) || askToShow.MatchString(m.Text)):
			q.Question = "请提供两台设备同一页面的脱敏截图，分别标明主备和完整安装版本，并说明想先查哪台。"
		case askCapture.MatchString(m.Text) && capturePanel.MatchString(m.Text) && !pairedProbe.MatchString(m.Text):
			q.Question = "请提供 F12 网络面板中失败请求的脱敏截图，保留请求路径、状态码和响应类型。请遮住 Cookie、令牌和个人信息。"
		default:
			return nil
		}
	case 1:
		if p.Previous != nil || len(c.Site) != 0 || c.CaseID != p.MessageRef || strings.TrimSpace(m.Text) == "" ||
			pairedProbe.MatchString(m.Text) || linkedImage.MatchString(strings.TrimSpace(m.Text)) {
			return nil
		}
		q.Field = "product"
		q.Question = "请确认这张截图对应的产品名称和完整安装版本。无需重发截图。"
	case 2:
		if p.Previous == nil || p.Previous.Question == nil || p.Previous.Question.Field != "screenshot" ||
			!pairedProbe.MatchString(c.Original) || !oneOfPair.MatchString(c.Original) ||
			!linkedImage.MatchString(strings.TrimSpace(m.Text)) || c.Pictures[0].Number != 1 || c.Pictures[1].Number != 2 {
			return nil
		}
		q.Field = "affected_object"
		q.Question = "已收到两张截图。要先排查哪台设备？请按发图顺序回复「第一张」或「第二张」。"
	default:
		return nil
	}
	// Only the accepted delivery can activate this clarification.
	return &conversation{Question: q, SingleProductScreen: q.Field == "product", AcceptedSeq: seq,
		CaseID: c.CaseID, Original: c.Original, Revision: c.Revision, Snapshot: c.Snapshot, Instance: c.Instance,
		Site: c.Site, Facts: c.Facts, Pictures: c.Pictures}
}
