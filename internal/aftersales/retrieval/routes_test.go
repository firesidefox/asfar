package retrieval_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	r "github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/firesidefox/asfar/internal/models/rerank"
	"github.com/stretchr/testify/require"
)

func testSnapshot() []r.Product {
	doc := manual("D")
	wiki := r.Item{Kind: "wiki", ID: "W", Title: "诊断日志", Content: "Wiki 介绍诊断日志", Revision: "w1", Approved: true, Scope: all,
		Sources: []r.Source{{ID: "D", Revision: "r1"}}, SourceID: "D", PassageRef: "W/w1/p1"}
	faq := r.Item{Kind: "faq", ID: "F", Title: "导出诊断日志", Content: "手册答复", Revision: "f1", Approved: true, Scope: all,
		Aliases: []string{"获取诊断日志"}, Negatives: []string{"不能导出诊断日志", "VPN 诊断日志"}}
	return []r.Product{{ID: "nsag", Name: "NSAG", Aliases: []string{"下一代安全认证网关"}, Enabled: true,
		Bindings: []r.Binding{{KBID: "manual", Scope: all, Items: []r.Item{doc, wiki}}, {KBID: "faq", Scope: all, Items: []r.Item{faq}}}}}
}

var q = r.Query{ProductID: "nsag", Query: "导出诊断日志", OriginalQuestion: "怎么导出诊断日志？"}

func TestSameSourceFusionAndIndependentFAQ(t *testing.T) {
	engine, err := r.New(testSnapshot())
	require.NoError(t, err)
	got, err := engine.Search(t.Context(), q)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"vector": "hit", "keyword": "hit", "wiki": "hit", "faq": "hit"}, got.Routes)
	require.Equal(t, "ok", got.Status)
	require.Len(t, got.Evidence, 2)
	doc, faq := got.Evidence[0], got.Evidence[1]
	require.Equal(t, []string{"vector", "keyword", "wiki"}, doc.MatchedBy)
	require.Equal(t, "W/w1/p1", doc.PassageRef)
	require.Equal(t, "进入系统诊断，导出诊断日志", doc.Excerpt)
	require.Equal(t, []string{"faq"}, faq.MatchedBy)
	require.Equal(t, "F", faq.ItemID)
	require.NotEmpty(t, faq.ContentHash)
	require.NotEmpty(t, faq.PublicationRef)
	require.NotEmpty(t, faq.IndexRevision)
	require.NotEqual(t, doc.ID, faq.ID)
}

func TestVersionAndNegativeFiltersPrecedeQuota(t *testing.T) {
	products := testSnapshot()
	b := products[0].Bindings
	b[0].Scope = r.Scope{Series: []string{"7.x"}}
	b[1].Scope = b[0].Scope
	old := r.Scope{Series: []string{"5.x", "7.x"}, Exclude: []string{"7.0.29.2"}}
	for i := 0; i < 30; i++ {
		item := manual(fmt.Sprint("old", i))
		item.Scope = old
		item.Content = "导出诊断日志"
		b[0].Items = append([]r.Item{item}, b[0].Items...)
		item.Kind = "faq"
		item.Negatives = []string{}
		b[1].Items = append([]r.Item{item}, b[1].Items...)
	}
	engine, err := r.New(products)
	require.NoError(t, err)
	query := q
	query.Version = "7.0.29.2"
	got, err := engine.Search(t.Context(), query)
	require.NoError(t, err)
	require.Len(t, got.Evidence, 2)
	for _, ev := range got.Evidence {
		require.NotContains(t, ev.SourceRef, "old")
	}
	query.OriginalQuestion = " VPN 诊断日志 "
	got, err = engine.Search(t.Context(), query)
	require.NoError(t, err)
	require.Len(t, got.Evidence, 1)
	require.Equal(t, "document", got.Evidence[0].SourceType)
	query.Query = "vpn 诊断日志"
	query.OriginalQuestion = "找诊断日志"
	got, err = engine.Search(t.Context(), query)
	require.NoError(t, err)
	require.Len(t, got.Evidence, 1)
	require.Equal(t, "document", got.Evidence[0].SourceType)
	for _, v := range []string{"", "5.2.5", "7.0.29.2-patch005"} {
		query.Version = v
		got, err = engine.Search(t.Context(), query)
		require.NoError(t, err)
		require.Empty(t, got.Evidence)
		require.NotEqual(t, "ok", got.Status)
	}
}

func TestUnapprovedAndUnmappedSources(t *testing.T) {
	products := testSnapshot()
	bindings := products[0].Bindings
	bindings[0].Items[1].Sources = append(bindings[0].Items[1].Sources, r.Source{ID: "missing", Revision: "1"})
	bindings[1].Items[0].Negatives = nil
	engine, err := r.New(products)
	require.NoError(t, err)
	result, err := engine.Search(t.Context(), q)
	require.NoError(t, err)
	require.Len(t, result.Evidence, 1)
	require.Equal(t, []string{"vector", "keyword"}, result.Evidence[0].MatchedBy)
	require.Empty(t, result.Leads)
	bindings[0].Items[1].Sources = bindings[0].Items[1].Sources[:1]
	bindings[0].Items[1].PassageRef = ""
	engine, err = r.New(products)
	require.NoError(t, err)
	result, err = engine.Search(t.Context(), q)
	require.NoError(t, err)
	require.Len(t, result.Leads, 1)
	require.Empty(t, result.Leads[0].Excerpt)
	require.Equal(t, []string{"vector", "keyword"}, result.Evidence[0].MatchedBy)
	bindings[0].Items[0].Revision = "r2"
	engine, err = r.New(products)
	require.NoError(t, err)
	result, err = engine.Search(t.Context(), q)
	require.NoError(t, err)
	require.Empty(t, result.Leads)
}

func TestTrialGroupsAndIdentification(t *testing.T) {
	for group, want := range map[string][]string{"A": {"vector", "keyword"}, "B": {"wiki"}, "C": {"vector", "keyword", "wiki"}, "D": {"vector", "keyword", "wiki", "faq"}} {
		engine, err := r.New(testSnapshot(), r.WithGroup(group))
		require.NoError(t, err)
		result, err := engine.Search(t.Context(), q)
		require.NoError(t, err)
		var paths []string
		for _, h := range result.Evidence {
			paths = append(paths, h.MatchedBy...)
		}
		require.ElementsMatch(t, want, paths, group)
		query := q
		query.Purpose = "identify"
		result, err = engine.Search(t.Context(), query)
		require.NoError(t, err)
		require.Equal(t, "unavailable", result.Status)
	}
}

// Simulate only the boundaries used by actual WeKnora model clients.
type models struct {
	embedErr, rankErr error
	score             float64
}

func (m models) Embed(context.Context, string) ([]float32, error) { return []float32{1, 0}, m.embedErr }
func (m models) BatchEmbed(_ context.Context, text []string) ([][]float32, error) {
	vec := make([][]float32, len(text))
	for i := range text {
		vec[i] = []float32{1, 0}
	}
	return vec, nil
}
func (m models) Rerank(_ context.Context, _ string, docs []string) ([]rerank.RankResult, error) {
	out := make([]rerank.RankResult, len(docs))
	for i := range docs {
		out[i] = rerank.RankResult{Index: i, RelevanceScore: m.score}
	}
	return out, m.rankErr
}

func TestFailureAndRerankThresholds(t *testing.T) {
	for _, test := range []struct {
		name string
		models
		status, rerank  string
		evidence, leads int
	}{
		{"vector timeout", models{embedErr: context.DeadlineExceeded, score: 1}, "partial", "ok", 1, 0},
		{"rerank error", models{rankErr: errors.New("private-model-url")}, "partial", "fallback", 0, 2},
		{"low score", models{score: .1}, "empty", "ok", 0, 0},
		{"lead threshold", models{score: .15}, "empty", "ok", 0, 2},
		{"lead", models{score: .2}, "empty", "ok", 0, 2},
		{"accepted", models{score: .30}, "ok", "ok", 2, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			engine, err := r.NewWithModels(t.Context(), testSnapshot(), test.models, test.models)
			require.NoError(t, err)
			result, err := engine.Search(t.Context(), q)
			require.NoError(t, err)
			require.Equal(t, test.status, result.Status)
			require.Equal(t, test.rerank, result.Rerank)
			require.Len(t, result.Evidence, test.evidence)
			require.Len(t, result.Leads, test.leads)
			raw, err := json.Marshal(result)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "private-model-url")
			if test.embedErr != nil {
				require.Equal(t, "timeout", result.Routes["vector"])
				require.Equal(t, "timeout", result.Routes["faq"])
				require.Equal(t, "hit", result.Routes["keyword"])
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err = engine.Search(ctx, q)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestFallbackInterleavesRoutes(t *testing.T) {
	products := testSnapshot()
	b := &products[0].Bindings[0]
	b.Items = append(b.Items, manual("D2"))
	m := models{rankErr: context.DeadlineExceeded}
	engine, err := r.NewWithModels(t.Context(), products, m, m)
	require.NoError(t, err)
	got, err := engine.Search(t.Context(), q)
	require.NoError(t, err)
	require.Equal(t, "partial", got.Status)
	require.Empty(t, got.Evidence)
	require.Len(t, got.Leads, 3)
	require.Equal(t, "manual/D", got.Leads[0].SourceRef)
	require.Equal(t, "faq/F", got.Leads[1].SourceRef)
	require.Equal(t, "manual/D2", got.Leads[2].SourceRef)
	for _, h := range got.Leads {
		require.Empty(t, h.Excerpt)
	}
}

func TestFAQOnlyFailureAndEmptyResults(t *testing.T) {
	products := testSnapshot()
	products[0].Bindings = products[0].Bindings[1:]
	m := models{embedErr: context.DeadlineExceeded}
	engine, err := r.NewWithModels(t.Context(), products, m, m)
	require.NoError(t, err)
	got, err := engine.Search(t.Context(), q)
	require.NoError(t, err)
	require.Equal(t, "error", got.Status)
	require.Equal(t, "timeout", got.Routes["faq"])
	require.Empty(t, got.Evidence)
	offline, err := r.New(products)
	require.NoError(t, err)
	query := q
	query.Query = "E-2056"
	got, err = offline.Search(t.Context(), query)
	require.NoError(t, err)
	require.Equal(t, "empty", got.Status)
	require.Equal(t, "empty", got.Routes["faq"])
	query.OriginalQuestion = ""
	got, err = offline.Search(t.Context(), query)
	require.NoError(t, err)
	require.Equal(t, "unavailable", got.Status)
	require.Equal(t, "skipped", got.Routes["faq"])
}

func TestResultContractForOrdinaryQuestion(t *testing.T) {
	engine, err := r.New(testSnapshot())
	require.NoError(t, err)
	query := q
	query.Version = "7.0.29.2"
	result, err := engine.Search(t.Context(), query)
	require.NoError(t, err)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	require.Equal(t, []any{}, got["facts"])
	require.Equal(t, []any{}, got["must_keep"])
	require.Equal(t, query.Version, got["evidence"].([]any)[0].(map[string]any)["applicable_to"])
}

type recordingModels struct {
	models
	indexed []string
}

func (m *recordingModels) BatchEmbed(ctx context.Context, text []string) ([][]float32, error) {
	m.indexed = append(m.indexed, text...)
	return m.models.BatchEmbed(ctx, text)
}

func TestModelIndexSkipsUnscopedAndUnpublishedText(t *testing.T) {
	products := testSnapshot()
	b := &products[0].Bindings[0]
	unknown := manual("unknown")
	unknown.Scope = r.Scope{}
	draft := manual("draft")
	draft.Approved = false
	b.Items = append(b.Items, unknown, draft)
	products[0].Bindings[1].Scope = r.Scope{}
	m := &recordingModels{}
	_, err := r.NewWithModels(t.Context(), products, m, m)
	require.NoError(t, err)
	require.Len(t, m.indexed, 1)
}
