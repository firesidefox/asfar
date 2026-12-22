package aftersales

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/duty"
	"github.com/firesidefox/asfar/internal/aftersales/privacy"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Task IDs double as escalation event IDs. A registered event has no
// delivery rights until the validated decision and turn commit together.
type matter struct {
	ID, EventID, CaseID, ObjectRef    string
	ExecutionEpoch                    int64
	Status, Supersedes, RequestCipher string
	DecisionCipher                    string
}

func (matter) TableName() string { return "support_matters" }

func registrations(tx *gorm.DB, t turn, caseID string) ([]duty.Registration, error) {
	var regs []duty.Registration
	// A late acceptance can block the task after its matters were marked
	// failed or queued for retry. Neither progress nor renewal may trust
	// those earlier states while the receipt is disputed.
	err := tx.Table("support_matters m").Select(`m.id AS matter_ref,m.event_id,m.case_id,m.object_ref,d.target AS product_id,d.business_date AS date,
 CASE WHEN d.resolved_ms>0 AND m.status='sent' THEN 'resolved'
 WHEN d.reason='conflicting_receipt' AND m.status<>'cancelled' THEN 'conflicting_receipt'
 WHEN m.status='blocked' AND d.status='blocked' AND d.attempt_no=0
      AND d.reason IN ('invalid_decision','execution_failed') THEN 'unnotified'
 ELSE m.status END AS status,
 CASE WHEN d.turn_id=? AND m.execution_epoch=? AND m.status='registered' THEN 'registered' ELSE 'existing' END AS mode`, t.ID, t.ExecutionEpoch).
		Joins("JOIN support_delivery_tasks d ON d.id=m.event_id JOIN support_turns t ON t.id=d.turn_id").
		Where("t.state_id=? AND t.session_epoch=? AND t.binding_revision=? AND m.case_id=? AND m.status <> 'superseded' AND d.status <> 'reopened'", t.StateID, t.SessionEpoch, t.BindingRevision, caseID).
		// A reopened turn may time out before it registers again. Only a
		// never-sent blocked event may show its last registration for status.
		Where(`m.execution_epoch=d.decision_revision OR (d.status='blocked' AND d.attempt_no=0 AND m.status='blocked'
 AND m.execution_epoch=(SELECT MAX(prev.execution_epoch) FROM support_matters prev WHERE prev.event_id=d.id))`).
		Order("t.seq,d.target,m.id").Scan(&regs).Error
	return regs, err
}

func (tools *turnTools) registerEscalation(srv *server.MCPServer, product mcp.ToolOption) {
	srv.AddTool(mcp.NewTool("escalate", product, mcp.WithDescription("仅登记一个待查事项或查询原单。不会发信。提交终态时逐项确认或取消 registered，existing 只查状态。"),
		mcp.WithDestructiveHintAnnotation(false), mcp.WithOpenWorldHintAnnotation(false), mcp.WithIdempotentHintAnnotation(true),
		mcp.WithString("reason"), mcp.WithString("summary"), mcp.WithArray("checked", mcp.WithStringItems()), mcp.WithArray("pending", mcp.WithStringItems()),
		mcp.WithString("object_ref"), mcp.WithString("matter_ref")), tools.call)
}

func (tools *turnTools) escalate(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	raw, err := json.Marshal(req.GetArguments())
	var r duty.Request
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err != nil || len(raw) > 8192 || dec.Decode(&r) != nil || tools.service.cfg.CorpID == "" {
		return mcp.NewToolResultError("登记字段无效"), nil
	}
	reg, err := tools.registerMatter(ctx, &r, false)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if (tools.handoffBrief || tools.fieldWorkflow) && reg.Mode == "registered" && r.MatterRef == "" {
		// A proposal only. The model must return a decision, and plan
		// checks it against all live registrations before a task can run.
		proposal := handoffProposal{Answers: []codex.AnswerItem{}, Escalations: []duty.Decision{handoffConfirmation(reg, r)}}
		if tools.fieldWorkflow {
			tools.mu.Lock()
			tools.fieldHandoffs = append(tools.fieldHandoffs, proposal.Escalations[0])
			tools.mu.Unlock()
		}
		tools.mcpActivity("handoff_proposal", "offered")
		return toolJSON(struct {
			duty.Registration
			Confirmation handoffProposal `json:"confirmation"`
		}{reg, proposal})
	}
	return toolJSON(reg)
}

type handoffProposal struct {
	Answers     []codex.AnswerItem `json:"answer_items"`
	Escalations []duty.Decision    `json:"escalations"`
}

// Both model and explicit user requests go through the same registration.
// Normalize the request in place so a proposal uses the same sanitized
// summary and pending questions as the registration.
func (tools *turnTools) registerMatter(ctx context.Context, r *duty.Request, firstOnly bool) (duty.Registration, error) {
	s, t := tools.service, tools.turn
	if _, ok := catalog.Find(s.cfg.Products, r.ProductID); !ok {
		return duty.Registration{}, errors.New("责任产品未启用")
	}
	if tools.transferDeclined(r.ProductID) {
		return duty.Registration{}, errors.New("本轮对此产品仅查证，不得新增研发通知")
	}
	// A repeat request authorizes replacement of one server-selected matter.
	// Omitting its reference must not turn the request into a new registration.
	if tools.renewRef != "" && r.MatterRef != tools.renewRef {
		return duty.Registration{}, errors.New("请引用本次指定的原事项")
	}
	// Different release roles of one device must not create different matters.
	objects := map[string]bool{}
	for _, o := range tools.site {
		if o.ProductID == r.ProductID && o.Source != "" {
			objects[o.ObjectRef] = true
		}
	}
	if r.ObjectRef == "" && len(objects) == 1 {
		for id := range objects {
			r.ObjectRef = id
		}
	}
	if r.MatterRef == "" && !objects[r.ObjectRef] {
		return duty.Registration{}, errors.New("请核实责任产品和设备后再登记")
	}
	if tools.handoffSummary != "" && r.MatterRef == "" {
		r.Summary, r.Checked = tools.handoffSummary, nil
		r.Pending = followupPending(r.Pending, tools.handoffSummary)
	}
	r.Reason, r.Summary = privacy.Text(r.Reason), privacy.Text(r.Summary)
	for _, list := range [][]string{r.Checked, r.Pending} {
		for i := range list {
			list[i] = privacy.Text(list[i])
		}
	}
	var reg duty.Registration
	err := s.cfg.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := s.check(tx, false); err != nil {
			return err
		}
		var st session
		if err := lock(tx).Where("id=? AND session_epoch=?", t.StateID, t.SessionEpoch).Take(&st).Error; err != nil {
			return err
		}
		var live turn
		if err := lock(tx).Where("id=? AND status='running' AND execution_epoch=? AND lease_until>?", t.ID, t.ExecutionEpoch, s.now()).Take(&live).Error; err != nil {
			return err
		}
		if firstOnly {
			// A topic change may have displaced the previous case from memory.
			// Never infer a second notification while the model is unavailable.
			var previous int64
			err := tx.Table("support_delivery_tasks d").Joins("JOIN support_turns t ON t.id=d.turn_id").
				Where("t.state_id=? AND t.session_epoch=? AND t.binding_revision=? AND d.kind='escalation' AND d.target=?",
					t.StateID, t.SessionEpoch, t.BindingRevision, r.ProductID).Count(&previous).Error
			if err != nil || previous != 0 || live.ExecutionEpoch != 1 || tools.caseID != live.ID || tools.renewRef != "" {
				return duty.ErrAmbiguous
			}
		}
		regs, err := registrations(tx, t, tools.caseID)
		if err != nil {
			return err
		}
		var old string
		if tools.renewRef != "" {
			for i, m := range regs {
				if renewable(m) && m.ProductID == r.ProductID && m.MatterRef == r.MatterRef &&
					(r.ObjectRef == "" || m.ObjectRef == r.ObjectRef) {
					old = m.MatterRef
					r.MatterRef, r.ObjectRef = "", m.ObjectRef
					regs = slices.Delete(regs, i, i+1)
					break
				}
			}
		}
		active, err := duty.Restore(tools.caseID, regs)
		if err != nil {
			return err
		}
		reg, err = active.Register(*r, s.cfg.Clock())
		if err != nil {
			return err
		}
		if reg.Mode == "existing" {
			return nil
		}
		newEvent := true
		for _, m := range regs {
			if m.MatterRef == reg.MatterRef {
				return nil
			}
			if m.EventID == reg.EventID {
				newEvent = false
			}
		}
		if newEvent {
			job := task{ID: reg.EventID, TurnID: t.ID, Kind: "escalation", Target: r.ProductID, Status: "registered", BusinessDate: reg.Date, DecisionRevision: t.ExecutionEpoch}
			var original task
			if err := tx.Where("turn_id=? AND kind='escalation' AND target=? AND status='reopened' AND attempt_no=0", t.ID, r.ProductID).Limit(1).Find(&original).Error; err != nil {
				return err
			}
			if original.ID != "" {
				// Keep the first registration day, never the old decisions.
				reg.EventID, reg.Date = original.ID, original.BusinessDate
				if err := changed(tx.Model(&original).Where("status='reopened'").Updates(map[string]any{"status": "registered", "decision_revision": t.ExecutionEpoch, "reason": ""})); err != nil {
					return err
				}
			} else if err := tx.Create(&job).Error; err != nil {
				return err
			}
		}
		cipher, err := s.seal(r)
		if err != nil {
			return err
		}
		return tx.Create(&matter{ID: reg.MatterRef, CaseID: reg.CaseID, EventID: reg.EventID, ObjectRef: reg.ObjectRef, ExecutionEpoch: t.ExecutionEpoch, Status: "registered", Supersedes: old, RequestCipher: cipher}).Error
	})
	if err != nil {
		return duty.Registration{}, errors.New("登记失败，请核实产品、设备或原事项")
	}
	return reg, nil
}

func safeHandoffQuote(text string) bool {
	return text != "" && utf8.RuneCountInString(text) <= 180 &&
		!strings.ContainsAny(text, "\r\n@<>〔〕「」") && !strings.Contains(text, types.RedactedMemoryPlaceholder) &&
		privacy.Text(text) == text && !privacy.HasPrivateAddress(text) &&
		!unsupportedNotice.MatchString(text) && !claimText.MatchString(text)
}

var missingProbeReply = regexp.MustCompile(`^(?:但)?(?:主机|备机)?(?:没(?:有)?|未)(?:收到|看到|抓到)(?:响应|回包|应答)[。.]?$`)

// Facts contains user replies, including choices and corrections. Never
// search backwards past a correction or copy arbitrary text from a match.
func (prev conversation) handoffReport() string {
	if len(prev.Facts) == 0 || len(prev.Pictures) != 0 || !prev.handoffTarget() {
		return ""
	}
	text := handoffText(prev.Facts[len(prev.Facts)-1])
	if !safeHandoffQuote(text) {
		return ""
	}
	if stepFeedback.MatchString(text) ||
		commandFailure.MatchString(prev.Original) && commandImpact.MatchString(text) ||
		standbyLoad.MatchString(text) && deploymentLoad(prev.Original, text) {
		return text
	}
	if diagnosticTarget(prev.Original) == applicationEndpoint {
		for _, report := range []*regexp.Regexp{endpointReceived, endpointReplied, receiptReport, reassignedReply, reassignedOwner} {
			match := report.FindString(text)
			if match != "" && strings.HasPrefix(text, match) && (match == text || missingProbeReply.MatchString(text[len(match):])) {
				return text
			}
		}
	}
	return ""
}

// A quoted user report never establishes a verified check.
func (prev conversation) followupSummary(feedback string) string {
	question := handoffText(prev.Original)
	var version string
	if len(prev.Site) != 0 {
		first := prev.Site[0]
		// An image selection can leave another device in the original text.
		if _, err := uuid.Parse(first.ObjectRef); err == nil {
			question = ""
		}
		o, err := prev.Site.Resolve(catalog.Selection{ProductID: first.ProductID, ObjectRef: first.ObjectRef, Role: "current"})
		if err == nil && o.VersionStatus == "confirmed" && versionAnswer.MatchString(o.Version) && len(o.Version) <= 40 {
			version = o.Version
		}
	}
	summary := "提问人请求继续跟进上一轮问题。"
	if safeHandoffQuote(question) {
		summary = "原提问「" + question + "」。"
		if report := prev.handoffReport(); report != "" {
			summary += "提问人补充「" + report + "」。"
		}
	}
	if version != "" && !strings.Contains(summary, version) {
		summary += "现场当前版本 " + version + "。"
	}
	if strings.Contains(feedback, "解决") || strings.Contains(feedback, "不行") || strings.Contains(feedback, "未恢复") {
		summary += "提问人反馈问题尚未解决。"
	}
	if prev.HandoffOnly || prev.ProbeRequest != "" {
		return summary + "上轮未能核实处理方案，现场操作及结果待确认。"
	}
	return summary + "上轮建议的执行情况待核实。"
}

// A bare handoff supplies no new findings. Keep requests for inspection,
// without forwarding a model-written account of completed steps.
var inspectionRequest = regexp.MustCompile(`^(?:请)?(?:协助)?(?:检查|排查|分析|确认|核对|核实|复核|定位|提供|给出|协查)[^，,。；;！？!?\r\n]{1,100}[。？?]?$`)

// A request for usable steps doesn't claim that the product works. Remove
// only the modifier on the request, then verify the rest as usual.
var requestModifier = regexp.MustCompile(`^((?:请)?(?:协助)?(?:提供|给出))可用的(.+)$`)

// A request can presuppose a cause the operator never reported. Replace
// vague or leading questions on a fresh incident, without suppressing
// claims that must be rejected by validateDetails.
var leadingInspection = regexp.MustCompile(`(?:导致|引起|造成)|^(?:请)?(?:协助)?(?:检查|排查|分析|确认|核对|核实|复核|定位)(?:故障|问题|具体)?原因[。？?]?$`)

func followupPending(items []string, summary string) []string {
	incident := incidentReport.MatchString(incidentQuote(summary))
	var requests []string
	for _, v := range items {
		if inspectionRequest.MatchString(v) && !strings.ContainsAny(v, "已曾") {
			// Notification supplies the “请协助” heading.
			v = strings.TrimPrefix(v, "请协助")
			v = requestModifier.ReplaceAllString(v, "$1$2")
			if incident && leadingInspection.MatchString(v) && !claimText.MatchString(v) && !unsupportedNotice.MatchString(v) {
				continue
			}
			requests = append(requests, v)
		}
	}
	if len(requests) == 0 {
		return incidentQuestions(summary)
	}
	return requests
}

// Only fixed rule names cross into diagnostics. The operator-facing status
// remains invalid_decision, with all the same restrictions on reopening.
type handoffRejection string

func (r handoffRejection) Error() string { return string(r) }
func (r handoffRejection) Unwrap() error { return duty.ErrDecision }

// Only the server may add a verified technical conclusion to a handoff.
func (tools *turnTools) validateDetails(events []duty.Event, regs []duty.Registration) error {
	objects := make(map[string]string, len(regs))
	for _, m := range regs {
		objects[m.MatterRef] = m.ObjectRef
	}
	for _, e := range events {
		for ref, d := range e.Details {
			if d.VerificationRefs == nil {
				return handoffRejection("verification_refs")
			}
			if tools.handoffSummary != "" {
				d.Summary, d.Checked = tools.handoffSummary, nil
				d.Pending = followupPending(d.Pending, tools.handoffSummary)
			}
			for i, list := range [][]string{{d.Summary}, d.Checked, d.Pending} {
				for _, v := range list {
					// A request to verify compatibility is allowed in the list
					// of open questions. Any accompanying assertion still fails.
					check := v
					if i == 0 && tools.handoffSummary != "" {
						if report := incidentQuote(v); report != "" {
							check = incidentClaimText(report)
						}
					}
					if i == 2 {
						check = pendingQuestion.ReplaceAllString(v, "")
					}
					if len(v) > 4096 || v != privacy.Text(v) {
						return handoffRejection("detail_text")
					}
					if claimText.MatchString(check) || unsupportedNotice.MatchString(v) {
						return handoffRejection("unsupported_claim")
					}
				}
			}
			for _, id := range d.VerificationRefs {
				f, ok := tools.facts[id]
				object := objects[ref]
				match := f.ProductID == e.ProductID && f.ObjectRef == object || f.RelatedProductID == e.ProductID && f.RelatedObjectRef == object
				if !ok || f.Outcome != "verified" || object == "" || !match {
					return handoffRejection("verification_ref")
				}
				line, err := tools.renderFact(codex.AnswerItem{VerificationRef: id, Outcome: f.Outcome, Result: f.Result, Conditions: f.Conditions})
				if err != nil {
					return err
				}
				d.Summary += "。" + line
			}
			e.Details[ref] = d
		}
		for ref, v := range e.CancelReasons {
			e.CancelReasons[ref] = privacy.Text(v)
		}
	}
	return nil
}

var pendingQuestion = regexp.MustCompile(`(?:是否|能否)(?:支持|兼容|适配|可用|登录|修复)`)
var unsupportedNotice = regexp.MustCompile(`已(?:经)?(?:为您|帮您)?(?:通知|转交|转给研发|转研|登记转研|联系|提及|发送给)|` +
	`(?:转研(?:发)?|通知研发)(?:已)?成功|研发已(?:经)?收到通知|已@|@所有人|@全体`)

// A firmware upgrade narrative or a question about a previous notification
// must not grant permission to supersede a matter.
const transferPrefix = `(?:([a-z0-9_-]+)[，,：:\s]*)?`
const repeatEscalation = `(?:再次|重新|再一次)(?:申请)?(?:升级|` + observedTransfer + `)`
const repeatDevice = `(?:(?:仅|只)?(?:为|给|针对)?(主机|备机))?`

var renewRequest = regexp.MustCompile(`(?i)^` + transferPrefix + `(?:请|麻烦)?(?:帮我|帮忙)?` + repeatDevice + repeatEscalation + `[。.!！]?$`)
var shortTransfer = regexp.MustCompile(`(?i)^` + transferPrefix + transferRequest)

const observedTransfer = transferAction + transferSuffix
const transferStatus = `(?:(?:已(?:经)?)?` + observedTransfer + `(?:了吗|了没|了没有)|(?:是否已(?:经)?|有没有)` + observedTransfer +
	`(?:了|过)?|(?:转研(?:发)?|研发)的?(?:处理)?(?:有进展吗|(?:进度|进展|状态)(?:如何|怎么样了?|到哪一步了)?))`
const declineTransfer = `(?:请)?(?:暂时?|先)?(?:不要|不用|无需|不需要|别|不)(?:(?:再次?|再一次|重新)(?:申请)?)?(?:帮(?:我|忙)?)?` + observedTransfer + `(?:了)?`

// “请分别转研” contains “别转研” but explicitly requests multiple handoffs.
var readOnlyTransfer = regexp.MustCompile(`(?:` + transferStatus + `|(?:^|[^分])` + declineTransfer + `)\s*(?:[，,。.!！?？；;\n]|$)`)
var statusQuery = regexp.MustCompile(`(?i)^(?:请问\s*)?` + transferPrefix + `(?:的)?(?:问题)?(?:(?:刚才|上面|之前|前面)?(?:的|这个|那个)?问题[，,\s]*)?(?:` +
	transferStatus + `|(` + declineTransfer + `)|(?:研发)?(?:通知了吗|已通知了吗|通知了没|进度如何|处理进度|帮我再看看|再看看|再通知一下|补发|申请补发|再发给研发)|` +
	`(?:请)?(?:不要|不用|无需|别)` + repeatDevice + repeatEscalation + `|(?:请)?` + repeatDevice + repeatEscalation + `(?:了吗|了没|吗|[？?]))[？?。！!]?$`)

// Even a technical question can include a refusal or a status query.
// In a mixed request allow only a separate, explicit request for a
// different product. An unscoped refusal applies to the whole message.
func (tools *turnTools) transferDeclined(product string) bool {
	message := handoffText(tools.message)
	if !readOnlyTransfer.MatchString(message) {
		return false
	}
	requested := false
	for _, part := range strings.FieldsFunc(message, func(r rune) bool {
		return strings.ContainsRune("，,。！？?!；;\n", r)
	}) {
		part = strings.TrimSpace(part)
		if readOnlyTransfer.MatchString(part) {
			scope := catalog.Observe(tools.service.cfg.Products, part, "", 0)
			if len(scope) != 1 || scope[0].ProductID == product {
				return true
			}
		} else if id := transferProduct.FindString(part); strings.EqualFold(id, product) &&
			quotedTransfer.MatchString(strings.TrimLeft(part[len(id):], " \t：:")) {
			requested = true
		}
	}
	return !requested
}

func renewable(m duty.Registration) bool {
	return m.Mode == "existing" && (m.Status == "failed" || m.Status == "sent" || m.Status == "resolved" || m.Status == "cancelled")
}

func renewalTarget(products []catalog.Product, regs []duty.Registration, original, product, node string) ([]duty.Registration, string) {
	var matches []duty.Registration
	for _, r := range regs {
		if product == "" && r.ProductID != regs[0].ProductID {
			return nil, "原事项涉及多个产品。请在再次转研请求前注明产品代号。"
		}
		if product != "" && !strings.EqualFold(product, r.ProductID) {
			continue
		}
		if node != "" {
			// A bare product uses the same object reference as its primary.
			// Another product's role label is not evidence for this device.
			if node == "主机" && !regexp.MustCompile(`(?i)(?:^|[^a-z0-9_-])`+regexp.QuoteMeta(r.ProductID)+`[\s,，、:：]*主机`).MatchString(original) {
				continue
			}
			// Reuse catalog device mapping only to select a stored matter.
			// Never add the result to the observed devices or their releases.
			scope := catalog.Observe(products, r.ProductID+" "+node, "", 0)
			if len(scope) != 1 || scope[0].ProductID != r.ProductID || scope[0].ObjectRef != r.ObjectRef {
				continue
			}
		}
		matches = append(matches, r)
	}
	switch len(matches) {
	case 0:
		return nil, "当前问题未找到对应转研事项，请核对产品和设备。"
	case 1:
		if !renewable(matches[0]) {
			return nil, progress(matches)
		}
		return matches, ""
	default:
		code := strings.ToUpper(matches[0].ProductID)
		return nil, "该产品有多个原事项。请明确设备，例如“" + code + " 请仅为主机再次转研”或“" + code + " 请仅为备机再次转研”。"
	}
}

const handoffFailure = "本轮未完成转研，未发出研发通知。请稍后重发问题和转研请求。"

func progress(regs []duty.Registration) string {
	return conversation{}.progress(regs)
}

func (c conversation) progress(regs []duty.Registration) string {
	if len(regs) == 0 {
		return "当前问题没有可查询的转研记录。"
	}
	counts := make(map[string]int)
	for _, m := range regs {
		counts[m.ProductID]++
	}
	positions := make(map[string]int)
	var result []string
	states := map[string]string{"pending": "等待发送", "sending": "发送中", "failed": "发送失败，需管理员核实后批准补发", "unknown": "渠道回执未知，正在等待核查", "sent": "钉钉已受理，尚未登记解决", "resolved": "已登记解决", "blocked": "未完成通知，需管理员核查", "cancelled": "已取消", "registered": "已登记，尚未发送"}
	for _, m := range regs {
		state := states[m.Status]
		if m.Status == "conflicting_receipt" {
			state = "通知回执有冲突，请联系管理员核对，暂不重复通知"
		}
		if m.Status == "unnotified" {
			state = "已登记，尚未通知研发。请先联系管理员核对原编号"
		}
		if state == "" {
			state = "待核查"
		}
		positions[m.ProductID]++
		var label string
		// A default object and an explicit primary can share the same
		// reference. Only display a role recorded for this case and device.
		if c.CaseID != "" && c.CaseID == m.CaseID && m.ObjectRef != "" {
			o, err := c.Site.Resolve(catalog.Selection{ProductID: m.ProductID, ObjectRef: m.ObjectRef})
			if err == nil && o.Source != "" && (o.Node == "主机" || o.Node == "备机") {
				label = " " + o.Node
			}
		}
		if label == "" && counts[m.ProductID] > 1 {
			// Number the displayed matters, never the devices or upload order.
			label = fmt.Sprintf(" 事项 %d", positions[m.ProductID])
		}
		result = append(result, fmt.Sprintf("%s%s · %s〔%s〕", strings.ToUpper(m.ProductID), label, state, m.EventID))
	}
	if len(regs) == 1 && regs[0].Status == "unnotified" {
		result = append(result, "原登记已不能重开。/clear 会清空你在本群的上下文并取消你在本群尚未发送的任务。仅在管理员确认未通知研发、没有其他待办且仍需转研时，才可清空后重新提交完整问题和转研请求。")
	}
	return strings.Join(result, "\n")
}

// The caller holds both the session and turn row locks. This check includes
// registrations arriving between SDK completion and the database commit.
func (s *Service) plan(tx *gorm.DB, t turn, out *output, failed bool) (bool, error) {
	if t.ExecutionEpoch > 1 {
		var n int64
		if err := tx.Model(&task{}).Where("turn_id=? AND status='reopened'", t.ID).Count(&n).Error; err != nil {
			return false, err
		}
		if n > 0 {
			if failed {
				return false, duty.ErrDecision
			}
			if err := tx.Model(&task{}).Where("turn_id=? AND status='reopened'", t.ID).Updates(map[string]any{"status": "cancelled", "reason": "cancelled"}).Error; err != nil {
				return false, err
			}
		}
	}
	var count int64
	if err := tx.Model(&task{}).Where("turn_id=? AND status='registered'", t.ID).Count(&count).Error; err != nil {
		return false, err
	}
	if count == 0 && len(out.Decisions) == 0 {
		return false, nil
	}
	if count == 0 {
		return false, handoffRejection("missing_registration")
	}
	if failed || out.Next == nil {
		return false, duty.ErrDecision
	}
	regs, err := registrations(tx, t, out.Next.CaseID)
	if err != nil {
		return false, err
	}
	session, err := duty.Restore(out.Next.CaseID, regs)
	if err != nil {
		return false, err
	}
	events, err := session.Decide(out.Decisions)
	if err != nil || len(events) != int(count) {
		return false, duty.ErrDecision
	}
	if err = (&turnTools{facts: out.proofs, handoffSummary: out.handoffSummary}).validateDetails(events, regs); err != nil {
		return false, err
	}
	// A renewal can replace only one explicit matter. If the parent receipt
	// changed after registration, retire just the replacement under this
	// lock and preserve the disputed original for subsequent status queries.
	for _, prior := range regs {
		if prior.Status != "conflicting_receipt" || len(events) != 1 {
			continue
		}
		r := tx.Model(&matter{}).Where("event_id=? AND supersedes=? AND status='registered'", events[0].EventID, prior.MatterRef).
			Update("status", "superseded")
		if r.Error != nil {
			return false, r.Error
		}
		if r.RowsAffected == 0 {
			continue
		}
		job := tx.Model(&task{}).Where("id=? AND turn_id=? AND status='registered'", events[0].EventID, t.ID)
		if err := changed(job.Update("status", "cancelled")); err != nil {
			return false, err
		}
		*out = output{Body: progress([]duty.Registration{prior}), Snapshot: out.Snapshot, TicketCaseID: prior.CaseID}
		return false, nil
	}
	if out.Body == "" && !slices.ContainsFunc(events, func(e duty.Event) bool { return e.Status == "pending" }) {
		out.Body = "本轮已取消转研，未通知研发。"
	}
	out.Events = events
	return true, nil
}

func (s *Service) commitEvents(tx *gorm.DB, t turn, out *output) error {
	attached := false
	for _, e := range out.Events {
		withReply := !attached && e.Status == "pending" && out.Body != ""
		attached = attached || withReply
		r := tx.Model(&task{}).Where("turn_id=? AND id=? AND status='registered' AND decision_revision=?", t.ID, e.EventID, t.ExecutionEpoch).Updates(map[string]any{"status": e.Status, "with_reply": withReply})
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return ErrStale
		}
		for _, ref := range append(slices.Clone(e.ConfirmRefs), e.CancelRefs...) {
			state := "cancelled"
			if _, ok := e.Details[ref]; ok {
				state = "pending"
			}
			var m matter
			if err := tx.Where("event_id=? AND id=? AND status='registered'", e.EventID, ref).Take(&m).Error; err != nil {
				return err
			}
			if state == "pending" && m.Supersedes != "" {
				// Never replace an unknown, queued or in-flight attempt.
				r := tx.Model(&matter{}).Where("id=? AND case_id=? AND status IN ('sent','failed','cancelled')", m.Supersedes, m.CaseID).Update("status", "superseded")
				if r.Error != nil {
					return r.Error
				}
				if r.RowsAffected != 1 {
					return ErrStale
				}
			}
			// The turn payload is discarded after acceptance. Keep the
			// per-matter decision separately, including the cancellation reason.
			material, err := s.seal(struct {
				Detail       duty.Detail
				Cancellation string
			}{e.Details[ref], e.CancelReasons[ref]})
			if err != nil {
				return err
			}
			if err := tx.Model(&m).Updates(map[string]any{"status": state, "decision_cipher": material}).Error; err != nil {
				return err
			}
		}
	}
	if !attached && out.Body != "" {
		return enqueue(tx, t)
	}
	return nil
}

func (s *Service) blockTurn(tx *gorm.DB, t turn, reason string) error {
	var registered []task
	if err := tx.Where("turn_id=? AND kind='escalation' AND status='registered' AND attempt_no=0", t.ID).
		Order("target").Find(&registered).Error; err != nil {
		return err
	}
	updates := map[string]any{"status": "blocked", "failure_code": reason, "lease_until": 0}
	if len(registered) != 0 {
		// A system receipt owns no escalation rights. Only the first blocked
		// execution can post it, even if an operator reopens the same event.
		notice := task{ID: uuid.NewString(), TurnID: t.ID, Kind: "control", Target: "registration",
			Status: "pending", WithReply: true, DecisionRevision: t.ExecutionEpoch}
		r := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&notice)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 0 {
			var lines []string
			for _, job := range registered {
				lines = append(lines, strings.ToUpper(job.Target)+" 转研 · 已登记，尚未通知研发。请联系管理员核查原登记。〔"+job.ID+"〕")
			}
			// Registration is durable even if this separate receipt fails.
			// Only link a new case. Preserve an existing case's prior context.
			var in input
			if t.TicketID == t.ID && s.read(t.InputCipher, &in) == nil {
				link, err := s.seal(conversation{CaseID: t.ID, Original: in.Message.Text, Revision: t.BindingRevision})
				if err != nil {
					return err
				}
				if err := changed(tx.Model(&session{}).Where("id=? AND session_epoch=?", t.StateID, t.SessionEpoch).Update("context_cipher", link)); err != nil {
					return err
				}
			}
			cipher, err := s.seal(output{Body: strings.Join(lines, "\n")})
			if err != nil {
				return err
			}
			updates["status"], updates["result_cipher"] = "committed", cipher
		}
	}
	q := tx.Model(&task{}).Where("turn_id=? AND status='registered'", t.ID)
	if err := tx.Model(&matter{}).Where("event_id IN (?) AND status='registered'", q.Select("id")).Update("status", "blocked").Error; err != nil {
		return err
	}
	if err := tx.Model(&task{}).Where("turn_id=? AND status IN ('registered','reopened')", t.ID).Updates(map[string]any{"status": "blocked", "reason": reason, "decision_revision": t.ExecutionEpoch}).Error; err != nil {
		return err
	}
	r := tx.Model(&turn{}).Where("id=? AND execution_epoch=? AND status='running'", t.ID, t.ExecutionEpoch).Updates(updates)
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return ErrStale
	}
	return nil
}
