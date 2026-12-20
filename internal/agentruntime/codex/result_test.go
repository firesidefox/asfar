package codex_test

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/stretchr/testify/require"
)

func TestResultFailureReason(t *testing.T) {
	require.Empty(t, codex.ResultFailureReason(nil))
	require.Empty(t, codex.ResultFailureReason(codex.ErrTurn))
	require.Equal(t, "unknown", codex.ResultFailureReason(codex.ErrResult))
	require.Equal(t, "unknown", codex.ResultFailureReason(fmt.Errorf("private-input: %w", codex.ErrResult)))
}

func TestResultFailureReasonForInvalidSDKAnswer(t *testing.T) {
	rt, err := codex.New(fixture(t))
	require.NoError(t, err)
	for _, tc := range []struct{ prompt, want string }{
		{"malformed", "answer_json"},
		{"rogue-fact", "answer_schema"},
		{"trailing", "trailing_data"},
		{"unsourced", "guidance_missing_evidence"},
		{"incomplete-option", "clarify_invalid_option"},
	} {
		t.Run(tc.prompt, func(t *testing.T) {
			result, err := rt.Run(t.Context(), codex.Input{ThreadID: "prior-thread", Prompt: tc.prompt})
			require.Zero(t, result)
			require.ErrorIs(t, err, codex.ErrResult)
			require.EqualError(t, err, codex.ErrResult.Error())
			require.Equal(t, tc.want, codex.ResultFailureReason(err))
		})
	}
}

func TestResultFailureReasonForInvalidShape(t *testing.T) {
	valid := codex.Result{
		ThreadID:    "thread",
		AnswerItems: []codex.AnswerItem{{Kind: "guidance", Text: "private-input", EvidenceIDs: []string{"doc"}}},
		Escalations: []json.RawMessage{},
	}
	require.NoError(t, valid.Validate())
	for _, tc := range []struct {
		want   string
		change func(*codex.Result)
	}{
		{"thread_id", func(r *codex.Result) { r.ThreadID = "private/input" }},
		{"missing_lists", func(r *codex.Result) { r.AnswerItems = nil }},
		{"missing_lists", func(r *codex.Result) { r.Escalations = nil }},
		{"empty_answer", func(r *codex.Result) { r.AnswerItems = []codex.AnswerItem{} }},
		{"clarify_invalid_monitor", func(r *codex.Result) {
			r.AnswerItems = []codex.AnswerItem{{Kind: "clarify", Field: "version", Question: "请确认版本", MonitorRows: []codex.MonitorRow{{ImageNo: 1}, {ImageNo: 2}}}}
		}},
		{"clarify_invalid_monitor", func(r *codex.Result) {
			r.AnswerItems = []codex.AnswerItem{{Kind: "clarify", Field: "affected_object", Question: "请选择", MonitorRows: []codex.MonitorRow{{ImageNo: 1}}}}
		}},
		{"answer_item_kind", func(r *codex.Result) { r.AnswerItems = []codex.AnswerItem{{Kind: "private-input"}} }},
		{"image_ref", func(r *codex.Result) { r.Images = []string{"/private/input"} }},
		{"escalation", func(r *codex.Result) { r.Escalations = []json.RawMessage{json.RawMessage(`"private-input"`)} }},
	} {
		t.Run(tc.want, func(t *testing.T) {
			r := valid
			tc.change(&r)
			err := r.Validate()
			require.ErrorIs(t, err, codex.ErrResult)
			require.EqualError(t, err, codex.ErrResult.Error())
			require.Equal(t, tc.want, codex.ResultFailureReason(fmt.Errorf("private-input: %w", err)))
		})
	}
}

func TestAnswerItemFailureReasons(t *testing.T) {
	const private = "private-model-value"
	for _, tc := range []struct {
		want string
		item codex.AnswerItem
	}{
		{"answer_item_kind", codex.AnswerItem{Kind: private, Text: private}},
		{"guidance_mixed_fields", codex.AnswerItem{Kind: "guidance", Question: private}},
		{"guidance_mixed_fields", codex.AnswerItem{Kind: "guidance", Conditions: []string{private}}},
		{"guidance_empty_text", codex.AnswerItem{Kind: "guidance", Text: "  ", EvidenceIDs: []string{private}}},
		{"guidance_missing_evidence", codex.AnswerItem{Kind: "guidance", Text: private, EvidenceIDs: []string{}}},
		{"guidance_blank_evidence", codex.AnswerItem{Kind: "guidance", Text: private, EvidenceIDs: []string{private, " "}}},
		{"clarify_mixed_fields", codex.AnswerItem{Kind: "clarify", EvidenceIDs: []string{private}}},
		{"clarify_mixed_fields", codex.AnswerItem{Kind: "clarify", Outcome: private}},
		{"clarify_empty_field", codex.AnswerItem{Kind: "clarify", Field: " ", Question: private}},
		{"clarify_empty_question", codex.AnswerItem{Kind: "clarify", Field: private, Question: " "}},
		{"clarify_invalid_option", codex.AnswerItem{Kind: "clarify", Field: private, Question: private, Options: []codex.Option{{Label: " ", ObjectRef: private}}}},
		{"fact_mixed_fields", codex.AnswerItem{Kind: "fact", Text: private}},
		{"fact_mixed_fields", codex.AnswerItem{Options: []codex.Option{{Label: private}}}},
		{"fact_missing_ref", codex.AnswerItem{Outcome: "verified", Result: private, VerificationRef: " "}},
		{"fact_invalid_outcome", codex.AnswerItem{Kind: "fact", VerificationRef: private, Outcome: private}},
		{"fact_invalid_result", codex.AnswerItem{Kind: "fact", VerificationRef: private, Outcome: "unresolved", Result: " "}},
		{"fact_invalid_result", codex.AnswerItem{VerificationRef: private, Outcome: "verified", Result: " "}},
	} {
		t.Run(tc.want, func(t *testing.T) {
			r := codex.Result{ThreadID: "thread", AnswerItems: []codex.AnswerItem{tc.item}, Escalations: []json.RawMessage{}}
			err := r.Validate()
			require.ErrorIs(t, err, codex.ErrResult)
			require.EqualError(t, err, codex.ErrResult.Error())
			require.Equal(t, tc.want, codex.ResultFailureReason(fmt.Errorf("%s: %w", private, err)))
		})
	}
}

func TestAnswerItemValidShapes(t *testing.T) {
	r := codex.Result{
		ThreadID: "thread", Escalations: []json.RawMessage{},
		AnswerItems: []codex.AnswerItem{
			{Kind: "guidance", Text: "answer", EvidenceIDs: []string{"ref"}},
			{Kind: "clarify", Field: "product", Question: "which?", Options: []codex.Option{{Label: "one"}, {Label: "two", ImageNo: 4, MessageRef: "message"}}},
			{Kind: "fact", VerificationRef: "ref", Outcome: "verified", Result: "yes", Conditions: []string{"condition"}},
			{VerificationRef: "ref", Outcome: "unresolved"},
		},
	}
	require.NoError(t, r.Validate())
}
