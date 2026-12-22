package aftersales

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/google/uuid"
)

// Diagnostic records bounded stage outcomes. Never include chat text, raw
// document names, model output, remote error strings or tool arguments.
type Diagnostic struct {
	Turn              string   `json:"turn"`
	Stage             string   `json:"stage"`
	Outcome           string   `json:"outcome"`
	Origin            string   `json:"origin,omitempty"` // host lookup or explicit MCP operation, absent on legacy events
	Sources           []string `json:"sources,omitempty"`
	Evidence          int      `json:"evidence,omitempty"`
	Leads             int      `json:"leads,omitempty"`
	Omitted           int      `json:"off_target,omitempty"`
	ImageCount        int      `json:"image_count,omitempty"`
	ElapsedMS         int64    `json:"elapsed_ms"`
	InputTokens       int64    `json:"input_tokens,omitempty"`
	CachedInputTokens int64    `json:"cached_input_tokens,omitempty"`
	OutputTokens      int64    `json:"output_tokens,omitempty"`
}

func (s *Service) observe(t turn, start time.Time, d Diagnostic) {
	if s.cfg.Observe == nil {
		return
	}
	d.Turn = fmt.Sprintf("%x", sha256.Sum256([]byte(t.ID)))[:16]
	if !start.IsZero() {
		d.ElapsedMS = time.Since(start).Milliseconds()
	}
	s.cfg.Observe(d)
}

// Model use is reported only as aggregate counters, never prompts, output
// or provider error bodies. An incomplete turn may have no usage report.
func (s *Service) observeModel(t turn, stage string, start time.Time, usage codex.Usage, err error) {
	outcome := "ok"
	if err != nil {
		outcome = "failed"
	}
	s.observe(t, start, Diagnostic{Stage: stage, Outcome: outcome, InputTokens: usage.InputTokens,
		CachedInputTokens: usage.CachedInputTokens, OutputTokens: usage.OutputTokens})
}

func (s *Service) observePhase(t turn, stage string, start time.Time, err error) {
	outcome := "ok"
	if err != nil {
		outcome = "failed"
	}
	s.observe(t, start, Diagnostic{Stage: stage, Outcome: outcome})
}

func (tools *turnTools) activity(stage, status string) {
	tools.service.observe(tools.turn, time.Time{}, Diagnostic{Stage: stage, Outcome: status})
}

func (tools *turnTools) mcpActivity(stage, status string) {
	tools.service.observe(tools.turn, time.Time{}, Diagnostic{Stage: stage, Outcome: status, Origin: "mcp"})
}

// A clarification can withhold an otherwise complete answer. Record the
// shape only, never an arbitrary SDK field, choice label or question.
func (tools *turnTools) observeClarification(item codex.AnswerItem, mixed bool) {
	field := item.Field
	switch field {
	case "version", "product_version", "product", "product_id", "purpose", "affected_object", "fault_time":
	default:
		field = "other"
	}
	if len(item.Options) > 0 {
		field += "_options"
	}
	if mixed {
		field += "_mixed"
	}
	tools.activity("clarification_shape", field)
}

// Record the kind of unsupported instruction, never the draft or command.
func operationCategory(op string) string {
	switch op {
	case "重启", "停机", "停服", "禁用":
		return "service_state"
	case "删除", "清空", "重置", "卸载", "格式化", "降级", "恢复出厂":
		return "destructive"
	case "强制":
		return "force"
	case "绕过":
		return "bypass"
	default:
		return "command"
	}
}

var versionOperator = regexp.MustCompile(`[<>]=?[ \t]*[vV]?\d+(?:\.\d+){2,}\b`)
var usagePhrase = regexp.MustCompile(`^[^，。；！？,;!?\n]{1,32}(?:核对|查看|检查|确认|查询)`)

var (
	supportTitle    = regexp.MustCompile(`《[^《》。！？\n]*支持[^《》。！？\n]*》`)
	supportRole     = regexp.MustCompile(`(?:技术|售后)支持(?:人员|同事|工程师|团队|部门|岗位)|(?:请|联系|咨询|反馈给)(?:技术|售后)支持`)
	supportAsk      = regexp.MustCompile(`(?:是否|是不是|支不)(?:已|仍|还|不再|不)?$`)
	supportQuestion = regexp.MustCompile(`^[^，。；！？,;!?\n]{0,48}[？?]`)
	supportNegative = regexp.MustCompile(`(?:不|未|无法|不能|没有|不代表|不等于)(?:再|予|继续|明确|完全|直接|原生)?$`)
)

// Classify the first prohibited delimiter without retaining the draft.
func markupCategory(text string) string {
	i := strings.IndexAny(text, "[]<>")
	if i < 0 {
		return ""
	}
	if text[i] == '[' || text[i] == ']' {
		return "square_bracket"
	}
	if loc := versionOperator.FindStringIndex(text[i:]); loc != nil && loc[0] == 0 {
		return "version_comparison"
	}
	return "angle_bracket"
}

// The matched value can contain a full login phrase or a version. Log
// only the rule family, never the value, the surrounding draft or its ID.
func claimCategory(match, claims string) string {
	switch strings.ToLower(match) {
	case "可用":
		// Only classify the first rejected match. A later product term
		// must not disguise a separate assertion earlier in the answer.
		before, after, _ := strings.Cut(claims, match)
		if strings.HasSuffix(before, "高") {
			return "ha_term"
		}
		if strings.HasPrefix(after, "于") {
			return "intended_use"
		}
		if strings.HasSuffix(before, "是否") {
			return "availability_question"
		}
		if usagePhrase.MatchString(after) {
			return "usage_phrase"
		}
		return "availability"
	case "支持":
		// Describe only the first rejected occurrence, never a later title
		// or question. These labels cannot authorize an answer.
		before, after, _ := strings.Cut(claims, match)
		if loc := supportTitle.FindStringIndex(claims); loc != nil && loc[0] < len(before) {
			return "support_title"
		}
		if loc := supportRole.FindStringIndex(claims); loc != nil && loc[0] < len(before) {
			return "support_role"
		}
		before = strings.TrimRight(before, " \t")
		if supportAsk.MatchString(before) || supportQuestion.MatchString(after) {
			return "support_question"
		}
		if supportNegative.MatchString(before) {
			return "support_negative"
		}
		return "support"
	case "support", "supported", "supports":
		return "support"
	case "能否":
		return "question"
	case "兼容", "适配":
		before, after, _ := strings.Cut(claims, match)
		before = strings.TrimRight(before, " \t")
		if supportAsk.MatchString(before) || supportQuestion.MatchString(after) {
			return "compatibility_question"
		}
		if supportNegative.MatchString(before) {
			return "compatibility_negative"
		}
		return "compatibility"
	case "compatib":
		return "compatibility"
	}
	if strings.HasSuffix(match, "登录") {
		return "login"
	}
	if strings.HasPrefix(match, "版本") {
		return "version"
	}
	return "release"
}

// Emit only a fixed reason, never the rejected input or error text. Preserve
// the original error so the worker's failure code and reply stay unchanged.
func (tools *turnTools) rejectOutput(reason string, err error) (output, error) {
	tools.activity("verification", reason)
	return output{}, err
}

// Classify stale handles from both formats. Only an exact match in this
// turn's evidence map grants access, regardless of format.
var passageHandle = regexp.MustCompile(`^ev_(?:[0-9]{15}|[A-Z2-7]{16})$`)

// Classify the first unknown label only. Do not infer the intended slot,
// emit the supplied value or look it up among the original tool grants.
func repairIDForm(id string) string {
	digits, ok := strings.CutPrefix(id, "ev_")
	switch {
	case passageHandle.MatchString(id):
		return "long_handle"
	case !ok || digits == "" || strings.Trim(digits, "0123456789") != "":
		return "other"
	case digits == "0":
		return "zero"
	case digits[0] == '0':
		return "padded"
	default:
		return "out_of_range"
	}
}

// Classify a missing grant only after the exact lookup has failed. Neither
// a navigation handle nor a reformatted UUID can authorize an answer.
func (tools *turnTools) missingEvidenceReason(id string) string {
	for doc := range tools.documents {
		if doc.Doc == id {
			return "document_as_evidence"
		}
	}
	if _, ok := tools.facts[id]; ok {
		return "fact_as_evidence"
	}
	if passageHandle.MatchString(id) {
		return "unknown_evidence"
	}
	if parsed, err := uuid.Parse(id); err != nil || parsed.String() != id {
		return "evidence_format"
	}
	return "unknown_evidence"
}

func retrievalOutcome(r retrieval.Result, omitted int) string {
	switch {
	case r.NoEligibleSources:
		return "no_eligible_sources"
	case r.Status == "partial" || len(r.Evidence) > 0:
		return r.Status
	case len(r.Leads) > 0:
		return "leads_only"
	case omitted > 0:
		return "off_target"
	default:
		return r.Status
	}
}

// Use the same digest before and after a turn-local handle is issued. This
// identifies a published passage, not a claim about the text it supports.
func sourceHash(e retrieval.Evidence) string {
	ref := sha256.Sum256([]byte(e.DocumentID + "\x00" + e.ID))
	return fmt.Sprintf("%x", ref[:8])
}

func (tools *turnTools) documentsRead(stage, status string, start time.Time, items []retrieval.Evidence, leads, omitted int) {
	tools.recordDocuments("host", stage, status, start, items, leads, omitted)
}

// Only the requested operation is an MCP read. Extra lookups performed by
// the host within the same request retain their own origin.
func (tools *turnTools) mcpDocumentsRead(stage, status string, start time.Time, items []retrieval.Evidence, leads, omitted int) {
	tools.recordDocuments("mcp", stage, status, start, items, leads, omitted)
}

func (tools *turnTools) recordDocuments(origin, stage, status string, start time.Time, items []retrieval.Evidence, leads, omitted int) {
	if tools.service.cfg.Observe == nil {
		return
	}
	d := Diagnostic{Stage: stage, Outcome: status, Origin: origin, Evidence: len(items), Leads: leads, Omitted: omitted}
	for _, e := range items[:min(len(items), 12)] {
		d.Sources = append(d.Sources, sourceHash(e))
	}
	tools.service.observe(tools.turn, start, d)
}

// Report only existing grants, including the inputs to an isolated repair.
// Never hash or log an unknown ID supplied by the model.
func (tools *turnTools) citations(stage, status string, start time.Time, ids []string) {
	trace := tools.service.provenance
	if tools.service.cfg.Observe == nil && trace == nil {
		return
	}
	d := Diagnostic{Stage: stage, Outcome: status}
	if stage == "deployment_rows" {
		d.Origin = "host"
	}
	for _, id := range ids {
		if ref := tools.evidence[id].sourceHash; ref != "" && !slices.Contains(d.Sources, ref) {
			d.Sources = append(d.Sources, ref)
			if len(d.Sources) == 12 {
				break
			}
		}
	}
	if trace != nil && status == "accepted" {
		// A repair replaces the draft. Never union its grants with earlier
		// searches, selected candidates or rejected attempts.
		trace.Sources = slices.Clone(d.Sources)
	}
	tools.service.observe(tools.turn, start, d)
}
