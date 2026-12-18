package retrieval

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGitRecallReusesTermsPerBinding(t *testing.T) {
	all := Scope{All: true}
	binding := func(kb, content string) Binding {
		return Binding{KBID: kb, Scope: all, Items: []Item{{
			ID: "same", Title: "manual", DocumentID: "doc", GitPath: "guide.md", Content: strings.Repeat(content, 300),
			Approved: true, Scope: all, Revision: "v1",
		}}}
	}
	e, err := New([]Product{{ID: "p", Name: "P", Enabled: true, Bindings: []Binding{
		binding("console", "配置发布 "), binding("trp", "实际请求 "),
	}}})
	require.NoError(t, err)
	rows := e.candidates(&e.products[0], Query{Purpose: "answer"})
	for _, route := range []string{"keyword", "vector"} {
		lookup := func() {
			hits, err := e.recall(t.Context(), route, rows[route], "配置发布", nil)
			require.NoError(t, err)
			require.Len(t, hits, 1)
			require.Equal(t, "console", hits[0].binding.KBID)
		}
		// Re-tokenizing a single document would allocate over 900 bigrams.
		require.Less(t, testing.AllocsPerRun(3, lookup), 100.0, route)
	}
}

// Same vectors as service/knowledgebase_search_fusion_test.go, extended
// with V1.7 T38's vector rank 2 + keyword rank 3 example.
func TestRRFMatchesNativeHybrid(t *testing.T) {
	makeHit := func(id string, score float64) hit {
		i := &Item{ID: id}
		return hit{row: row{binding: &Binding{KBID: "manual"}, source: i, item: i}, score: score}
	}
	vec, kw, both, other := makeHit("vec", .9), makeHit("kw", 16.1239), makeHit("both", .8), makeHit("other", 8.06195)
	result := fuse(map[string][]hit{"vector": {vec, both}, "keyword": {kw, other, both}})
	require.Len(t, result, 4)
	require.Equal(t, "both", result[0].source.ID)
	require.InDelta(t, .979, result[0].score, .001)
	require.InDelta(t, .7, result[1].score, 1e-9)
	require.InDelta(t, .3, result[2].score, 1e-9)
	result = fuse(map[string][]hit{"vector": {both, vec}, "keyword": {both}})
	require.InDelta(t, 1, result[0].score, 1e-9)
	result = fuse(map[string][]hit{"vector": {vec}})
	require.InDelta(t, .9, result[0].score, 1e-9)
	result = fuse(map[string][]hit{"keyword": {kw, other}})
	require.InDelta(t, 1, result[0].score, 1e-9)
	require.InDelta(t, .5, result[1].score, 1e-9)
}

func TestStableTieByChunkID(t *testing.T) {
	var rows []row
	for _, id := range []string{"b", "c", "a"} {
		item := &Item{ID: id, Title: "E100"}
		rows = append(rows, row{binding: &Binding{KBID: "kb"}, source: item, item: item})
	}
	e := Engine{}
	for _, route := range []string{"keyword", "vector"} {
		hits, err := e.recall(context.Background(), route, rows, "E100", nil)
		require.NoError(t, err)
		require.Len(t, hits, 3)
		require.Equal(t, "a", hits[0].source.ID)
	}
}
