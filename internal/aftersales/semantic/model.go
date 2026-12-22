// Package semantic populates and reads WeKnora's native SQLite vector index
// for approved after-sales documents. A separate receipt binds each native row
// to the publication source revision and embedding model revision.
package semantic

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/models/embedding"
	"github.com/firesidefox/asfar/internal/models/utils/ollama"
	"github.com/firesidefox/asfar/internal/types"
	"gorm.io/gorm"
)

type Model struct {
	Key      string
	Dim      int
	Embedder retrieval.Embedder
}

// Resolve uses the KB's actual model binding. The pilot uses the provisioned
// loopback Ollama embedding provider; no default or unrelated QA model is used.
func Resolve(ctx context.Context, db *gorm.DB, tenant uint64, id string) (Model, error) {
	var m types.Model
	err := db.WithContext(ctx).Where("id=? AND (tenant_id=? OR is_builtin=?) AND type=? AND status=?", id, tenant, true, types.ModelTypeEmbedding, types.ModelStatusActive).Take(&m).Error
	if err != nil {
		return Model{}, errors.New("embedding model unavailable")
	}
	base := strings.TrimSuffix(m.Parameters.BaseURL, "/")
	if m.Source != types.ModelSourceLocal || (base != "" && base != "http://127.0.0.1:11434" && base != "http://localhost:11434" && base != "http://127.0.0.1:11434/v1" && base != "http://localhost:11434/v1") {
		return Model{}, errors.New("configured embedding provider unavailable for the local support index")
	}
	service, err := ollama.GetOllamaService()
	if err != nil {
		return Model{}, err
	}
	config := embedding.ConfigFromModel(&m, "", "")
	emb, err := embedding.NewEmbedder(config, nil, service)
	if err != nil {
		return Model{}, err
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d\x00%d", m.ID, m.Name, base, config.Dimensions, config.TruncatePromptTokens, m.UpdatedAt.UnixNano()))))
	if config.Dimensions < 1 || config.Dimensions > 8192 {
		return Model{}, errors.New("invalid configured embedding dimension")
	}
	return Model{Key: key, Dim: config.Dimensions, Embedder: emb}, nil
}
