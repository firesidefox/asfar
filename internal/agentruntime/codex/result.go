package codex

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

// Only the SDK can establish the thread and usage. The model owns the answer
// payload, and may not submit delivery targets, approval flags or facts.
func decodeResult(raw []byte) (Result, error) {
	var turn struct {
		ThreadID string `json:"thread_id"`
		Usage    Usage  `json:"usage"`
		Answer   string `json:"answer"`
	}
	if json.Unmarshal(raw, &turn) != nil {
		return Result{}, ErrResult
	}
	var body struct {
		AnswerItems []AnswerItem      `json:"answer_items"`
		Escalations []json.RawMessage `json:"escalations"`
		Images      []string          `json:"images"`
	}
	dec := json.NewDecoder(strings.NewReader(turn.Answer))
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(json.RawMessage)) != io.EOF {
		return Result{}, ErrResult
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
	if !opaqueID.MatchString(r.ThreadID) || r.AnswerItems == nil || r.Escalations == nil || len(r.AnswerItems)+len(r.Escalations) == 0 {
		return ErrResult
	}
	for _, item := range r.AnswerItems {
		if !item.valid() {
			return ErrResult
		}
	}
	for _, id := range r.Images {
		if !opaqueID.MatchString(id) {
			return ErrResult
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
			return ErrResult
		}
	}
	return nil
}

func (item AnswerItem) valid() bool {
	if item.Kind != "clarify" && (item.Field != "" || item.Question != "" || len(item.Options) > 0) {
		return false
	}
	if item.Kind != "guidance" && (item.Text != "" || len(item.EvidenceIDs) > 0) {
		return false
	}
	switch item.Kind {
	case "clarify", "guidance":
		if item.VerificationRef != "" || item.Outcome != "" || item.Result != "" || len(item.Conditions) > 0 {
			return false
		}
		if item.Kind == "guidance" {
			for _, id := range item.EvidenceIDs {
				if strings.TrimSpace(id) == "" {
					return false
				}
			}
			return strings.TrimSpace(item.Text) != "" && len(item.EvidenceIDs) > 0
		}
		for _, option := range item.Options {
			if strings.TrimSpace(option.Label) == "" || option.ImageNo < 0 || option.ImageNo > 4 || option.ImageNo > 0 && option.MessageRef == "" {
				return false
			}
		}
		return strings.TrimSpace(item.Field) != "" && strings.TrimSpace(item.Question) != ""
	case "", "fact":
		if strings.TrimSpace(item.VerificationRef) == "" {
			return false
		}
		return item.Outcome == "verified" && strings.TrimSpace(item.Result) != "" || item.Outcome == "unresolved" && item.Result == ""
	}
	return false
}
