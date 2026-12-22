package retrieval_test

import (
	"context"
	"sync/atomic"
	"testing"

	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

type countingModel struct {
	models
	queries atomic.Int32
}

func (m *countingModel) Embed(ctx context.Context, text string) ([]float32, error) {
	m.queries.Add(1)
	return m.models.Embed(ctx, text)
}

func TestAllowedKBsBeforeVectorAndFAQRequests(t *testing.T) {
	products := testSnapshot()
	products[0].Bindings[1].VectorSpaces = []string{"faq"}
	docModel, faqModel := new(countingModel), new(countingModel)
	e, err := r.NewWithSpaces(t.Context(), products, map[string]r.Embedder{"default": docModel, "faq": faqModel}, models{score: 1})
	require.NoError(t, err)
	query := q
	query.AllowedKBs = []string{}
	got, err := e.Search(t.Context(), query)
	require.NoError(t, err)
	require.Empty(t, got.Groups)
	require.Zero(t, docModel.queries.Load())
	query.AllowedKBs = []string{"manual"}
	query.RequiredKBs = []string{"faq"}
	got, err = e.Search(t.Context(), query)
	require.NoError(t, err)
	require.Equal(t, "needs_verification", got.Verification)
	require.Len(t, got.Evidence, 1)
	require.Equal(t, "manual/D", got.Evidence[0].SourceRef)
	require.EqualValues(t, 1, docModel.queries.Load())
	require.Zero(t, faqModel.queries.Load())
}

func TestBrowseNamespacedPagesAndSources(t *testing.T) {
	products := testSnapshot()
	other := testSnapshot()[0].Bindings[0]
	other.KBID = "manual/other"
	other.Items[0].Content = "别库资料"
	other.Items[1].Title = "另一页面"
	other.Items[1].Content = "独立内容"
	products[0].Bindings = append(products[0].Bindings, other)
	e, err := r.New(products, r.WithGroup("B"))
	require.NoError(t, err)
	require.Equal(t, "B", e.Group())
	query := r.Query{ProductID: "nsag"}
	list, err := e.Browse(t.Context(), query, "wiki", "")
	require.NoError(t, err)
	require.Equal(t, []r.Entry{
		{ID: "manual/W", SourceRef: "manual/W", Kind: "wiki", Title: "诊断日志"},
		{ID: "manual%2Fother/W", SourceRef: "manual%2Fother/W", Kind: "wiki", Title: "另一页面"},
	}, list)
	query.Query = "独立"
	filtered, err := e.Browse(t.Context(), query, "wiki", "")
	require.NoError(t, err)
	require.Equal(t, list[1:], filtered)
	query.Query = ""
	page, err := e.Browse(t.Context(), query, "wiki", list[1].ID)
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.Equal(t, "独立内容", page[0].Content)
	require.Equal(t, []r.Source{{ID: "manual%2Fother/D", Revision: "r1"}}, page[0].Sources)
	doc, err := e.Browse(t.Context(), query, "document", page[0].Sources[0].ID)
	require.NoError(t, err)
	require.Len(t, doc, 1)
	require.Equal(t, "别库资料", doc[0].Content)
	query.AllowedKBs = []string{"manual"}
	for _, id := range []string{"D", "manual/W", "manual/other/D", page[0].Sources[0].ID} {
		out, err := e.Browse(t.Context(), query, "document", id)
		require.NoError(t, err)
		require.Empty(t, out)
	}
	query.AllowedKBs = []string{}
	denied, err := e.Browse(t.Context(), query, "wiki", "")
	require.NoError(t, err)
	require.Empty(t, denied)
}

func TestBrowseValidatesPageAndEverySourceWithinOneBinding(t *testing.T) {
	for _, reason := range []string{"unapproved", "stale", "missing", "version", "binding", "purpose", "group"} {
		t.Run(reason, func(t *testing.T) {
			products := testSnapshot()
			products[0].Bindings = append(products[0].Bindings, r.Binding{KBID: "another", Scope: all, Items: []r.Item{manual("X")}})
			b := &products[0].Bindings[0]
			page := &b.Items[1]
			group := "D"
			switch reason {
			case "unapproved":
				page.Approved = false
			case "stale":
				b.Items[0].Revision = "r2"
			case "missing":
				page.Sources = append(page.Sources, r.Source{ID: "X", Revision: "r1"})
			case "version":
				b.Items[0].Scope = r.Scope{Series: []string{"5.x"}}
			case "binding":
				b.Scope = r.Scope{Series: []string{"5.x"}}
			case "purpose":
				b.Purpose = "identify"
			case "group":
				group = "A"
			}
			e, err := r.New(products, r.WithGroup(group))
			require.NoError(t, err)
			for _, id := range []string{"", "manual/W"} {
				result, err := e.Browse(t.Context(), r.Query{ProductID: "nsag", Version: "7.1"}, "wiki", id)
				require.NoError(t, err)
				require.Empty(t, result)
			}
		})
	}
}
