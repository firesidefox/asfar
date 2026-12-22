package retrieval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/firesidefox/asfar/internal/models/rerank"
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
	products       []Product
	group          string
	lead, accept   float64
	timeout        time.Duration
	spaces         map[string]vectorIndex
	lexical        map[*Item]termVector
	gitRefs        map[*Binding]*Library
	ranker         Reranker
	nativeSemantic bool
}

type vectorIndex struct {
	embedder Embedder
	vectors  map[*Item][]float32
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
	e.lexical = make(map[*Item]termVector)
	e.gitRefs = make(map[*Binding]*Library)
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
			// References never become Items or enter the lexical/vector indexes.
			if p.Enabled && p.ID == "nsag" && b.Purpose == "answer" && e.group != "B" && len(b.GitReferences) != 0 {
				lib, err := NewLibrary(b.GitReferences)
				if err != nil {
					return nil, err
				}
				e.gitRefs[b] = lib
			}
			slices.Sort(b.VectorSpaces)
			for i, name := range b.VectorSpaces {
				if strings.TrimSpace(name) == "" || i > 0 && b.VectorSpaces[i-1] == name {
					return nil, errors.New("empty or duplicate vector space")
				}
			}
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
				// Both local recall routes share this immutable snapshot. Chunk
				// IDs alone are not unique across bindings or publications.
				if item.GitPath != "" && published(item) {
					e.lexical[item] = gitTerms(indexText(item))
				}
			}
		}
	}
	return e, nil
}

// NewWithModels indexes a small approved snapshot once. Callers must first
// authorize both endpoints for the data and ensure model tracing is redacted.
// Never silently switch to lexical ranking when an external model fails.
func NewWithModels(ctx context.Context, products []Product, emb Embedder, rr Reranker, opts ...Option) (*Engine, error) {
	return NewWithSpaces(ctx, products, map[string]Embedder{"default": emb}, rr, opts...)
}

// NewWithSpaces indexes the same reviewed content independently in each
// declared space. Never compare raw scores across different embedding models.
func NewWithSpaces(ctx context.Context, products []Product, models map[string]Embedder, rr Reranker, opts ...Option) (*Engine, error) {
	if len(models) == 0 || rr == nil {
		return nil, errors.New("both retrieval models required")
	}
	for _, m := range models {
		if m == nil {
			return nil, errors.New("embedding model required")
		}
	}
	e, err := New(products, opts...)
	if err != nil {
		return nil, err
	}
	e.spaces, e.ranker = make(map[string]vectorIndex), rr
	items := make(map[string][]*Item)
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
				for _, name := range b.spaces() {
					if models[name] == nil {
						return nil, errors.New("unconfigured vector space")
					}
					items[name] = append(items[name], item)
				}
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(items)) {
		keys := items[name]
		docs := make([]string, len(keys))
		for i, item := range keys {
			docs[i] = indexText(item)
		}
		vectors, err := models[name].BatchEmbed(ctx, docs)
		if err != nil || len(vectors) != len(keys) {
			return nil, errors.New("failed to index retrieval snapshot")
		}
		idx := vectorIndex{embedder: models[name], vectors: make(map[*Item][]float32, len(keys))}
		for i, key := range keys {
			if len(vectors[i]) == 0 || len(vectors[i]) != len(vectors[0]) {
				return nil, errors.New("invalid index embedding dimensions")
			}
			idx.vectors[key] = slices.Clone(vectors[i])
		}
		e.spaces[name] = idx
	}
	return e, nil
}

func (e *Engine) Group() string { return e.group }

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
