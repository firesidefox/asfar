package retrieval

import (
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

type nativeTestEmbedding struct{}

func (nativeTestEmbedding) Embed(context.Context, string) ([]float32, error) {
	return []float32{1, 0}, nil
}
func (nativeTestEmbedding) BatchEmbed(context.Context, []string) ([][]float32, error) {
	panic("unexpected indexing")
}

func TestNativeVectorsOnlyUseApprovedRevision(t *testing.T) {
	scope := Scope{All: true}
	p := Product{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []Binding{{KBID: "kb", EmbeddingModelID: "model", VectorSpaces: []string{"model"}, Scope: scope, Items: []Item{{ID: "a", Revision: "r1", Kind: "document", Title: "目标", Content: "完全不同的文字", Approved: true, Scope: scope}, {ID: "b", Revision: "r1", Kind: "document", Title: "秘密", Content: "未发布", Approved: false, Scope: scope}, {ID: "c", Revision: "r2", Kind: "document", Title: "更新", Content: "已变化", Approved: true, Scope: scope}}}}}
	e, err := New([]Product{p})
	require.NoError(t, err)
	require.Len(t, e.SemanticBindings(), 1)
	require.Len(t, e.SemanticBindings()[0].Items, 2)
	v := e.WithNativeVectors(map[string]Embedder{"model": nativeTestEmbedding{}}, []NativeVector{{KBID: "kb", ID: "a", Revision: "r1", Values: []float32{1, 0}}, {KBID: "kb", ID: "b", Revision: "r1", Values: []float32{1, 0}}, {KBID: "kb", ID: "c", Revision: "r1", Values: []float32{1, 0}}})
	require.Len(t, v.spaces["model"].vectors, 1)
	require.Nil(t, e.spaces)
	q := Query{ProductID: "nsag", Query: "语义相近"}
	result, err := v.Search(t.Context(), q)
	require.NoError(t, err)
	require.NotEmpty(t, result.Leads)
	require.Equal(t, "kb/a", result.Leads[0].SourceRef)
}
