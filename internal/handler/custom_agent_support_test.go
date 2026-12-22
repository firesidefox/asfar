package handler

import (
	"encoding/json"
	"testing"

	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
)

func TestSupportDirectImagesPatchIsIndependent(t *testing.T) {
	agent := &types.CustomAgent{Config: types.CustomAgentConfig{ModelID: "flash", SystemPrompt: "keep", ImageUploadEnabled: true}}
	for _, tc := range []struct {
		body, model string
		direct      bool
	}{
		{`{"support_direct_images":true}`, "flash", true},
		{`{"model_id":"local"}`, "local", true},
		{`{"support_direct_images":false}`, "local", false},
	} {
		var patch PatchAgentRequest
		require.NoError(t, json.Unmarshal([]byte(tc.body), &patch))
		agent.Config = patch.apply(agent).Config
		require.Equal(t, tc.direct, agent.Config.SupportDirectImages)
		require.Equal(t, tc.model, agent.Config.ModelID)
		require.Equal(t, "keep", agent.Config.SystemPrompt)
		require.True(t, agent.Config.ImageUploadEnabled)
		encoded, err := json.Marshal(agent.Config)
		require.NoError(t, err)
		var fields map[string]any
		require.NoError(t, json.Unmarshal(encoded, &fields))
		require.Equal(t, tc.direct, fields["support_direct_images"])
	}
	var invalid PatchAgentRequest
	require.Error(t, json.Unmarshal([]byte(`{"support_direct_images":"yes"}`), &invalid))
}
