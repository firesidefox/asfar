package retrieval

// SemanticItem is the exact current approved source identity. Native retrieval
// can populate an embedding for it without changing the publication itself.
type SemanticItem struct{ ID, Revision string }
type SemanticBinding struct {
	KBID, ModelID string
	Items         []SemanticItem
}
type NativeVector struct {
	KBID, ID, Revision string
	Values             []float32
}

func (e *Engine) SemanticBindings() []SemanticBinding {
	var result []SemanticBinding
	for _, p := range e.products {
		if !p.Enabled {
			continue
		}
		for _, b := range p.Bindings {
			if b.EmbeddingModelID == "" || !b.Scope.defined() {
				continue
			}
			binding := SemanticBinding{KBID: b.KBID, ModelID: b.EmbeddingModelID}
			for _, item := range b.Items {
				if published(&item) && item.Kind != "wiki" {
					binding.Items = append(binding.Items, SemanticItem{item.ID, item.Revision})
				}
			}
			if len(binding.Items) > 0 {
				result = append(result, binding)
			}
		}
	}
	return result
}

// Preserve the immutable publication: only the cloned engine owns the native
// vector maps, and a stale/unreviewed vector can never be selected.
func (e *Engine) WithNativeVectors(models map[string]Embedder, vectors []NativeVector) *Engine {
	clone := *e
	clone.nativeSemantic = true
	clone.spaces = make(map[string]vectorIndex)
	type vectorKey struct{ kb, id, revision string }
	indexed := make(map[vectorKey][]float32, len(vectors))
	for _, v := range vectors {
		indexed[vectorKey{v.KBID, v.ID, v.Revision}] = v.Values
	}
	for _, p := range clone.products {
		if !p.Enabled {
			continue
		}
		for _, b := range p.Bindings {
			model := models[b.EmbeddingModelID]
			if model == nil || !b.Scope.defined() {
				continue
			}
			idx, ok := clone.spaces[b.EmbeddingModelID]
			if !ok {
				idx = vectorIndex{embedder: model, vectors: make(map[*Item][]float32)}
			}
			for i := range b.Items {
				item := &b.Items[i]
				if !published(item) || item.Kind == "wiki" {
					continue
				}
				if values := indexed[vectorKey{b.KBID, item.ID, item.Revision}]; len(values) > 0 {
					idx.vectors[item] = values
				}
			}
			clone.spaces[b.EmbeddingModelID] = idx
		}
	}
	return &clone
}
