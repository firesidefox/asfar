package aftersales

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/ingress"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
)

// A free-form report, quotation, condition or technical request still
// requires interpretation. Accept only an explicit product and release,
// a single observed failure and an optional unsuccessful retest.
const incidentObject = `(?:管理台|管理页面|客户端|业务资源|登录页|服务端|网关)`

var incidentReport = regexp.MustCompile(`^([a-zA-Z0-9_-]+)[ \t]+([0-9]+(?:\.[0-9]+){2,3})[ \t]*` +
	`(` + incidentObject + `(?:异常|超时|打不开)|` + incidentObject + `?(?:` +
	`(?:登录|连接|访问|认证)(?:失败|超时|异常)|无法(?:登录|访问|连接)|登录后(?:又|仍)?(?:回到|跳回)登录页))` +
	`(?:[，,。][ \t]*(?:换(?:了)?(?:浏览器|电脑|网络))?(?:重新)?(?:复测|重试)(?:后)?(?:也一样|仍然?失败|还是失败|仍然?复现|依旧如此))?$`)

// A current incident can say 无法登录 without asserting a product limitation.
// Only normalize for the claim check. Keep the original quote for delivery.
func incidentClaimText(report string) string {
	if strings.Contains(report, "无法登录") && incidentReport.MatchString(report) {
		return strings.Replace(report, "无法登录", "登录失败", 1)
	}
	return report
}

func incidentQuote(summary string) string {
	report, ok := strings.CutPrefix(summary, "提问人反馈「")
	if !ok || !strings.HasSuffix(report, "」。") {
		return ""
	}
	return strings.TrimSuffix(report, "」。")
}

var authenticationFailure = regexp.MustCompile(`(?:登录|认证)(?:失败|异常)$`)
var upgradeExecutionFailure = regexp.MustCompile(`升级(?:安装)?失败`)
var fieldDeclinesUpgradeHandoff = regexp.MustCompile(`(?:暂不|无需|不需要|不要|不用|不必)(?:转研|联系研发|转研发|通知研发)`)

// A malformed response should not lose an urgent upgrade-recovery request
// already registered after examining the user's image. Confirm exactly the
// single registered event using the user's reported failure; tool-generated
// assertions are not copied into the notification.
func (tools *turnTools) recoverUpgradeHandoff(ctx context.Context, m ingress.Message, next *conversation) (output, bool) {
	if !tools.fieldWorkflow || len(m.Images) == 0 || !upgradeExecutionFailure.MatchString(m.Text) ||
		len(tools.fieldHandoffs) != 1 || tools.renewRef != "" ||
		tools.service.current(ctx, tools.turn) != nil || !tools.service.publicationCurrent(ctx) {
		return output{}, false
	}
	// The registration already resolved its product and object. Recheck that
	// scope without promoting a patch filename to an installed release.
	next.Site = tools.site
	if !next.handoffTarget() {
		tools.activity("handoff_proposal", "recovery_scope")
		return output{}, false
	}
	decision := tools.fieldHandoffs[0]
	if len(decision.ConfirmRefs) != 1 || len(decision.CancelRefs) != 0 || tools.transferDeclined(decision.ProductID) {
		return output{}, false
	}
	ref := decision.ConfirmRefs[0]
	o, err := next.Site.Resolve(catalog.Selection{ProductID: decision.ProductID, Role: "current"})
	if err != nil {
		tools.activity("handoff_proposal", "recovery_scope")
		return output{}, false
	}
	product := strings.ToUpper(o.ProductID)
	if o.VersionStatus == "confirmed" && o.Version != "" {
		product += " " + o.Version
	}
	decision.Details[ref] = duty.Detail{
		Summary:          product + " 网关升级失败，提问人请求现场处理办法。",
		Pending:          []string{"核对升级包身份、最初失败日志、回退结果和当前业务状态", "给出安全恢复及复测步骤"},
		VerificationRefs: []string{},
	}
	raw, err := json.Marshal(decision)
	if err != nil {
		return output{}, false
	}
	tools.activity("handoff_proposal", "recovered_upgrade_failure")
	return output{
		Body: "已报告升级失败，请先暂停重复安装、手工回退、重启和日志清理，保留完整升级日志及当前服务状态。需要研发核实最初失败环节、回退是否完成以及安全恢复方案。",
		Next: next, Snapshot: tools.service.cfg.Snapshot, Decisions: []json.RawMessage{raw},
	}, true
}

// Ask about the observed symptom only. A retest belongs to the report,
// never to an assertion that a component or configuration is at fault.
func incidentQuestions(summary string) []string {
	fields := incidentReport.FindStringSubmatch(incidentClaimText(incidentQuote(summary)))
	if fields == nil {
		return []string{"核实现场操作及结果，给出下一步排查建议"}
	}
	problem := fields[3]
	check := "定位" + problem + "的原因"
	switch {
	case strings.Contains(problem, "登录后"):
		check = "核对登录请求与回跳请求的会话是否一致并定位回跳原因"
	case strings.HasSuffix(problem, "超时"):
		check = "定位" + problem + "发生的环节并核对该次请求的耗时"
	case authenticationFailure.MatchString(problem):
		check = "核对认证请求与响应并定位" + problem + "的原因"
	}
	return []string{check, "给出恢复建议和复测步骤"}
}

// A focused prompt is only for an explicit, single-device report. The
// prompt itself never authorizes registration or delivery.
func (tools *turnTools) explicitIncident(m ingress.Message, p modelInput, next *conversation) bool {
	s, t := tools.service, tools.turn
	if s.cfg.CorpID == "" || !m.Mentioned || m.ReplyToBot || m.QuotedID != "" || m.QuotedText != "" ||
		p.Previous != nil || len(p.Matters) != 0 || tools.renewRef != "" || t.ExecutionEpoch != 1 ||
		next.CaseID != t.ID || len(next.Site) != 1 || !next.handoffTarget() || len(next.Pictures)+len(p.Missing) != 0 {
		return false
	}
	report := directHandoffReport(m)
	fields := incidentReport.FindStringSubmatch(strings.TrimSpace(report))
	o := next.Site[0]
	return fields != nil && strings.EqualFold(fields[1], o.ProductID) && fields[2] == o.Version &&
		o.Source == t.ID && catalog.Role(o.Role) == "current" && o.VersionStatus == "confirmed" &&
		slices.Contains(p.Defaults, o.ProductID) && p.onlyProduct(o.ProductID, report) &&
		tools.handoffSummary == "提问人反馈「"+report+"」。"
}

// The provider must have failed before any tool activity or output.
// This decision represents the user's own instruction. It cannot adopt
// a model registration, open an old matter or send a notification here.
func (tools *turnTools) directHandoff(ctx context.Context, m ingress.Message, p modelInput, next *conversation, cause error) (output, bool) {
	if !tools.explicitIncident(m, p, next) {
		return output{}, false
	}
	s, t, o := tools.service, tools.turn, next.Site[0]
	tools.mu.Lock()
	idle := tools.closed && !tools.called
	tools.mu.Unlock()
	if !idle || s.current(ctx, t) != nil || !s.publicationCurrent(ctx) {
		return output{}, false
	}
	report := duty.Request{
		ProductID: o.ProductID, ObjectRef: o.ObjectRef, Reason: "提问人明确要求研发介入",
		Summary: tools.handoffSummary,
	}
	reg, err := tools.registerMatter(ctx, &report, true)
	if err != nil || reg.Mode != "registered" {
		return output{}, false
	}
	decision, err := json.Marshal(handoffConfirmation(reg, report))
	if err != nil {
		return output{}, false
	}
	code := "provider_unavailable"
	if errors.Is(cause, codex.ErrProviderUsageLimit) {
		code = "provider_usage_limit"
	}
	s.observe(t, time.Time{}, Diagnostic{Stage: "direct_handoff", Origin: "host", Outcome: code})
	return output{Next: next, Snapshot: s.cfg.Snapshot, handoffSummary: tools.handoffSummary, Decisions: []json.RawMessage{decision}}, true
}

func handoffConfirmation(reg duty.Registration, report duty.Request) duty.Decision {
	return duty.Decision{
		ProductID: reg.ProductID, EventID: reg.EventID, ConfirmRefs: []string{reg.MatterRef}, CancelRefs: []string{},
		Details:       map[string]duty.Detail{reg.MatterRef: {Summary: report.Summary, Pending: report.Pending, VerificationRefs: []string{}}},
		CancelReasons: map[string]string{},
	}
}
