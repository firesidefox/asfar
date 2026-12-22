package retrieval_test

import (
	"context"
	"testing"

	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

var all = r.Scope{All: true}

func manual(id string) r.Item {
	return r.Item{ID: id, Title: "诊断日志", Content: "进入系统诊断，导出诊断日志", Approved: true, Revision: "r1", Scope: all}
}

func catalog(t *testing.T, items []r.Item, opts ...r.Option) *r.Engine {
	t.Helper()
	engine, err := r.New([]r.Product{{ID: "nsag", Name: "NSAG", Enabled: true, Bindings: []r.Binding{{KBID: "manual", Scope: all, Items: items}}}, {ID: "aisg", Name: "AISG"}}, opts...)
	require.NoError(t, err)
	return engine
}

func TestProductBounds(t *testing.T) {
	unreviewed := manual("draft")
	unreviewed.Approved = false
	items := []r.Item{manual("manual"), unreviewed}
	engine := catalog(t, items)
	items[0].Content = "修改原切片不影响已发布快照"
	require.Len(t, engine.Products(), 1)
	q := r.Query{ProductID: "nsag", Query: "怎么导出诊断日志"}
	result, err := engine.Search(context.Background(), q)
	require.NoError(t, err)
	require.Equal(t, "ok", result.Status)
	require.Len(t, result.Evidence, 1)
	require.Equal(t, "进入系统诊断，导出诊断日志", result.Evidence[0].Excerpt)
	require.NotEmpty(t, result.Evidence[0].ID)
	for _, id := range []string{"", "aisg", "missing"} {
		q.ProductID = id
		_, err = engine.Search(context.Background(), q)
		require.Error(t, err)
	}
}

func TestScopeWithoutCandidatesIsDistinctFromNoMatch(t *testing.T) {
	q := r.Query{ProductID: "nsag", Query: "unrelatedterm"}
	for _, approved := range []bool{false, true} {
		item := manual("manual")
		item.Approved = approved
		got, err := catalog(t, []r.Item{item}).Search(context.Background(), q)
		require.NoError(t, err)
		if approved {
			require.Equal(t, "empty", got.Status)
		} else {
			require.Equal(t, "unavailable", got.Status)
		}
		require.Equal(t, !approved, got.NoEligibleSources)
	}
}
