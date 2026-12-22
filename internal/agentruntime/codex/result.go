package codex

import (
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"strings"
	"unicode"
)

type resultFailure string

func (resultFailure) Error() string { return ErrResult.Error() }
func (resultFailure) Unwrap() error { return ErrResult }

// ResultFailureReason returns a fixed diagnostic code, never decoder or model
// text. It returns an empty string for errors unrelated to ErrResult.
func ResultFailureReason(err error) string {
	if !errors.Is(err, ErrResult) {
		return ""
	}
	var reason resultFailure
	if errors.As(err, &reason) {
		return string(reason)
	}
	return "unknown"
}

// Only the SDK can establish the thread and usage. The model owns the answer
// payload, and may not submit delivery targets, approval flags or facts.
func decodeResult(raw []byte) (Result, error) {
	var turn struct {
		ThreadID string `json:"thread_id"`
		Usage    Usage  `json:"usage"`
		Answer   string `json:"answer"`
	}
	if json.Unmarshal(raw, &turn) != nil {
		return Result{}, resultFailure("envelope")
	}
	var body struct {
		AnswerItems []AnswerItem      `json:"answer_items"`
		Escalations []json.RawMessage `json:"escalations"`
		Images      []string          `json:"images"`
	}
	dec := json.NewDecoder(strings.NewReader(turn.Answer))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil {
		// Unknown-field errors contain model-supplied names. Do not wrap them.
		if !json.Valid([]byte(turn.Answer)) {
			return Result{}, resultFailure("answer_json")
		}
		return Result{}, resultFailure("answer_schema")
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return Result{}, resultFailure("trailing_data")
	}
	result := Result{
		ThreadID: turn.ThreadID, Usage: turn.Usage,
		AnswerItems: body.AnswerItems, Escalations: body.Escalations, Images: body.Images,
	}
	if err := result.Validate(); err != nil {
		return Result{}, err
	}
	return result, nil
}

var opaqueID = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._:-]{0,255}$`)

// Validate checks the SDK result's shape only. The caller must still verify
// evidence, image ownership and exact coverage of registered escalation matters.
func (r Result) Validate() error {
	switch {
	case !opaqueID.MatchString(r.ThreadID):
		return resultFailure("thread_id")
	case r.AnswerItems == nil || r.Escalations == nil:
		return resultFailure("missing_lists")
	case len(r.AnswerItems)+len(r.Escalations) == 0:
		return resultFailure("empty_answer")
	}
	for _, item := range r.AnswerItems {
		if item.Kind == "resolution" && (len(r.AnswerItems) != 1 || len(r.Escalations)+len(r.Images) != 0 || item.ImageVersionHint != nil || len(item.MonitorRows) != 0 || item.NetworkPanel != nil) {
			return resultFailure("invalid_resolution")
		}
		if item.NetworkPanel != nil || item.Kind == "network_panel" {
			if item.Kind != "network_panel" || len(r.AnswerItems) != 1 || len(r.Escalations)+len(r.Images) != 0 ||
				item.ImageVersionHint != nil || len(item.MonitorRows) != 0 {
				return resultFailure("invalid_network_panel")
			}
		}
		if len(item.MonitorRows) != 0 && (len(item.MonitorRows) != 2 ||
			len(r.AnswerItems) != 1 || len(r.Escalations)+len(r.Images)+len(item.Options) != 0 ||
			item.Kind != "clarify" || item.Field != "affected_object") {
			return resultFailure("clarify_invalid_monitor")
		}
		if hint := item.ImageVersionHint; hint != nil {
			if len(r.AnswerItems) != 1 || len(r.Escalations)+len(r.Images)+len(item.Options) != 0 ||
				item.Kind != "clarify" || item.Field != "version" || hint.ImageNo < 1 || hint.ImageNo > 4 ||
				len(hint.Labels) == 0 || len(hint.Labels) > 4096 {
				return resultFailure("clarify_invalid_image_version")
			}
		}
		if err := item.validate(); err != nil {
			return err
		}
	}
	for _, id := range r.Images {
		if !opaqueID.MatchString(id) {
			return resultFailure("image_ref")
		}
	}
	for _, raw := range r.Escalations {
		var decision struct {
			EventID   string   `json:"event_id"`
			ProductID string   `json:"product_id"`
			Confirm   []string `json:"confirm_refs"`
			Cancel    []string `json:"cancel_refs"`
		}
		if json.Unmarshal(raw, &decision) != nil || decision.EventID == "" || decision.ProductID == "" || decision.Confirm == nil || decision.Cancel == nil || len(decision.Confirm)+len(decision.Cancel) == 0 {
			return resultFailure("escalation")
		}
	}
	return nil
}

func (panel *NetworkPanel) valid() bool {
	if panel == nil || panel.ImageNo < 1 || panel.ImageNo > 4 || len(panel.Rows) == 0 || len(panel.Rows) > 32 {
		return false
	}
	// One field must never introduce a second row or a different column.
	validCell := func(s string, limit int) bool {
		return len(s) > 0 && len(s) <= limit && strings.IndexFunc(s, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
		}) < 0
	}
	for _, row := range panel.Rows {
		if row.Status < 100 || row.Status > 599 || !validCell(row.Name, 512) || !validCell(row.Type, 64) {
			return false
		}
	}
	return true
}

func (item AnswerItem) validate() error {
	hasClarification := item.Field != "" || item.Question != "" || len(item.Options) > 0
	hasGuidance := item.Text != "" || len(item.EvidenceIDs) > 0
	hasFact := item.VerificationRef != "" || item.Outcome != "" || item.Result != "" || len(item.Conditions) > 0
	switch item.Kind {
	case "resolution":
		if hasClarification || hasFact || len(item.EvidenceIDs) != 0 || strings.TrimSpace(item.Text) == "" || len(item.Text) > 800 {
			return resultFailure("invalid_resolution")
		}
	case "network_panel":
		if hasClarification || hasFact || hasGuidance || !item.NetworkPanel.valid() {
			return resultFailure("invalid_network_panel")
		}
	case "guidance":
		if hasClarification || hasFact {
			return resultFailure("guidance_mixed_fields")
		}
		if strings.TrimSpace(item.Text) == "" {
			return resultFailure("guidance_empty_text")
		}
		if len(item.EvidenceIDs) == 0 {
			return resultFailure("guidance_missing_evidence")
		}
		for _, id := range item.EvidenceIDs {
			if strings.TrimSpace(id) == "" {
				return resultFailure("guidance_blank_evidence")
			}
		}
	case "clarify":
		if hasGuidance || hasFact {
			return resultFailure("clarify_mixed_fields")
		}
		if strings.TrimSpace(item.Field) == "" {
			return resultFailure("clarify_empty_field")
		}
		if strings.TrimSpace(item.Question) == "" {
			return resultFailure("clarify_empty_question")
		}
		for _, option := range item.Options {
			if strings.TrimSpace(option.Label) == "" || option.ImageNo < 0 || option.ImageNo > 4 || option.ImageNo > 0 && option.MessageRef == "" {
				return resultFailure("clarify_invalid_option")
			}
		}
	case "", "fact":
		if hasClarification || hasGuidance {
			return resultFailure("fact_mixed_fields")
		}
		if strings.TrimSpace(item.VerificationRef) == "" {
			return resultFailure("fact_missing_ref")
		}
		if item.Outcome != "verified" && item.Outcome != "unresolved" {
			return resultFailure("fact_invalid_outcome")
		}
		if item.Outcome == "verified" && strings.TrimSpace(item.Result) == "" || item.Outcome == "unresolved" && item.Result != "" {
			return resultFailure("fact_invalid_result")
		}
	default:
		return resultFailure("answer_item_kind")
	}
	return nil
}
