package aftersales

import (
	"fmt"
	"testing"

	"github.com/Tencent/WeKnora/internal/aftersales/catalog"
	"github.com/Tencent/WeKnora/internal/aftersales/retrieval"
	"github.com/stretchr/testify/require"
)

func TestRecoveryCitationsIgnoreEphemeralHandlesOnTies(t *testing.T) {
	// Seven equally relevant passages compete for six positions. The one
	// explicitly opened after retrieval should survive every relabelling.
	var expected []string
	for offset := range 7 {
		tools := turnTools{message: "UKey", evidence: map[string]citation{}, evidenceRefs: map[string]string{}}
		q := retrieval.Query{ProductID: "nsag", VersionRole: "current", Purpose: "answer"}
		for i := range 7 {
			e := retrieval.Evidence{ID: fmt.Sprintf("part-%d", i), DocumentID: fmt.Sprintf("doc-%d", i),
				Title: fmt.Sprintf("文档%d", i), Readable: true, ApplicableTo: "all", ReviewStatus: "approved",
				SourceType: "document", Excerpt: "请核对 UKey 证书。", MatchedBy: []string{"keyword"}}
			tools.evidenceRefs[e.ID+"\x00"+e.Excerpt] = fmt.Sprintf("ev_%015d", (i+offset)%7)
			hit := e
			tools.retainEvidence(q, &hit)
			if i == 6 {
				e.MatchedBy = nil
				tools.retainEvidence(q, &e)
				require.Equal(t, hit.ID, e.ID)
			}
		}
		var selected []string
		for _, id := range tools.recoveryCitations() {
			selected = append(selected, tools.evidence[id].item.DocumentID)
		}
		require.Len(t, selected, 6)
		require.Equal(t, "doc-6", selected[0])
		if offset == 0 {
			expected = selected
		}
		require.Equal(t, expected, selected)
		tools.message = "许可到期"
		require.Empty(t, tools.recoveryCitations(), "opening a passage cannot make it relevant")
		_, reason := tools.recoverySelection(false)
		require.Equal(t, "no_ranked_match", reason)
	}
}

func TestRecoveryCitationsStayWithinOneReviewedScope(t *testing.T) {
	base := citation{product: "a", role: "current", object: "gateway", item: retrieval.Evidence{
		Readable: true, SourceType: "document", ReviewStatus: "approved", ApplicableTo: "2.x",
		Title: "远程维护", Excerpt: "核对管理通道。",
	}}
	tools := turnTools{message: "管理通道", evidence: map[string]citation{"A": base}}
	require.Equal(t, []string{"A"}, tools.recoveryCitations())
	tools.site = catalog.Observations{{ProductID: "a", ObjectRef: "gateway"}}
	require.Equal(t, []string{"A"}, tools.recoveryCitations())
	for _, other := range []catalog.Observation{
		{ProductID: "b", ObjectRef: "gateway", Role: "current"},
		{ProductID: "a", ObjectRef: "other", Role: "current"},
		{ProductID: "a", ObjectRef: "gateway", Role: "target"},
		{ProductID: "a", ObjectRef: "gateway", Role: "current", VersionStatus: "conflict"},
	} {
		tools.site = catalog.Observations{{ProductID: "a", ObjectRef: "gateway", Role: "current"}, other}
		require.Empty(t, tools.recoveryCitations())
		tools.site = catalog.Observations{other}
		require.Empty(t, tools.recoveryCitations())
	}
	tools.site = nil
	for name, change := range map[string]func(*citation){
		"product": func(c *citation) { c.product = "b" },
		"role":    func(c *citation) { c.role = "target" },
		"object":  func(c *citation) { c.object = "client" },
		"release": func(c *citation) { c.item.ApplicableTo = "1.x" },
		"lead":    func(c *citation) { c.item.Readable = false },
		"pending": func(c *citation) { c.item.ReviewStatus = "pending" },
		"faq":     func(c *citation) { c.item.SourceType = "faq" },
		"empty":   func(c *citation) { c.item.Excerpt = "" },
	} {
		other := base
		change(&other)
		tools.evidence["B"] = other
		_, reason := tools.recoverySelection(false)
		require.Contains(t, []string{"mixed_scope", "ineligible_source"}, reason)
		require.Empty(t, tools.recoveryCitations(), name)
	}
	for i := range 9 {
		item := base
		item.item.Title = fmt.Sprintf("文档%d", i)
		tools.evidence[item.item.Title] = item
	}
	delete(tools.evidence, "B")
	require.Len(t, tools.recoveryCitations(), 6)
	tools.otherCall = true
	require.Empty(t, tools.recoveryCitations())
	tools.otherCall = false
	tools.message = "许可证过期"
	require.Empty(t, tools.recoveryCitations())
}
