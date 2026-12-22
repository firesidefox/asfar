package aftersales

import (
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/ingress"
)

var sameFaultProduct = regexp.MustCompile(`^(?:(?:纠正|更正)(?:一下)?\s*[，,]\s*)?同一(?:个)?故障[，,\s]*(?:现场确认)?(?:其实|实际)?[是为]\s*([^，,。\n]+?)` +
	`(?:(?:\s+|\s*[，,]\s*(?:确认)?版本号?\s*[是为:：]\s*)[vV]?(\d+(?:\.\d+){1,5}))?[。.]?$`)

// Require a single, separable symptom. Free-form tails can contain another
// device, a ticket, an instruction, or a request to notify someone.
var reportedAccessFault = regexp.MustCompile(`^([^，,：:\n]+)[，,：:]\s*((?:访问|打开|登录|连接|请求)(?:应用|资源|服务|系统|页面|接口|管理页|后台|站点)?(?:时|后)?\s*(?:(?:报错|返回|提示|出现)\s*(?:(?i:HTTP)\s*)?[45]\d{2}|失败|超时|打不开)[。.!！]?)$`)

// recent has already passed the delivery, adjacency, time and snapshot checks.
// A product change starts a fresh case. Only the user's symptom survives.
func (p *modelInput) correctedFault(m ingress.Message, recent conversation) string {
	if m.Quoted || len(m.Images)+len(m.QuotedImages) != 0 || len(p.Site) != 1 ||
		recent.Question == nil || len(recent.Question.Options) != 0 || len(recent.Site) != 1 ||
		len(recent.Facts)+len(recent.Pictures) != 0 || recent.VerifiedUsage != "" {
		return ""
	}
	switch recent.Question.Field {
	case "fault_time", "time", "occurred_at":
	default:
		return ""
	}
	change := sameFaultProduct.FindStringSubmatch(strings.TrimSpace(m.Text))
	old, current := recent.Site[0], p.Site[0]
	if change == nil || p.exactProduct(strings.TrimSpace(change[1])) != current.ProductID || current.ProductID == old.ProductID ||
		current.Version != "" && current.Version != change[2] {
		return ""
	}
	report := reportedAccessFault.FindStringSubmatch(strings.TrimSpace(recent.Original))
	if report == nil || old.Role != "current" {
		return ""
	}
	name := strings.TrimSpace(report[1])
	if old.Version != "" {
		parts := namedVersionAnswer.FindStringSubmatch(name)
		if parts == nil || !strings.EqualFold(parts[2], old.Version) {
			return ""
		}
		name = parts[1]
	}
	if p.exactProduct(name) != old.ProductID {
		return ""
	}
	// The separately confirmed release belongs to this turn's sole product.
	p.Site[0].Version = change[2]
	p.Defaults = []string{current.ProductID}
	return report[2]
}
