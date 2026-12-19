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
		{"unsourced", "answer_item"},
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
		{"answer_item", func(r *codex.Result) { r.AnswerItems = []codex.AnswerItem{{Kind: "private-input"}} }},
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
