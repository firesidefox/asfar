package retrieval_test

import (
	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestT54WikiParagraphUsesExactSourceOrRemainsNavigation(t *testing.T) {
	a, b := manual("A"), manual("B")
	a.Title, a.Content = "登录", "证书登录入口"
	b.Title, b.Content = "排障", "请导出审查事件"
	page := r.Item{Kind: "wiki", ID: "page", Title: "排障说明", Content: "登录需要证书。\n证书登录审计入口。", Approved: true, Scope: all, Revision: "w1",
		Sources: []r.Source{{ID: "A", Revision: "r1"}, {ID: "B", Revision: "r1"}},
		Passages: []r.WikiPassage{
			{Ref: "p1", Text: "登录需要证书。", SourceID: "A"},
			{Ref: "p2", Text: "证书登录审计入口。", SourceID: "B"},
		}}
	for _, mapped := range []bool{true, false} {
		if !mapped {
			page.Passages = page.Passages[:1]
		}
		products := testSnapshot()
		products[0].Bindings = []r.Binding{{KBID: "manual", Scope: all, Items: []r.Item{a, b, page}}}
		engine, err := r.NewWithModels(t.Context(), products, spaceModel{document: []float32{-1, 0}}, models{score: 1})
		require.NoError(t, err)
		result, err := engine.Search(t.Context(), r.Query{ProductID: "nsag", Query: "证书登录审计入口"})
		require.NoError(t, err)
		require.Equal(t, "manual/A", result.Evidence[0].SourceRef)
		require.Equal(t, []string{"keyword"}, result.Evidence[0].MatchedBy)
		if mapped {
			require.Len(t, result.Evidence, 2)
			require.Equal(t, "manual/B", result.Evidence[1].SourceRef)
			require.Equal(t, []string{"wiki"}, result.Evidence[1].MatchedBy)
			require.Equal(t, "p2", result.Evidence[1].PassageRef)
			require.Equal(t, "page", result.Evidence[1].PageRef)
		} else {
			require.Len(t, result.Evidence, 1)
			require.Len(t, result.Leads, 1)
			require.Equal(t, "page", result.Leads[0].PageRef)
			require.Empty(t, result.Leads[0].PassageRef)
			require.Empty(t, result.Leads[0].Excerpt)
		}
	}
}
