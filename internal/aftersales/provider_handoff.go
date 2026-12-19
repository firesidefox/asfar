package aftersales

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/duty"
	"github.com/Tencent/WeKnora/internal/aftersales/ingress"
	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
)

// A free-form report, quotation, condition or technical request still
// requires interpretation. Accept only an explicit product and release,
// a single observed failure and an optional unsuccessful retest.
const incidentObject = `(?:管理台|管理页面|客户端|业务资源|登录页|服务端|网关)`

var incidentReport = regexp.MustCompile(`^([a-zA-Z0-9_-]+)[ \t]+([0-9]+(?:\.[0-9]+){2,3})[ \t]*` +
	`(?:` + incidentObject + `(?:异常|超时|打不开)|` + incidentObject + `?(?:` +
	`(?:登录|连接|访问|认证)(?:失败|超时|异常)|无法(?:登录|访问|连接)|登录后(?:又|仍)?(?:回到|跳回)登录页))` +
	`(?:[，,。][ \t]*(?:换(?:了)?(?:浏览器|电脑|网络))?(?:重新)?(?:复测|重试)(?:后)?(?:也一样|仍然?失败|还是失败|仍然?复现|依旧如此))?$`)

// The provider must have failed before any tool activity or output.
// This decision represents the user's own instruction. It cannot adopt
// a model registration, open an old matter or send a notification here.
func (tools *turnTools) directHandoff(ctx context.Context, m ingress.Message, p modelInput, next *conversation, cause error) (output, bool) {
	s, t := tools.service, tools.turn
	if s.cfg.CorpID == "" || !m.Mentioned || m.ReplyToBot || m.QuotedID != "" || m.QuotedText != "" ||
		p.Previous != nil || len(p.Matters) != 0 || tools.renewRef != "" || t.ExecutionEpoch != 1 ||
		next.CaseID != t.ID || len(next.Site) != 1 || !next.handoffTarget() || len(next.Pictures)+len(p.Missing) != 0 {
		return output{}, false
	}
	report := directHandoffReport(m)
	fields := incidentReport.FindStringSubmatch(strings.TrimSpace(report))
	o := next.Site[0]
	if fields == nil || !strings.EqualFold(fields[1], o.ProductID) || fields[2] != o.Version ||
		o.Source != t.ID || catalog.Role(o.Role) != "current" || o.VersionStatus != "confirmed" ||
		!slices.Contains(p.Defaults, o.ProductID) || !p.onlyProduct(o.ProductID, report) ||
		tools.handoffSummary != "提问人反馈「"+report+"」。" {
		return output{}, false
	}
	tools.mu.Lock()
	idle := tools.closed && !tools.called
	tools.mu.Unlock()
	if !idle || s.current(ctx, t) != nil || !s.publicationCurrent(ctx) {
		return output{}, false
	}
	pending := []string{"定位上述故障原因并给出下一步排查建议"}
	reg, err := tools.registerMatter(ctx, duty.Request{
		ProductID: o.ProductID, ObjectRef: o.ObjectRef, Reason: "提问人明确要求研发介入",
		Summary: tools.handoffSummary, Pending: pending,
	}, true)
	if err != nil || reg.Mode != "registered" {
		return output{}, false
	}
	decision, err := json.Marshal(duty.Decision{
		ProductID: reg.ProductID, EventID: reg.EventID, ConfirmRefs: []string{reg.MatterRef}, CancelRefs: []string{},
		Details:       map[string]duty.Detail{reg.MatterRef: {Summary: tools.handoffSummary, Pending: pending, VerificationRefs: []string{}}},
		CancelReasons: map[string]string{},
	})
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
