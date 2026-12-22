package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/application/repository"
	"github.com/firesidefox/asfar/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func bindTestModel(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	cfg := types.CustomAgentConfig{AgentMode: types.AgentModeSmartReasoning, ModelID: id}
	result := db.Model(&types.CustomAgent{}).Where("id = ?", "agent").Update("config", cfg)
	require.NoError(t, result.Error)
	require.EqualValues(t, 1, result.RowsAffected)
}

func TestAgentModelUsesNativeCredentials(t *testing.T) {
	_, db := databaseFixture(t)
	ctx := t.Context()
	o := options{tenant: 42, agent: "agent"}
	t.Setenv("WEKNORA_CODEX_MODEL", "fallback")
	t.Setenv("WEKNORA_SUPPORT_OLLAMA_URL", "http://127.0.0.1:11435/v1")
	t.Setenv("WEKNORA_CODEX_API_KEY", "")
	config, _, err := o.agentModel(ctx, db)
	require.NoError(t, err)
	require.Equal(t, codex.Config{Model: "fallback", OllamaURL: "http://127.0.0.1:11435/v1"}, config)

	const testKey = "test-only-model-secret"
	for _, tt := range []struct {
		name, base, provider, ollama string
	}{
		{"hy4", "https://tokenhub.tencentmaas.com/plan/v3", "tencent-token-plan", ""},
		{"tencent", "https://tokenhub.tencentmaas.com/plan/v3/", "tencent-token-plan", ""},
		{"qwen3.8-flash", "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1", "aliyun-token-plan", ""},
		{"aliyun", "https://token-plan.cn-beijing.maas.aliyuncs.com/compatible-mode/v1/", "aliyun-token-plan", ""},
		{"deepseek-flash", "https://api.deepseek.com", "deepseek", ""},
		{"deepseek-native", "https://api.deepseek.com/v1/", "deepseek", ""},
		{"MiniMax-M3.1-Flash", "https://api.minimax.cn/v1/", "minimax", ""},
		{"official", "https://api.openai.com/v1", "", ""},
		{"local", "", "", "http://127.0.0.1:11434/v1"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := types.Model{TenantID: 42, Name: tt.name, DisplayName: "显示名", Status: types.ModelStatusActive,
				Type: types.ModelTypeKnowledgeQA, Source: types.ModelSourceRemote,
				Parameters: types.ModelParameters{BaseURL: tt.base, APIKey: testKey}}
			if tt.ollama != "" {
				m.Source = types.ModelSourceLocal
				m.Parameters.APIKey = ""
			}
			require.NoError(t, repository.NewModelRepository(db).Create(ctx, &m))
			bindTestModel(t, db, m.ID)
			got, _, err := o.agentModel(ctx, db)
			require.NoError(t, err)
			require.Equal(t, m.Name, got.Model)
			require.Equal(t, tt.provider, got.Provider)
			require.Equal(t, tt.ollama, got.OllamaURL)
			require.True(t, m.Parameters.APIKey == got.APIKey)
			raw, err := json.Marshal(got)
			require.NoError(t, err)
			require.NotContains(t, string(raw), testKey)
			if tt.ollama == "" {
				var stored string
				require.NoError(t, db.Raw("SELECT parameters FROM models WHERE id=?", m.ID).Scan(&stored).Error)
				require.Contains(t, stored, "enc:v1:")
				require.NotContains(t, stored, testKey)
				t.Setenv("SYSTEM_AES_KEY", strings.Repeat("b", 32))
				got, _, err = o.agentModel(ctx, db)
				require.Error(t, err)
				require.NotContains(t, err.Error(), testKey)
				require.Zero(t, got)
			}
		})
	}
}

func TestAgentModelRejectsInvalidBindingWithoutFallback(t *testing.T) {
	_, db := databaseFixture(t)
	ctx := t.Context()
	o := options{tenant: 42, agent: "agent"}
	t.Setenv("WEKNORA_CODEX_MODEL", "fallback")
	t.Setenv("WEKNORA_CODEX_API_KEY", "test-only-fallback-secret")
	t.Setenv("WEKNORA_SUPPORT_OLLAMA_URL", "")
	fallback, _, err := o.agentModel(ctx, db)
	require.NoError(t, err)
	require.Equal(t, "fallback", fallback.Model)
	require.True(t, fallback.APIKey == "test-only-fallback-secret")
	for _, invalid := range []options{{tenant: 1, agent: "agent"}, {tenant: 42, agent: "normal"}} {
		got, _, err := invalid.agentModel(ctx, db)
		require.Error(t, err)
		require.Zero(t, got)
	}
	bindTestModel(t, db, "missing")
	got, _, err := o.agentModel(ctx, db)
	require.Error(t, err)
	require.Zero(t, got)

	for name, change := range map[string]func(*types.Model){
		"another tenant":      func(m *types.Model) { m.TenantID = 1 },
		"shared builtin":      func(m *types.Model) { m.TenantID, m.IsBuiltin = 1, true },
		"inactive":            func(m *types.Model) { m.Status = types.ModelStatusDownloading },
		"embedding":           func(m *types.Model) { m.Type = types.ModelTypeEmbedding },
		"missing name":        func(m *types.Model) { m.Name = " " },
		"missing key":         func(m *types.Model) { m.Parameters.APIKey = "" },
		"redacted key":        func(m *types.Model) { m.Parameters.APIKey = types.RedactedSecretPlaceholder },
		"invalid key":         func(m *types.Model) { m.Parameters.APIKey += "\n" },
		"remote marked local": func(m *types.Model) { m.Source = types.ModelSourceLocal },
		"unapproved source":   func(m *types.Model) { m.Source = types.ModelSourceAzureOpenAI },
		"wrong host":          func(m *types.Model) { m.Parameters.BaseURL = "https://api.openai.com.invalid/v1" },
		"wrong deepseek host": func(m *types.Model) { m.Parameters.BaseURL = "https://api.deepseek.com.invalid/v1" },
		"wrong deepseek path": func(m *types.Model) { m.Parameters.BaseURL = "https://api.deepseek.com/other" },
		"wrong minimax host":  func(m *types.Model) { m.Parameters.BaseURL = "https://api.minimax.cn.invalid/v1" },
		"wrong minimax path":  func(m *types.Model) { m.Parameters.BaseURL = "https://api.minimax.cn/v1/chat/completions" },
		"wrong aliyun host": func(m *types.Model) {
			m.Parameters.BaseURL = "https://token-plan.cn-beijing.maas.aliyuncs.com.invalid/compatible-mode/v1"
		},
		"extra path":   func(m *types.Model) { m.Parameters.BaseURL += "//" },
		"query string": func(m *types.Model) { m.Parameters.BaseURL += "?key=test-only-secret" },
	} {
		t.Run(name, func(t *testing.T) {
			m := types.Model{TenantID: 42, Name: "model", Source: types.ModelSourceRemote,
				Type: types.ModelTypeKnowledgeQA, Status: types.ModelStatusActive,
				Parameters: types.ModelParameters{BaseURL: "https://tokenhub.tencentmaas.com/plan/v3", APIKey: "test-only-secret"}}
			change(&m)
			require.NoError(t, repository.NewModelRepository(db).Create(ctx, &m))
			bindTestModel(t, db, m.ID)
			got, _, err := o.agentModel(ctx, db)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "test-only-")
			require.Zero(t, got)
		})
	}
}
