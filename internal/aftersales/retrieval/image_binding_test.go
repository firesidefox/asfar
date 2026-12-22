package retrieval_test

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestImageBindingsNeedOneCommonReleaseAndExactAnswerSource(t *testing.T) {
	all := retrieval.Scope{All: true}
	v1 := retrieval.Scope{Include: []string{"7.0.29.1"}}
	v2 := retrieval.Scope{Include: []string{"7.0.29.2"}}
	product := retrieval.Product{ID: "nsag", Name: "网关", Enabled: true}
	for _, tc := range []struct {
		name, purpose, kind string
		binding, item       retrieval.Scope
		reason              string
		unverified          bool
	}{
		{"common", "answer", "document", all, v2, "", false},
		{"escaped", "answer", "faq", v2, all, "", false},
		{"identify_only", "identify", "document", all, all, "not_published", false},
		{"wiki_page", "answer", "wiki", all, all, "unsupported_source", true},
		{"not_reviewed", "answer", "document", all, all, "not_published", false},
		{"different_releases", "answer", "document", v1, v2, "scope_mismatch", false},
		{"excluded", "answer", "document", retrieval.Scope{All: true, Exclude: []string{"7.0.x"}}, v2, "scope_mismatch", false},
		{"unknown_release", "answer", "document", all, retrieval.Scope{Series: []string{"8.x"}}, "scope_unverified", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := retrieval.Item{ID: "chunk/a", Revision: "r", Kind: tc.kind, Title: "文档", Content: "已读内容",
				Approved: tc.name != "not_reviewed", Scope: tc.item}
			product.Bindings = []retrieval.Binding{{KBID: "kb/1", Purpose: tc.purpose, Scope: tc.binding, Items: []retrieval.Item{item}}}
			engine, err := retrieval.New([]retrieval.Product{product})
			require.NoError(t, err)
			report := engine.CheckImageBindings([]retrieval.ImageBinding{{ProductID: "nsag", SourceRef: "kb%2F1/chunk%2Fa", Revision: "r"}},
				map[string][]string{"nsag": {"7.0.29.1", "7.0.29.2"}})
			require.Equal(t, 1, report.Available+report.Mismatched+report.Unverified)
			if tc.reason == "" {
				require.Equal(t, 1, report.Available)
				require.Empty(t, report.Reasons)
				return
			}
			require.Equal(t, map[string]int{tc.reason: 1}, report.Reasons)
			require.Equal(t, tc.unverified, report.Unverified == 1)
			require.Zero(t, report.Available)
		})
	}
}
