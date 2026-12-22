package retrieval_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

// Query "gateway" has no lexical match. Only the local model fixtures can
// put these fragments into the reranker.
type spaceModel struct {
	models
	document []float32
	delay    time.Duration
}

func (m spaceModel) BatchEmbed(_ context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for i := range texts {
		out[i] = m.document
	}
	return out, nil
}
func (m spaceModel) Embed(ctx context.Context, _ string) ([]float32, error) {
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	vec := make([]float32, len(m.document))
	vec[0] = 1
	return vec, m.embedErr
}

func TestT65FairVectorQuotaWithReplicatedFragments(t *testing.T) {
	// Binding shared is present in both spaces. It counts toward quota once.
	products := testSnapshot()
	products[0].Bindings = []r.Binding{
		{KBID: "low", Scope: all, VectorSpaces: []string{"B"}, Items: []r.Item{manual("Z")}},
		{KBID: "high", Scope: all, VectorSpaces: []string{"A"}},
		{KBID: "shared", Scope: all, VectorSpaces: []string{"A", "B"}, Items: []r.Item{manual("0")}},
	}
	for i := 1; i <= 20; i++ {
		products[0].Bindings[1].Items = append(products[0].Bindings[1].Items, manual(fmt.Sprintf("A%02d", i)))
	}
	for _, slow := range []string{"A", "B"} {
		a := spaceModel{document: []float32{.9, .436}}
		b := spaceModel{document: []float32{.65, .76, 0}}
		if slow == "A" {
			a.delay = 10 * time.Millisecond
		} else {
			b.delay = 10 * time.Millisecond
		}
		e, err := r.NewWithSpaces(t.Context(), products, map[string]r.Embedder{"A": a, "B": b}, models{score: 1})
		require.NoError(t, err)
		result, err := e.Search(t.Context(), r.Query{ProductID: "nsag", Query: "gateway"})
		require.NoError(t, err)
		require.Equal(t, "empty", result.Routes["keyword"])
		require.Len(t, result.Evidence, 20)
		require.Equal(t, "shared/0", result.Evidence[0].SourceRef)
		require.Equal(t, "low/Z", result.Evidence[1].SourceRef)
		require.Equal(t, "high/A18", result.Evidence[19].SourceRef)
	}
}

func TestT47FailedGroupKeepsValidResultsAndBlocksFAQ(t *testing.T) {
	products := testSnapshot()
	b := products[0].Bindings
	b[0].VectorSpaces = []string{"A"}
	b[1].VectorSpaces = []string{"A"}
	products[0].Bindings = append(b, r.Binding{KBID: "reports", Scope: all, VectorSpaces: []string{"B"}, Items: []r.Item{manual("R")}})
	bad := models{embedErr: context.DeadlineExceeded}
	good := models{score: 1}
	for _, positive := range []bool{true, false} {
		var a r.Embedder = good
		if !positive {
			a = spaceModel{document: []float32{-1, 0}}
		}
		engine, err := r.NewWithSpaces(t.Context(), products, map[string]r.Embedder{"B": bad, "A": a}, good)
		require.NoError(t, err)
		query := q
		query.RequiredKBs = []string{"reports"}
		query.Query = "gateway"
		result, err := engine.Search(t.Context(), query)
		require.NoError(t, err)
		require.Equal(t, "partial", result.Routes["vector"])
		require.Equal(t, "partial", result.Status)
		require.Equal(t, "needs_verification", result.Verification)
		if positive {
			require.Len(t, result.Evidence, 1)
			require.Equal(t, "manual/D", result.Evidence[0].SourceRef)
			require.Len(t, result.Leads, 1)
			require.Equal(t, "faq/F", result.Leads[0].SourceRef)
			require.Empty(t, result.Leads[0].Excerpt)
		} else {
			require.Empty(t, result.Evidence)
		}
	}
}

type partialIndex struct{ models }

func (m partialIndex) BatchEmbed(ctx context.Context, docs []string) ([][]float32, error) {
	vectors, err := m.models.BatchEmbed(ctx, docs)
	vectors[1] = []float32{0, 0}
	return vectors, err
}

func TestT47MixedGroupKeepsResultsAndError(t *testing.T) {
	products := testSnapshot()
	products[0].Bindings = products[0].Bindings[:1]
	b := &products[0].Bindings[0]
	b.Items = append(b.Items, manual("broken"), manual("after"))
	m := partialIndex{models{score: 1}}
	e, err := r.NewWithModels(t.Context(), products, m, m)
	require.NoError(t, err)
	result, err := e.Search(t.Context(), r.Query{ProductID: "nsag", Query: "gateway"})
	require.NoError(t, err)
	require.Equal(t, "partial", result.Status)
	require.Equal(t, "partial", result.Routes["vector"])
	require.Len(t, result.Evidence, 2)
	require.Equal(t, "manual/D", result.Evidence[0].SourceRef)
	require.Equal(t, "manual/after", result.Evidence[1].SourceRef)
}
