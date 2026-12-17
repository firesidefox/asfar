package retrieval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/Tencent/WeKnora/internal/models/rerank"
)

// The narrow model interfaces are satisfied by WeKnora's embedding.Embedder
// and rerank.Reranker. No provider, key or default model is selected here.
type Embedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
	BatchEmbed(ctx context.Context, texts []string) ([][]float32, error)
}
type Reranker interface {
	Rerank(ctx context.Context, query string, docs []string) ([]rerank.RankResult, error)
}

type Engine struct {
	products     []Product
	group        string
	lead, accept float64
	timeout      time.Duration
	embedder     Embedder
	vectors      map[*Item][]float32
	ranker       Reranker
}

type Option func(*Engine) error

// WithGroup binds one of V1.7's four trial groups on the server.
func WithGroup(group string) Option {
	return func(e *Engine) error {
		switch group {
		case "A", "B", "C", "D":
			e.group = group
			return nil
		}
		return errors.New("unknown retrieval trial group")
	}
}

func WithThresholds(lead, accept float64) Option {
	return func(e *Engine) error {
		if !(lead < accept) {
			return errors.New("invalid retrieval thresholds")
		}
		e.lead, e.accept = lead, accept
		return nil
	}
}

// New builds a local replay index. Its sparse vectors and token-coverage
// reranking are deterministic offline baselines, not scores from an LLM.
func New(products []Product, opts ...Option) (*Engine, error) {
	e := &Engine{lead: .15, accept: .30, group: "D", timeout: 10 * time.Second}
	for _, opt := range opts {
		if err := opt(e); err != nil {
			return nil, err
		}
	}
	// Own all nested slices, including scopes and reviewed metadata.
	snapshot, err := json.Marshal(products)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(snapshot, &e.products); err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	faqKB := map[string]bool{}
	for i := range e.products {
		p := &e.products[i]
		if strings.TrimSpace(p.ID) == "" || strings.TrimSpace(p.Name) == "" || ids[p.ID] {
			return nil, errors.New("invalid or duplicate product")
		}
		ids[p.ID] = true
		bindings := map[[2]string]bool{}
		for j := range p.Bindings {
			b := &p.Bindings[j]
			if b.Purpose == "" {
				b.Purpose = "answer"
			}
			key := [2]string{b.KBID, b.Purpose}
			if strings.TrimSpace(b.KBID) == "" || bindings[key] || (b.Purpose != "answer" && b.Purpose != "identify") {
				return nil, errors.New("invalid or duplicate product binding")
			}
			bindings[key] = true
			seen := map[string]bool{}
			for k := range b.Items {
				item := &b.Items[k]
				if item.Kind == "" {
					item.Kind = "document"
				}
				switch item.Kind {
				case "document", "wiki", "faq":
				default:
					return nil, errors.New("unsupported publication kind")
				}
				if strings.TrimSpace(item.ID) == "" || seen[item.ID] {
					return nil, errors.New("invalid or duplicate item")
				}
				seen[item.ID] = true
				faq := item.Kind == "faq"
				if isFAQ, exists := faqKB[b.KBID]; exists && faq != isFAQ {
					return nil, errors.New("FAQ requires an independent knowledge base")
				}
				faqKB[b.KBID] = faq
			}
		}
	}
	return e, nil
}

// NewWithModels indexes a small approved snapshot once. Callers must first
// authorize both endpoints for the data and ensure model tracing is redacted.
// Never silently switch to lexical ranking when an external model fails.
func NewWithModels(ctx context.Context, products []Product, emb Embedder, rr Reranker, opts ...Option) (*Engine, error) {
	if emb == nil || rr == nil {
		return nil, errors.New("both retrieval models required")
	}
	e, err := New(products, opts...)
	if err != nil {
		return nil, err
	}
	e.embedder, e.ranker = emb, rr
	var docs []string
	var keys []*Item
	for _, p := range e.products {
		if !p.Enabled {
			continue
		}
		for _, b := range p.Bindings {
			if !b.Scope.defined() {
				continue
			}
			for i := range b.Items {
				item := &b.Items[i]
				if !published(item) || item.Kind == "wiki" || (item.Kind == "document" && e.group == "B") {
					continue
				}
				if item.Kind == "faq" && (e.group != "D" || b.Purpose != "answer" || item.Negatives == nil) {
					continue
				}
				keys = append(keys, item)
				docs = append(docs, indexText(item))
			}
		}
	}
	if len(docs) == 0 {
		return e, nil
	}
	vectors, err := emb.BatchEmbed(ctx, docs)
	if err != nil || len(vectors) != len(keys) {
		return nil, errors.New("failed to index retrieval snapshot")
	}
	e.vectors = make(map[*Item][]float32, len(keys))
	for i, key := range keys {
		if len(vectors[i]) == 0 || len(vectors[i]) != len(vectors[0]) {
			return nil, errors.New("invalid index embedding dimensions")
		}
		e.vectors[key] = slices.Clone(vectors[i])
	}
	return e, nil
}

func (e *Engine) Products() []ProductInfo {
	var out []ProductInfo
	for _, p := range e.products {
		if p.Enabled {
			out = append(out, ProductInfo{ID: p.ID, Name: p.Name, Aliases: slices.Clone(p.Aliases)})
		}
	}
	return out
}

func published(item *Item) bool {
	return item != nil && item.Approved && item.Scope.defined() && strings.TrimSpace(item.Revision) != "" &&
		strings.TrimSpace(item.Content) != "" && strings.TrimSpace(item.Title) != ""
}

func indexText(item *Item) string {
	if item.Kind == "faq" {
		return item.Title + "\n" + strings.Join(item.Aliases, "\n")
	}
	return item.Title + "\n" + item.Content + "\n" + strings.Join(item.Aliases, "\n")
}

func digest(parts ...any) string {
	raw, _ := json.Marshal(parts)
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:])
}

func (e *Engine) product(id string) (*Product, error) {
	for i := range e.products {
		p := &e.products[i]
		if p.ID == id && p.Enabled {
			return p, nil
		}
	}
	return nil, errors.New("product unavailable")
}
