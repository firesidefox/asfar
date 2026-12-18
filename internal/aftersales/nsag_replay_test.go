package aftersales_test

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Tencent/WeKnora/internal/agentruntime/codex"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/stretchr/testify/require"
)

func TestNSAGReplaySessions(t *testing.T) {
	const input = `{"suite":"field-regression","case_id":"FIELD-A","turn_id":"a","turn_index":1,"input_fingerprint":"private-ref","images":[],"user":"NSAG 登录失败"}
{"suite":"field-regression","case_id":"FIELD-A","turn_id":"b","turn_index":2,"input_fingerprint":"private-ref","images":[],"user":"今天上午十点"}
{"suite":"synthetic-regression","case_id":"SYN-B","turn_id":"a","turn_index":1,"input_fingerprint":"private-ref","images":[],"user":"今天上午十点"}`
	c := setup(t)
	c.Knowledge = fixture(t)
	calls := 0
	c.Runtime = runtimeFunc(func(_ context.Context, in codex.Input) (codex.Result, error) {
		calls++
		for _, private := range []string{"field-regression", "FIELD-A", "SYN-B", "private-ref"} {
			require.NotContains(t, in.Prompt, private)
		}
		require.Equal(t, calls == 2, strings.Contains(in.Prompt, "previous_case"))
		if calls == 3 {
			require.NotContains(t, in.Prompt, "登录失败")
		}
		return ask("time", "故障时间？"), nil
	})
	var buf bytes.Buffer
	turns, err := readNSAGTurns(strings.NewReader(input))
	require.NoError(t, err)
	replayNSAG(t, c, turns, &buf)
	require.Equal(t, 3, calls)
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	require.Len(t, lines, 3)
	for i, line := range lines {
		var result struct {
			Case  string `json:"case_id"`
			Reply string `json:"simulated_reply"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &result))
		require.Equal(t, turns[i].Case, result.Case)
		require.Contains(t, result.Reply, "故障时间")
		require.Contains(t, line, "private-ref")
		require.Contains(t, line, `"stage":"delivery"`)
	}
	for _, bad := range []string{
		"", strings.Replace(input, "field-regression", "baseline", 1),
		strings.Replace(input, `"images":[]`, `"images":["missing"]`, 1),
		strings.Replace(input, `"user":`, `"checks":[],"user":`, 1),
		strings.Replace(input, `"turn_index":2`, `"turn_index":3`, 1),
		input + "\n" + input,
	} {
		_, err = readNSAGTurns(strings.NewReader(bad))
		require.Error(t, err)
	}
}

func TestNSAGReplayRequiresBoundModel(t *testing.T) {
	t.Setenv("SYSTEM_AES_KEY", strings.Repeat("z", 32))
	db := setup(t).DB
	m := types.Model{TenantID: 1, Name: "deepseek-flash", Source: types.ModelSourceRemote,
		Type: types.ModelTypeKnowledgeQA, Status: types.ModelStatusActive,
		Parameters: types.ModelParameters{BaseURL: "https://api.deepseek.com", APIKey: "test-only-value"}}
	require.NoError(t, db.Create(&m).Error)
	_, err := replayModel(t.Context(), db, 1, "channel")
	require.Error(t, err)
	cfg := types.CustomAgentConfig{AgentMode: types.AgentModeSmartReasoning, ModelID: m.ID}
	require.NoError(t, db.Model(&types.CustomAgent{}).Where("id=?", "agent").Update("config", cfg).Error)
	model, err := replayModel(t.Context(), db, 1, "channel")
	require.NoError(t, err)
	require.Equal(t, "deepseek", model.Provider)
	require.True(t, model.APIKey == "test-only-value")
	_, err = replayModel(t.Context(), db, 2, "channel")
	require.Error(t, err)
	require.NoError(t, db.Table("im_channels").Where("id=?", "channel").Update("enabled", false).Error)
	_, err = replayModel(t.Context(), db, 1, "channel")
	require.Error(t, err)
}
