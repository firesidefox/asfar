package main

import (
	"context"
	"errors"
	"os"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales"
	"github.com/firesidefox/asfar/internal/agentruntime/codex"
	"github.com/firesidefox/asfar/internal/application/repository"
	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
)

var errAgentModel = errors.New("售后智能体绑定的模型不可用，请检查模型类型、状态、服务地址和凭据")

func (o options) agentModel(ctx context.Context, db *gorm.DB) (codex.Config, bool, error) {
	var agent types.CustomAgent
	err := db.WithContext(ctx).Select("config").
		Where("id = ? AND tenant_id = ? AND is_builtin = ?", o.agent, o.tenant, false).
		Take(&agent).Error
	if err != nil || !agent.IsAgentMode() {
		return codex.Config{}, false, aftersales.ErrAgent
	}
	model, err := o.modelByID(ctx, db, agent.Config.ModelID)
	return model, agent.Config.SupportDirectImages, err
}

func (o options) modelByID(ctx context.Context, db *gorm.DB, id string) (codex.Config, error) {
	if id == "" {
		return codex.Config{
			Model:     os.Getenv("WEKNORA_CODEX_MODEL"),
			APIKey:    os.Getenv("WEKNORA_CODEX_API_KEY"),
			OllamaURL: os.Getenv("WEKNORA_SUPPORT_OLLAMA_URL"),
		}, nil
	}

	// GetByID normally also exposes shared builtins. Restrict the query
	// before ModelParameters.Scan decrypts the selected credential.
	scoped := db.Where("tenant_id = ? AND is_builtin = ? AND type = ? AND status = ?",
		o.tenant, false, types.ModelTypeKnowledgeQA, types.ModelStatusActive)
	m, err := repository.NewModelRepository(scoped).GetByID(ctx, o.tenant, id)
	if err != nil || m == nil || strings.TrimSpace(m.Name) == "" {
		return codex.Config{}, errAgentModel
	}
	const local = "http://127.0.0.1:11434/v1"
	base := strings.TrimSuffix(m.Parameters.BaseURL, "/")
	key := m.Parameters.APIKey
	if m.Source == types.ModelSourceLocal && (m.Parameters.BaseURL == "" || base == local) && key == "" {
		return codex.Config{Model: m.Name, OllamaURL: local}, nil
	}
	if m.Source != types.ModelSourceRemote || types.IsRedactedOrEmpty(strings.TrimSpace(key)) || strings.ContainsAny(key, "\x00\r\n") {
		return codex.Config{}, errAgentModel
	}
	if provider := codex.ResponsesProviderID(base); provider != "" {
		return codex.Config{Model: m.Name, APIKey: key, Provider: provider}, nil
	}
	if base == "https://api.openai.com/v1" {
		return codex.Config{Model: m.Name, APIKey: key}, nil
	}
	return codex.Config{}, errAgentModel
}
