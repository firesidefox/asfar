package aftersales

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// A question about a possible observation does not establish it.
const reportedEnd = `\s*了?\s*(?:[，,。；;！!\n]|$)`

var (
	proxyHostField     = regexp.MustCompile(`(?i)自定义\s*Host\b|(?:改|修改|调整)(?:了|过)?\s*Host\b`)
	proxyOtherScope    = regexp.MustCompile(`(?i)定制|补丁|旧版|脚本|X-Forwarded|SNI|证书|虚拟主机|多路径|正则|源码|工单|另一个|其他资源|另外|假设|如果|是否支持|如何配置|怎么配置|重启|命令|切换`)
	savedProxy         = regexp.MustCompile(`保存成功|已(?:经)?保存了?`)
	publishedProxy     = regexp.MustCompile(`发布成功|已(?:经)?发布了?`)
	effectQuestion     = regexp.MustCompile(`生效|关单|(?:怎么|如何)(?:验证|确认)|能否确认|可以结束|恢复了吗`)
	proxyDoubt         = regexp.MustCompile(`(?:并非|不是|不确定|假如|假设|失败|否认|更正|撤回|没(?:有)?|未|不曾|还没|是否|能否).{0,10}(?:接到|收到|保存|发布|加载|回读|正常|保留|留了)|(?:保存|发布|加载|回读)失败|新值.{0,4}不在`)
	htmlResult         = regexp.MustCompile(`(?i)(?:仍然?|依然|还是|依旧)(?:为|是|返回|得到|收到)?\s*(?:text/)?HTML\b` + reportedEnd)
	unsafeRestore      = regexp.MustCompile(`其他业务.{0,6}(?:异常|影响|不正常)|原(?:来|先)?(?:的配置|值).{0,8}(?:错|不|没|忘|丢)|不确定|不能|不要|只读|禁止|同时|还改|其他(?:参数|改动|变更)|生产资源`)
	oldHost            = regexp.MustCompile(`(?i)后端[^。？！\n]{0,38}收到的?(?:还是|仍是|仍然是|是)?\s*(?:原来|原先|旧)的?\s*Host\b` + reportedEnd)
	newHost            = regexp.MustCompile(`(?i)后端(?:日志)?(?:确认|也)?收到(?:了|的是)?新(?:的)?\s*Host\b` + reportedEnd)
	keepsOriginal      = regexp.MustCompile(`(?:(?:原值|原来的配置|原配置)(?:我)?(?:已经?)?(?:留了|保留了|记录了|备份了)|(?:留存|保留|记录|备份)了(?:原值|原配置))` + reportedEnd)
	otherTrafficOK     = regexp.MustCompile(`(?:^|[，,。；;\n])\s*其他业务正常` + reportedEnd)
	singleTestResource = regexp.MustCompile(`(?:^|[，,。；;\n 上])(?:只有|仅有|仅涉及)一个测试资源`)
	proxyIncident      = regexp.MustCompile(`(?i)(?:崩溃|非预期(?:整机)?重启|(?:产生|生成|发生|触发|出现|报|节点|网关|整机|进程)了?\s*(?:Core\s*Dump|OOM)|新增业务中断|` +
		`(?:原(?:本|先|来)正常的?|原有|其他|全部|全局|核心)业务(?:现在|也|全部|已经?)*(?:中断|不可用|无法访问)|(?:还原|恢复原值|回退|回滚)失败)` + reportedEnd)
	unreportedIncident = regexp.MustCompile(`没|未|无|不|否认|假设|假如|如果|是否|会|上次|上个|以前|历史|例如|演练|示例`)
	suspectedIncident  = regexp.MustCompile(`可能|好像|怀疑|疑似|担心|不排除|尚未确认`)
)

const proxyIncidentCheck = "**立即停止变更和试错，保留现场证据。**\n\n请将已有信息立即交接给值班研发，注明节点、版本、发生时间、自定义 Host 变更记录、变更前后状态和受影响业务。保留已有的转储和相关日志，不必等材料补齐。仅凭先后顺序不能确定原因。"
const proxyIncidentPause = "请先停止变更，保留已有现场证据。本轮未能核实交接指引，请立即联系值班人员。"

// A successful retry of the target request cannot clear a reported crash
// or collateral outage. Match only affirmative observations in this case.
func reportedProxyIncident(text string) bool {
	for _, clause := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune("，,。；;！!\n", r) }) {
		if loc := proxyIncident.FindStringIndex(clause); loc != nil &&
			!unreportedIncident.MatchString(clause[:loc[0]]) && !suspectedIncident.MatchString(clause[:loc[0]]) {
			return true
		}
	}
	return false
}

// A save receipt, node publication and a request seen at the backend
// establish different facts. Base the next check on the user's latest
// observation, never on a node name or an outcome from a previous reply.
func proxyPublishCheck(original, report string, facts ...string) string {
	if !proxyHostField.MatchString(original) || !(strings.Contains(original, "反向代理") || strings.Contains(original, "反代")) ||
		otherDiagnosticSite.MatchString(report) || newTopic.MatchString(report) {
		return ""
	}
	history := original + "\n" + report + "\n" + strings.Join(facts, "\n")
	if reportedProxyIncident(history) {
		return proxyIncidentCheck
	}
	if !savedProxy.MatchString(original) && !publishedProxy.MatchString(original) ||
		proxyOtherScope.MatchString(original+"\n"+report) || proxyDoubt.MatchString(report) {
		return ""
	}
	image := strings.Contains(original, "验证码") && strings.Contains(original, "图片")
	switch {
	case newHost.MatchString(report) && strings.Contains(report, "加载") && image &&
		htmlResult.MatchString(report) && strings.Contains(report, "重试"):
		check := "保留现状，先核实变更前的值、影响范围和其他业务状态，暂不改动。"
		// Require fresh positive evidence, but respect limits given earlier in this case.
		if keepsOriginal.MatchString(report) && otherTrafficOK.MatchString(report) &&
			singleTestResource.MatchString(original) && !unsafeRestore.MatchString(history) && !suspectedIncident.MatchString(history) {
			check = "先确认没有其他变更，再按留存的原值只还原该测试资源的自定义 Host 字段。只向本次变更涉及的节点重新发布，逐台回读生成配置，通过原入口复测后端收到的 Host、验证码显示和其他业务。"
		}
		return "**后端已收到新 Host，但浏览器仍得到 HTML。先停止试改。**\n\n1. " + check + "\n2. 按时间和路径对照直连与代理请求的响应类型、实际内容和跳转记录，确认 HTML 是在哪一段返回的。只提供脱敏结果。"
	case oldHost.MatchString(report) && (strings.Contains(report, "重新打开") || strings.Contains(report, "回读")) && strings.Contains(report, "新值"):
		return "**表单能回读新值，但后端仍看到旧 Host。先定位这次请求实际命中的节点。**\n\n1. 按时间、原入口和请求路径核对命中的资源和节点，确认对应的自定义 Host 字段。\n2. 对照该资源的发布目标和下发结果，核实目标节点是否接收并加载生成配置。若值一致，再查实际匹配的路径和后端收到的 Host。"
	case effectQuestion.MatchString(report) && publishedProxy.MatchString(report):
		result := "核对原业务的响应类型和实际内容。"
		if image {
			result = "检查验证码响应类型、图片内容和浏览器实际显示，再验证登录。"
		}
		return "**发布成功还不能确认业务恢复。**\n\n1. 在刚发布的目标节点回读该资源的生成配置，确认自定义 Host 字段已加载。\n2. 通过原入口重试同一请求，确认命中该节点及对应路径，核对后端收到的 Host。" + result
	case effectQuestion.MatchString(report) && savedProxy.MatchString(report):
		result := "对照直连与代理的响应类型和实际内容。"
		if image && strings.Contains(original, "200") {
			result += "HTTP 200 不能证明返回的是验证码图片，需核对浏览器显示。"
		}
		return "**保存成功只说明管理操作返回成功，尚不能确认实际生效。**\n\n1. 重新打开原资源，核对匹配路径和自定义 Host 字段，保留原值。\n2. 核实发布目标、节点是否接收和加载配置。通过原入口发起一次新请求，核对实际命中的节点和后端收到的 Host。\n3. " + result
	}
	return ""
}

// Verify both passages on the same approved page. An incident takes
// priority even when its source cannot be read or its answer is rejected.
func (tools *turnTools) proxyPublication(ctx context.Context, p *modelInput) (string, bool) {
	if !tools.singleCurrentNSAG() || ticketMention.MatchString(tools.message) ||
		otherDiagnosticGateway.MatchString(tools.message) || len(tools.clientContext()) > 0 {
		return "", false
	}
	body := proxyPublishCheck(tools.question, tools.message, tools.answers...)
	incident := body == proxyIncidentCheck
	if body == "" || tools.site[0].VersionStatus != "confirmed" || tools.service.cfg.Knowledge == nil || len(p.Manual) != 0 || tools.skipRecovery(*p) {
		return "", incident
	}
	query := "HTTP 反向代理 自定义 Host 保存 发布 目标节点"
	boundary := "目标节点是否接收"
	terms := []string{"资源配置保存与节点下发", "只够证明当前管理操作返回成功", "回读该资源的生成配置", "原入口发起一次新请求", "后端收到的 Host", "不足以确认业务结果"}
	if incident {
		query = "升级研发判定规则 重大系统异常 立即停手并交接"
		boundary = "新增业务中断，或波及变更前正常的业务"
		terms = []string{"保留证据", "交接", "变更对象和前后状态", "受影响业务", "关联日志"}
	}
	q := tools.knowledgeQuery(tools.site[0], "answer", query)
	match := func(q retrieval.Query, e *retrieval.Evidence) bool {
		if incident {
			return approvedNSAGDocument(q.ProductID, e) && strings.Contains(e.Title, "升级研发判定规则") &&
				hasDiagnosticTerms(inlineText(e.Excerpt), "重大系统异常", "立即停手并交接", "立即用已有信息形成交接", "当轮不下发")
		}
		return approvedNSAGDocument(q.ProductID, e) && e.ApplicableTo == q.Version &&
			hasDiagnosticTerms(inlineText(e.Excerpt), "在标准 "+q.Version+" 的 HTTP 反向代理资源中", "自定义 Host 字段", "重新打开表单后的目标字段和资源范围")
	}
	id := tools.preloadPage(ctx, p, q, "diagnostic_lookup", match, func(doc retrieval.DocumentPage) []retrieval.Evidence {
		other := diagnosticBoundary(q.ProductID, doc.Passages, boundary)
		if other == nil || !hasDiagnosticTerms(inlineText(other.Excerpt), terms...) {
			return nil
		}
		return []retrieval.Evidence{doc.Passages[0], *other}
	})
	if id == "" || len(p.Manual) != 2 {
		return "", incident
	}
	ids := []string{id, p.Manual[1].ID}
	answer, reason := tools.publishedGuidance(codex.AnswerItem{Kind: "guidance", Text: body, EvidenceIDs: ids})
	if reason != "" {
		tools.activity("diagnostic_check", reason)
		return "", incident
	}
	tools.citations("diagnostic_check", "accepted", time.Time{}, ids)
	return answer, incident
}
