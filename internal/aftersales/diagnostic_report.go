package aftersales

import (
	"regexp"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
)

var (
	otherDiagnosticSite = regexp.MustCompile(`另一|(?:其他|别的|更?换了?|改用)(?:一[台个套])?(?:机器|设备|网关|集群|电脑|终端|域名|端口|网址|地址|站点|证书)|如果|假如|假设|要是|例如|工单|源码|转研|研发`)
	notLoginObservation = regexp.MustCompile(`(?:没(?:有)?|未|不再|并非|不是|是否|会不会).{0,12}登录|管理台|控制台|登录成功|(?:已|拿到|得到|获取).{0,4}业务(?:数据|内容)`)
	sameWebTarget       = regexp.MustCompile(`(?:同一|原|这)(?:个|台|条)?(?:终端|机器|测试机|地址|网页|网址|站点|网站|资源|路径)`)
	loginResponse       = regexp.MustCompile(`(?:返回|显示|看到|出现|出来|跳转|得到)[^。？?\n]{0,22}登录(?:页|界面|表单)`)
	certificateRetry    = regexp.MustCompile(`(?i)(?:国密模式|TLCP).{0,36}(?:仍|还是|看到|收到|拿到|返回).{0,8}\bRSA\b`)
	standbyCounter      = regexp.MustCompile(`(?:备节点|备机).{0,12}(?:包数|计数|报文数|连接数).{0,8}(?:变化|增加|增长|涨|变多|上升)`)
)

func reportedLoginPage(text string) bool {
	return sameWebTarget.MatchString(text) && loginResponse.MatchString(text) &&
		!notLoginObservation.MatchString(text) && !otherDiagnosticSite.MatchString(text) &&
		!clientInstalled.MatchString(text) && !businessResult.MatchString(text)
}

// A fresh measurement can identify a diagnostic without restating its
// product or terminology. Only one recent, delivered, text-only case is
// eligible. Do not generalize a symptom or a bare status code into a link.
func (p *modelInput) bindDiagnosticReport(m ingress.Message, prev conversation) bool {
	if prev.Question != nil || (!prev.UnresolvedDiagnostic && (!prev.LastComposed || prev.LastGuidance == "")) ||
		!prev.recentReply(m) || m.Quoted || requestsHandoff(m) || len(prev.Facts) >= 8 ||
		len(prev.Pictures)+len(m.Images)+len(m.QuotedImages)+len(p.Matters)+len(p.Site) != 0 ||
		len(prev.Site) > 1 || len(p.Defaults) != 1 || p.Defaults[0] != "nsag" {
		return false
	}
	if len(prev.Site) == 1 {
		o := prev.Site[0]
		if o.ProductID != "nsag" || catalog.Role(o.Role) != "current" || o.VersionStatus == "conflict" ||
			prev.UnresolvedDiagnostic && o.Version != "" {
			return false
		}
	}
	text := strings.TrimSpace(m.Text)
	scope := prev.Original + "\n" + text
	if newTopic.MatchString(text) || otherDiagnosticSite.MatchString(text) || releaseUpdate.MatchString(text) ||
		deploymentRelease.MatchString(text) || ticketMention.MatchString(text) || len(clientsIn(text)) != 0 ||
		!p.onlyProduct("nsag", scope) || otherDiagnosticGateway.MatchString(scope) || certificateIssuer.MatchString(scope) {
		return false
	}
	topic := diagnosticLookup(prev.Original)
	// The classifier also recognizes “一台” as a device label. An explicit
	// reference to the same unit does not introduce another device.
	labels := strings.ReplaceAll(text, "同一", "这")
	if topic.query == loadStatus {
		labels = strings.NewReplacer("备机", "", "备节点", "").Replace(labels)
	}
	if deviceLabel.MatchString(labels) {
		return false
	}
	switch topic.query {
	case spaAccess:
		if !reportedLoginPage(text) {
			return false
		}
		topic.focus = "用户已补充网页实际返回。区分响应状态、登录页与预期的受保护业务内容，说明同一请求要记录的条件和下一步只读对照。不要重复端口测试。"
	case siteHandshake:
		if !certificateRetry.MatchString(text) {
			return false
		}
	case loadStatus:
		if !standbyCounter.MatchString(text) || otherLoadIntent.MatchString(text) {
			return false
		}
	default:
		return false
	}
	p.diagnosticReport = &topic
	return true
}

func (p *modelInput) lookupDiagnostic(message string) diagnosticTopic {
	if p.diagnosticReport != nil && p.Previous != nil {
		return *p.diagnosticReport
	}
	return diagnosticLookup(message)
}
