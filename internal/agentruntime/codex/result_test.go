package codex_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/agentruntime/codex"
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

func TestResultNetworkPanel(t *testing.T) {
	var r codex.Result
	require.NoError(t, json.Unmarshal([]byte(`{
		"thread_id":"thread","escalations":[],
		"answer_items":[{"kind":"network_panel","network_panel":{"image_no":1,"rows":[
			{"name":"index.html","status":200,"type":"document"},
			{"name":"assets/main.js","status":403,"type":"script"}
		]}}]
	}`), &r))
	require.NoError(t, r.Validate())
}

func TestResultNetworkPanelIsExclusive(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*codex.Result, *codex.AnswerItem)
	}{
		{"missing panel", func(_ *codex.Result, a *codex.AnswerItem) { a.NetworkPanel = nil }},
		{"nested in guidance", func(_ *codex.Result, a *codex.AnswerItem) {
			a.Kind, a.Text, a.EvidenceIDs = "guidance", "answer", []string{"ref"}
		}},
		{"another answer", func(r *codex.Result, a *codex.AnswerItem) { r.AnswerItems = append(r.AnswerItems, *a) }},
		{"escalation", func(r *codex.Result, _ *codex.AnswerItem) {
			r.Escalations = []json.RawMessage{json.RawMessage(`{"event_id":"event","product_id":"product","confirm_refs":["one"],"cancel_refs":[]}`)}
		}},
		{"image output", func(r *codex.Result, _ *codex.AnswerItem) { r.Images = []string{"image"} }},
		{"guidance", func(_ *codex.Result, a *codex.AnswerItem) { a.Text = "answer" }},
		{"evidence", func(_ *codex.Result, a *codex.AnswerItem) { a.EvidenceIDs = []string{"ref"} }},
		{"fact", func(_ *codex.Result, a *codex.AnswerItem) { a.VerificationRef = "ref" }},
		{"clarification", func(_ *codex.Result, a *codex.AnswerItem) { a.Question = "which?" }},
		{"options", func(_ *codex.Result, a *codex.AnswerItem) { a.Options = []codex.Option{{Label: "one"}} }},
		{"image hint", func(_ *codex.Result, a *codex.AnswerItem) {
			a.ImageVersionHint = &codex.ImageVersionHint{ImageNo: 1, Labels: "version"}
		}},
		{"monitor", func(_ *codex.Result, a *codex.AnswerItem) {
			a.MonitorRows = []codex.MonitorRow{{ImageNo: 1}, {ImageNo: 2}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			panel := codex.NetworkPanel{ImageNo: 1, Rows: []codex.NetworkRow{{Name: "a.js", Status: 403, Type: "script"}}}
			r := codex.Result{ThreadID: "thread", Escalations: []json.RawMessage{},
				AnswerItems: []codex.AnswerItem{{Kind: "network_panel", NetworkPanel: &panel}}}
			tc.change(&r, &r.AnswerItems[0])
			err := r.Validate()
			require.ErrorIs(t, err, codex.ErrResult)
			require.Equal(t, "invalid_network_panel", codex.ResultFailureReason(err))
		})
	}
}

func TestResultNetworkPanelBounds(t *testing.T) {
	row := codex.NetworkRow{Name: "asset.css", Status: 404, Type: "stylesheet"}
	rows := make([]codex.NetworkRow, 33)
	for i := range rows {
		rows[i] = row
	}
	rows[0].Status, rows[31].Status = 100, 599
	rows[0].Name, rows[0].Type = strings.Repeat("a", 512), strings.Repeat("b", 64)
	panel := codex.NetworkPanel{ImageNo: 4, Rows: rows[:32]}
	r := codex.Result{ThreadID: "thread", Escalations: []json.RawMessage{},
		AnswerItems: []codex.AnswerItem{{Kind: "network_panel", NetworkPanel: &panel}}}
	require.NoError(t, r.Validate())
	for _, tc := range []struct {
		name string
		edit func(*codex.NetworkPanel)
	}{
		{"missing image", func(p *codex.NetworkPanel) { p.ImageNo = 0 }},
		{"image out of range", func(p *codex.NetworkPanel) { p.ImageNo = 5 }},
		{"no rows", func(p *codex.NetworkPanel) { p.Rows = nil }},
		{"too many rows", func(p *codex.NetworkPanel) { p.Rows = rows }},
		{"missing name", func(p *codex.NetworkPanel) { p.Rows[1].Name = "" }},
		{"missing type", func(p *codex.NetworkPanel) { p.Rows[1].Type = "" }},
		{"name too long", func(p *codex.NetworkPanel) { p.Rows[1].Name = rows[0].Name + "x" }},
		{"type too long", func(p *codex.NetworkPanel) { p.Rows[1].Type = rows[0].Type + "x" }},
		{"short status", func(p *codex.NetworkPanel) { p.Rows[1].Status = 99 }},
		{"invalid status", func(p *codex.NetworkPanel) { p.Rows[1].Status = 600 }},
		{"extra row", func(p *codex.NetworkPanel) { p.Rows[1].Name = "x.js\t403\tscript\nasset.css" }},
		{"extra column", func(p *codex.NetworkPanel) { p.Rows[1].Type = "style\tsheet" }},
		{"space", func(p *codex.NetworkPanel) { p.Rows[1].Name = " x.js" }},
		{"line separator", func(p *codex.NetworkPanel) { p.Rows[1].Type = "script\u2028" }},
		{"format control", func(p *codex.NetworkPanel) { p.Rows[1].Name = "x\u202e.js" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			panel = codex.NetworkPanel{ImageNo: 1, Rows: []codex.NetworkRow{row, row}}
			tc.edit(&panel)
			err := r.Validate()
			require.ErrorIs(t, err, codex.ErrResult)
			require.Equal(t, "invalid_network_panel", codex.ResultFailureReason(err))
		})
	}
}
