package aftersales

import (
	"testing"

	"github.com/firesidefox/asfar/internal/aftersales/catalog"
	"github.com/firesidefox/asfar/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestProductSearchNoticeRequiresCurrentCitedResult(t *testing.T) {
	tools := turnTools{
		turn: turn{ID: "now"},
		site: catalog.Observations{
			{ProductID: "nsag", ObjectRef: "n", Source: "now", Role: "current"},
			{ProductID: "aisg", ObjectRef: "a", Source: "now", Role: "current"},
			{ProductID: "other", Source: "previous", Role: "current"},
		},
		evidence: map[string]citation{
			"E1": {product: "nsag", role: "current", object: "n"},
			"E2": {product: "nsag", role: "previous", object: "n"},
			"E3": {product: "aisg", role: "current", object: "a"},
			"E4": {product: "nsag", role: "current", object: "other"},
		},
	}
	q := retrieval.Query{ProductID: "nsag", ObjectRef: "n", Purpose: "answer", VersionRole: "current"}
	tools.recordProductSearch(q, true)
	used := map[string]bool{"E1": true}
	for _, invalid := range []retrieval.Query{
		{ProductID: "aisg", ObjectRef: "a", Purpose: "identify", VersionRole: "current"},
		{ProductID: "aisg", ObjectRef: "a", Purpose: "answer", VersionRole: "target"},
		{ProductID: "aisg", ObjectRef: "different", Purpose: "answer", VersionRole: "current"},
		{ProductID: "other", Purpose: "answer", VersionRole: "current"},
		{ProductID: "unknown", Purpose: "answer", VersionRole: "current"},
	} {
		tools.recordProductSearch(invalid, false)
		require.Empty(t, tools.incompleteSearch(used))
	}
	q.ProductID, q.ObjectRef = "aisg", "a"
	tools.recordProductSearch(q, false)
	require.Empty(t, tools.incompleteSearch(nil))
	require.Empty(t, tools.incompleteSearch(map[string]bool{"E2": true, "E3": true, "E4": true, "unknown": true}))
	require.Contains(t, tools.incompleteSearch(used), "AISG 资料暂不可用")
	tools.closed = true
	tools.recordProductSearch(q, true)
	require.Contains(t, tools.incompleteSearch(used), "AISG 资料暂不可用")
	// A completed search (even with zero hits) wins in either completion order.
	tools.closed = false
	tools.recordProductSearch(q, true)
	require.Empty(t, tools.incompleteSearch(used))
	tools.recordProductSearch(q, false)
	require.Empty(t, tools.incompleteSearch(used))
}
